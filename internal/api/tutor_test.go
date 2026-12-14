package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"chess-tutor/internal/engine"
	"chess-tutor/internal/game"
	"chess-tutor/internal/tutor"
)

type parsedSSEEvent struct {
	Name string
	Data string
}

func parseSSE(t *testing.T, body string) []parsedSSEEvent {
	t.Helper()

	blocks := strings.Split(strings.TrimSpace(body), "\n\n")
	events := make([]parsedSSEEvent, 0, len(blocks))

	for _, block := range blocks {
		if strings.TrimSpace(block) == "" {
			continue
		}

		event := parsedSSEEvent{Name: "message"}
		var data []string

		for _, line := range strings.Split(block, "\n") {
			line = strings.TrimSuffix(line, "\r")
			switch {
			case strings.HasPrefix(line, "event:"):
				event.Name = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			case strings.HasPrefix(line, "data:"):
				data = append(data, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
			}
		}

		event.Data = strings.Join(data, "\n")
		events = append(events, event)
	}

	return events
}

func tutorTestAnalysis() engine.Analysis {
	return engine.Analysis{
		BestMove: "g1f3",
		Ponder:   "g8f6",
		Duration: 20 * time.Millisecond,
		Lines: []engine.Line{{
			MultiPV: 1,
			Depth:   18,
			Score:   engine.Score{Type: "cp", Value: 38},
			PV:      []string{"g1f3", "g8f6", "d2d4"},
		}},
	}
}

func TestTutorStreamEndpoint(t *testing.T) {
	analyzer := &fakeAnalyzer{analysis: tutorTestAnalysis()}
	explainer := &fakeExplainer{chunks: []string{"A ideia ", "é desenvolver ", "o cavalo."}}
	handler := newTestHandlerWithTutor(t, game.NewSession(), analyzer, explainer)

	response := performJSON(t, handler, http.MethodPost, "/api/tutor/stream",
		`{"mode":"analysis","multi_pv":2,"move_time_ms":400}`)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	if contentType := response.Header().Get("Content-Type"); !strings.HasPrefix(contentType, "text/event-stream") {
		t.Fatalf("Content-Type = %q", contentType)
	}

	events := parseSSE(t, response.Body.String())
	if len(events) != 5 {
		t.Fatalf("eventos = %d, want 5: %+v", len(events), events)
	}
	if events[0].Name != "meta" || events[1].Name != "token" ||
		events[2].Name != "token" || events[3].Name != "token" || events[4].Name != "done" {
		t.Fatalf("sequência de eventos inesperada: %+v", events)
	}

	var meta analysisResponse
	if err := json.Unmarshal([]byte(events[0].Data), &meta); err != nil {
		t.Fatalf("meta inválido: %v", err)
	}
	if meta.BestMoveSAN != "Nf3" {
		t.Fatalf("BestMoveSAN = %q, want Nf3", meta.BestMoveSAN)
	}
	if len(meta.Lines) != 1 || len(meta.Lines[0].PVSAN) != 3 {
		t.Fatalf("linhas no meta inesperadas: %+v", meta.Lines)
	}

	var text strings.Builder
	for _, event := range events[1:4] {
		var token tutorTokenEvent
		if err := json.Unmarshal([]byte(event.Data), &token); err != nil {
			t.Fatalf("token inválido: %v", err)
		}
		text.WriteString(token.Text)
	}
	if text.String() != "A ideia é desenvolver o cavalo." {
		t.Fatalf("texto = %q", text.String())
	}

	var done tutorDoneEvent
	if err := json.Unmarshal([]byte(events[4].Data), &done); err != nil {
		t.Fatalf("done inválido: %v", err)
	}
	if done.Chars != len([]rune(text.String())) {
		t.Fatalf("Chars = %d, want %d", done.Chars, len([]rune(text.String())))
	}

	if explainer.lastFacts.BestMoveSAN != "Nf3" {
		t.Fatalf("fatos sem best move: %+v", explainer.lastFacts)
	}
	if explainer.lastFacts.Mode != tutor.ModeAnalysis {
		t.Fatalf("mode = %q", explainer.lastFacts.Mode)
	}
	if len(explainer.lastFacts.Lines) != 1 {
		t.Fatalf("fatos sem linhas: %+v", explainer.lastFacts)
	}
	if analyzer.lastLimits.MultiPV != 2 || analyzer.lastLimits.MoveTime != 400*time.Millisecond {
		t.Fatalf("limites = %+v", analyzer.lastLimits)
	}
}

func TestTutorHintForcesMultiPVOne(t *testing.T) {
	analyzer := &fakeAnalyzer{analysis: tutorTestAnalysis()}
	explainer := &fakeExplainer{chunks: []string{"Dica curta."}}
	handler := newTestHandlerWithTutor(t, game.NewSession(), analyzer, explainer)

	response := performJSON(t, handler, http.MethodPost, "/api/tutor/stream",
		`{"mode":"hint","multi_pv":5,"move_time_ms":300}`)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	if analyzer.lastLimits.MultiPV != 1 {
		t.Fatalf("MultiPV = %d, want 1", analyzer.lastLimits.MultiPV)
	}
	if explainer.lastFacts.Mode != tutor.ModeHint {
		t.Fatalf("mode = %q, want hint", explainer.lastFacts.Mode)
	}
}

func TestTutorNotConfiguredReturns503(t *testing.T) {
	analyzer := &fakeAnalyzer{analysis: tutorTestAnalysis()}
	explainer := &fakeExplainer{readyErr: tutor.ErrNotConfigured}
	handler := newTestHandlerWithTutor(t, game.NewSession(), analyzer, explainer)

	response := performJSON(t, handler, http.MethodPost, "/api/tutor/stream", `{}`)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", response.Code)
	}
	if analyzer.calls != 0 || explainer.calls != 0 {
		t.Fatalf("dependências não deveriam ser chamadas: analyzer=%d tutor=%d",
			analyzer.calls, explainer.calls)
	}
}

