package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"chess-tutor/internal/engine"
	"chess-tutor/internal/game"
	"chess-tutor/internal/storage"
	"chess-tutor/internal/tutor"
)

type fakeAnalyzer struct {
	analysis   engine.Analysis
	err        error
	onCall     func()
	lastFEN    string
	lastLimits engine.Limits
	calls      int
}

func (f *fakeAnalyzer) Analyze(_ context.Context, fen string, limits engine.Limits) (engine.Analysis, error) {
	f.calls++
	f.lastFEN = fen
	f.lastLimits = limits
	if f.onCall != nil {
		f.onCall()
	}
	return f.analysis, f.err
}

type fakeExplainer struct {
	chunks     []string
	readyErr   error
	explainErr error
	onExplain  func()
	calls      int
	lastFacts  tutor.Facts
}

func (f *fakeExplainer) Ready() error {
	return f.readyErr
}

func (f *fakeExplainer) Explain(_ context.Context, facts tutor.Facts, onChunk func(string) error) error {
	f.calls++
	f.lastFacts = facts
	if f.onExplain != nil {
		f.onExplain()
	}
	for _, chunk := range f.chunks {
		if err := onChunk(chunk); err != nil {
			return err
		}
	}
	return f.explainErr
}

func newTestHandler(t *testing.T, session *game.Session, analyzer Analyzer) http.Handler {
	t.Helper()
	return newTestHandlerWithTutor(t, session, analyzer, &fakeExplainer{})
}

