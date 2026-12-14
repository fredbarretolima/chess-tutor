// Package tutor integra uma LLM OpenAI-compatible para explicar, em streaming,
// os fatos produzidos pelo Stockfish.
//
// A LLM nunca recebe a tarefa de calcular lances: o backend envia avaliação,
// melhor lance e linha principal já convertida para SAN. O prompt de sistema
// proíbe explicitamente inventar lances ou avaliações.
package tutor

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

// ErrNotConfigured indica que base_url ou model ainda não foram definidos.
var ErrNotConfigured = errors.New("tutor: LLM não configurada")

// Mode define o tipo de explicação solicitada.
type Mode string

const (
	ModeAnalysis Mode = "analysis"
	ModeHint     Mode = "hint"
)

// ParseMode valida o modo recebido pela API.
func ParseMode(raw string) (Mode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(ModeAnalysis):
		return ModeAnalysis, nil
	case string(ModeHint):
		return ModeHint, nil
	default:
		return "", fmt.Errorf("modo inválido: use %q ou %q", ModeAnalysis, ModeHint)
	}
}

// Explainer é o contrato de streaming usado pela camada HTTP.
type Explainer interface {
	// Ready valida a configuração antes de iniciar uma requisição longa.
	Ready() error
	// Explain transmite a explicação em pedaços. O callback deve escrever e
	// liberar cada pedaço imediatamente; se ele falhar, a requisição à LLM é
	// interrompida.
	Explain(ctx context.Context, facts Facts, onChunk func(string) error) error
}

// Score representa uma avaliação já formatada pelo backend.
type Score struct {
	Type  string
	Value int
	Text  string
}

// Line é uma linha principal do Stockfish, já convertida para SAN.
type Line struct {
	Rank  int
	Depth int
	Score Score
	PVSAN []string
}

// Facts contém exclusivamente dados extraídos do jogo/Stockfish. A LLM deve
// traduzi-los, sem recalcular nada.
type Facts struct {
	FEN         string
	Turn        string
	MoveHistory []string
	BestMoveSAN string
	Lines       []Line
	Mode        Mode
	Question    string
}

// Config aponta para qualquer endpoint compatível com OpenAI Chat Completions.
type Config struct {
	BaseURL     string
	APIKey      string
	Model       string
	Temperature float64
	MaxTokens   int
	// ReasoningEffort é repassado ao provedor. Em modelos "thinking" do Ollama,
	// "none" desativa o raciocínio; vazio omite o campo.
	ReasoningEffort string
}

// Client implementa Explainer usando apenas a biblioteca padrão.
type Client struct {
	cfg        Config
	httpClient *http.Client
}

// NewClient cria o cliente. A configuração é validada em Ready/Explain para
// que o servidor continue útil mesmo sem uma LLM configurada.
func NewClient(cfg Config) *Client {
	return &Client{
		cfg:        cfg,
		httpClient: &http.Client{},
	}
}

// Ready valida base_url e model.
func (c *Client) Ready() error {
	if strings.TrimSpace(c.cfg.BaseURL) == "" {
		return fmt.Errorf("%w: defina tutor.base_url ou TUTOR_BASE_URL", ErrNotConfigured)
	}
	if strings.TrimSpace(c.cfg.Model) == "" {
		return fmt.Errorf("%w: defina tutor.model ou TUTOR_MODEL", ErrNotConfigured)
	}

	parsed, err := url.Parse(c.cfg.BaseURL)
	if err != nil {
		return fmt.Errorf("%w: base_url inválida: %v", ErrNotConfigured, err)
	}
	if (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return fmt.Errorf("%w: base_url deve ser http(s) com host", ErrNotConfigured)
	}
	return nil
}

