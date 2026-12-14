package api

import (
	"errors"
	"io"
	"net/http"

	"chess-tutor/internal/storage"
)

type saveGameRequest struct {
	Name string `json:"name"`
}

func (s *Server) handleListGames(w http.ResponseWriter, r *http.Request) {
	games, err := s.storage.List(r.Context())
	if err != nil {
		s.logger.Error("listar partidas salvas", "err", err)
		s.writeError(w, http.StatusInternalServerError, "falha ao listar partidas salvas")
		return
	}

	s.writeJSON(w, http.StatusOK, map[string]any{"games": games})
}

func (s *Server) handleSaveGame(w http.ResponseWriter, r *http.Request) {
	var request saveGameRequest
	if err := decodeJSON(w, r, &request); err != nil && !errors.Is(err, io.EOF) {
		s.writeError(w, http.StatusBadRequest, "corpo inválido: "+err.Error())
		return
	}

	export := s.game.Export()
	saved, err := s.storage.Save(r.Context(), storage.SaveInput{
		Name:     request.Name,
		StartFEN: export.StartFEN,
		Moves:    export.Moves,
		PGN:      export.PGN,
		FEN:      export.FEN,
		Outcome:  export.Outcome,
		Method:   export.Method,
	})
	if err != nil {
		if errors.Is(err, storage.ErrInvalid) {
			s.writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.logger.Error("salvar partida", "err", err)
		s.writeError(w, http.StatusInternalServerError, "falha ao salvar partida")
		return
	}

	s.writeJSON(w, http.StatusCreated, map[string]any{"game": saved})
}

func (s *Server) handleLoadGame(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	saved, err := s.storage.Get(r.Context(), id)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			s.writeError(w, http.StatusNotFound, err.Error())
			return
		}
		s.logger.Error("buscar partida salva", "id", id, "err", err)
		s.writeError(w, http.StatusInternalServerError, "falha ao buscar partida salva")
		return
	}

	snapshot, err := s.game.Load(saved.StartFEN, saved.Moves)
	if err != nil {
		s.logger.Error("carregar partida salva", "id", id, "err", err)
		s.writeError(w, http.StatusUnprocessableEntity, "partida salva contém lances inválidos")
		return
	}

	s.writeJSON(w, http.StatusOK, snapshot)
}

func (s *Server) handleDeleteGame(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.storage.Delete(r.Context(), id); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			s.writeError(w, http.StatusNotFound, err.Error())
			return
		}
		s.logger.Error("excluir partida salva", "id", id, "err", err)
		s.writeError(w, http.StatusInternalServerError, "falha ao excluir partida salva")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