func TestTutorUpstreamErrorBecomesSSEEvent(t *testing.T) {
	analyzer := &fakeAnalyzer{analysis: tutorTestAnalysis()}
	explainer := &fakeExplainer{
		chunks:     []string{"Texto parcial"},
		explainErr: errors.New("provedor caiu"),
	}
	handler := newTestHandlerWithTutor(t, game.NewSession(), analyzer, explainer)

	response := performJSON(t, handler, http.MethodPost, "/api/tutor/stream", `{}`)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", response.Code)
	}

	events := parseSSE(t, response.Body.String())
	if len(events) != 3 {
		t.Fatalf("eventos = %d, want 3: %+v", len(events), events)
	}
	if events[0].Name != "meta" || events[1].Name != "token" || events[2].Name != "error" {
		t.Fatalf("sequência inesperada: %+v", events)
	}
	if !strings.Contains(events[2].Data, "provedor caiu") {
		t.Fatalf("evento de erro = %s", events[2].Data)
	}
}

func TestTutorRejectsInvalidRequest(t *testing.T) {
	handler := newTestHandlerWithTutor(t, game.NewSession(),
		&fakeAnalyzer{analysis: tutorTestAnalysis()},
		&fakeExplainer{},
	)

	tests := []string{
		`{"mode":"inventado"}`,
		`{"question":"` + strings.Repeat("a", maxQuestionRunes+1) + `"}`,
		`{"multi_pv":99}`,
	}
	for _, body := range tests {
		response := performJSON(t, handler, http.MethodPost, "/api/tutor/stream", body)
		if response.Code != http.StatusBadRequest {
			t.Errorf("body=%s status = %d, want 400; response=%s", body, response.Code, response.Body.String())
		}
	}
}

func TestTutorRejectsFinishedGame(t *testing.T) {
	session := game.NewSession()
	for _, move := range []string{"e4", "e5", "Qh5", "Nc6", "Bc4", "Nf6", "Qxf7#"} {
		if _, err := session.Move(move); err != nil {
			t.Fatalf("preparar mate: %v", err)
		}
	}

	handler := newTestHandlerWithTutor(t, session,
		&fakeAnalyzer{analysis: tutorTestAnalysis()},
		&fakeExplainer{},
	)

	response := performJSON(t, handler, http.MethodPost, "/api/tutor/stream", `{}`)
	if response.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", response.Code)
	}
}
