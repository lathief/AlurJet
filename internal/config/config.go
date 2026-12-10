package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	minSecretLen = 32
)

// MySQLConfig holds database connection parameters shared by API, worker, and migrator.
type MySQLConfig struct {
	Host         string
	Port         int
	Database     string
	User         string
	Password     string
	MaxOpenConns int
}

// Config holds validated runtime configuration for API and worker processes.
type Config struct {
	HTTPAddr               string
	MetricsAddr            string
	MySQL                  MySQLConfig
	AdminAPIKey            string
	WebhookTokens          map[string]string
	AllowedOrigins         []string
	DevPrivateOrigin       string
	WorkerPollInterval     time.Duration
	WorkerAttemptTimeout   time.Duration
	WorkerLeaseDuration    time.Duration
	WorkerConcurrency      int
	WorkerRecoveryInterval time.Duration
	WorkerRecoveryBatch    int
	MaxPayloadBytes        int64
	MaxOutboundBytes       int64
	MaxResponseHeaderBytes int64
	MaxActivePerFlow       int
	MaxFlowYAMLBytes       int64
	RetentionDays          int
	ShutdownTimeout        time.Duration
	LogLevel               slog.Level
}

// LoadMySQL loads only MySQL configuration (used by the migrate subcommand).
func LoadMySQL() (MySQLConfig, error) {
	return loadMySQLFrom(os.LookupEnv, os.ReadFile)
}

// Load reads and validates the full runtime configuration from environment variables.
func Load() (Config, error) {
	return loadFrom(os.LookupEnv, os.ReadFile)
}

type lookupEnvFunc func(string) (string, bool)
type readFileFunc func(string) ([]byte, error)

func loadMySQLFrom(lookup lookupEnvFunc, readFile readFileFunc) (MySQLConfig, error) {
	var cfg MySQLConfig
	var err error

	cfg.Host = envOrDefault(lookup, "ALURJET_MYSQL_HOST", "mysql")
	if strings.TrimSpace(cfg.Host) == "" {
		return cfg, errors.New("ALURJET_MYSQL_HOST must not be empty")
	}

	cfg.Port, err = parsePositiveInt(lookup, "ALURJET_MYSQL_PORT", 3306)
	if err != nil {
		return cfg, err
	}
	if cfg.Port > 65535 {
		return cfg, errors.New("ALURJET_MYSQL_PORT must be <= 65535")
	}

	cfg.Database = envOrDefault(lookup, "ALURJET_MYSQL_DATABASE", "alurjet")
	if strings.TrimSpace(cfg.Database) == "" {
		return cfg, errors.New("ALURJET_MYSQL_DATABASE must not be empty")
	}

	cfg.User = envOrDefault(lookup, "ALURJET_MYSQL_USER", "alurjet")
	if strings.TrimSpace(cfg.User) == "" {
		return cfg, errors.New("ALURJET_MYSQL_USER must not be empty")
	}

	cfg.Password, err = readSecret(lookup, readFile, "ALURJET_MYSQL_PASSWORD")
	if err != nil {
		return cfg, err
	}
	if cfg.Password == "" {
		return cfg, errors.New("ALURJET_MYSQL_PASSWORD must not be empty")
	}

	cfg.MaxOpenConns, err = parsePositiveInt(lookup, "ALURJET_MYSQL_MAX_OPEN_CONNS", 20)
	if err != nil {
		return cfg, err
	}

	return cfg, nil
}

