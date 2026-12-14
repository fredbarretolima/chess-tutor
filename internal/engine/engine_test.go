package engine

import (
	"context"
	"errors"
	"os/exec"
	"testing"
	"time"
)

const startFEN = "rnbqkbnr/pppppppp/8/8/8/8/PPPPPPPP/RNBQKBNR w KQkq - 0 1"

func TestInvalidLimitsDoesNotStartProcess(t *testing.T) {
	client := New("stockfish")
	t.Cleanup(func() { _ = client.Close() })

	_, err := client.Analyze(context.Background(), startFEN, Limits{MultiPV: MaxMultiPV + 1})
	if !errors.Is(err, ErrInvalidLimits) {
		t.Fatalf("err = %v, want ErrInvalidLimits", err)
	}
}

func TestAnalyzeWithStockfish(t *testing.T) {
	path, err := exec.LookPath("stockfish")
	if err != nil {
		t.Skip("stockfish não está no PATH")
	}

	client := New(path)
	t.Cleanup(func() { _ = client.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	analysis, err := client.Analyze(ctx, startFEN, Limits{
		MultiPV:  2,
		MoveTime: 500 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Analyze() error = %v", err)
	}
	if analysis.BestMove == "" {
		t.Fatal("BestMove vazio")
	}
	if len(analysis.Lines) == 0 {
		t.Fatal("nenhuma linha principal retornada")
	}
	if analysis.Lines[0].MultiPV != 1 {
		t.Fatalf("primeira linha tem MultiPV = %d, want 1", analysis.Lines[0].MultiPV)
	}
	if len(analysis.Lines[0].PV) == 0 {
		t.Fatal("PV vazia")
	}
	if analysis.Lines[0].Score.Type != "cp" && analysis.Lines[0].Score.Type != "mate" {
		t.Fatalf("tipo de score inesperado: %q", analysis.Lines[0].Score.Type)
	}

	// Segunda análise reutiliza o processo e reduz o MultiPV. Se houvesse
	// linhas residuais no canal, este teste detectaria.
	second, err := client.Analyze(ctx, startFEN, Limits{
		MultiPV:  1,
		MoveTime: 250 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("segunda Analyze() error = %v", err)
	}
	if len(second.Lines) != 1 {
		t.Fatalf("len(Lines) = %d, want 1", len(second.Lines))
	}
	if second.Duration <= 0 {
		t.Fatal("Duration deveria ser positiva")
	}
}

func TestCancellationKeepsEngineUsable(t *testing.T) {
	path, err := exec.LookPath("stockfish")
	if err != nil {
		t.Skip("stockfish não está no PATH")
	}

	client := New(path)
	t.Cleanup(func() { _ = client.Close() })

	warmCtx, warmCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer warmCancel()

	if _, err := client.Analyze(warmCtx, startFEN, Limits{
		MultiPV:  1,
		MoveTime: 200 * time.Millisecond,
	}); err != nil {
		t.Fatalf("aquecimento: %v", err)
	}

	cancelCtx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()

	_, err = client.Analyze(cancelCtx, startFEN, Limits{
		MultiPV:  1,
		MoveTime: 10 * time.Second,
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}

	ctx, ctxCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer ctxCancel()

	analysis, err := client.Analyze(ctx, startFEN, Limits{
		MultiPV:  1,
		MoveTime: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("análise após cancelamento: %v", err)
	}
	if analysis.BestMove == "" {
		t.Fatal("BestMove vazio após recuperação")
	}
}