func newTestHandlerWithTutor(t *testing.T, session *game.Session, analyzer Analyzer, explainer tutor.Explainer) http.Handler {
	t.Helper()

	handler, err := New(Options{
		Static: fstest.MapFS{
			"index.html": &fstest.MapFile{Data: []byte("<!doctype html><title>teste</title>")},
		},
		EnginePath: "stockfish",
		Analyzer:   analyzer,
		Tutor:      explainer,
		Game:       session,
		Storage:    storage.New(filepath.Join(t.TempDir(), "data", "partidas.json")),
		DefaultLimits: engine.Limits{
			MultiPV:  2,
			MoveTime: 500 * time.Millisecond,
		},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return handler
}

func performJSON(t *testing.T, handler http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()

	request := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func decodeSnapshot(t *testing.T, recorder *httptest.ResponseRecorder) game.Snapshot {
	t.Helper()

	var snapshot game.Snapshot
	if err := json.Unmarshal(recorder.Body.Bytes(), &snapshot); err != nil {
		t.Fatalf("decodificar snapshot: %v (body=%s)", err, recorder.Body.String())
	}
	return snapshot
}

func TestGameEndpoints(t *testing.T) {
	session := game.NewSession()
	handler := newTestHandler(t, session, &fakeAnalyzer{})

	response := performJSON(t, handler, http.MethodGet, "/api/game", "")
	if response.Code != http.StatusOK {
		t.Fatalf("GET /api/game status = %d", response.Code)
	}
	snapshot := decodeSnapshot(t, response)
	if snapshot.Turn != "white" || len(snapshot.LegalMoves) != 20 {
		t.Fatalf("estado inicial inesperado: %+v", snapshot)
	}

	response = performJSON(t, handler, http.MethodPost, "/api/game/moves", `{"move":"e2e4"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("POST move status = %d body=%s", response.Code, response.Body.String())
	}
	snapshot = decodeSnapshot(t, response)
	if len(snapshot.Moves) != 1 || snapshot.Moves[0].SAN != "e4" {
		t.Fatalf("lance não aplicado: %+v", snapshot.Moves)
	}

	response = performJSON(t, handler, http.MethodPost, "/api/game/moves", `{"move":"e2e5"}`)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("lance inválido status = %d, want 400", response.Code)
	}

	response = performJSON(t, handler, http.MethodPost, "/api/game/moves", `{"move":`)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("JSON inválido status = %d, want 400", response.Code)
	}

	response = performJSON(t, handler, http.MethodPost, "/api/game/takeback", "")
	if response.Code != http.StatusOK {
		t.Fatalf("takeback status = %d body=%s", response.Code, response.Body.String())
	}
	if snapshot = decodeSnapshot(t, response); len(snapshot.Moves) != 0 {
		t.Fatalf("takeback não removeu o lance: %+v", snapshot.Moves)
	}

	response = performJSON(t, handler, http.MethodPost, "/api/game/takeback", "")
	if response.Code != http.StatusConflict {
		t.Fatalf("takeback vazio status = %d, want 409", response.Code)
	}

	if _, err := session.Move("e2e4"); err != nil {
		t.Fatalf("preparar reset: %v", err)
	}
	response = performJSON(t, handler, http.MethodPost, "/api/game/reset", "")
	if response.Code != http.StatusOK {
		t.Fatalf("reset status = %d", response.Code)
	}
	if snapshot = decodeSnapshot(t, response); len(snapshot.Moves) != 0 {
		t.Fatalf("reset não limpou o histórico: %+v", snapshot.Moves)
	}
}

func TestAnalysisEndpoint(t *testing.T) {
	analyzer := &fakeAnalyzer{
		analysis: engine.Analysis{
			BestMove: "e2e4",
			Ponder:   "e7e5",
			Duration: 12 * time.Millisecond,
			Lines: []engine.Line{{
				MultiPV: 1,
				Depth:   18,
				Score:   engine.Score{Type: "cp", Value: 25},
				Nodes:   12345,
				NPS:     500000,
				PV:      []string{"e2e4", "e7e5"},
			}},
		},
	}
	session := game.NewSession()
	handler := newTestHandler(t, session, analyzer)

	response := performJSON(t, handler, http.MethodPost, "/api/analysis", `{}`)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}

	var analysis analysisResponse
	if err := json.Unmarshal(response.Body.Bytes(), &analysis); err != nil {
		t.Fatalf("decodificar análise: %v", err)
	}

	if analysis.BestMoveSAN != "e4" {
		t.Fatalf("BestMoveSAN = %q, want e4", analysis.BestMoveSAN)
	}
	if len(analysis.Lines) != 1 {
		t.Fatalf("len(Lines) = %d, want 1", len(analysis.Lines))
	}
	if analysis.Lines[0].ScoreText != "+0.25" {
		t.Fatalf("ScoreText = %q, want +0.25", analysis.Lines[0].ScoreText)
	}
	if got := analysis.Lines[0].PVSAN; len(got) != 2 || got[0] != "e4" || got[1] != "e5" {
		t.Fatalf("PVSAN = %v", got)
	}
	if analysis.DurationMS != 12 {
		t.Fatalf("DurationMS = %d, want 12", analysis.DurationMS)
	}
	if analyzer.lastFEN != session.Snapshot().FEN {
		t.Fatalf("FEN enviada ao analyzer = %q", analyzer.lastFEN)
	}
	if analyzer.lastLimits.MultiPV != 2 || analyzer.lastLimits.MoveTime != 500*time.Millisecond {
		t.Fatalf("limites default inesperados: %+v", analyzer.lastLimits)
	}
}

func TestAnalysisOverridesLimits(t *testing.T) {
	analyzer := &fakeAnalyzer{
		analysis: engine.Analysis{
			BestMove: "e2e4",
			Lines: []engine.Line{{
				MultiPV: 1,
				Score:   engine.Score{Type: "cp", Value: 10},
				PV:      []string{"e2e4"},
			}},
		},
	}
	handler := newTestHandler(t, game.NewSession(), analyzer)

	response := performJSON(t, handler, http.MethodPost, "/api/analysis",
		`{"multi_pv":1,"move_time_ms":250}`)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	if analyzer.lastLimits.MultiPV != 1 || analyzer.lastLimits.MoveTime != 250*time.Millisecond {
		t.Fatalf("limites = %+v", analyzer.lastLimits)
	}

	response = performJSON(t, handler, http.MethodPost, "/api/analysis",
		`{"depth":10,"move_time_ms":500}`)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	if analyzer.lastLimits.Depth != 10 || analyzer.lastLimits.MoveTime != 0 {
		t.Fatalf("profundidade deveria ter prioridade: %+v", analyzer.lastLimits)
	}
}

func TestAnalysisRejectsStalePosition(t *testing.T) {
	session := game.NewSession()
	analyzer := &fakeAnalyzer{
		analysis: engine.Analysis{
			BestMove: "e2e4",
			Lines: []engine.Line{{
				MultiPV: 1,
				Score:   engine.Score{Type: "cp", Value: 10},
				PV:      []string{"e2e4"},
			}},
		},
		onCall: func() {
			// Simula um lance chegando enquanto o engine ainda pensa.
			if _, err := session.Move("d2d4"); err != nil {
				t.Errorf("Move() durante análise: %v", err)
			}
		},
	}
	handler := newTestHandler(t, session, analyzer)

	response := performJSON(t, handler, http.MethodPost, "/api/analysis", `{}`)
	if response.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409; body=%s", response.Code, response.Body.String())
	}
}

func TestAnalysisRejectsFinishedGame(t *testing.T) {
	session := game.NewSession()
	for _, move := range []string{"e4", "e5", "Qh5", "Nc6", "Bc4", "Nf6", "Qxf7#"} {
		if _, err := session.Move(move); err != nil {
			t.Fatalf("preparar mate: %v", err)
		}
	}

	analyzer := &fakeAnalyzer{}
	handler := newTestHandler(t, session, analyzer)

	response := performJSON(t, handler, http.MethodPost, "/api/analysis", `{}`)
	if response.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", response.Code)
	}
	if analyzer.calls != 0 {
		t.Fatal("engine não deveria ser chamado em partida encerrada")
	}
}

func TestStaticFrontend(t *testing.T) {
	handler := newTestHandler(t, game.NewSession(), &fakeAnalyzer{})
	response := performJSON(t, handler, http.MethodGet, "/", "")
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d", response.Code)
	}
	if !strings.Contains(response.Body.String(), "teste") {
		t.Fatalf("body inesperado: %s", response.Body.String())
	}
}