func loadFrom(lookup lookupEnvFunc, readFile readFileFunc) (Config, error) {
	var cfg Config
	var err error

	cfg.HTTPAddr = envOrDefault(lookup, "ALURJET_HTTP_ADDR", ":8080")
	cfg.MetricsAddr = envOrDefault(lookup, "ALURJET_METRICS_ADDR", ":9090")

	cfg.MySQL, err = loadMySQLFrom(lookup, readFile)
	if err != nil {
		return cfg, err
	}

	cfg.AdminAPIKey, err = readSecret(lookup, readFile, "ALURJET_ADMIN_API_KEY")
	if err != nil {
		return cfg, err
	}
	if len(cfg.AdminAPIKey) < minSecretLen {
		return cfg, fmt.Errorf("ALURJET_ADMIN_API_KEY must be at least %d characters", minSecretLen)
	}

	tokensRaw, err := readSecret(lookup, readFile, "ALURJET_WEBHOOK_TOKENS_JSON")
	if err != nil {
		return cfg, err
	}
	if tokensRaw == "" {
		tokensRaw = "{}"
	}
	cfg.WebhookTokens, err = parseWebhookTokens(tokensRaw, cfg.AdminAPIKey)
	if err != nil {
		return cfg, err
	}

	originsRaw := envOrDefault(lookup, "ALURJET_ALLOWED_ORIGINS", "")
	cfg.AllowedOrigins, err = parseAllowedOrigins(originsRaw)
	if err != nil {
		return cfg, err
	}

	devOriginRaw := strings.TrimSpace(envOrDefault(lookup, "ALURJET_DEV_PRIVATE_ORIGIN", ""))
	if devOriginRaw != "" {
		norm, normErr := NormalizeOrigin(devOriginRaw)
		if normErr != nil {
			return cfg, fmt.Errorf("ALURJET_DEV_PRIVATE_ORIGIN invalid: %w", normErr)
		}
		if !containsString(cfg.AllowedOrigins, norm) {
			return cfg, errors.New("ALURJET_DEV_PRIVATE_ORIGIN must also be listed in ALURJET_ALLOWED_ORIGINS")
		}
		cfg.DevPrivateOrigin = norm
	}

	if cfg.WorkerPollInterval, err = parsePositiveDuration(lookup, "ALURJET_WORKER_POLL_INTERVAL", 2*time.Second); err != nil {
		return cfg, err
	}
	if cfg.WorkerAttemptTimeout, err = parsePositiveDuration(lookup, "ALURJET_WORKER_ATTEMPT_TIMEOUT", 15*time.Second); err != nil {
		return cfg, err
	}
	if cfg.WorkerLeaseDuration, err = parsePositiveDuration(lookup, "ALURJET_WORKER_LEASE_DURATION", 60*time.Second); err != nil {
		return cfg, err
	}
	if cfg.WorkerAttemptTimeout >= cfg.WorkerLeaseDuration {
		return cfg, errors.New("ALURJET_WORKER_ATTEMPT_TIMEOUT must be strictly less than ALURJET_WORKER_LEASE_DURATION")
	}

	if cfg.ShutdownTimeout, err = parsePositiveDuration(lookup, "ALURJET_SHUTDOWN_TIMEOUT", 25*time.Second); err != nil {
		return cfg, err
	}
	if cfg.ShutdownTimeout < cfg.WorkerAttemptTimeout+10*time.Second {
		return cfg, errors.New("ALURJET_SHUTDOWN_TIMEOUT must be at least ALURJET_WORKER_ATTEMPT_TIMEOUT + 10s")
	}

	if cfg.WorkerConcurrency, err = parsePositiveInt(lookup, "ALURJET_WORKER_CONCURRENCY", 4); err != nil {
		return cfg, err
	}
	if cfg.WorkerRecoveryInterval, err = parsePositiveDuration(lookup, "ALURJET_WORKER_RECOVERY_INTERVAL", 15*time.Second); err != nil {
		return cfg, err
	}
	if cfg.WorkerRecoveryBatch, err = parsePositiveInt(lookup, "ALURJET_WORKER_RECOVERY_BATCH", 50); err != nil {
		return cfg, err
	}
	if cfg.MaxPayloadBytes, err = parsePositiveInt64(lookup, "ALURJET_MAX_PAYLOAD_BYTES", 1048576); err != nil {
		return cfg, err
	}
	if cfg.MaxOutboundBytes, err = parsePositiveInt64(lookup, "ALURJET_MAX_OUTBOUND_BYTES", 1048576); err != nil {
		return cfg, err
	}
	if cfg.MaxResponseHeaderBytes, err = parsePositiveInt64(lookup, "ALURJET_MAX_RESPONSE_HEADER_BYTES", 65536); err != nil {
		return cfg, err
	}
	if cfg.MaxActivePerFlow, err = parsePositiveInt(lookup, "ALURJET_MAX_ACTIVE_PER_FLOW", 250); err != nil {
		return cfg, err
	}
	if cfg.MaxFlowYAMLBytes, err = parsePositiveInt64(lookup, "ALURJET_MAX_FLOW_YAML_BYTES", 65536); err != nil {
		return cfg, err
	}
	if cfg.RetentionDays, err = parseNonNegativeInt(lookup, "ALURJET_RETENTION_DAYS", 14); err != nil {
		return cfg, err
	}

	cfg.LogLevel, err = parseLogLevel(envOrDefault(lookup, "ALURJET_LOG_LEVEL", "info"))
	if err != nil {
		return cfg, err
	}

	return cfg, nil
}

// readSecret resolves either <name> or <name>_FILE, failing if both are set.
func readSecret(lookup lookupEnvFunc, readFile readFileFunc, name string) (string, error) {
	val, hasVal := lookup(name)
	filePath, hasFile := lookup(name + "_FILE")

	valSet := hasVal && strings.TrimSpace(val) != ""
	fileSet := hasFile && strings.TrimSpace(filePath) != ""

	if valSet && fileSet {
		return "", fmt.Errorf("cannot set both %s and %s_FILE", name, name)
	}
	if fileSet {
		b, err := readFile(strings.TrimSpace(filePath))
		if err != nil {
			return "", fmt.Errorf("failed to read %s_FILE: %w", name, err)
		}
		return strings.TrimSpace(string(b)), nil
	}
	return strings.TrimSpace(val), nil
}

