package engine

import (
	"reflect"
	"testing"
)

func TestParseInfo(t *testing.T) {
	tests := []struct {
		name string
		line string
		want Line
		ok   bool
	}{
		{
			name: "cp multi pv",
			line: "info depth 12 seldepth 18 multipv 2 score cp -34 nodes 12345 nps 500000 hashfull 10 tbhits 0 time 100 pv e7e5 g1f3 b8c6",
			want: Line{
				MultiPV: 2, Depth: 12, SelDepth: 18,
				Score: Score{Type: "cp", Value: -34},
				Nodes: 12345, NPS: 500000,
				PV: []string{"e7e5", "g1f3", "b8c6"},
			},
			ok: true,
		},
		{
			name: "mate",
			line: "info depth 20 multipv 1 score mate 3 nodes 100 pv h5f7",
			want: Line{
				MultiPV: 1, Depth: 20,
				Score: Score{Type: "mate", Value: 3},
				Nodes: 100,
				PV:    []string{"h5f7"},
			},
			ok: true,
		},
		{
			name: "bound is ignored",
			line: "info depth 18 score cp 120 lowerbound pv e2e4",
			want: Line{
				MultiPV: 1, Depth: 18,
				Score: Score{Type: "cp", Value: 120},
				PV:    []string{"e2e4"},
			},
			ok: true,
		},
		{
			name: "info string is ignored",
			line: "info string NNUE evaluation using nn-1234.nnue",
			ok:   false,
		},
		{
			name: "without pv is ignored",
			line: "info depth 10 score cp 15 nodes 1000",
			ok:   false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, ok := parseInfo(test.line)
			if ok != test.ok {
				t.Fatalf("ok = %v, want %v", ok, test.ok)
			}
			if !test.ok {
				return
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("parseInfo() = %#v, want %#v", got, test.want)
			}
		})
	}
}

func TestParseBestMove(t *testing.T) {
	tests := []struct {
		line       string
		wantMove   string
		wantPonder string
	}{
		{"bestmove e2e4 ponder e7e5", "e2e4", "e7e5"},
		{"bestmove e7e8q", "e7e8q", ""},
		{"bestmove (none)", "", ""},
		{"something else", "", ""},
	}

	for _, test := range tests {
		gotMove, gotPonder := parseBestMove(test.line)
		if gotMove != test.wantMove || gotPonder != test.wantPonder {
			t.Errorf("parseBestMove(%q) = (%q, %q), want (%q, %q)",
				test.line, gotMove, gotPonder, test.wantMove, test.wantPonder)
		}
	}
}

func TestScoreText(t *testing.T) {
	tests := []struct {
		score Score
		want  string
	}{
		{Score{Type: "cp", Value: 34}, "+0.34"},
		{Score{Type: "cp", Value: -120}, "-1.20"},
		{Score{Type: "mate", Value: 3}, "M3"},
		{Score{Type: "mate", Value: -2}, "-M2"},
		{Score{Type: "unknown", Value: 1}, "?"},
	}

	for _, test := range tests {
		if got := test.score.Text(); got != test.want {
			t.Errorf("Score%+v.Text() = %q, want %q", test.score, got, test.want)
		}
	}
}
