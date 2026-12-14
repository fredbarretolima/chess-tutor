package game

import (
	"errors"
	"testing"

	"github.com/notnil/chess"
)

func TestSessionMoveAndTakeback(t *testing.T) {
	session := NewSession()

	initial := session.Snapshot()
	if initial.Turn != "white" {
		t.Fatalf("turn = %q, want white", initial.Turn)
	}
	if initial.Outcome != "*" {
		t.Fatalf("outcome = %q, want *", initial.Outcome)
	}
	if len(initial.LegalMoves) != 20 {
		t.Fatalf("len(LegalMoves) = %d, want 20", len(initial.LegalMoves))
	}
	if initial.CanTakeback {
		t.Fatal("CanTakeback deveria ser false na posição inicial")
	}

	afterE4, err := session.Move("e2e4")
	if err != nil {
		t.Fatalf("Move(e2e4) error = %v", err)
	}
	if afterE4.Revision != 1 {
		t.Fatalf("revision = %d, want 1", afterE4.Revision)
	}
	if len(afterE4.Moves) != 1 || afterE4.Moves[0].SAN != "e4" || afterE4.Moves[0].Color != "white" {
		t.Fatalf("histórico inesperado: %+v", afterE4.Moves)
	}
	if afterE4.Turn != "black" {
		t.Fatalf("turn = %q, want black", afterE4.Turn)
	}

	afterE5, err := session.Move("e5")
	if err != nil {
		t.Fatalf("Move(e5) error = %v", err)
	}
	if len(afterE5.Moves) != 2 || afterE5.Moves[1].SAN != "e5" {
		t.Fatalf("histórico inesperado: %+v", afterE5.Moves)
	}

	afterTakeback, err := session.Takeback()
	if err != nil {
		t.Fatalf("Takeback() error = %v", err)
	}
	if afterTakeback.Revision != 3 {
		t.Fatalf("revision = %d, want 3", afterTakeback.Revision)
	}
	if len(afterTakeback.Moves) != 1 || afterTakeback.Moves[0].SAN != "e4" {
		t.Fatalf("histórico inesperado: %+v", afterTakeback.Moves)
	}
	if afterTakeback.Turn != "black" {
		t.Fatalf("turn = %q, want black", afterTakeback.Turn)
	}

	if _, err := session.Takeback(); err != nil {
		t.Fatalf("segundo Takeback() error = %v", err)
	}
	if _, err := session.Takeback(); !errors.Is(err, ErrNoMoves) {
		t.Fatalf("terceiro Takeback() error = %v, want ErrNoMoves", err)
	}
}

func TestSessionRejectsInvalidMove(t *testing.T) {
	session := NewSession()

	if _, err := session.Move("e2e5"); !errors.Is(err, ErrInvalidMove) {
		t.Fatalf("err = %v, want ErrInvalidMove", err)
	}
	if session.Snapshot().Revision != 0 {
		t.Fatal("lance inválido não deveria alterar a revisão")
	}
}

func TestSessionCheckmateAndReset(t *testing.T) {
	session := NewSession()

	for _, move := range []string{"e4", "e5", "Qh5", "Nc6", "Bc4", "Nf6", "Qxf7#"} {
		if _, err := session.Move(move); err != nil {
			t.Fatalf("Move(%q) error = %v", move, err)
		}
	}

	final := session.Snapshot()
	if final.Outcome != chess.WhiteWon.String() {
		t.Fatalf("outcome = %q, want %q", final.Outcome, chess.WhiteWon)
	}
	if final.Method != chess.Checkmate.String() {
		t.Fatalf("method = %q, want %q", final.Method, chess.Checkmate)
	}
	if _, err := session.Move("a6"); !errors.Is(err, ErrGameOver) {
		t.Fatalf("err = %v, want ErrGameOver", err)
	}

	afterTakeback, err := session.Takeback()
	if err != nil {
		t.Fatalf("Takeback() error = %v", err)
	}
	if afterTakeback.Outcome != "*" || len(afterTakeback.Moves) != 6 {
		t.Fatalf("estado após takeback inesperado: outcome=%q moves=%d",
			afterTakeback.Outcome, len(afterTakeback.Moves))
	}

	reset, err := session.Reset()
	if err != nil {
		t.Fatalf("Reset() error = %v", err)
	}
	if reset.FEN != chess.StartingPosition().String() {
		t.Fatalf("FEN após reset = %q", reset.FEN)
	}
	if len(reset.Moves) != 0 || reset.Revision == 0 {
		t.Fatalf("reset inesperado: %+v", reset)
	}
}

func TestSessionExportLoadRoundTrip(t *testing.T) {
	session := NewSession()
	for _, move := range []string{"e4", "e5", "Nf3"} {
		if _, err := session.Move(move); err != nil {
			t.Fatalf("Move(%q) error = %v", move, err)
		}
	}

	exported := session.Export()
	if exported.StartFEN != chess.StartingPosition().String() {
		t.Fatalf("StartFEN = %q", exported.StartFEN)
	}
	if len(exported.Moves) != 3 || exported.Moves[0] != "e2e4" {
		t.Fatalf("Moves = %+v", exported.Moves)
	}
	if exported.PGN == "" || exported.FEN == "" {
		t.Fatalf("export incompleto: %+v", exported)
	}

	restored := NewSession()
	snapshot, err := restored.Load(exported.StartFEN, exported.Moves)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if snapshot.FEN != exported.FEN {
		t.Fatalf("FEN = %q, want %q", snapshot.FEN, exported.FEN)
	}
	if len(snapshot.Moves) != 3 || snapshot.Moves[2].SAN != "Nf3" {
		t.Fatalf("histórico restaurado = %+v", snapshot.Moves)
	}

	if _, err := restored.Takeback(); err != nil {
		t.Fatalf("Takeback() após load error = %v", err)
	}
	if len(restored.Snapshot().Moves) != 2 {
		t.Fatal("takeback após load não removeu o último lance")
	}
}

func TestSessionLoadIsAtomic(t *testing.T) {
	session := NewSession()
	if _, err := session.Move("e4"); err != nil {
		t.Fatalf("Move() error = %v", err)
	}
	before := session.Snapshot()

	_, err := session.Load(chess.StartingPosition().String(), []string{"e2e4", "e7e5", "e2e4"})
	if err == nil {
		t.Fatal("esperava erro para lance inválido")
	}

	after := session.Snapshot()
	if after.FEN != before.FEN || after.Revision != before.Revision {
		t.Fatalf("estado mudou após Load inválido: before=%+v after=%+v", before, after)
	}

	if _, err := session.Load("FEN inválida", nil); err == nil {
		t.Fatal("esperava erro para FEN inválida")
	}
}

func TestNewSessionFromFEN(t *testing.T) {
	fen := "r3k2r/8/8/8/8/8/8/R3K2R w KQkq - 0 1"
	session, err := NewSessionFromFEN(fen)
	if err != nil {
		t.Fatalf("NewSessionFromFEN() error = %v", err)
	}

	snapshot := session.Snapshot()
	if snapshot.FEN != fen {
		t.Fatalf("FEN = %q, want %q", snapshot.FEN, fen)
	}

	if _, err := NewSessionFromFEN("posição inválida"); err == nil {
		t.Fatal("esperava erro para FEN inválida")
	}
}