// parseWebhookTokens validates a JSON object mapping slug -> unique token (>= 32 chars, != adminKey).
func parseWebhookTokens(raw, adminKey string) (map[string]string, error) {
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	tok, err := dec.Token()
	if err != nil {
		return nil, errors.New("ALURJET_WEBHOOK_TOKENS_JSON must be a valid JSON object")
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return nil, errors.New("ALURJET_WEBHOOK_TOKENS_JSON must be a JSON object")
	}

	result := make(map[string]string)
	seenTokens := make(map[string]string)

	for dec.More() {
		keyTok, kErr := dec.Token()
		if kErr != nil {
			return nil, errors.New("ALURJET_WEBHOOK_TOKENS_JSON has invalid key")
		}
		slug, ok := keyTok.(string)
		if !ok || strings.TrimSpace(slug) == "" {
			return nil, errors.New("ALURJET_WEBHOOK_TOKENS_JSON contains empty slug")
		}
		if _, dup := result[slug]; dup {
			return nil, fmt.Errorf("ALURJET_WEBHOOK_TOKENS_JSON contains duplicate slug %q", slug)
		}

		valTok, vErr := dec.Token()
		if vErr != nil {
			return nil, fmt.Errorf("ALURJET_WEBHOOK_TOKENS_JSON has invalid value for slug %q", slug)
		}
		token, ok := valTok.(string)
		if !ok {
			return nil, fmt.Errorf("ALURJET_WEBHOOK_TOKENS_JSON value for slug %q must be a string", slug)
		}
		if len(token) < minSecretLen {
			return nil, fmt.Errorf("ALURJET_WEBHOOK_TOKENS_JSON token for slug %q must be at least %d characters", slug, minSecretLen)
		}
		if token == adminKey {
			return nil, fmt.Errorf("ALURJET_WEBHOOK_TOKENS_JSON token for slug %q must differ from ALURJET_ADMIN_API_KEY", slug)
		}
		if prevSlug, dup := seenTokens[token]; dup {
			return nil, fmt.Errorf("ALURJET_WEBHOOK_TOKENS_JSON reuses the same token for slugs %q and %q", prevSlug, slug)
		}

		result[slug] = token
		seenTokens[token] = slug
	}

	if _, err := dec.Token(); err != nil {
		return nil, errors.New("ALURJET_WEBHOOK_TOKENS_JSON is malformed")
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errors.New("ALURJET_WEBHOOK_TOKENS_JSON contains trailing data")
	}
	return result, nil
}

// NormalizeOrigin validates and normalizes an HTTP(S) origin (lowercase scheme/host, explicit default port stripped).
func NormalizeOrigin(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("origin must not be empty")
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("invalid URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", errors.New("origin scheme must be http or https")
	}
	if u.User != nil {
		return "", errors.New("origin must not contain userinfo")
	}
	if u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("origin must not contain path, query, fragment, or trailing slash")
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "", errors.New("origin host must not be empty")
	}
	port := u.Port()
	if port != "" {
		p, pErr := strconv.Atoi(port)
		if pErr != nil || p < 1 || p > 65535 {
			return "", errors.New("origin port is invalid")
		}
		if (scheme == "http" && p == 80) || (scheme == "https" && p == 443) {
			port = ""
		}
	}
	if port != "" {
		return scheme + "://" + net.JoinHostPort(host, port), nil
	}
	if strings.Contains(host, ":") {
		return scheme + "://[" + host + "]", nil
	}
	return scheme + "://" + host, nil
}

func parseAllowedOrigins(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	origins := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, p := range parts {
		norm, err := NormalizeOrigin(p)
		if err != nil {
			return nil, fmt.Errorf("ALURJET_ALLOWED_ORIGINS entry %q invalid: %w", strings.TrimSpace(p), err)
		}
		if _, dup := seen[norm]; !dup {
			seen[norm] = struct{}{}
			origins = append(origins, norm)
		}
	}
	return origins, nil
}

func envOrDefault(lookup lookupEnvFunc, key, def string) string {
	if v, ok := lookup(key); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return def
}

func parsePositiveInt(lookup lookupEnvFunc, key string, def int) (int, error) {
	v, ok := lookup(key)
	if !ok || strings.TrimSpace(v) == "" {
		return def, nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer", key)
	}
	return n, nil
}

func parseNonNegativeInt(lookup lookupEnvFunc, key string, def int) (int, error) {
	v, ok := lookup(key)
	if !ok || strings.TrimSpace(v) == "" {
		return def, nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%s must be a non-negative integer", key)
	}
	return n, nil
}

func parsePositiveInt64(lookup lookupEnvFunc, key string, def int64) (int64, error) {
	v, ok := lookup(key)
	if !ok || strings.TrimSpace(v) == "" {
		return def, nil
	}
	n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer", key)
	}
	return n, nil
}

func parsePositiveDuration(lookup lookupEnvFunc, key string, def time.Duration) (time.Duration, error) {
	v, ok := lookup(key)
	if !ok || strings.TrimSpace(v) == "" {
		return def, nil
	}
	d, err := time.ParseDuration(strings.TrimSpace(v))
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%s must be a positive duration", key)
	}
	return d, nil
}

func parseLogLevel(raw string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info", "":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("ALURJET_LOG_LEVEL %q is not supported", raw)
	}
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}
