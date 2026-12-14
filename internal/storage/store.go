// Package storage persiste partidas em um arquivo JSON local.
//
// A escrita é atômica (arquivo temporário + rename) e protegida por mutex,
// porque requisições HTTP concorrentes podem salvar/excluir ao mesmo tempo.
package storage

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	fileVersion  = 1
	maxNameRunes = 80
)

var (
	// ErrNotFound indica que o ID não existe no arquivo.
	ErrNotFound = errors.New("partida salva não encontrada")
	// ErrInvalid indica dados inválidos para persistência.
	ErrInvalid = errors.New("dados da partida inválidos")
)

// SavedGame é o registro persistido de uma partida.
type SavedGame struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	SavedAt   time.Time `json:"saved_at"`
	StartFEN  string    `json:"start_fen"`
	Moves     []string  `json:"moves"`
	PGN       string    `json:"pgn,omitempty"`
	FEN       string    `json:"fen"`
	Outcome   string    `json:"outcome"`
	Method    string    `json:"method,omitempty"`
	MoveCount int       `json:"move_count"`
}

// SaveInput reúne os dados exportados pelo jogo.
type SaveInput struct {
	Name     string
	StartFEN string
	Moves    []string
	PGN      string
	FEN      string
	Outcome  string
	Method   string
}

// Store gerencia o arquivo de partidas.
type Store struct {
	mu   sync.Mutex
	path string
}

type fileData struct {
	Version int         `json:"version"`
	Games   []SavedGame `json:"games"`
}

// New cria um store para o caminho informado. O arquivo só é criado no
// primeiro Save.
func New(path string) *Store {
	return &Store{path: path}
}

// List devolve as partidas salvas, mais recentes primeiro.
func (s *Store) List(ctx context.Context) ([]SavedGame, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := s.readLocked()
	if err != nil {
		return nil, err
	}

	sort.SliceStable(data.Games, func(i, j int) bool {
		if data.Games[i].SavedAt.Equal(data.Games[j].SavedAt) {
			return data.Games[i].ID > data.Games[j].ID
		}
		return data.Games[i].SavedAt.After(data.Games[j].SavedAt)
	})

	games := make([]SavedGame, len(data.Games))
	for i, game := range data.Games {
		games[i] = cloneGame(game)
	}
	return games, nil
}

// Save cria um novo registro e devolve a partida salva.
func (s *Store) Save(ctx context.Context, input SaveInput) (SavedGame, error) {
	if err := ctx.Err(); err != nil {
		return SavedGame{}, err
	}
	if strings.TrimSpace(input.StartFEN) == "" {
		return SavedGame{}, fmt.Errorf("%w: FEN inicial vazia", ErrInvalid)
	}

	name, err := normalizeName(input.Name)
	if err != nil {
		return SavedGame{}, err
	}

	game := SavedGame{
		ID:        newID(),
		Name:      name,
		SavedAt:   time.Now().UTC(),
		StartFEN:  input.StartFEN,
		Moves:     append([]string{}, input.Moves...),
		PGN:       input.PGN,
		FEN:       input.FEN,
		Outcome:   input.Outcome,
		Method:    input.Method,
		MoveCount: len(input.Moves),
	}
	if game.Outcome == "" {
		game.Outcome = "*"
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := s.readLocked()
	if err != nil {
		return SavedGame{}, err
	}
	data.Games = append(data.Games, game)
	if err := s.writeLocked(data); err != nil {
		return SavedGame{}, err
	}

	return cloneGame(game), nil
}

// Get devolve uma partida pelo ID.
func (s *Store) Get(ctx context.Context, id string) (SavedGame, error) {
	if err := ctx.Err(); err != nil {
		return SavedGame{}, err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return SavedGame{}, ErrNotFound
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := s.readLocked()
	if err != nil {
		return SavedGame{}, err
	}
	for _, game := range data.Games {
		if game.ID == id {
			return cloneGame(game), nil
		}
	}
	return SavedGame{}, ErrNotFound
}

// Delete remove uma partida pelo ID.
func (s *Store) Delete(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := s.readLocked()
	if err != nil {
		return err
	}

	found := false
	filtered := data.Games[:0]
	for _, game := range data.Games {
		if game.ID == id {
			found = true
			continue
		}
		filtered = append(filtered, game)
	}
	if !found {
		return ErrNotFound
	}

	data.Games = filtered
	return s.writeLocked(data)
}

func (s *Store) readLocked() (fileData, error) {
	if strings.TrimSpace(s.path) == "" {
		return fileData{}, errors.New("storage: caminho não configurado")
	}

	raw, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return fileData{Version: fileVersion, Games: []SavedGame{}}, nil
	}
	if err != nil {
		return fileData{}, fmt.Errorf("ler partidas: %w", err)
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return fileData{Version: fileVersion, Games: []SavedGame{}}, nil
	}

	var data fileData
	if err := json.Unmarshal(raw, &data); err != nil {
		return fileData{}, fmt.Errorf("interpretar %s: %w", s.path, err)
	}
	if data.Version > fileVersion {
		return fileData{}, fmt.Errorf("versão de arquivo não suportada: %d", data.Version)
	}
	if data.Version == 0 {
		data.Version = fileVersion
	}
	if data.Games == nil {
		data.Games = []SavedGame{}
	}
	return data, nil
}

func (s *Store) writeLocked(data fileData) error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("criar diretório de partidas: %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".partidas-*.tmp")
	if err != nil {
		return fmt.Errorf("criar arquivo temporário: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("ajustar permissões: %w", err)
	}

	encoder := json.NewEncoder(tmp)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("serializar partidas: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sincronizar partidas: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("fechar arquivo temporário: %w", err)
	}

	if err := os.Rename(tmpName, s.path); err != nil {
		return fmt.Errorf("substituir %s: %w", s.path, err)
	}
	return nil
}

func normalizeName(name string) (string, error) {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		name = "Partida " + time.Now().UTC().Format("02/01/2006 15:04")
	}
	if utf8.RuneCountInString(name) > maxNameRunes {
		return "", fmt.Errorf("%w: o nome deve ter no máximo %d caracteres", ErrInvalid, maxNameRunes)
	}
	return name, nil
}

func newID() string {
	var buffer [8]byte
	if _, err := rand.Read(buffer[:]); err == nil {
		return hex.EncodeToString(buffer[:])
	}
	return fmt.Sprintf("%d", time.Now().UnixNano())
}

func cloneGame(game SavedGame) SavedGame {
	game.Moves = append([]string{}, game.Moves...)
	return game
}