// Explain envia os fatos e transmite os tokens conforme chegam.
func (c *Client) Explain(ctx context.Context, facts Facts, onChunk func(string) error) error {
	if err := c.Ready(); err != nil {
		return err
	}
	if onChunk == nil {
		return errors.New("tutor: callback onChunk não informado")
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	messages, err := buildMessages(facts)
	if err != nil {
		return err
	}

	body, err := json.Marshal(chatRequest{
		Model:           c.cfg.Model,
		Messages:        messages,
		Stream:          true,
		Temperature:     c.cfg.Temperature,
		MaxTokens:       c.cfg.MaxTokens,
		ReasoningEffort: c.cfg.ReasoningEffort,
	})
	if err != nil {
		return fmt.Errorf("tutor: montar requisição: %w", err)
	}

	endpoint := strings.TrimRight(c.cfg.BaseURL, "/")
	if !strings.HasSuffix(endpoint, "/chat/completions") {
		endpoint += "/chat/completions"
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("tutor: criar requisição: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "text/event-stream")
	request.Header.Set("User-Agent", "chess-tutor/1.0")
	if key := strings.TrimSpace(c.cfg.APIKey); key != "" {
		request.Header.Set("Authorization", "Bearer "+key)
	}

	client := c.httpClient
	if client == nil {
		client = http.DefaultClient
	}

	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("tutor: chamar LLM: %w", err)
	}
	defer response.Body.Close()

	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return newUpstreamError(response)
	}

	return consumeStream(response.Body, onChunk)
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Model           string        `json:"model"`
	Messages        []chatMessage `json:"messages"`
	Stream          bool          `json:"stream"`
	Temperature     float64       `json:"temperature"`
	MaxTokens       int           `json:"max_tokens,omitempty"`
	ReasoningEffort string        `json:"reasoning_effort,omitempty"`
}

type streamChunk struct {
	Choices []struct {
		Delta struct {
			Content string `json:"content"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Error json.RawMessage `json:"error"`
}

func consumeStream(body io.Reader, onChunk func(string) error) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)

	gotContent := false
	finished := false
	done := false

	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}

		payload, isData := strings.CutPrefix(line, "data:")
		if !isData {
			// event:, id:, retry: e comentários não carregam tokens.
			continue
		}

		payload = strings.TrimSpace(payload)
		if payload == "" {
			continue
		}
		if payload == "[DONE]" {
			done = true
			break
		}

		content, chunkFinished, err := processStreamPayload(payload, onChunk)
		if err != nil {
			return err
		}
		gotContent = gotContent || content
		finished = finished || chunkFinished
	}

	if err := scanner.Err(); err != nil {
		return fmt.Errorf("tutor: ler stream: %w", err)
	}
	if !done && !finished {
		return errors.New("tutor: stream terminou sem [DONE] ou finish_reason")
	}
	if !gotContent {
		return errors.New("tutor: LLM não retornou texto")
	}
	return nil
}

func processStreamPayload(payload string, onChunk func(string) error) (bool, bool, error) {
	var chunk streamChunk
	if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
		return false, false, fmt.Errorf("tutor: chunk SSE inválido: %w", err)
	}

	if message := parseErrorMessage(chunk.Error); message != "" {
		return false, false, &UpstreamError{StatusCode: http.StatusOK, Message: message}
	}

	gotContent := false
	finished := false

	for _, choice := range chunk.Choices {
		if choice.FinishReason != "" {
			finished = true
		}
		if choice.Delta.Content == "" {
			continue
		}

		gotContent = true
		if err := onChunk(choice.Delta.Content); err != nil {
			return false, false, fmt.Errorf("tutor: enviar chunk: %w", err)
		}
	}

	return gotContent, finished, nil
}

// UpstreamError preserva o status HTTP devolvido pelo provedor.
type UpstreamError struct {
	StatusCode int
	Message    string
}

func (e *UpstreamError) Error() string {
	return fmt.Sprintf("tutor: LLM respondeu HTTP %d: %s", e.StatusCode, e.Message)
}

func newUpstreamError(response *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(response.Body, 8<<10))

	message := strings.TrimSpace(string(body))
	var envelope struct {
		Message string          `json:"message"`
		Error   json.RawMessage `json:"error"`
	}
	if json.Unmarshal(body, &envelope) == nil {
		if envelope.Message != "" {
			message = envelope.Message
		}
		if parsed := parseErrorMessage(envelope.Error); parsed != "" {
			message = parsed
		}
	}

	if message == "" {
		message = http.StatusText(response.StatusCode)
	}

	return &UpstreamError{
		StatusCode: response.StatusCode,
		Message:    truncate(message, 600),
	}
}

func parseErrorMessage(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}

	var text string
	if json.Unmarshal(raw, &text) == nil && strings.TrimSpace(text) != "" {
		return strings.TrimSpace(text)
	}

	var object struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &object) == nil && strings.TrimSpace(object.Message) != "" {
		return strings.TrimSpace(object.Message)
	}

	return strings.TrimSpace(string(raw))
}

func truncate(value string, limit int) string {
	if utf8.RuneCountInString(value) <= limit {
		return value
	}
	runes := []rune(value)
	return string(runes[:limit]) + "…"
}
