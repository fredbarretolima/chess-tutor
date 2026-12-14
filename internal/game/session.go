// Package game mantém o estado da partida e traduz lances entre UCI e SAN.
//
// A biblioteca github.com/notnil/chess é usada como fonte de verdade para
// legalidade, histórico, FEN e resultado. A camada é segura para concorrência:
// todas as leituras e mutações passam por um sync.RWMutex.
package game

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/notnil/chess"
)

var (
	// ErrInvalidMove indica um lance ilegal ou em formato desconhecido.
	ErrInvalidMove = errors.New("lance inválido")
	// ErrGameOver indica tentativa de mover após o fim da partida.
	ErrGameOver = errors.New("a partida já terminou")
	// ErrNoMoves indica takeback sem lances.
	ErrNoMoves = errors.New("não há lances para desfazer")
)

// Snapshot é uma visão imutável do estado atual, pronta para JSON/HTTP.
type Snapshot struct {
	Revision    uint64       `json:"revision"`
	FEN         string       `json:"fen"`
	Turn        string       `json:"turn"`
	Outcome     string       `json:"outcome"`
	Method      string       `json:"method,omitempty"`
	Moves       []MoveRecord `json:"moves"`
	LegalMoves  []LegalMove  `json:"legal_moves"`
	CanTakeback bool         `json:"can_takeback"`
}

// MoveRecord descreve um lance já jogado.
type MoveRecord struct {
	Ply   int    `json:"ply"`
	UCI   string `json:"uci"`
	SAN   string `json:"san"`
	Color string `json:"color"`
}

// LegalMove é uma opção válida na posição atual.
type LegalMove struct {
	UCI string `json:"uci"`
	SAN string `json:"san"`
}

// Export é o estado persistível de uma partida.
type Export struct {
	StartFEN string
	Moves    []string
	PGN      string
	FEN      string
	Outcome  string
	Method   string
}

// Session representa uma partida em memória.
type Session struct {
	mu       sync.RWMutex
	startFEN string
	game     *chess.Game
	revision uint64
}

// NewSession inicia uma partida na posição inicial.
func NewSession() *Session {
	startFEN := chess.StartingPosition().String()
	return &Session{
		startFEN: startFEN,
		game:     chess.NewGame(),
	}
}

// NewSessionFromFEN inicia uma partida a partir de uma posição arbitrária.
// O histórico começa vazio, assim como o takeback.
func NewSessionFromFEN(fen string) (*Session, error) {
	option, err := chess.FEN(fen)
	if err != nil {
		return nil, fmt.Errorf("FEN inválida: %w", err)
	}
	return &Session{
		startFEN: fen,
		game:     chess.NewGame(option),
	}, nil
}

// Snapshot devolve uma cópia consistente do estado atual.
func (s *Session) Snapshot() Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snapshotLocked()
}

// Revision permite detectar se a posição mudou durante uma análise longa.
func (s *Session) Revision() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.revision
}

// Export devolve uma cópia persistível da partida atual.
func (s *Session) Export() Export {
	s.mu.RLock()
	defer s.mu.RUnlock()

	moves := s.game.Moves()
	uci := make([]string, len(moves))
	for i, move := range moves {
		uci[i] = move.String()
	}

	method := ""
	if s.game.Method() != chess.NoMethod {
		method = s.game.Method().String()
	}

	return Export{
		StartFEN: s.startFEN,
		Moves:    uci,
		PGN:      s.game.String(),
		FEN:      s.game.FEN(),
		Outcome:  s.game.Outcome().String(),
		Method:   method,
	}
}

