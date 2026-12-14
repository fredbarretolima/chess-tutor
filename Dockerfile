# syntax=docker/dockerfile:1

ARG GO_VERSION=1.23
ARG ALPINE_VERSION=3.22
ARG STOCKFISH_VERSION=sf_19
ARG STOCKFISH_SHA256=519b653d0d1ffb96531d982ccbe5c6a19425e8388e0e3c2f70f34b424ab32d76

# ---------------------------------------------------------------------------
# stockfish: compila o engine a partir do código-fonte, dentro do Docker.
#
# A Alpine não distribui o pacote "stockfish". Compilar aqui mantém o host
# totalmente limpo (sem g++, make ou bibliotecas) e produz um binário musl
# compatível com a imagem final.
# ---------------------------------------------------------------------------
FROM alpine:${ALPINE_VERSION} AS stockfish

ARG STOCKFISH_VERSION
ARG STOCKFISH_SHA256

RUN apk add --no-cache build-base ca-certificates curl

WORKDIR /tmp/stockfish

RUN curl -fsSL -o source.tar.gz \
      "https://github.com/official-stockfish/Stockfish/archive/refs/tags/${STOCKFISH_VERSION}.tar.gz" \
 && echo "${STOCKFISH_SHA256}  source.tar.gz" | sha256sum -c - \
 && tar -xzf source.tar.gz --strip-components=1

# Compila para a arquitetura nativa do build (x86-64 ou ARM64).
# "x86-64" é o baseline portável; não usamos -march=native para manter o
# binário reproduzível entre máquinas.
RUN case "$(uname -m)" in \
      x86_64)  arch=x86-64 ;; \
      aarch64) arch=armv8 ;; \
      *) echo "arquitetura não suportada: $(uname -m)" >&2; exit 1 ;; \
    esac \
 && make -C src -j"$(nproc)" build ARCH="$arch" \
 && ./src/stockfish <<'EOF'
quit
EOF

# ---------------------------------------------------------------------------
# base: Go + Stockfish + dependências comuns aos targets
# ---------------------------------------------------------------------------
FROM golang:${GO_VERSION}-alpine${ALPINE_VERSION} AS base

RUN apk add --no-cache \
      ca-certificates \
      libstdc++ \
      tzdata

COPY --from=stockfish /tmp/stockfish/src/stockfish /usr/local/bin/stockfish

# CGO desligado: um único binário Go estático, sem compilador C no runtime.
ENV CGO_ENABLED=0 \
    GOFLAGS=-buildvcs=false

WORKDIR /app

# Esta camada só é invalidada quando go.mod/go.sum mudam. Em desenvolvimento,
# o docker compose mantém /go/pkg/mod em um volume nomeado.
COPY go.* ./
RUN go mod download

# ---------------------------------------------------------------------------
# dev: hot-reload com Air (usado pelo docker compose)
# ---------------------------------------------------------------------------
FROM base AS dev

# Air v1.61.7 é a última linha compatível com Go 1.23.
RUN go install github.com/air-verse/air@v1.61.7

ENV PATH="/go/bin:${PATH}"

# Em dev o bind mount sobrescreve /app, mas copiamos o código para que a
# imagem também possa ser executada sozinha (docker run --target dev).
COPY . .

EXPOSE 8080

CMD ["air", "-c", ".air.toml"]

# ---------------------------------------------------------------------------
# build: compila o binário estático do servidor
# ---------------------------------------------------------------------------
FROM base AS build

COPY . .

RUN go build \
      -trimpath \
      -ldflags="-s -w" \
      -o /out/chess-tutor \
      ./cmd/server

# ---------------------------------------------------------------------------
# runtime: imagem final enxuta, sem Go SDK nem cache de módulos
# ---------------------------------------------------------------------------
FROM alpine:${ALPINE_VERSION} AS runtime

RUN apk add --no-cache \
      ca-certificates \
      libstdc++ \
      tzdata \
 && addgroup -S app \
 && adduser -S -G app app

COPY --from=stockfish /tmp/stockfish/src/stockfish /usr/local/bin/stockfish

WORKDIR /app

COPY --from=build /out/chess-tutor /usr/local/bin/chess-tutor

RUN mkdir -p /app/data && chown -R app:app /app

USER app

ENV ADDR=0.0.0.0:8080 \
    STOCKFISH_PATH=stockfish \
    CONFIG_PATH=/app/config.json

EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=6s --start-period=10s --retries=3 \
  CMD wget -q -O /dev/null http://127.0.0.1:8080/api/health || exit 1

ENTRYPOINT ["chess-tutor"]
