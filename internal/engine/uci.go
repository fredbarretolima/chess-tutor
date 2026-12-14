package engine

import (
	"strconv"
	"strings"
)

// parseInfo interpreta uma linha "info" do UCI. Apenas linhas com score e PV
// são úteis para o tutor; as demais (currmove, string, etc.) são descartadas.
func parseInfo(line string) (Line, bool) {
	fields := strings.Fields(line)
	if len(fields) < 3 || fields[0] != "info" {
		return Line{}, false
	}

	info := Line{MultiPV: 1}
	hasScore := false

	for i := 1; i < len(fields); i++ {
		switch fields[i] {
		case "multipv":
			if i+1 < len(fields) {
				if n, err := strconv.Atoi(fields[i+1]); err == nil && n > 0 {
					info.MultiPV = n
				}
				i++
			}

		case "depth":
			if i+1 < len(fields) {
				info.Depth, _ = strconv.Atoi(fields[i+1])
				i++
			}

		case "seldepth":
			if i+1 < len(fields) {
				info.SelDepth, _ = strconv.Atoi(fields[i+1])
				i++
			}

		case "nodes":
			if i+1 < len(fields) {
				info.Nodes, _ = strconv.ParseInt(fields[i+1], 10, 64)
				i++
			}

		case "nps":
			if i+1 < len(fields) {
				info.NPS, _ = strconv.ParseInt(fields[i+1], 10, 64)
				i++
			}

		case "score":
			if i+2 >= len(fields) {
				i = len(fields)
				continue
			}
			scoreType := fields[i+1]
			value, err := strconv.Atoi(fields[i+2])
			if err == nil && (scoreType == "cp" || scoreType == "mate") {
				info.Score = Score{Type: scoreType, Value: value}
				hasScore = true
			}
			i += 2
			// "lowerbound"/"upperbound" podem aparecer depois do valor.
			if i+1 < len(fields) && (fields[i+1] == "lowerbound" || fields[i+1] == "upperbound") {
				i++
			}

		case "pv":
			info.PV = append([]string(nil), fields[i+1:]...)
			i = len(fields)
		}
	}

	if !hasScore || len(info.PV) == 0 {
		return Line{}, false
	}
	return info, true
}

// parseBestMove extrai "bestmove e2e4 ponder e7e5". Em posições terminais o
// Stockfish responde "bestmove (none)".
func parseBestMove(line string) (bestMove, ponder string) {
	fields := strings.Fields(line)
	if len(fields) < 2 || fields[0] != "bestmove" {
		return "", ""
	}
	if fields[1] == "(none)" {
		return "", ""
	}

	bestMove = fields[1]
	for i := 2; i+1 < len(fields); i++ {
		if fields[i] == "ponder" {
			ponder = fields[i+1]
			break
		}
	}
	return bestMove, ponder
}
