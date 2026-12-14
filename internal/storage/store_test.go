package storage

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const startFEN = "rnbqkbnr/pppppppp/8/8/8/8/PPPPPPPP/RNBQKBNR w KQkq - 0 1"

func TestStoreSaveListGetDelete(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", "partidas.json")
	store := New(path)
	ctx := context.Background()

	first, err := store.Save(ctx, SaveInput{
		Name:     "Abertura",
		StartFEN: startFEN,
		Moves:    []string{"e2e4", "e7e5"},
		FEN:      "rnbqkbnr/pppp1ppp/8/4p3/4P3/8/PPPP1PPP/RNBQKBNR w KQkq e6 0 2",
		Outcome:  "*",
		PGN:      "1. e4 e5",
	})
	if err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	if first.ID == "" || first.MoveCount != 2 || first.Name != "Abertura" {
		t.Fatalf("registro inesperado: %+v", first)
	}
	if first.SavedAt.IsZero() {
		t.Fatal("SavedAt vazio")
	}

	time.Sleep(2 * time.Millisecond)

	second, err := store.Save(ctx, SaveInput{
		Name:     "Final",
		StartFEN: startFEN,
		Moves:    []string{"d2d4"},
		FEN:      "rnbqkbnr/pppppppp/8/8/3P4/8/PPP1PPPP/RNBQKBNR b KQkq d3 0 1",
		Outcome:  "*",
	})
	if err != nil {
		t.Fatalf("segundo Save() error = %v", err)
	}

	list, err := store.List(ctx)
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("len(List) = %d, want 2", len(list))
	}
	if list[0].ID != second.ID || list[1].ID != first.ID {
		t.Fatalf("ordem inesperada: %s, %s", list[0].ID, list[1].ID)
	}

	got, err := store.Get(ctx, first.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if len(got.Moves) != 2 || got.Moves[0] != "e2e4" {
		t.Fatalf("Get() lances = %+v", got.Moves)
	}

	// A cópia devolvida não pode mutar o store.
	got.Moves[0] = "alterado"
	gotAgain, err := store.Get(ctx, first.ID)
	if err != nil {
		t.Fatalf("Get() após mutação error = %v", err)
	}
	if gotAgain.Moves[0] != "e2e4" {
		t.Fatalf("store foi mutado: %+v", gotAgain.Moves)
	}

	// Um novo Store deve enxergar o arquivo persistido.
	fresh := New(path)
	freshList, err := fresh.List(ctx)
	if err != nil {
		t.Fatalf("List() com novo Store error = %v", err)
	}
	if len(freshList) != 2 {
		t.Fatalf("len(List) = %d, want 2", len(freshList))
	}

	if err := store.Delete(ctx, first.ID); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if _, err := store.Get(ctx, first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get() após delete error = %v, want ErrNotFound", err)
	}
	if err := store.Delete(ctx, first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete() repetido error = %v, want ErrNotFound", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ler arquivo: %v", err)
	}
	var file fileData
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatalf("arquivo não é JSON válido: %v", err)
	}
	if file.Version != fileVersion || len(file.Games) != 1 {
		t.Fatalf("conteúdo do arquivo inesperado: %+v", file)
	}
}

func TestStoreCreatesDirectoryAndDefaultName(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a", "b", "partidas.json")
	store := New(path)

	saved, err := store.Save(context.Background(), SaveInput{StartFEN: startFEN})
	if err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	if !strings.HasPrefix(saved.Name, "Partida ") {
		t.Fatalf("nome default = %q", saved.Name)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("arquivo não criado: %v", err)
	}
}

func TestStoreRejectsInvalidInput(t *testing.T) {
	store := New(filepath.Join(t.TempDir(), "partidas.json"))
	ctx := context.Background()

	if _, err := store.Save(ctx, SaveInput{Moves: []string{"e2e4"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("FEN vazia error = %v, want ErrInvalid", err)
	}
	if _, err := store.Save(ctx, SaveInput{Name: strings.Repeat("x", 81), StartFEN: startFEN}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nome longo error = %v, want ErrInvalid", err)
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := store.List(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatalf("List(ctx cancelado) error = %v", err)
	}
}

func TestStoreRejectsCorruptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "partidas.json")
	if err := os.WriteFile(path, []byte("{invalido"), 0o644); err != nil {
		t.Fatalf("preparar arquivo: %v", err)
	}

	store := New(path)
	if _, err := store.List(context.Background()); err == nil {
		t.Fatal("esperava erro para arquivo corrompido")
	}
}
