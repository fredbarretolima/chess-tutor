package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"chess-tutor/internal/game"
	"chess-tutor/internal/storage"
)

type savedGamesResponse struct {
	Games []storage.SavedGame `json:"games"`
}

type savedGameResponse struct {
	Game storage.SavedGame `json:"game"`
}

func TestGamesSaveListLoadDelete(t *testing.T) {
	session := game.NewSession()
	handler := newTestHandler(t, session, &fakeAnalyzer{})

	response := performJSON(t, handler, http.MethodGet, "/api/games", "")
	if response.Code != http.StatusOK {
		t.Fatalf("list inicial status = %d", response.Code)
	}
	var list savedGamesResponse
	if err := json.Unmarshal(response.Body.Bytes(), &list); err != nil {
		t.Fatalf("decodificar lista: %v", err)
	}
	if len(list.Games) != 0 {
		t.Fatalf("lista inicial = %+v", list.Games)
	}

	if _, err := session.Move("e2e4"); err != nil {
		t.Fatalf("preparar lance: %v", err)
	}

	response = performJSON(t, handler, http.MethodPost, "/api/games", `{"name":"Abertura Italiana"}`)
	if response.Code != http.StatusCreated {
		t.Fatalf("save status = %d body=%s", response.Code, response.Body.String())
	}
	var saved savedGameResponse
	if err := json.Unmarshal(response.Body.Bytes(), &saved); err != nil {
		t.Fatalf("decodificar save: %v", err)
	}
	if saved.Game.ID == "" || saved.Game.Name != "Abertura Italiana" {
		t.Fatalf("registro salvo inesperado: %+v", saved.Game)
	}
	if saved.Game.MoveCount != 1 || len(saved.Game.Moves) != 1 || saved.Game.Moves[0] != "e2e4" {
		t.Fatalf("lances salvos inesperados: %+v", saved.Game)
	}

	// Muda a posição e carrega o jogo salvo de volta.
	if _, err := session.Move("e7e5"); err != nil {
		t.Fatalf("preparar segundo lance: %v", err)
	}
	response = performJSON(t, handler, http.MethodPost, "/api/games/"+saved.Game.ID+"/load", "")
	if response.Code != http.StatusOK {
		t.Fatalf("load status = %d body=%s", response.Code, response.Body.String())
	}
	snapshot := decodeSnapshot(t, response)
	if len(snapshot.Moves) != 1 || snapshot.Moves[0].SAN != "e4" {
		t.Fatalf("partida carregada inesperada: %+v", snapshot.Moves)
	}

	response = performJSON(t, handler, http.MethodGet, "/api/games", "")
	if err := json.Unmarshal(response.Body.Bytes(), &list); err != nil {
		t.Fatalf("decodificar lista após save: %v", err)
	}
	if len(list.Games) != 1 {
		t.Fatalf("len(games) = %d, want 1", len(list.Games))
	}

	response = performJSON(t, handler, http.MethodDelete, "/api/games/"+saved.Game.ID, "")
	if response.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d body=%s", response.Code, response.Body.String())
	}

	response = performJSON(t, handler, http.MethodPost, "/api/games/"+saved.Game.ID+"/load", "")
	if response.Code != http.StatusNotFound {
		t.Fatalf("load após delete status = %d, want 404", response.Code)
	}
}

func TestSaveGameRejectsLongName(t *testing.T) {
	handler := newTestHandler(t, game.NewSession(), &fakeAnalyzer{})

	body := `{"name":"` + strings.Repeat("a", 81) + `"}`
	response := performJSON(t, handler, http.MethodPost, "/api/games", body)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", response.Code, response.Body.String())
	}
}

func TestLoadUnknownGame(t *testing.T) {
	handler := newTestHandler(t, game.NewSession(), &fakeAnalyzer{})
	response := performJSON(t, handler, http.MethodPost, "/api/games/inexistente/load", "")
	if response.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", response.Code)
	}
}
