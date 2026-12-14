// Package config carrega a configuração do aplicativo a partir de config.json
// e permite que variáveis de ambiente sobrescrevam valores sensíveis (como a
// chave da LLM), evitando segredos versionados no repositório.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

// DefaultPath é o caminho padrão do arquivo de configuração dentro do container.
const DefaultPath = "config.json"

type Config struct {
	Server  ServerConfig  `json:"server"`
	Engine  EngineConfig  `json:"engine"`
	Tutor   TutorConfig   `json:"tutor"`
	Storage StorageConfig `json:"storage"`
}

type ServerConfig struct {
	Addr string `json:"addr"`
}

type EngineConfig struct {
	Path       string `json:"path"`
	MultiPV    int    `json:"multi_pv"`
	MoveTimeMS int    `json:"move_time_ms"`
}

type TutorConfig struct {
	BaseURL         string  `json:"base_url"`
	APIKey          string  `json:"api_key"`
	Model           string  `json:"model"`
	Temperature     float64 `json:"temperature"`
	MaxTokens       int     `json:"max_tokens"`
	ReasoningEffort string  `json:"reasoning_effort"`
}

type StorageConfig struct {
	Path string `json:"path"`
}

// Default devolve uma configuração funcional mesmo sem config.json no disco.
func Default() Config {
	return Config{
		Server: ServerConfig{
			Addr: "0.0.0.0:8080",
		},
		Engine: EngineConfig{
			Path:       "stockfish",
			MultiPV:    3,
			MoveTimeMS: 1500,
		},
		Tutor: TutorConfig{
			Temperature: 0.3,
			MaxTokens:   400,
		},
		Storage: StorageConfig{
			Path: "./data/partidas.json",
		},
	}
}

// Load lê path (se existir), aplica defaults e depois variáveis de ambiente.
// A ausência do arquivo não é erro: o app sobe apenas com defaults + env vars.
func Load(path string) (Config, error) {
	if strings.TrimSpace(path) == "" {
		path = DefaultPath
	}

	cfg := Default()

	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := json.Unmarshal(data, &cfg); err != nil {
			return Config{}, fmt.Errorf("interpretar %s: %w", path, err)
		}
	case errors.Is(err, fs.ErrNotExist):
		// Sem config.json: seguimos com defaults + variáveis de ambiente.
	default:
		return Config{}, fmt.Errorf("ler %s: %w", path, err)
	}

	applyEnv(&cfg)

	if err := cfg.validate(); err != nil {
		return Config{}, fmt.Errorf("configuração inválida: %w", err)
	}

	return cfg, nil
}

func applyEnv(c *Config) {
	if v := os.Getenv("ADDR"); v != "" {
		c.Server.Addr = v
	}
	if v := os.Getenv("STOCKFISH_PATH"); v != "" {
		c.Engine.Path = v
	}
	if v := os.Getenv("TUTOR_BASE_URL"); v != "" {
		c.Tutor.BaseURL = v
	}
	if v := os.Getenv("TUTOR_API_KEY"); v != "" {
		c.Tutor.APIKey = v
	}
	if v := os.Getenv("TUTOR_MODEL"); v != "" {
		c.Tutor.Model = v
	}
	if v := os.Getenv("TUTOR_REASONING_EFFORT"); v != "" {
		c.Tutor.ReasoningEffort = v
	}
}

func (c Config) validate() error {
	if strings.TrimSpace(c.Server.Addr) == "" {
		return errors.New("server.addr não pode ser vazio")
	}
	if strings.TrimSpace(c.Engine.Path) == "" {
		return errors.New("engine.path não pode ser vazio")
	}
	if c.Engine.MultiPV < 1 {
		return errors.New("engine.multi_pv deve ser maior ou igual a 1")
	}
	if c.Engine.MoveTimeMS < 1 {
		return errors.New("engine.move_time_ms deve ser maior ou igual a 1")
	}
	if strings.TrimSpace(c.Storage.Path) == "" {
		return errors.New("storage.path não pode ser vazio")
	}
	return nil
}
