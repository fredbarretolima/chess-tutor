// Package engine implementa um cliente UCI persistente para o Stockfish.
//
// O processo é iniciado sob demanda e reutilizado entre análises. Como o
// protocolo UCI é sequencial, todas as operações são serializadas por um
// sync.Mutex: apenas uma análise roda por vez, e requisições concorrentes
// aguardam na fila.
package engine

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	// ErrClosed indica que Close já foi chamado.
	ErrClosed = errors.New("engine: cliente encerrado")
	// ErrInvalidLimits indica parâmetros de análise fora dos limites aceitos.
	ErrInvalidLimits = errors.New("engine: limites de análise inválidos")
	// ErrInvalidFEN indica uma posição malformada.
	ErrInvalidFEN = errors.New("engine: FEN inválida")
)

const (
	// MaxMultiPV limita quantas linhas principais o cliente aceita.
	MaxMultiPV = 5
	// MaxMoveTime evita que uma requisição prenda o engine por muito tempo.
	MaxMoveTime = 30 * time.Second
	// MaxDepth limita a profundidade máxima permitida.
	MaxDepth = 40
	// DefaultMoveTime é usado quando o chamador não define tempo nem profundidade.
	DefaultMoveTime = 1500 * time.Millisecond

	handshakeTimeout = 10 * time.Second
	shutdownTimeout  = 2 * time.Second
	abortTimeout     = 2 * time.Second
)

// Limits define como uma análise deve ser conduzida.
// Se Depth for maior que zero, ele tem prioridade sobre MoveTime.
type Limits struct {
	MultiPV  int
	MoveTime time.Duration
	Depth    int
}

// Score é a avaliação do Stockfish na perspectiva de quem deve jogar.
// Type é "cp" (centipeões) ou "mate" (lances até o mate).
type Score struct {
	Type  string `json:"type"`
	Value int    `json:"value"`
}

// Text devolve uma representação compacta, útil para logs e interface.
func (s Score) Text() string {
	switch s.Type {
	case "cp":
		return fmt.Sprintf("%+.2f", float64(s.Value)/100)
	case "mate":
		if s.Value < 0 {
			return fmt.Sprintf("-M%d", -s.Value)
		}
		return fmt.Sprintf("M%d", s.Value)
	default:
		return "?"
	}
}

// Line é uma linha principal (PV) informada pelo engine.
type Line struct {
	MultiPV  int      `json:"multipv"`
	Depth    int      `json:"depth"`
	SelDepth int      `json:"seldepth,omitempty"`
	Score    Score    `json:"score"`
	Nodes    int64    `json:"nodes,omitempty"`
	NPS      int64    `json:"nps,omitempty"`
	PV       []string `json:"pv"`
}

// Analysis contém os fatos extraídos do Stockfish para uma posição.
// A PV permanece em UCI; a conversão para SAN é responsabilidade da camada game.
type Analysis struct {
	FEN      string
	BestMove string
	Ponder   string
	Lines    []Line
	Duration time.Duration
}

// Engine é um cliente UCI persistente e seguro para uso concorrente.
type Engine struct {
	path string

	mu      sync.Mutex
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	lines   chan string
	done    chan struct{}
	waitCh  chan error
	exited  chan struct{}
	stderr  lockedBuffer
	name    string
	multiPV int
	closed  bool
}

// New cria um cliente para o executável indicado. O processo só é iniciado
// na primeira chamada a Analyze.
func New(path string) *Engine {
	return &Engine{path: path}
}

// Analyze executa uma busca e devolve a melhor linha e as MultiPV solicitadas.
// O contexto cancela a busca com "stop" para manter o processo sincronizado.
func (e *Engine) Analyze(ctx context.Context, fen string, limits Limits) (Analysis, error) {
	if err := ctx.Err(); err != nil {
		return Analysis{}, err
	}

	fen = strings.TrimSpace(fen)
	if fen == "" || strings.ContainsAny(fen, "\r\n") {
		return Analysis{}, fmt.Errorf("%w: posição vazia ou com quebra de linha", ErrInvalidFEN)
	}

	limits, err := normalizeLimits(limits)
	if err != nil {
		return Analysis{}, err
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	if e.closed {
		return Analysis{}, ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return Analysis{}, err
	}

	if err := e.ensureStartedLocked(ctx); err != nil {
		return Analysis{}, err
	}
	if err := e.drainLocked(); err != nil {
		e.shutdownLocked()
		return Analysis{}, err
	}
	if err := e.setMultiPVLocked(limits.MultiPV); err != nil {
		e.shutdownLocked()
		return Analysis{}, err
	}
	if err := e.sendLocked("position fen " + fen); err != nil {
		e.shutdownLocked()
		return Analysis{}, err
	}

	goCommand := fmt.Sprintf("go movetime %d", limits.MoveTime.Milliseconds())
	if limits.Depth > 0 {
		goCommand = fmt.Sprintf("go depth %d", limits.Depth)
	}

	started := time.Now()
	if err := e.sendLocked(goCommand); err != nil {
		e.shutdownLocked()
		return Analysis{}, err
	}

	analysis, err := e.collectLocked(ctx, fen, started)
	if err != nil {
		// Em cancelamento normal o processo continua sincronizado. Em qualquer
		// outra falha, descartamos o processo para a próxima chamada recomeçar.
		if ctx.Err() == nil {
			e.shutdownLocked()
		}
		return Analysis{}, err
	}

	return analysis, nil
}

// Close encerra o processo de forma graciosa. É seguro chamar mais de uma vez.
func (e *Engine) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.closed {
		return nil
	}
	e.closed = true
	e.shutdownLocked()
	return nil
}

