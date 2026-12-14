package tutor

import (
	"strings"
	"testing"
)

func TestBuildMessagesContainsFactsAndGuardrails(t *testing.T) {
	messages, err := buildMessages(testFacts())
	if err != nil {
		t.Fatalf("buildMessages() error = %v", err)
	}
	if len(messages) != 2 {
		t.Fatalf("mensagens = %d, want 2", len(messages))
	}

	system := messages[0].Content
	for _, expected := range []string{
		"Nunca calcule",
		"notação SAN",
		"português do Brasil",
		"Stockfish",
	} {
		if !strings.Contains(system, expected) {
			t.Fatalf("system prompt sem %q:\n%s", expected, system)
		}
	}

	user := messages[1].Content
	for _, expected := range []string{
		"1. e4 e5",
		"brancas",
		"Nf3",
		"+0.38",
		"Nf3 Nc6 Bb5",
		"análise da posição",
	} {
		if !strings.Contains(user, expected) {
			t.Fatalf("user prompt sem %q:\n%s", expected, user)
		}
	}
	if strings.Contains(user, "g1f3") {
		t.Fatalf("prompt não deveria conter UCI:\n%s", user)
	}
}

func TestBuildMessagesHintMode(t *testing.T) {
	facts := testFacts()
	facts.Mode = ModeHint
	facts.Question = "  Por que   Nf3?  "

	messages, err := buildMessages(facts)
	if err != nil {
		t.Fatalf("buildMessages() error = %v", err)
	}
	user := messages[1].Content

	if !strings.Contains(user, "MODO: dica") {
		t.Fatalf("modo dica ausente:\n%s", user)
	}
	if !strings.Contains(user, "PERGUNTA DO JOGADOR") {
		t.Fatalf("pergunta ausente:\n%s", user)
	}
	if !strings.Contains(user, `"Por que Nf3?"`) {
		t.Fatalf("pergunta não normalizada:\n%s", user)
	}
}

func TestFormatMoveHistory(t *testing.T) {
	tests := []struct {
		name  string
		moves []string
		want  string
	}{
		{"vazio", nil, "nenhum lance jogado"},
		{"um", []string{"e4"}, "1. e4"},
		{"par", []string{"e4", "e5"}, "1. e4 e5"},
		{"ímpar", []string{"e4", "e5", "Nf3"}, "1. e4 e5 2. Nf3"},
	}

	for _, test := range tests {
		if got := formatMoveHistory(test.moves); got != test.want {
			t.Errorf("%s: formatMoveHistory() = %q, want %q", test.name, got, test.want)
		}
	}
}

func TestParseMode(t *testing.T) {
	tests := []struct {
		input string
		want  Mode
		ok    bool
	}{
		{"", ModeAnalysis, true},
		{"analysis", ModeAnalysis, true},
		{"HINT", ModeHint, true},
		{"outro", "", false},
	}

	for _, test := range tests {
		got, err := ParseMode(test.input)
		if test.ok && (err != nil || got != test.want) {
			t.Errorf("ParseMode(%q) = (%q, %v)", test.input, got, err)
		}
		if !test.ok && err == nil {
			t.Errorf("ParseMode(%q) deveria falhar", test.input)
		}
	}
}
