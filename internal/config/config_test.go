package config

import (
	"errors"
	"strings"
	"testing"
)

func validBaseEnv() map[string]string {
	return map[string]string{
		"ALURJET_MYSQL_PASSWORD":      "local-db-password",
		"ALURJET_ADMIN_API_KEY":       "admin-secret-key-at-least-32-chars-0001",
		"ALURJET_WEBHOOK_TOKENS_JSON": `{"order-to-api":"webhook-token-at-least-32-chars-0001"}`,
		"ALURJET_ALLOWED_ORIGINS":     "https://api.example.com:443, http://mock-api:8081",
		"ALURJET_DEV_PRIVATE_ORIGIN":  "http://mock-api:8081",
	}
}

func mapLookup(m map[string]string) lookupEnvFunc {
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

func TestLoad(t *testing.T) {
	t.Run("valid configuration with defaults and origin normalization", func(t *testing.T) {
		env := validBaseEnv()
		cfg, err := loadFrom(mapLookup(env), func(string) ([]byte, error) { return nil, errors.New("unexpected read") })
		if err != nil {
			t.Fatalf("expected nil error, got %v", err)
		}
		if cfg.MetricsAddr != ":9090" {
			t.Errorf("expected default MetricsAddr :9090, got %s", cfg.MetricsAddr)
		}
		if cfg.RetentionDays != 14 {
			t.Errorf("expected default RetentionDays 14, got %d", cfg.RetentionDays)
		}
		if len(cfg.AllowedOrigins) != 2 || cfg.AllowedOrigins[0] != "https://api.example.com" || cfg.AllowedOrigins[1] != "http://mock-api:8081" {
			t.Errorf("unexpected normalized origins: %v", cfg.AllowedOrigins)
		}
	})

	t.Run("supports *_FILE secret loading", func(t *testing.T) {
		env := validBaseEnv()
		delete(env, "ALURJET_ADMIN_API_KEY")
		env["ALURJET_ADMIN_API_KEY_FILE"] = "/run/secrets/admin_key"

		cfg, err := loadFrom(mapLookup(env), func(path string) ([]byte, error) {
			if path == "/run/secrets/admin_key" {
				return []byte("admin-file-secret-key-at-least-32-chars\n"), nil
			}
			return nil, errors.New("not found")
		})
		if err != nil {
			t.Fatalf("expected nil error, got %v", err)
		}
		if cfg.AdminAPIKey != "admin-file-secret-key-at-least-32-chars" {
			t.Fatalf("unexpected AdminAPIKey length %d", len(cfg.AdminAPIKey))
		}
	})

	tests := []struct {
		name         string
		mutate       func(map[string]string)
		wantErrPart  string
		secretToHide string
	}{
		{
			name: "short admin key rejected without leaking secret",
			mutate: func(e map[string]string) {
				e["ALURJET_ADMIN_API_KEY"] = "too-short-secret"
			},
			wantErrPart:  "at least 32",
			secretToHide: "too-short-secret",
		},
		{
			name: "both VAR and VAR_FILE rejected",
			mutate: func(e map[string]string) {
				e["ALURJET_ADMIN_API_KEY_FILE"] = "/run/secrets/admin"
			},
			wantErrPart: "cannot set both ALURJET_ADMIN_API_KEY",
		},
		{
			name: "admin key reused as webhook token rejected",
			mutate: func(e map[string]string) {
				e["ALURJET_WEBHOOK_TOKENS_JSON"] = `{"order-to-api":"admin-secret-key-at-least-32-chars-0001"}`
			},
			wantErrPart:  "must differ from ALURJET_ADMIN_API_KEY",
			secretToHide: "admin-secret-key-at-least-32-chars-0001",
		},
		{
			name: "duplicate webhook token across slugs rejected",
			mutate: func(e map[string]string) {
				e["ALURJET_WEBHOOK_TOKENS_JSON"] = `{"a":"shared-webhook-token-at-least-32-chars","b":"shared-webhook-token-at-least-32-chars"}`
			},
			wantErrPart:  "reuses the same token",
			secretToHide: "shared-webhook-token-at-least-32-chars",
		},
		{
			name: "duplicate slug key in JSON rejected",
			mutate: func(e map[string]string) {
				e["ALURJET_WEBHOOK_TOKENS_JSON"] = `{"a":"first-webhook-token-at-least-32-chars0","a":"second-webhook-token-at-least-32-char0"}`
			},
			wantErrPart: "duplicate slug",
		},
		{
			name: "attempt timeout >= lease rejected",
			mutate: func(e map[string]string) {
				e["ALURJET_WORKER_ATTEMPT_TIMEOUT"] = "60s"
				e["ALURJET_WORKER_LEASE_DURATION"] = "60s"
			},
			wantErrPart: "strictly less than ALURJET_WORKER_LEASE_DURATION",
		},
		{
			name: "shutdown timeout without 10s margin rejected",
			mutate: func(e map[string]string) {
				e["ALURJET_WORKER_ATTEMPT_TIMEOUT"] = "15s"
				e["ALURJET_SHUTDOWN_TIMEOUT"] = "20s"
			},
			wantErrPart: "ALURJET_WORKER_ATTEMPT_TIMEOUT + 10s",
		},
		{
			name: "dev private origin missing from allowlist rejected",
			mutate: func(e map[string]string) {
				e["ALURJET_DEV_PRIVATE_ORIGIN"] = "http://other-private:8081"
			},
			wantErrPart: "must also be listed in ALURJET_ALLOWED_ORIGINS",
		},
		{
			name: "origin with trailing slash rejected",
			mutate: func(e map[string]string) {
				e["ALURJET_ALLOWED_ORIGINS"] = "https://api.example.com/"
			},
			wantErrPart: "trailing slash",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := validBaseEnv()
			tc.mutate(env)
			_, err := loadFrom(mapLookup(env), func(string) ([]byte, error) { return nil, errors.New("no file") })
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErrPart)
			}
			if !strings.Contains(err.Error(), tc.wantErrPart) {
				t.Fatalf("expected error containing %q, got %q", tc.wantErrPart, err.Error())
			}
			if tc.secretToHide != "" && strings.Contains(err.Error(), tc.secretToHide) {
				t.Fatalf("error leaked secret value: %q", err.Error())
			}
		})
	}
}
