// Package api concentra o roteamento HTTP e a tradução entre as camadas
// engine/game e os contratos JSON consumidos pelo frontend.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"time"

	"chess-tutor/internal/engine"
	"chess-tutor/internal/game"
	"chess-tutor/internal/storage"
	"chess-tutor/internal/tutor"
)

const (
	maxBodyBytes       = 1 << 20
	probeTimeout       = 5 * time.Second
	analysisTimeout    = 60 * time.Second
	tutorStreamTimeout = 2 * time.Minute
	maxQuestionRunes   = 500
)

var (
	errPositionChanged    = errors.New("a posição mudou durante a análise")
	errAnalysisConversion = errors.New("falha ao converter a análise para SAN")
)

// Analyzer é o contrato mínimo da API com o motor de análise. O *engine.Engine
// concreto o implementa; testes podem usar um fake.
type Analyzer interface {
	Analyze(ctx context.Context, fen string, limits engine.Limits) (engine.Analysis, error)
}

// Options reúne as dependências do servidor HTTP.
type Options struct {
	Static        fs.FS
	EnginePath    string
	Analyzer      Analyzer
	Tutor         tutor.Explainer
	Game          *game.Session
	Storage       *storage.Store
	DefaultLimits engine.Limits
	Logger        *slog.Logger
}

// Server implementa os handlers HTTP.
type Server struct {
	static        fs.FS
	enginePath    string
	analyzer      Analyzer
	tutor         tutor.Explainer
	game          *game.Session
	storage       *storage.Store
	defaultLimits engine.Limits
	logger        *slog.Logger
}

// New monta o mux com as rotas da API e o frontend embutido.
func New(opts Options) (http.Handler, error) {
	if opts.Static == nil {
		return nil, errors.New("api: frontend estático não informado")
	}
	if opts.Analyzer == nil {
		return nil, errors.New("api: analyzer não informado")
	}
	if opts.Tutor == nil {
		return nil, errors.New("api: tutor não informado")
	}
	if opts.Game == nil {
		return nil, errors.New("api: sessão de jogo não informada")
	}
	if opts.Storage == nil {
		return nil, errors.New("api: storage não informado")
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}

	server := &Server{
		static:        opts.Static,
		enginePath:    opts.EnginePath,
		analyzer:      opts.Analyzer,
		tutor:         opts.Tutor,
		game:          opts.Game,
		storage:       opts.Storage,
		defaultLimits: opts.DefaultLimits,
		logger:        opts.Logger,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", server.handleHealth)
	mux.HandleFunc("GET /api/game", server.handleGame)
	mux.HandleFunc("POST /api/game/moves", server.handleMove)
	mux.HandleFunc("POST /api/game/takeback", server.handleTakeback)
	mux.HandleFunc("POST /api/game/reset", server.handleReset)
	mux.HandleFunc("POST /api/analysis", server.handleAnalysis)
	mux.HandleFunc("POST /api/tutor/stream", server.handleTutorStream)
	mux.HandleFunc("GET /api/games", server.handleListGames)
	mux.HandleFunc("POST /api/games", server.handleSaveGame)
	mux.HandleFunc("POST /api/games/{id}/load", server.handleLoadGame)
	mux.HandleFunc("DELETE /api/games/{id}", server.handleDeleteGame)

	fileServer := http.FileServerFS(server.static)
	mux.Handle("GET /", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// no-cache facilita o desenvolvimento com hot-reload do Air.
		w.Header().Set("Cache-Control", "no-cache")
		fileServer.ServeHTTP(w, r)
	}))

	return withRequestLog(server.logger, withRecovery(server.logger, mux)), nil
}

type healthResponse struct {
	Status string       `json:"status"`
	Engine engineHealth `json:"engine"`
}

type engineHealth struct {
	Available bool   `json:"available"`
	Path      string `json:"path"`
	Name      string `json:"name,omitempty"`
	LatencyMS int64  `json:"latency_ms"`
	Error     string `json:"error,omitempty"`
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), probeTimeout)
	defer cancel()

	info, err := engine.Probe(ctx, s.enginePath)

	response := healthResponse{
		Status: "ok",
		Engine: engineHealth{
			Available: err == nil,
			Path:      s.enginePath,
			Name:      info.Name,
			LatencyMS: info.Latency.Milliseconds(),
		},
	}

	status := http.StatusOK
	if err != nil {
		response.Status = "degraded"
		response.Engine.Error = err.Error()
		status = http.StatusServiceUnavailable
		s.logger.Warn("stockfish indisponível", "path", s.enginePath, "err", err)
	}

	s.writeJSON(w, status, response)
}

