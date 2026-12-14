package tutor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func testFacts() Facts {
	return Facts{
		FEN:         "rnbqkbnr/pppppppp/8/8/8/8/PPPPPPPP/RNBQKBNR w KQkq - 0 1",
		Turn:        "white",
		MoveHistory: []string{"e4", "e5"},
		BestMoveSAN: "Nf3",
		Lines: []Line{{
			Rank:  1,
			Depth: 18,
			Score: Score{Type: "cp", Value: 38, Text: "+0.38"},
			PVSAN: []string{"Nf3", "Nc6", "Bb5"},
		}},
		Mode: ModeAnalysis,
	}
}

func TestExplainStreamsContent(t *testing.T) {
	var received chatRequest

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s", r.Method)
		}
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if authorization := r.Header.Get("Authorization"); authorization != "Bearer secret" {
			t.Errorf("Authorization = %q", authorization)
		}
		if accept := r.Header.Get("Accept"); accept != "text/event-stream" {
			t.Errorf("Accept = %q", accept)
		}
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Errorf("decodificar requisição: %v", err)
			return
		}

		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"A ideia \"},\"finish_reason\":null}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"é desenvolver.\"},\"finish_reason\":null}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	client := NewClient(Config{
		BaseURL:         server.URL + "/v1",
		APIKey:          "secret",
		Model:           "modelo-teste",
		Temperature:     0.2,
		MaxTokens:       200,
		ReasoningEffort: "none",
	})

	var got strings.Builder
	err := client.Explain(context.Background(), testFacts(), func(chunk string) error {
		got.WriteString(chunk)
		return nil
	})
	if err != nil {
		t.Fatalf("Explain() error = %v", err)
	}
	if got.String() != "A ideia é desenvolver." {
		t.Fatalf("texto = %q", got.String())
	}

	if !received.Stream || received.Model != "modelo-teste" {
		t.Fatalf("requisição inesperada: %+v", received)
	}
	if received.MaxTokens != 200 || received.Temperature != 0.2 {
		t.Fatalf("parâmetros inesperados: %+v", received)
	}
	if received.ReasoningEffort != "none" {
		t.Fatalf("ReasoningEffort = %q, want none", received.ReasoningEffort)
	}
	if len(received.Messages) != 2 {
		t.Fatalf("mensagens = %d, want 2", len(received.Messages))
	}
	if !strings.Contains(received.Messages[0].Content, "Nunca calcule") {
		t.Fatalf("system prompt sem guardrail: %s", received.Messages[0].Content)
	}
	if !strings.Contains(received.Messages[1].Content, "Nf3") ||
		!strings.Contains(received.Messages[1].Content, "+0.38") {
		t.Fatalf("user prompt sem fatos: %s", received.Messages[1].Content)
	}
}

func TestExplainAcceptsStreamWithoutDone(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":null}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
	}))
	defer server.Close()

	client := NewClient(Config{BaseURL: server.URL + "/v1", Model: "m"})
	var got strings.Builder
	if err := client.Explain(context.Background(), testFacts(), func(chunk string) error {
		got.WriteString(chunk)
		return nil
	}); err != nil {
		t.Fatalf("Explain() error = %v", err)
	}
	if got.String() != "ok" {
		t.Fatalf("texto = %q", got.String())
	}
}

func TestExplainUpstreamError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":{"message":"invalid api key"}}`)
	}))
	defer server.Close()

	client := NewClient(Config{BaseURL: server.URL + "/v1", Model: "m"})
	err := client.Explain(context.Background(), testFacts(), func(string) error { return nil })
	if err == nil {
		t.Fatal("esperava erro")
	}

	var upstream *UpstreamError
	if !errors.As(err, &upstream) {
		t.Fatalf("err = %T %v, want *UpstreamError", err, err)
	}
	if upstream.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d", upstream.StatusCode)
	}
	if !strings.Contains(upstream.Message, "invalid api key") {
		t.Fatalf("message = %q", upstream.Message)
	}
}

func TestExplainMalformedChunk(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "data: isto-não-é-json\n\n")
	}))
	defer server.Close()

	client := NewClient(Config{BaseURL: server.URL + "/v1", Model: "m"})
	err := client.Explain(context.Background(), testFacts(), func(string) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "chunk SSE inválido") {
		t.Fatalf("err = %v", err)
	}
}

func TestExplainPropagatesCallbackError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"x\"},\"finish_reason\":null}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	client := NewClient(Config{BaseURL: server.URL + "/v1", Model: "m"})
	sentinel := errors.New("cliente desconectou")
	err := client.Explain(context.Background(), testFacts(), func(string) error {
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want sentinel", err)
	}
}

func TestClientReady(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
		ok   bool
	}{
		{"válida", Config{BaseURL: "https://api.exemplo.com/v1", Model: "m"}, true},
		{"sem base", Config{Model: "m"}, false},
		{"sem model", Config{BaseURL: "https://api.exemplo.com/v1"}, false},
		{"base inválida", Config{BaseURL: "não-é-url", Model: "m"}, false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := NewClient(test.cfg).Ready()
			if test.ok && err != nil {
				t.Fatalf("Ready() error = %v", err)
			}
			if !test.ok && !errors.Is(err, ErrNotConfigured) {
				t.Fatalf("Ready() error = %v, want ErrNotConfigured", err)
			}
		})
	}
}