func normalizeLimits(l Limits) (Limits, error) {
	if l.MultiPV == 0 {
		l.MultiPV = 1
	}
	if l.MultiPV < 1 || l.MultiPV > MaxMultiPV {
		return Limits{}, fmt.Errorf("%w: multi_pv deve estar entre 1 e %d", ErrInvalidLimits, MaxMultiPV)
	}
	if l.MoveTime < 0 || l.MoveTime > MaxMoveTime {
		return Limits{}, fmt.Errorf("%w: move_time deve estar entre 0 e %s", ErrInvalidLimits, MaxMoveTime)
	}
	if l.Depth < 0 || l.Depth > MaxDepth {
		return Limits{}, fmt.Errorf("%w: depth deve estar entre 0 e %d", ErrInvalidLimits, MaxDepth)
	}

	if l.Depth > 0 {
		l.MoveTime = 0
	} else if l.MoveTime == 0 {
		l.MoveTime = DefaultMoveTime
	} else if l.MoveTime < time.Millisecond {
		// Evita "go movetime 0", que o UCI pode interpretar como busca infinita.
		l.MoveTime = time.Millisecond
	}
	return l, nil
}

func (e *Engine) ensureStartedLocked(ctx context.Context) error {
	if e.cmd != nil {
		select {
		case <-e.exited:
			e.shutdownLocked()
		default:
			return nil
		}
	}
	return e.startLocked(ctx)
}

func (e *Engine) startLocked(ctx context.Context) error {
	if strings.TrimSpace(e.path) == "" {
		return errors.New("engine: caminho do Stockfish não configurado")
	}

	e.stderr.Reset()

	// O processo é compartilhado entre requisições; seu ciclo de vida é
	// controlado por Close/shutdown, não pelo contexto de uma análise isolada.
	cmd := exec.CommandContext(context.Background(), e.path)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("abrir stdin do Stockfish: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("abrir stdout do Stockfish: %w", err)
	}
	cmd.Stderr = &e.stderr

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("iniciar %q: %w", e.path, err)
	}

	lines := make(chan string, 1024)
	done := make(chan struct{})
	waitCh := make(chan error, 1)
	exited := make(chan struct{})

	e.cmd = cmd
	e.stdin = stdin
	e.lines = lines
	e.done = done
	e.waitCh = waitCh
	e.exited = exited
	e.name = ""
	e.multiPV = 1

	go readLines(stdout, lines, done)
	go func() {
		waitCh <- cmd.Wait()
		close(exited)
	}()

	handshakeCtx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()

	if err := e.sendLocked("uci"); err != nil {
		e.shutdownLocked()
		return err
	}

	for {
		line, err := e.nextLineLocked(handshakeCtx)
		if err != nil {
			e.shutdownLocked()
			return fmt.Errorf("handshake UCI: %w", err)
		}

		if name, ok := strings.CutPrefix(line, "id name "); ok {
			e.name = strings.TrimSpace(name)
			continue
		}
		if line == "uciok" {
			break
		}
	}

	if err := e.sendLocked("isready"); err != nil {
		e.shutdownLocked()
		return err
	}

	for {
		line, err := e.nextLineLocked(handshakeCtx)
		if err != nil {
			e.shutdownLocked()
			return fmt.Errorf("handshake UCI (isready): %w", err)
		}
		if line == "readyok" {
			break
		}
	}

	return nil
}

func readLines(r io.Reader, lines chan<- string, done <-chan struct{}) {
	defer close(lines)

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)

	for scanner.Scan() {
		select {
		case lines <- scanner.Text():
		case <-done:
			return
		}
	}
}

func (e *Engine) nextLineLocked(ctx context.Context) (string, error) {
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case line, ok := <-e.lines:
		if !ok {
			return "", fmt.Errorf("Stockfish encerrou o processo (stderr: %s)", e.stderrTextLocked())
		}
		return line, nil
	}
}