func (s *Server) handleGame(w http.ResponseWriter, r *http.Request) {
	s.writeJSON(w, http.StatusOK, s.game.Snapshot())
}

type moveRequest struct {
	Move string `json:"move"`
}

func (s *Server) handleMove(w http.ResponseWriter, r *http.Request) {
	var request moveRequest
	if err := decodeJSON(w, r, &request); err != nil {
		s.writeError(w, http.StatusBadRequest, "corpo inválido: "+err.Error())
		return
	}

	snapshot, err := s.game.Move(request.Move)
	if err != nil {
		switch {
		case errors.Is(err, game.ErrInvalidMove):
			s.writeError(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, game.ErrGameOver):
			s.writeError(w, http.StatusConflict, err.Error())
		default:
			s.logger.Error("falha ao aplicar lance", "err", err)
			s.writeError(w, http.StatusInternalServerError, "falha ao aplicar lance")
		}
		return
	}

	s.writeJSON(w, http.StatusOK, snapshot)
}

func (s *Server) handleTakeback(w http.ResponseWriter, r *http.Request) {
	snapshot, err := s.game.Takeback()
	if err != nil {
		if errors.Is(err, game.ErrNoMoves) {
			s.writeError(w, http.StatusConflict, err.Error())
			return
		}
		s.logger.Error("falha no takeback", "err", err)
		s.writeError(w, http.StatusInternalServerError, "falha ao desfazer lance")
		return
	}

	s.writeJSON(w, http.StatusOK, snapshot)
}

func (s *Server) handleReset(w http.ResponseWriter, r *http.Request) {
	snapshot, err := s.game.Reset()
	if err != nil {
		s.logger.Error("falha ao reiniciar partida", "err", err)
		s.writeError(w, http.StatusInternalServerError, "falha ao reiniciar partida")
		return
	}

	s.writeJSON(w, http.StatusOK, snapshot)
}

type analysisRequest struct {
	MultiPV    int `json:"multi_pv"`
	MoveTimeMS int `json:"move_time_ms"`
	Depth      int `json:"depth"`
}

type analysisResponse struct {
	FEN         string         `json:"fen"`
	Revision    uint64         `json:"revision"`
	Turn        string         `json:"turn"`
	BestMove    string         `json:"best_move,omitempty"`
	BestMoveSAN string         `json:"best_move_san,omitempty"`
	Ponder      string         `json:"ponder,omitempty"`
	Lines       []analysisLine `json:"lines"`
	DurationMS  int64          `json:"duration_ms"`
}

type analysisLine struct {
	Rank      int          `json:"rank"`
	Depth     int          `json:"depth"`
	SelDepth  int          `json:"seldepth,omitempty"`
	Score     engine.Score `json:"score"`
	ScoreText string       `json:"score_text"`
	PVUCI     []string     `json:"pv_uci"`
	PVSAN     []string     `json:"pv_san"`
	Nodes     int64        `json:"nodes,omitempty"`
	NPS       int64        `json:"nps,omitempty"`
}

func (s *Server) handleAnalysis(w http.ResponseWriter, r *http.Request) {
	var request analysisRequest
	if err := decodeJSON(w, r, &request); err != nil && !errors.Is(err, io.EOF) {
		s.writeError(w, http.StatusBadRequest, "corpo inválido: "+err.Error())
		return
	}

	if err := validateAnalysisOptions(request); err != nil {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	limits := s.analysisLimits(request)

	snapshot := s.game.Snapshot()
	if snapshot.Outcome != "*" {
		s.writeError(w, http.StatusConflict, "a partida já terminou ("+snapshot.Outcome+")")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), analysisTimeout)
	defer cancel()

	response, err := s.runAnalysis(ctx, snapshot, limits)
	if err != nil {
		s.handleAnalysisError(w, r, err)
		return
	}

	s.writeJSON(w, http.StatusOK, response)
}

// runAnalysis executa o Stockfish, confere a revisão e converte a PV para SAN.
// É compartilhado entre a análise JSON e o tutor SSE.
func (s *Server) runAnalysis(ctx context.Context, snapshot game.Snapshot, limits engine.Limits) (analysisResponse, error) {
	analysis, err := s.analyzer.Analyze(ctx, snapshot.FEN, limits)
	if err != nil {
		return analysisResponse{}, err
	}

	if s.game.Revision() != snapshot.Revision {
		return analysisResponse{}, errPositionChanged
	}

	response, err := buildAnalysisResponse(snapshot, analysis)
	if err != nil {
		return analysisResponse{}, fmt.Errorf("%w: %v", errAnalysisConversion, err)
	}

	return response, nil
}

