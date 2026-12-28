package config

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	ListenAddr          string
	PublicURL           string
	DatabaseURL         string
	SecretKey           string
	AllowRegistration   bool
	BehindHTTPSProxy    bool
	CORSOrigins         []string
	SessionTTL          time.Duration
	LLMConnectTimeout   time.Duration
	LLMFirstTimeout     time.Duration
	LLMIdleTimeout      time.Duration
	LLMTotalTimeout     time.Duration
	OpenAIBaseURL       string
	OpenAIAPIKey        string
	OpenAIModel         string
	AgentMaxSteps       int
	AgentUpdateDir      string
	UploadDir           string
	AgentUpdatePubKey   string
	AgentUpdatePrivKey  string // optional; when empty the server signs with data/updates/signing.key
	AgentBuildDir       string
	AgentBuildPlatforms []string
	GoBin               string
	PairingTTLSec       int
	LogFile             string

	FreeHandEnabled       bool
	FreeHandDir           string
	FreeHandPythonImage   string
	FreeHandBridgePort    int
	FreeHandDockerBin     string
	FreeHandLocalPython   string
	FreeHandDefaultEngine string
	FreeHandMaxTurns      int
}

// LoadEnvFile loads KEY=VALUE lines from a .env file without overriding already
// set process environment variables (convenient for Baota Go Project / Supervisor).
func LoadEnvFile(path string) error {
	if path == "" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		}
		idx := strings.IndexByte(line, '=')
		if idx <= 0 {
			continue
		}
		k := strings.TrimSpace(line[:idx])
		v := strings.TrimSpace(line[idx+1:])
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		if _, exists := os.LookupEnv(k); !exists {
			_ = os.Setenv(k, v)
		}
	}
	return sc.Err()
}

func LoadFromEnv() (*Config, error) {
	sessionTTL := 168 * time.Hour
	if raw := os.Getenv("SESSION_TTL"); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid SESSION_TTL: %w", err)
		}
		sessionTTL = d
	}

	secret := strings.TrimSpace(os.Getenv("SECRET_KEY"))
	if secret == "" {
		var err error
		secret, err = loadOrCreateSecret("./data/.secret.key")
		if err != nil {
			return nil, err
		}
	}

	var cors []string
	for _, o := range strings.Split(os.Getenv("CORS_ORIGINS"), ",") {
		if o = strings.TrimSpace(o); o != "" {
			cors = append(cors, o)
		}
	}

	maxTurns, err := strconv.Atoi(envOr("FREEHAND_MAX_TURNS", "0"))
	if err != nil || maxTurns < 0 {
		return nil, fmt.Errorf("FREEHAND_MAX_TURNS must be a non-negative integer (0 = unlimited)")
	}
	maxSteps, err := strconv.Atoi(envOr("AGENT_MAX_STEPS", "16"))
	if err != nil || maxSteps < 0 {
		return nil, fmt.Errorf("AGENT_MAX_STEPS must be a non-negative integer (0 = unlimited)")
	}
	return &Config{
		ListenAddr:          envOr("LISTEN_ADDR", "127.0.0.1:8080"),
		PublicURL:           strings.TrimRight(envOr("PUBLIC_URL", "http://127.0.0.1:8080"), "/"),
		DatabaseURL:         envOr("DATABASE_URL", "sqlite://./data/remote-agent.db"),
		SecretKey:           secret,
		AllowRegistration:   envBool("ALLOW_REGISTRATION", false),
		BehindHTTPSProxy:    envBool("BEHIND_HTTPS_PROXY", false),
		CORSOrigins:         cors,
		SessionTTL:          sessionTTL,
		LLMConnectTimeout:   time.Duration(envInt("LLM_CONNECT_TIMEOUT_SECONDS", 10)) * time.Second,
		LLMFirstTimeout:     time.Duration(envInt("LLM_FIRST_TIMEOUT_SECONDS", 180)) * time.Second,
		LLMIdleTimeout:      time.Duration(envInt("LLM_IDLE_TIMEOUT_SECONDS", 90)) * time.Second,
		LLMTotalTimeout:     time.Duration(envInt("LLM_TOTAL_TIMEOUT_SECONDS", 600)) * time.Second,
		OpenAIBaseURL:       strings.TrimRight(envOr("OPENAI_BASE_URL", "https://api.openai.com/v1"), "/"),
		OpenAIAPIKey:        strings.TrimSpace(os.Getenv("OPENAI_API_KEY")),
		OpenAIModel:         envOr("OPENAI_MODEL", "gpt-4o-mini"),
		AgentMaxSteps:       maxSteps,
		AgentUpdateDir:      envOr("AGENT_UPDATE_DIR", "./data/updates"),
		UploadDir:           strings.TrimSpace(os.Getenv("UPLOAD_DIR")),
		AgentUpdatePubKey:   strings.TrimSpace(os.Getenv("AGENT_UPDATE_PUBKEY")),
		AgentUpdatePrivKey:  strings.TrimSpace(os.Getenv("AGENT_UPDATE_PRIVKEY")),
		AgentBuildDir:       envOr("AGENT_BUILD_DIR", "./data/buildsrc"),
		AgentBuildPlatforms: envListOr("AGENT_BUILD_PLATFORMS", []string{"windows/amd64", "linux/amd64"}),
		GoBin:               envOr("GO_BIN", "go"),
		PairingTTLSec:       envInt("PAIRING_TTL_SEC", 300),
		LogFile:             strings.TrimSpace(os.Getenv("LOG_FILE")),

		FreeHandEnabled:       envBool("FREEHAND_ENABLED", true),
		FreeHandDir:           strings.TrimSpace(os.Getenv("FREEHAND_DIR")),
		FreeHandPythonImage:   envOr("FREEHAND_PYTHON_IMAGE", "python:3.12-slim"),
		FreeHandBridgePort:    envInt("FREEHAND_BRIDGE_PORT", 18097),
		FreeHandDockerBin:     envOr("DOCKER_BIN", "docker"),
		FreeHandLocalPython:   strings.TrimSpace(os.Getenv("FREEHAND_LOCAL_PYTHON")),
		FreeHandDefaultEngine: envOr("FREEHAND_DEFAULT_ENGINE", "freehand"),
		FreeHandMaxTurns:      maxTurns,
	}, nil
}

func (c *Config) LLMConfigured() bool {
	return c.OpenAIAPIKey != "" && c.OpenAIBaseURL != "" && c.OpenAIModel != ""
}

func loadOrCreateSecret(path string) (string, error) {
	if b, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(b))) >= 32 {
		return strings.TrimSpace(string(b)), nil
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	secret := hex.EncodeToString(raw)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err == nil {
		_ = os.WriteFile(path, []byte(secret), 0o600)
	}
	return secret, nil
}

func envListOr(k string, def []string) []string {
	raw := strings.TrimSpace(os.Getenv(k))
	if raw == "" {
		return def
	}
	var out []string
	for _, item := range strings.Split(raw, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	if len(out) == 0 {
		return def
	}
	return out
}

func envOr(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func envBool(k string, def bool) bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv(k)))
	if v == "" {
		return def
	}
	return v == "1" || v == "true" || v == "yes" || v == "on"
}

func envInt(k string, def int) int {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}