// drainLocked descarta saída residual de uma análise anterior. Normalmente não
// há nada aqui, mas isso protege contra um bestmove antigo após cancelamentos.
func (e *Engine) drainLocked() error {
	for {
		select {
		case _, ok := <-e.lines:
			if !ok {
				return fmt.Errorf("Stockfish encerrou inesperadamente (stderr: %s)", e.stderrTextLocked())
			}
		default:
			return nil
		}
	}
}

func (e *Engine) setMultiPVLocked(n int) error {
	if e.multiPV == n {
		return nil
	}
	if err := e.sendLocked(fmt.Sprintf("setoption name MultiPV value %d", n)); err != nil {
		return err
	}
	e.multiPV = n
	return nil
}

func (e *Engine) sendLocked(command string) error {
	if e.stdin == nil {
		return errors.New("Stockfish não está em execução")
	}
	if strings.ContainsAny(command, "\r\n") {
		return errors.New("comando UCI inválido")
	}
	if _, err := io.WriteString(e.stdin, command+"\n"); err != nil {
		return fmt.Errorf("enviar %q ao Stockfish: %w", command, err)
	}
	return nil
}

func (e *Engine) collectLocked(ctx context.Context, fen string, started time.Time) (Analysis, error) {
	analysis := Analysis{FEN: fen}
	linesByRank := make(map[int]Line, 3)

	for {
		select {
		case <-ctx.Done():
			return Analysis{}, e.abortLocked(ctx)
		case line, ok := <-e.lines:
			if !ok {
				return Analysis{}, fmt.Errorf(
					"Stockfish encerrou durante a análise (stderr: %s)",
					e.stderrTextLocked(),
				)
			}

			switch {
			case strings.HasPrefix(line, "info "):
				info, valid := parseInfo(line)
				if !valid {
					continue
				}
				previous, exists := linesByRank[info.MultiPV]
				if !exists || info.Depth >= previous.Depth {
					linesByRank[info.MultiPV] = info
				}

			case strings.HasPrefix(line, "bestmove"):
				analysis.BestMove, analysis.Ponder = parseBestMove(line)
				analysis.Duration = time.Since(started)

				for _, info := range linesByRank {
					analysis.Lines = append(analysis.Lines, info)
				}
				sort.Slice(analysis.Lines, func(i, j int) bool {
					return analysis.Lines[i].MultiPV < analysis.Lines[j].MultiPV
				})

				return analysis, nil
			}
		}
	}
}

// abortLocked envia "stop" e consome a saída até o bestmove, deixando o engine
// pronto para a próxima análise. Se o processo não colaborar, ele é descartado.
func (e *Engine) abortLocked(ctx context.Context) error {
	cause := ctx.Err()
	if cause == nil {
		cause = context.Canceled
	}

	if err := e.sendLocked("stop"); err != nil {
		e.shutdownLocked()
		return fmt.Errorf("cancelar análise: %w", err)
	}

	timer := time.NewTimer(abortTimeout)
	defer timer.Stop()

	for {
		select {
		case <-timer.C:
			e.shutdownLocked()
			return fmt.Errorf("cancelar análise: Stockfish não respondeu a stop: %w", cause)
		case line, ok := <-e.lines:
			if !ok {
				e.shutdownLocked()
				return fmt.Errorf("análise cancelada e Stockfish encerrou: %w", cause)
			}
			if strings.HasPrefix(line, "bestmove") {
				return cause
			}
		}
	}
}

func (e *Engine) shutdownLocked() {
	stdin := e.stdin
	cmd := e.cmd
	done := e.done
	exited := e.exited
	waitCh := e.waitCh

	if stdin != nil {
		_, _ = io.WriteString(stdin, "quit\n")
		_ = stdin.Close()
	}

	if cmd != nil && cmd.Process != nil {
		select {
		case <-exited:
		case <-time.After(shutdownTimeout):
			_ = cmd.Process.Kill()
			if waitCh != nil {
				select {
				case <-waitCh:
				case <-time.After(time.Second):
				}
			}
		}
	}

	if done != nil {
		close(done)
	}

	e.cmd = nil
	e.stdin = nil
	e.lines = nil
	e.done = nil
	e.waitCh = nil
	e.exited = nil
	e.multiPV = 0
}

func (e *Engine) stderrTextLocked() string {
	s := strings.TrimSpace(e.stderr.String())
	if s == "" {
		return "vazio"
	}
	return s
}

// lockedBuffer permite ler o stderr do processo sem corrida com o goroutine
// interno de os/exec e limita o crescimento da memória.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	const maxStderr = 64 << 10
	if remaining := maxStderr - b.b.Len(); remaining > 0 {
		if len(p) > remaining {
			p = p[:remaining]
		}
		_, _ = b.b.Write(p)
	}
	return len(p), nil
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func (b *lockedBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.b.Reset()
}
