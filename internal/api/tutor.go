package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"chess-tutor/internal/game"
	"chess-tutor/internal/tutor"
)

type tutorStreamRequest struct {
	Mode       string `json:"mode"`
	MultiPV    int    `json:"multi_pv"`
	MoveTimeMS int    `json:"move_time_ms"`
	Depth      int    `json:"depth"`
	Question   string `json:"question"`
}

type tutorTokenEvent struct {
	Text string `json:"text"`
}

type tutorDoneEvent struct {
	Chars int `json:"chars"`
}

func (s *Server) handleTutorStream(w http.ResponseWriter, r *http.Request) {
	var request tutorStreamRequest
	if err := decodeJSON(w, r, &request); err != nil && !errors.Is(err, io.EOF) {
		s.writeError(w, http.StatusBadRequest, "corpo inválido: "+err.Error())
		return
	}

	mode, err := tutor.ParseMode(request.Mode)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	question := strings.Join(strings.Fields(request.Question), " ")
	if utf8.RuneCountInString(question) > maxQuestionRunes {
		s.writeError(w, http.StatusBadRequest, fmt.Sprintf("a pergunta deve ter no máximo %d caracteres", maxQuestionRunes))
		return
	}

	options := analysisRequest{
		MultiPV:    request.MultiPV,
		MoveTimeMS: request.MoveTimeMS,
		Depth:      request.Depth,
	}
	if err := validateAnalysisOptions(options); err != nil {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	limits := s.analysisLimits(options)
	if mode == tutor.ModeHint {
		// Uma dica não precisa de múltiplas linhas.
		limits.MultiPV = 1
	}

	snapshot := s.game.Snapshot()
	if snapshot.Outcome != "*" {
		s.writeError(w, http.StatusConflict, "a partida já terminou ("+snapshot.Outcome+")")
		return
	}

	// Falha cedo (antes de gastar tempo do Stockfish) se a LLM não estiver
	// configurada. Erros do provedor só aparecem depois, via evento SSE.
	if err := s.tutor.Ready(); err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}

	analysisCtx, cancelAnalysis := context.WithTimeout(r.Context(), analysisTimeout)
	analysis, err := s.runAnalysis(analysisCtx, snapshot, limits)
	cancelAnalysis()
	if err != nil {
		s.handleAnalysisError(w, r, err)
		return
	}

	facts := buildTutorFacts(snapshot, analysis, mode, question)

	streamCtx, cancelStream := context.WithTimeout(r.Context(), tutorStreamTimeout)
	defer cancelStream()

	s.streamTutor(w, r, streamCtx, analysis, facts)
}

// streamTutor envia o metadado estruturado e, depois, os tokens da LLM.
// O status 200 é comprometido antes do primeiro token; erros posteriores são
// comunicados pelo evento "error", pois não é mais possível trocar o status.
func (s *Server) streamTutor(
	w http.ResponseWriter,
	r *http.Request,
	ctx context.Context,
	meta analysisResponse,
	facts tutor.Facts,
) {
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	stream := newSSEStream(w)

	if err := stream.send("meta", meta); err != nil {
		return
	}

	chars := 0
	err := s.tutor.Explain(ctx, facts, func(chunk string) error {
		if chunk == "" {
			return nil
		}
		chars += utf8.RuneCountInString(chunk)
		return stream.send("token", tutorTokenEvent{Text: chunk})
	})

	if err != nil {
		if r.Context().Err() != nil {
			// Cliente desconectou; não há leitor para o evento de erro.
			return
		}

		if ctx.Err() != nil {
			s.logger.Warn("tempo limite do streaming do tutor", "err", err)
			_ = stream.send("error", errorResponse{Error: "tempo limite do tutor excedido"})
			return
		}

		s.logger.Warn("falha no streaming do tutor", "err", err)
		_ = stream.send("error", errorResponse{Error: err.Error()})
		return
	}

	_ = stream.send("done", tutorDoneEvent{Chars: chars})
}

func buildTutorFacts(snapshot game.Snapshot, analysis analysisResponse, mode tutor.Mode, question string) tutor.Facts {
	history := make([]string, len(snapshot.Moves))
	for i, move := range snapshot.Moves {
		history[i] = move.SAN
	}

	lines := make([]tutor.Line, 0, len(analysis.Lines))
	for _, line := range analysis.Lines {
		lines = append(lines, tutor.Line{
			Rank:  line.Rank,
			Depth: line.Depth,
			Score: tutor.Score{
				Type:  line.Score.Type,
				Value: line.Score.Value,
				Text:  line.ScoreText,
			},
			PVSAN: line.PVSAN,
		})
	}

	return tutor.Facts{
		FEN:         snapshot.FEN,
		Turn:        snapshot.Turn,
		MoveHistory: history,
		BestMoveSAN: analysis.BestMoveSAN,
		Lines:       lines,
		Mode:        mode,
		Question:    question,
	}
}

// sseStream encapsula escrita e Flush. http.ResponseController percorre a
// cadeia de Unwrap do middleware até o ResponseWriter original.
type sseStream struct {
	writer     http.ResponseWriter
	controller *http.ResponseController
}

func newSSEStream(w http.ResponseWriter) *sseStream {
	return &sseStream{
		writer:     w,
		controller: http.NewResponseController(w),
	}
}

func (s *sseStream) send(event string, payload any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("serializar evento SSE: %w", err)
	}

	if _, err := fmt.Fprintf(s.writer, "event: %s\ndata: %s\n\n", event, data); err != nil {
		return fmt.Errorf("escrever evento SSE: %w", err)
	}

	if err := s.controller.Flush(); err != nil {
		return fmt.Errorf("flush SSE: %w", err)
	}
	return nil
}
