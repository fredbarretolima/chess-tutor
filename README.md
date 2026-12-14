# Tutor de Xadrez Interativo

Backend em Go que combina **Stockfish** (avaliação determinística) com uma **LLM**
(explicações pedagógicas em português). Todo o ambiente de build e execução vive
em Docker: o host precisa apenas de Git e Docker.

> **Status:** Passo 4 concluído — engine UCI persistente, regras de xadrez,
> tutor LLM com streaming SSE, tabuleiro interativo com arrastar-e-soltar,
> barra de avaliação, dica/análise, takeback e persistência em JSON.

## Subir o ambiente

```bash
# opcional: configuração local (sem ele, os defaults do Go são usados)
cp config.example.json config.json

# opcional: chave da LLM via ambiente
cp .env.example .env

docker compose up --build
```

Abra <http://localhost:8080>. A página consulta `GET /api/health`, que inicia o
Stockfish e espera pelo `uciok`.

Verificação direta:

```bash
curl -s http://localhost:8080/api/health | jq
```

Resposta esperada:

```json
{
  "status": "ok",
  "engine": {
    "available": true,
    "path": "stockfish",
    "name": "Stockfish ...",
    "latency_ms": 12
  }
}
```

Se o Stockfish não responder, o endpoint devolve **HTTP 503** com
`"status": "degraded"`, o que também marca o container como `unhealthy`.

O primeiro build também compila o Stockfish a partir do código-fonte dentro de
um stage Docker (a Alpine não distribui o pacote). Isso leva alguns segundos e
fica em cache; o host não precisa de compilador C/C++.

## API de jogo e análise

O estado da partida fica em memória e aceita lances em **UCI** (`e2e4`,
`e7e8q`) ou **SAN** (`Nf3`, `O-O`, `exd5`).

```bash
# Estado atual: FEN, turno, histórico SAN/UCI, lances legais e revisão
curl -s http://localhost:8080/api/game | jq

# Jogar um lance (UCI ou SAN)
curl -s -X POST http://localhost:8080/api/game/moves \
  -H 'Content-Type: application/json' \
  -d '{"move":"e2e4"}' | jq

# Desfazer / reiniciar
curl -s -X POST http://localhost:8080/api/game/takeback | jq
curl -s -X POST http://localhost:8080/api/game/reset | jq

# Análise: 3 linhas principais, 1,5s de busca
curl -s -X POST http://localhost:8080/api/analysis \
  -H 'Content-Type: application/json' \
  -d '{"multi_pv":3,"move_time_ms":1500}' | jq
```

A resposta de análise já contém os fatos que a LLM receberá, sem espaço para
alucinação de lances:

```json
{
  "fen": "rnbqkbnr/pppppppp/8/8/4P3/8/PPPP1PPP/RNBQKBNR b KQkq e3 0 1",
  "revision": 1,
  "turn": "black",
  "best_move": "e7e5",
  "best_move_san": "e5",
  "lines": [
    {
      "rank": 1,
      "depth": 18,
      "score": { "type": "cp", "value": 28 },
      "score_text": "+0.28",
      "pv_uci": ["e7e5", "g1f3", "b8c6"],
      "pv_san": ["e5", "Nf3", "Nc6"]
    }
  ]
}
```

- `score` é sempre na perspectiva de **quem deve jogar** (`cp` ou `mate`).
- `depth`, `move_time_ms` e `multi_pv` são opcionais; profundidade tem
  prioridade sobre tempo.
- Se um lance chegar enquanto o Stockfish pensa, a resposta devolve **409** e o
  campo `revision` permite ao frontend descartar análises de posições antigas.
- Em partida encerrada, `/api/analysis` devolve **409** sem chamar o engine.

## Tutor LLM com streaming (SSE)

O endpoint `POST /api/tutor/stream` executa o Stockfish, converte a PV para SAN e
só então envia os fatos à LLM. O navegador recebe a explicação em tempo real.

```bash
curl -N -X POST http://localhost:8080/api/tutor/stream \
  -H 'Content-Type: application/json' \
  -d '{"mode":"analysis","multi_pv":2,"move_time_ms":1000}'
```

Eventos:

```text
event: meta
data: {"revision":0,"best_move_san":"e4","lines":[{"score_text":"+0.33","pv_san":["e4","e5"]}]}

event: token
data: {"text":"O Stockfish prefere "}

event: token
data: {"text":"e4 porque..."}

event: done
data: {"chars":179}
```

- `mode`: `analysis` (padrão) ou `hint`; dica força `multi_pv=1`.
- `question` é opcional (até 500 caracteres) e é tratada como pergunta, não
  como instrução para a LLM.