func validateAnalysisOptions(request analysisRequest) error {
	if request.MultiPV < 0 || request.MultiPV > engine.MaxMultiPV {
		return fmt.Errorf("multi_pv deve estar entre 1 e %d", engine.MaxMultiPV)
	}
	if request.MoveTimeMS < 0 || request.MoveTimeMS > int(engine.MaxMoveTime/time.Millisecond) {
		return fmt.Errorf("move_time_ms deve estar entre 1 e %d", engine.MaxMoveTime/time.Millisecond)
	}
	if request.Depth < 0 || request.Depth > engine.MaxDepth {
		return fmt.Errorf("depth deve estar entre 1 e %d", engine.MaxDepth)
	}
	return nil
}

func (s *Server) analysisLimits(request analysisRequest) engine.Limits {
	limits := s.defaultLimits

	if request.MultiPV != 0 {
		limits.MultiPV = request.MultiPV
	}
	if request.MoveTimeMS != 0 {
		limits.MoveTime = time.Duration(request.MoveTimeMS) * time.Millisecond
	}
	if request.Depth != 0 {
		limits.Depth = request.Depth
		limits.MoveTime = 0 // profundidade tem prioridade
	}

	return limits
}

func (s *Server) handleAnalysisError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, errPositionChanged):
		s.writeError(w, http.StatusConflict, err.Error()+"; solicite novamente")

	case errors.Is(err, errAnalysisConversion):
		s.logger.Error("falha ao montar resposta de análise", "err", err)
		s.writeError(w, http.StatusInternalServerError, "falha ao converter a análise para SAN")

	case errors.Is(err, engine.ErrInvalidLimits), errors.Is(err, engine.ErrInvalidFEN):
		s.writeError(w, http.StatusBadRequest, err.Error())

	case errors.Is(err, context.Canceled) && r.Context().Err() != nil:
		// Cliente desconectou; não há mais para onde escrever.
		return

	case errors.Is(err, context.DeadlineExceeded):
		s.writeError(w, http.StatusGatewayTimeout, "a análise excedeu o tempo limite")

	case errors.Is(err, engine.ErrClosed):
		s.writeError(w, http.StatusServiceUnavailable, "o motor de análise foi encerrado")

	default:
		s.logger.Error("falha na análise", "err", err)
		s.writeError(w, http.StatusServiceUnavailable, "motor de análise indisponível: "+err.Error())
	}
}

func buildAnalysisResponse(snapshot game.Snapshot, analysis engine.Analysis) (analysisResponse, error) {
	response := analysisResponse{
		FEN:        snapshot.FEN,
		Revision:   snapshot.Revision,
		Turn:       snapshot.Turn,
		BestMove:   analysis.BestMove,
		Ponder:     analysis.Ponder,
		DurationMS: analysis.Duration.Milliseconds(),
		Lines:      make([]analysisLine, 0, len(analysis.Lines)),
	}

	if analysis.BestMove != "" && analysis.BestMove != "0000" {
		san, err := game.UCIToSAN(snapshot.FEN, analysis.BestMove)
		if err != nil {
			return analysisResponse{}, fmt.Errorf("converter bestmove %q: %w", analysis.BestMove, err)
		}
		response.BestMoveSAN = san
	}

	for _, line := range analysis.Lines {
		sans, err := game.PVToSAN(snapshot.FEN, line.PV)
		if err != nil {
			return analysisResponse{}, fmt.Errorf("converter PV do multipv %d: %w", line.MultiPV, err)
		}

		response.Lines = append(response.Lines, analysisLine{
			Rank:      line.MultiPV,
			Depth:     line.Depth,
			SelDepth:  line.SelDepth,
			Score:     line.Score,
			ScoreText: line.Score.Text(),
			PVUCI:     line.PV,
			PVSAN:     sans,
			Nodes:     line.Nodes,
			NPS:       line.NPS,
		})
	}

	return response, nil
}

type errorResponse struct {
	Error string `json:"error"`
}

func (s *Server) writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)

	if err := json.NewEncoder(w).Encode(payload); err != nil {
		s.logger.Error("escrever resposta JSON", "err", err)
	}
}

func (s *Server) writeError(w http.ResponseWriter, status int, message string) {
	s.writeJSON(w, status, errorResponse{Error: message})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(dst); err != nil {
		return err
	}

	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("o corpo deve conter exatamente um objeto JSON")
	}
	return nil
}
