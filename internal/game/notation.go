package game

import (
	"fmt"
	"strings"

	"github.com/notnil/chess"
)

// PVToSAN converte uma sequência de lances UCI em SAN, partindo da FEN dada.
// Se algum lance for ilegal, devolve os SANs já convertidos e um erro.
//
// A conversão usa o próprio Game para validar cada lance. Isso é importante
// porque a UCINotation.Decode apenas interpreta coordenadas; a legalidade e as
// tags de xeque/mate são preenchidas pela geração de lances da biblioteca.
func PVToSAN(fen string, pv []string) ([]string, error) {
	option, err := chess.FEN(fen)
	if err != nil {
		return nil, fmt.Errorf("FEN inválida: %w", err)
	}

	validator := chess.NewGame(option, chess.UseNotation(chess.UCINotation{}))
	sans := make([]string, 0, len(pv))

	for i, raw := range pv {
		uci := strings.TrimSpace(raw)
		before := validator.Position()

		if err := validator.MoveStr(uci); err != nil {
			return sans, fmt.Errorf("lance %d da PV (%q): %w", i+1, uci, err)
		}

		moves := validator.Moves()
		move := moves[len(moves)-1]
		sans = append(sans, (chess.AlgebraicNotation{}).Encode(before, move))
	}

	return sans, nil
}

// UCIToSAN converte um único lance.
func UCIToSAN(fen, uci string) (string, error) {
	sans, err := PVToSAN(fen, []string{uci})
	if err != nil {
		return "", err
	}
	if len(sans) == 0 {
		return "", fmt.Errorf("nenhum lance convertido")
	}
	return sans[0], nil
}