- Antes do primeiro byte, erros de configuração/análise usam JSON e status HTTP
  normal (**503/400/409/504**). Depois do `meta`, falhas do provedor viram
  `event: error`, pois o status 200 já foi comprometido.
- `http.ResponseController.Flush()` libera cada token; o `statusRecorder` expõe
  `Unwrap()` para alcançar o `Flusher` real através do middleware.
- Se o navegador desconectar, `r.Context()` é cancelado e a requisição HTTP à
  LLM também é interrompida.

### Zero alucinação de lances

1. O backend envia ao modelo apenas fatos: FEN, histórico SAN, melhor lance SAN e
   linhas principais já validadas e convertidas para SAN.
2. O prompt de sistema proíbe calcular, corrigir ou propor lances alternativos e
   proíbe notação UCI.
3. O modelo não recebe ferramentas nem acesso a um tabuleiro executável.
4. O frontend mostra separadamente o `best_move_san` e a avaliação extraídos do
   Stockfish, então qualquer contradição textual fica visível.

A LLM ainda pode errar conceitualmente; o que a arquitetura impede é que ela
escolha o lance: essa decisão continua 100% no Stockfish.

### Configurar um provedor

Copie `config.example.json` para `config.json` e ajuste `tutor`:

```json
{
  "tutor": {
    "base_url": "https://api.groq.com/openai/v1",
    "api_key": "",
    "model": "llama-3.3-70b-versatile",
    "temperature": 0.3,
    "max_tokens": 400,
    "reasoning_effort": ""
  }
}
```

Ou use apenas ambiente, sem colocar segredo no arquivo:

```bash
cp .env.example .env
# edite TUTOR_API_KEY, TUTOR_BASE_URL e TUTOR_MODEL
```

Funciona com qualquer endpoint compatível com `POST /v1/chat/completions` e
`"stream": true` (Groq, OpenRouter, Gemini ou servidor local). O modelo precisa
existir na conta do provedor. Sem `base_url`/`model`, a página continua
funcionando e o endpoint do tutor responde **503**.

Modelos com reasoning podem ser usados, mas o campo `delta.reasoning` é
ignorado e não aparece no painel. Se o modelo permitir desativar o raciocínio,
use `"reasoning_effort": "none"`; isso evita consumir `max_tokens` antes da
resposta final.

### Ollama no WSL2/Docker

Se o Ollama roda no host WSL2 e o backend em Docker, o container não alcança
`127.0.0.1`. Configure o Ollama para escutar em `0.0.0.0:11434` e adicione ao
serviço do compose:

```yaml
    extra_hosts:
      - "host.docker.internal:host-gateway"
```

Exemplo de `config.json`:

```json
"tutor": {
  "base_url": "http://host.docker.internal:11434/v1",
  "api_key": "",
  "model": "gemma4:12b",
  "temperature": 0.3,
  "max_tokens": 400,
  "reasoning_effort": "none"
}
```

O `reasoning_effort: "none"` é importante para modelos “thinking” do Ollama
(como `gemma4`): sem ele, o modelo pode gastar todo o `max_tokens` em
`delta.reasoning` e não enviar `content`. Alternativa sem reasoning:
`llama3.1`.

## Interface web

A página em <http://localhost:8080> é um app de duas colunas:

- **Tabuleiro** com [cm-chessboard](https://github.com/shaack/cm-chessboard)
  (arrastar e soltar, casas legais, promoção com diálogo) e regras no cliente
  com [chess.js](https://github.com/jhlywa/chess.js), ambos via CDN.
- **Barra de avaliação** atualizada automaticamente após cada lance (Stockfish,
  `multi_pv=1`), normalizada na perspectiva das brancas.
- **Dica** e **Analisar posição** disparam o tutor SSE no painel lateral; se o
  jogador mover durante o streaming, a requisição é abortada.
- **Histórico** em SAN, **Desfazer**, **Nova partida** e **Virar tabuleiro**.
- **Salvar/Carregar/Excluir** partidas em `data/partidas.json`.

O tabuleiro do navegador é apenas uma cópia de interface: toda jogada é enviada
em UCI para `POST /api/game/moves`, validada pelo backend com `notnil/chess` e
devolvida como snapshot. Se o servidor rejeitar o lance, o tabuleiro é
ressincronizado.

As bibliotecas do tabuleiro são carregadas por CDN; sem internet o restante da
página continua carregando, mas o tabuleiro mostra um aviso de fallback.

### API de partidas salvas

```bash
# Lista (mais recentes primeiro)
curl -s http://localhost:8080/api/games | jq

# Salva a partida atual em memória
curl -s -X POST http://localhost:8080/api/games \
  -H 'Content-Type: application/json' \
  -d '{"name":"Minha partida"}' | jq

# Carrega uma partida salva na sessão atual
curl -s -X POST http://localhost:8080/api/games/<id>/load | jq

# Exclui
curl -s -X DELETE http://localhost:8080/api/games/<id> -o /dev/null -w '%{http_code}\n'
```

O arquivo `data/partidas.json` guarda `start_fen`, lances em UCI, PGN, FEN,
resultado e data. A escrita usa arquivo temporário + `rename` atômico e um
`sync.Mutex` por `Store`, evitando arquivo corrompido em salvas concorrentes.

## Hot-reload

O serviço `dev` roda o [Air](https://github.com/air-verse/air) dentro do
container. Ao salvar um arquivo `.go`, `html`, `css` ou `js`, o Air recompila e
reinicia o servidor. O polling está ligado por padrão para funcionar em bind
mounts do Docker Desktop; em Linux nativo pode ser desativado em `.air.toml`.

```bash
docker compose logs -f dev
docker compose exec dev sh -c 'printf "uci\nquit\n" | stockfish'
```

## Estrutura

```text
.
├── cmd/
│   └── server/main.go          # entrypoint: config, HTTP, shutdown gracioso
├── internal/
│   ├── api/
│   │   ├── server.go           # jogo, análise e JSON
│   │   ├── tutor.go            # SSE + montagem dos fatos
│   │   ├── games.go            # salvar/listar/carregar/excluir
│   │   └── middleware.go       # logging, recovery e Unwrap
│   ├── config/config.go        # config.json + overrides por env
│   ├── engine/
│   │   ├── probe.go            # handshake UCI do health check
│   │   ├── engine.go           # processo persistente + Analyze
│   │   └── uci.go              # parser de info/bestmove
│   ├── game/
│   │   ├── session.go          # estado, histórico, export/load, FEN
│   │   └── notation.go         # PV UCI → SAN
│   ├── storage/store.go        # JSON atômico + mutex
│   └── tutor/
│       ├── client.go           # OpenAI-compatible + parser SSE
│       └── prompt.go           # prompt anti-alucinação
├── web/
│   ├── embed.go                # //go:embed all:static
│   └── static/                 # HTML/CSS/JS servidos pelo binário
├── data/                       # partidas.json (volume do host)
├── Dockerfile                  # targets: dev, build, runtime
├── docker-compose.yml
├── .air.toml
├── config.example.json
└── go.mod
```

## Decisões de arquitetura

- **`CGO_ENABLED=0`**: o binário Go é estático; o Stockfish continua sendo um
  processo externo dentro do container, o que não exige CGO.
- **Stockfish compilado em stage próprio**: a Alpine não empacota o engine, então
  o `Dockerfile` baixa uma versão fixa (tag + SHA-256), compila com `make` em um
  stage descartável e copia o binário musl para `dev`/`runtime`. Nenhuma
  ferramenta de compilação entra na imagem final.
- **Targets multi-stage**: `dev` inclui Go SDK + Air + Stockfish; `runtime`
  contém apenas o binário, Stockfish e bibliotecas de runtime, rodando como
  usuário não-root.
- **`//go:embed`**: frontend versionado junto ao binário, sem bundler nem
  servidor de arquivos separado.
- **`http.NewServeMux` com métodos (Go 1.22+)**: `GET /api/health` e `GET /`
  declarativos, sem framework.
- **`WriteTimeout` desligado**: necessário para SSE de longa duração. O
  `statusRecorder` do middleware implementa `Unwrap()`, permitindo que
  `http.ResponseController` alcance o `Flusher` original.
- **`signal.NotifyContext` + `srv.Shutdown`**: parada graciosa em `SIGINT` e
  `SIGTERM`, essencial para o Air reiniciar o processo sem deixar conexões
  penduradas.
- **Configuração em camadas**: defaults → `config.json` → variáveis de
  ambiente. Segredos ficam no `.env`, nunca no repositório.
- **Engine persistente**: o `internal/engine` inicia um único processo
  Stockfish sob demanda. `sync.Mutex` serializa as análises, porque o protocolo
  UCI é sequencial; requisições concorrentes esperam a vez.
- **Cancelamento cooperativo**: ao cancelar o contexto, o cliente envia
  `stop`, consome o `bestmove` pendente e mantém o processo sincronizado. Se o
  engine não responder, o processo é descartado e recriado na próxima chamada.
- **Camadas desacopladas**: `engine` devolve PV em UCI; `game` valida a
  legalidade e converte para SAN usando `notnil/chess`. A LLM nunca recebe um
  lance que o backend não tenha validado.
- **Revisão da partida**: cada mutação incrementa `revision`. Uma análise só é
  devolvida se a posição ainda for a mesma; caso contrário, **409 Conflict**.
- **Interface `Analyzer` na API**: o handler depende do contrato
  `Analyze(ctx, fen, limits)`, não do tipo concreto. Isso permite testar HTTP
  com um fake, sem abrir o Stockfish.
- **Interface `Explainer` no tutor**: `Explain(ctx, facts, onChunk)` permite
  trocar OpenAI-compatible por outro provedor e testar o SSE com um fake.
- **Fatos em vez de liberdade**: a API monta `tutor.Facts` apenas a partir do
  snapshot validado e da análise do Stockfish. O prompt recebe SAN, nunca UCI,
  e a LLM não tem ferramentas para gerar lances.
- **Streaming em duas fases**: análise antes do `text/event-stream` (erros ainda
  podem ser JSON) e explicação depois (`meta` → `token`* → `done`/`error`).
- **Cancelamento encadeado**: desconexão do cliente → `r.Context()` → requisição
  HTTP da LLM. O callback `onChunk` retorna erro se a escrita SSE falhar.
- **Backend como fonte de verdade**: o tabuleiro usa chess.js para validar e
  animar, mas cada lance só entra no histórico após `POST /api/game/moves`.
  O snapshot do servidor substitui o estado local em caso de divergência.
- **Persistência atômica**: `internal/storage` serializa leituras/escritas com
  `sync.Mutex` e grava em arquivo temporário + `os.Rename`, evitando JSON
  truncado. O formato tem `version`, permitindo evolução futura.
- **Export/import de sessão**: a partida é salva como `start_fen` + lances UCI;
  o carregamento valida todos os lances em uma sessão nova e só então substitui
  o estado atual. Um arquivo inválido não corrompe a partida em andamento.
- **Avaliação normalizada no cliente**: o Stockfish devolve score na perspectiva
  de quem joga; a barra converte para a perspectiva das brancas e usa uma curva
  logística para o tamanho do preenchimento.
- **Streaming cancelável**: mover, desfazer, resetar ou carregar aborta o
  `fetch` SSE em andamento; o `r.Context()` do Go cancela a LLM e o Stockfish.
- **Testes em Docker**: parsers UCI, regras, storage, prompt, cliente SSE e
  handlers têm testes; o cliente UCI tem teste de integração real com o
  Stockfish do container. O túnel SSE foi validado também com um provedor
  OpenAI-compatible falso dentro da rede Docker.

```bash
docker compose run --rm --no-deps dev go test ./...
docker compose run --rm --no-deps dev go vet ./...
```

## Configuração

| Variável | Padrão | Descrição |
| --- | --- | --- |
| `ADDR` | `0.0.0.0:8080` | Endereço HTTP dentro do container |
| `STOCKFISH_PATH` | `stockfish` | Executável UCI (PATH ou caminho absoluto) |
| `CONFIG_PATH` | `config.json` | Arquivo de configuração |
| `TUTOR_BASE_URL` | — | Base OpenAI-compatible (`.../v1`) |
| `TUTOR_API_KEY` | — | Chave da LLM (vazia para Ollama local) |
| `TUTOR_MODEL` | — | Nome do modelo |
| `TUTOR_REASONING_EFFORT` | — | Ex.: `none` para desativar thinking no Ollama |

O arquivo `./data/partidas.json` e o `config.json` são gravados no host pelo bind
mount `.:/app`; ambos estão no `.gitignore` (exceto `data/.gitkeep`).

## Build de produção

```bash
cp config.example.json config.json   # o bind mount abaixo exige o arquivo

docker build --target runtime -t chess-tutor:prod .
docker run --rm -p 8080:8080 \
  -v "$PWD/config.json:/app/config.json:ro" \
  -v "$PWD/data:/app/data" \
  chess-tutor:prod
```

A imagem `runtime` roda como usuário `app` e pode ser validada com
`curl http://localhost:8080/api/health`.

## Possíveis evoluções

- Navegação pelo histórico (voltar/avançar posições) sem alterar a partida.
- Modo “jogar contra o Stockfish”, com nível configurável.
- Exportar/importar PGN pela interface.
- Cache de análises por FEN para reduzir chamadas ao engine.
- Testes end-to-end automatizados no navegador.
- Opção de servir cm-chessboard/chess.js localmente para uso offline.
