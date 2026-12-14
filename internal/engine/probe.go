package engine

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
)

const probeTimeout = 5 * time.Second

// Info descreve o resultado de um handshake UCI bem-sucedido.
type Info struct {
	Path    string
	Name    string
	Latency time.Duration
}

// Probe inicia o Stockfish, envia "uci" e espera por "uciok".
// O processo é encerrado com "quit" ao final.
func Probe(ctx context.Context, path string) (Info, error) {
	if strings.TrimSpace(path) == "" {
		return Info{}, errors.New("caminho do Stockfish não configurado")
	}

	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, path)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return Info{}, fmt.Errorf("abrir stdin do Stockfish: %w", err)
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Info{}, fmt.Errorf("abrir stdout do Stockfish: %w", err)
	}

	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	started := time.Now()
	if err := cmd.Start(); err != nil {
		return Info{}, fmt.Errorf("iniciar %q: %w", path, err)
	}

	// Em qualquer retorno de erro, garante que o processo não fique órfão.
	finished := false
	defer func() {
		if !finished {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()

	if _, err := io.WriteString(stdin, "uci\n"); err != nil {
		return Info{}, fmt.Errorf("enviar comando uci: %w", err)
	}

	info := Info{Path: path}
	scanner := bufio.NewScanner(stdout)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())

		if name, ok := strings.CutPrefix(line, "id name "); ok {
			info.Name = strings.TrimSpace(name)
			continue
		}

		if line == "uciok" {
			info.Latency = time.Since(started)

			// Encerramento gracioso do processo.
			_, _ = io.WriteString(stdin, "quit\n")
			_ = stdin.Close()
			_ = cmd.Wait()
			finished = true

			return info, nil
		}
	}

	if err := ctx.Err(); err != nil {
		return Info{}, fmt.Errorf("tempo esgotado aguardando uciok: %w", err)
	}
	if err := scanner.Err(); err != nil {
		return Info{}, fmt.Errorf("ler saída do Stockfish: %w (stderr: %s)", err, strings.TrimSpace(stderr.String()))
	}

	return Info{}, fmt.Errorf(
		"Stockfish encerrou sem responder uciok (stderr: %s)",
		strings.TrimSpace(stderr.String()),
	)
}
