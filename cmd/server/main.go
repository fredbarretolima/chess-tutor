package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"chess-tutor/internal/api"
	"chess-tutor/internal/config"
	"chess-tutor/internal/engine"
	"chess-tutor/internal/game"
	"chess-tutor/internal/storage"
	"chess-tutor/internal/tutor"
	"chess-tutor/web"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	configPath := os.Getenv("CONFIG_PATH")
	if configPath == "" {
		configPath = config.DefaultPath
	}

	cfg, err := config.Load(configPath)
	if err != nil {
		logger.Error("falha ao carregar configuração", "path", configPath, "err", err)
		os.Exit(1)
	}

	logger.Info("configuração carregada",
		"path", configPath,
		"addr", cfg.Server.Addr,
		"stockfish", cfg.Engine.Path,
	)

	if err := run(ctx, cfg, logger); err != nil {
		logger.Error("servidor encerrado com erro", "err", err)
		os.Exit(1)
	}

	logger.Info("servidor encerrado")
}

func run(ctx context.Context, cfg config.Config, logger *slog.Logger) error {
	staticFS, err := fs.Sub(web.Static, "static")
	if err != nil {
		return fmt.Errorf("preparar arquivos estáticos: %w", err)
	}

	engineClient := engine.New(cfg.Engine.Path)
	defer func() {
		if err := engineClient.Close(); err != nil {
			logger.Warn("falha ao encerrar Stockfish", "err", err)
		}
	}()

	session := game.NewSession()
	store := storage.New(cfg.Storage.Path)

	tutorClient := tutor.NewClient(tutor.Config{
		BaseURL:         cfg.Tutor.BaseURL,
		APIKey:          cfg.Tutor.APIKey,
		Model:           cfg.Tutor.Model,
		Temperature:     cfg.Tutor.Temperature,
		MaxTokens:       cfg.Tutor.MaxTokens,
		ReasoningEffort: cfg.Tutor.ReasoningEffort,
	})

	if err := tutorClient.Ready(); err != nil {
		logger.Warn("tutor LLM não configurado; /api/tutor/stream responderá 503", "err", err)
	} else {
		logger.Info("tutor LLM configurado", "model", cfg.Tutor.Model)
	}

	handler, err := api.New(api.Options{
		Static:     staticFS,
		EnginePath: cfg.Engine.Path,
		Analyzer:   engineClient,
		Tutor:      tutorClient,
		Game:       session,
		Storage:    store,
		DefaultLimits: engine.Limits{
			MultiPV:  cfg.Engine.MultiPV,
			MoveTime: time.Duration(cfg.Engine.MoveTimeMS) * time.Millisecond,
		},
		Logger: logger,
	})
	if err != nil {
		return fmt.Errorf("configurar API: %w", err)
	}

	srv := &http.Server{
		Addr:              cfg.Server.Addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       2 * time.Minute,
		// WriteTimeout fica desligado de propósito: o endpoint SSE manterá a
		// resposta aberta enquanto a LLM transmite os tokens.
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("servidor ouvindo", "url", "http://"+cfg.Server.Addr)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		logger.Info("sinal recebido, iniciando shutdown gracioso")
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("servir HTTP: %w", err)
		}
		return nil
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}

	return nil
}
