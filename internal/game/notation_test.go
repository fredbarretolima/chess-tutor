package game

import (
	"reflect"
	"testing"

	"github.com/notnil/chess"
)

func TestPVToSAN(t *testing.T) {
	tests := []struct {
		name string
		fen  string
		pv   []string
		want []string
	}{
		{
			name: "mate do pastor",
			fen:  chess.StartingPosition().String(),
			pv:   []string{"e2e4", "e7e5", "d1h5", "b8c6", "f1c4", "g8f6", "h5f7"},
			want: []string{"e4", "e5", "Qh5", "Nc6", "Bc4", "Nf6", "Qxf7#"},
		},
		{
			name: "roques",
			fen:  "r3k2r/8/8/8/8/8/8/R3K2R w KQkq - 0 1",
			pv:   []string{"e1g1", "e8c8"},
			want: []string{"O-O", "O-O-O"},
		},
		{
			name: "promoção",
			fen:  "8/P7/8/8/8/8/7k/K7 w - - 0 1",
			pv:   []string{"a7a8q"},
			want: []string{"a8=Q"},
		},
		{
			name: "PV vazia",
			fen:  chess.StartingPosition().String(),
			pv:   nil,
			want: []string{},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := PVToSAN(test.fen, test.pv)
			if err != nil {
				t.Fatalf("PVToSAN() error = %v", err)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("PVToSAN() = %v, want %v", got, test.want)
			}
		})
	}
}

func TestPVToSANRejectsIllegalMove(t *testing.T) {
	_, err := PVToSAN(chess.StartingPosition().String(), []string{"e2e5"})
	if err == nil {
		t.Fatal("esperava erro para lance ilegal")
	}
}

func TestUCIToSAN(t *testing.T) {
	san, err := UCIToSAN(chess.StartingPosition().String(), "g1f3")
	if err != nil {
		t.Fatalf("UCIToSAN() error = %v", err)
	}
	if san != "Nf3" {
		t.Fatalf("UCIToSAN() = %q, want Nf3", san)
	}
}