// Load substitui a partida atual por startFEN + moves (UCI). A sessão só é
// alterada depois de todos os lances serem validados; em caso de erro, o
// estado anterior permanece intacto.
func (s *Session) Load(startFEN string, moves []string) (Snapshot, error) {
	startFEN = strings.TrimSpace(startFEN)
	if startFEN == "" {
		return Snapshot{}, errors.New("FEN inicial vazia")
	}

	option, err := chess.FEN(startFEN)
	if err != nil {
		return Snapshot{}, fmt.Errorf("FEN inicial inválida: %w", err)
	}

	rebuilt := chess.NewGame(option)
	for i, raw := range moves {
		uci := strings.TrimSpace(raw)
		move, err := (chess.UCINotation{}).Decode(rebuilt.Position(), uci)
		if err != nil {
			return Snapshot{}, fmt.Errorf("lance %d (%q): %w", i+1, uci, err)
		}
		if err := rebuilt.Move(move); err != nil {
			return Snapshot{}, fmt.Errorf("lance %d (%q) ilegal: %w", i+1, uci, err)
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.startFEN = startFEN
	s.game = rebuilt
	s.revision++
	return s.snapshotLocked(), nil
}

// Move aplica um lance em UCI (e2e4, e7e8q) ou SAN (Nf3, O-O, exd5).
func (s *Session) Move(input string) (Snapshot, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return Snapshot{}, fmt.Errorf("%w: informe um lance em UCI ou SAN", ErrInvalidMove)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.game.Outcome() != chess.NoOutcome {
		return Snapshot{}, fmt.Errorf("%w (%s)", ErrGameOver, s.game.Outcome())
	}

	if err := s.applyLocked(input); err != nil {
		return Snapshot{}, err
	}

	s.revision++
	return s.snapshotLocked(), nil
}

func (s *Session) applyLocked(input string) error {
	position := s.game.Position()

	// UCI é tentado primeiro porque é inequívoco e é o formato usado pelo
	// Stockfish. Se a decodificação falhar, tentamos SAN.
	if move, err := (chess.UCINotation{}).Decode(position, input); err == nil {
		if err := s.game.Move(move); err == nil {
			return nil
		}
	}

	if err := s.game.MoveStr(input); err != nil {
		return fmt.Errorf("%w: %q (use UCI ou SAN, ex.: e2e4 ou Nf3)", ErrInvalidMove, input)
	}
	return nil
}

// Takeback desfaz o último lance, reconstruindo a partida a partir da posição
// inicial registrada. O(1) em memória adicional e seguro para vários undos.
func (s *Session) Takeback() (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	moves := s.game.Moves()
	if len(moves) == 0 {
		return Snapshot{}, ErrNoMoves
	}

	option, err := chess.FEN(s.startFEN)
	if err != nil {
		return Snapshot{}, fmt.Errorf("reconstruir partida: %w", err)
	}

	rebuilt := chess.NewGame(option)
	for i, move := range moves[:len(moves)-1] {
		if err := rebuilt.Move(move); err != nil {
			return Snapshot{}, fmt.Errorf("reconstruir lance %d: %w", i+1, err)
		}
	}

	s.game = rebuilt
	s.revision++
	return s.snapshotLocked(), nil
}

// Reset reinicia a partida na posição inicial.
func (s *Session) Reset() (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	option, err := chess.FEN(s.startFEN)
	if err != nil {
		return Snapshot{}, fmt.Errorf("reiniciar partida: %w", err)
	}

	s.game = chess.NewGame(option)
	s.revision++
	return s.snapshotLocked(), nil
}

func (s *Session) snapshotLocked() Snapshot {
	history := s.game.MoveHistory()
	moves := make([]MoveRecord, 0, len(history))

	for i, item := range history {
		moves = append(moves, MoveRecord{
			Ply:   i + 1,
			UCI:   item.Move.String(),
			SAN:   (chess.AlgebraicNotation{}).Encode(item.PrePosition, item.Move),
			Color: colorName(item.PrePosition.Turn()),
		})
	}

	valid := s.game.ValidMoves()
	legalMoves := make([]LegalMove, 0, len(valid))
	for _, move := range valid {
		legalMoves = append(legalMoves, LegalMove{
			UCI: move.String(),
			SAN: (chess.AlgebraicNotation{}).Encode(s.game.Position(), move),
		})
	}
	sort.Slice(legalMoves, func(i, j int) bool {
		return legalMoves[i].SAN < legalMoves[j].SAN
	})

	method := ""
	if s.game.Method() != chess.NoMethod {
		method = s.game.Method().String()
	}

	return Snapshot{
		Revision:    s.revision,
		FEN:         s.game.FEN(),
		Turn:        colorName(s.game.Position().Turn()),
		Outcome:     s.game.Outcome().String(),
		Method:      method,
		Moves:       moves,
		LegalMoves:  legalMoves,
		CanTakeback: len(moves) > 0,
	}
}

func colorName(color chess.Color) string {
	switch color {
	case chess.White:
		return "white"
	case chess.Black:
		return "black"
	default:
		return "unknown"
	}
}
