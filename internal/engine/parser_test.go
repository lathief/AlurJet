package engine

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lathief/AlurJet/internal/domain"
)

func testCompileOpts(env map[string]string) CompileOptions {
	return CompileOptions{
		AllowedOrigins:    []string{"http://mock-api:8081", "https://api.example.com"},
		DevPrivateOrigin:  "http://mock-api:8081",
		MaxFlowYAMLBytes:  65536,
		MaxAttemptTimeout: 15 * time.Second,
		LookupEnv: func(name string) (string, bool, error) {
			v, ok := env[name]
			return v, ok, nil
		},
	}
}

func TestCompile_ExampleFixtures(t *testing.T) {
	env := map[string]string{
		"ALURJET_FLOW_TARGET_URL":   "http://mock-api:8081",
		"ALURJET_FLOW_TARGET_TOKEN": "super-secret-target-token-do-not-persist",
	}

	t.Run("order-to-api.yaml compiles cleanly", func(t *testing.T) {
		raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "examples", "order-to-api.yaml"))
		if err != nil {
			t.Fatalf("read fixture: %v", err)
		}
		compiled, compiledJSON, err := Compile(raw, testCompileOpts(env))
		if err != nil {
			t.Fatalf("Compile failed: %v", err)
		}
		if compiled.Slug != "order-to-api" {
			t.Fatalf("expected slug order-to-api, got %q", compiled.Slug)
		}
		if compiled.HTTP.URL != "http://mock-api:8081/orders" {
			t.Fatalf("expected resolved URL, got %q", compiled.HTTP.URL)
		}
		if compiled.Validate == nil || compiled.Transform == nil {
			t.Fatalf("expected validate and transform steps to be compiled")
		}
		if compiledJSON == "" {
			t.Fatalf("expected non-empty compiled JSON")
		}
	})

	t.Run("order-to-api-auth.yaml compiles and keeps header templates without secret value", func(t *testing.T) {
		raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "examples", "order-to-api-auth.yaml"))
		if err != nil {
			t.Fatalf("read fixture: %v", err)
		}
		compiled, compiledJSON, err := Compile(raw, testCompileOpts(env))
		if err != nil {
			t.Fatalf("Compile failed: %v", err)
		}
		gotTmpl := compiled.HTTP.HeaderTemplates["Authorization"]
		if gotTmpl != "Bearer ${ALURJET_FLOW_TARGET_TOKEN}" {
			t.Fatalf("expected raw template, got %q", gotTmpl)
		}
		if strings.Contains(compiledJSON, "super-secret-target-token-do-not-persist") {
			t.Fatalf("compiled JSON leaked header secret value (violates ADR-003)")
		}
	})
}

func TestCompile_ValidationCases(t *testing.T) {
	baseEnv := map[string]string{
		"ALURJET_FLOW_TARGET_URL":   "https://api.example.com",
		"ALURJET_FLOW_TARGET_TOKEN": "target-secret-token",
		"ALURJET_FLOW_BAD_CRLF":     "bad\r\nvalue",
	}

	build65Fields := func() string {
		var b strings.Builder
		b.WriteString("apiVersion: alurjet/v1\nkind: Flow\nmetadata:\n  name: Big\n  slug: big-flow\nspec:\n  trigger:\n    type: webhook\n  steps:\n    - id: tr\n      type: transform\n      fields:\n")
		for i := 1; i <= 65; i++ {
			fmt.Fprintf(&b, "        f%d: \"$.a\"\n", i)
		}
		b.WriteString("    - id: fwd\n      type: http\n      method: POST\n      url: \"${ALURJET_FLOW_TARGET_URL}/orders\"\n")
		return b.String()
	}

	build11Headers := func() string {
		var b strings.Builder
		b.WriteString("apiVersion: alurjet/v1\nkind: Flow\nmetadata:\n  name: Hdr\n  slug: hdr-flow\nspec:\n  trigger:\n    type: webhook\n  steps:\n    - id: fwd\n      type: http\n      method: POST\n      url: \"${ALURJET_FLOW_TARGET_URL}/orders\"\n      headers:\n")
		for i := 1; i <= 11; i++ {
			fmt.Fprintf(&b, "        X-H-%d: \"val\"\n", i)
		}
		return b.String()
	}

	tests := []struct {
		name       string
		yaml       string
		wantStatus int
		wantCode   string
		wantPart   string
	}{
		{
			name:       "malformed YAML returns 400 INVALID_YAML",
			yaml:       "apiVersion: [unclosed",
			wantStatus: http.StatusBadRequest,
			wantCode:   domain.CodeInvalidYAML,
		},
		{
			name:       "unknown field rejected with 422",
			yaml:       "apiVersion: alurjet/v1\nkind: Flow\nextraField: nope\nmetadata:\n  name: A\n  slug: a\nspec:\n  trigger:\n    type: webhook\n  steps:\n    - id: h\n      type: http\n      method: POST\n      url: \"${ALURJET_FLOW_TARGET_URL}/o\"\n",
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   domain.CodeInvalidFlow,
			wantPart:   "extraField",
		},
		{
			name:       "YAML anchor and alias rejected",
			yaml:       "apiVersion: alurjet/v1\nkind: Flow\nmetadata:\n  name: &n A\n  slug: a\nspec:\n  trigger:\n    type: webhook\n  steps:\n    - id: *n\n      type: http\n      method: POST\n      url: \"${ALURJET_FLOW_TARGET_URL}/o\"\n",
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   domain.CodeInvalidFlow,
			wantPart:   "anchor",
		},
		{
			name:       "multi-document YAML rejected",
			yaml:       "apiVersion: alurjet/v1\nkind: Flow\nmetadata:\n  name: A\n  slug: a\nspec:\n  trigger:\n    type: webhook\n  steps:\n    - id: h\n      type: http\n      method: POST\n      url: \"${ALURJET_FLOW_TARGET_URL}/o\"\n---\napiVersion: alurjet/v1\n",
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   domain.CodeInvalidFlow,
			wantPart:   "multiple YAML documents",
		},
		{
			name:       "invalid slug rejected",
			yaml:       "apiVersion: alurjet/v1\nkind: Flow\nmetadata:\n  name: A\n  slug: Bad_Slug\nspec:\n  trigger:\n    type: webhook\n  steps:\n    - id: h\n      type: http\n      method: POST\n      url: \"${ALURJET_FLOW_TARGET_URL}/o\"\n",
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   domain.CodeInvalidFlow,
			wantPart:   "metadata.slug",
		},
		{
			name:       "two http steps rejected",
			yaml:       "apiVersion: alurjet/v1\nkind: Flow\nmetadata:\n  name: A\n  slug: a\nspec:\n  trigger:\n    type: webhook\n  steps:\n    - id: h1\n      type: http\n      method: POST\n      url: \"${ALURJET_FLOW_TARGET_URL}/1\"\n    - id: h2\n      type: http\n      method: POST\n      url: \"${ALURJET_FLOW_TARGET_URL}/2\"\n",
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   domain.CodeInvalidFlow,
			wantPart:   "spec.steps[0]",
		},
		{
			name:       "two transform steps rejected (ADR-009)",
			yaml:       "apiVersion: alurjet/v1\nkind: Flow\nmetadata:\n  name: A\n  slug: a\nspec:\n  trigger:\n    type: webhook\n  steps:\n    - id: t1\n      type: transform\n      fields:\n        a: \"$.a\"\n    - id: t2\n      type: transform\n      fields:\n        b: \"$.b\"\n    - id: h\n      type: http\n      method: POST\n      url: \"${ALURJET_FLOW_TARGET_URL}/o\"\n",
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   domain.CodeInvalidFlow,
			wantPart:   "at most one transform",
		},
		{
			name:       "transform before validate rejected (ADR-009 fixed order)",
			yaml:       "apiVersion: alurjet/v1\nkind: Flow\nmetadata:\n  name: A\n  slug: a\nspec:\n  trigger:\n    type: webhook\n  steps:\n    - id: t1\n      type: transform\n      fields:\n        a: \"$.a\"\n    - id: v1\n      type: validate\n      required: [a]\n    - id: h\n      type: http\n      method: POST\n      url: \"${ALURJET_FLOW_TARGET_URL}/o\"\n",
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   domain.CodeInvalidFlow,
			wantPart:   "validate step must come before",
		},
		{
			name:       "empty validate.required rejected",
			yaml:       "apiVersion: alurjet/v1\nkind: Flow\nmetadata:\n  name: A\n  slug: a\nspec:\n  trigger:\n    type: webhook\n  steps:\n    - id: v1\n      type: validate\n      required: []\n    - id: h\n      type: http\n      method: POST\n      url: \"${ALURJET_FLOW_TARGET_URL}/o\"\n",
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   domain.CodeInvalidFlow,
			wantPart:   "required",
		},
		{
			name:       "empty transform.fields rejected",
			yaml:       "apiVersion: alurjet/v1\nkind: Flow\nmetadata:\n  name: A\n  slug: a\nspec:\n  trigger:\n    type: webhook\n  steps:\n    - id: t1\n      type: transform\n      fields: {}\n    - id: h\n      type: http\n      method: POST\n      url: \"${ALURJET_FLOW_TARGET_URL}/o\"\n",
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   domain.CodeInvalidFlow,
			wantPart:   "fields",
		},
		{
			name:       "65 transform fields rejected",
			yaml:       build65Fields(),
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   domain.CodeInvalidFlow,
			wantPart:   "maximum of 64",
		},
		{
			name:       "unsupported placeholder prefix rejected",
			yaml:       "apiVersion: alurjet/v1\nkind: Flow\nmetadata:\n  name: A\n  slug: a\nspec:\n  trigger:\n    type: webhook\n  steps:\n    - id: h\n      type: http\n      method: POST\n      url: \"${OTHER_ENV_VAR}/o\"\n",
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   domain.CodeInvalidFlow,
			wantPart:   "ALURJET_FLOW_",
		},
		{
			name:       "forbidden header rejected",
			yaml:       "apiVersion: alurjet/v1\nkind: Flow\nmetadata:\n  name: A\n  slug: a\nspec:\n  trigger:\n    type: webhook\n  steps:\n    - id: h\n      type: http\n      method: POST\n      url: \"${ALURJET_FLOW_TARGET_URL}/o\"\n      headers:\n        Idempotency-Key: \"abc\"\n",
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   domain.CodeInvalidFlow,
			wantPart:   "forbidden",
		},
		{
			name:       "more than 10 headers rejected",
			yaml:       build11Headers(),
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   domain.CodeInvalidFlow,
			wantPart:   "maximum of 10",
		},
		{
			name:       "CRLF in header env value rejected",
			yaml:       "apiVersion: alurjet/v1\nkind: Flow\nmetadata:\n  name: A\n  slug: a\nspec:\n  trigger:\n    type: webhook\n  steps:\n    - id: h\n      type: http\n      method: POST\n      url: \"${ALURJET_FLOW_TARGET_URL}/o\"\n      headers:\n        X-Custom: \"${ALURJET_FLOW_BAD_CRLF}\"\n",
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   domain.CodeInvalidFlow,
			wantPart:   "CR or LF",
		},
		{
			name:       "timeout exceeding ALURJET_WORKER_ATTEMPT_TIMEOUT rejected",
			yaml:       "apiVersion: alurjet/v1\nkind: Flow\nmetadata:\n  name: A\n  slug: a\nspec:\n  trigger:\n    type: webhook\n  steps:\n    - id: h\n      type: http\n      method: POST\n      url: \"${ALURJET_FLOW_TARGET_URL}/o\"\n      timeout: 20s\n",
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   domain.CodeInvalidFlow,
			wantPart:   "ALURJET_WORKER_ATTEMPT_TIMEOUT",
		},
		{
			name:       "origin not in allowlist rejected",
			yaml:       "apiVersion: alurjet/v1\nkind: Flow\nmetadata:\n  name: A\n  slug: a\nspec:\n  trigger:\n    type: webhook\n  steps:\n    - id: h\n      type: http\n      method: POST\n      url: \"https://evil.example.com/o\"\n",
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   domain.CodeInvalidFlow,
			wantPart:   "ALURJET_ALLOWED_ORIGINS",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := Compile([]byte(tc.yaml), testCompileOpts(baseEnv))
			if err == nil {
				t.Fatalf("expected error, got nil")
			}
			var appErr *domain.AppError
			if !errors.As(err, &appErr) {
				t.Fatalf("expected AppError, got %T: %v", err, err)
			}
			if appErr.HTTPStatus != tc.wantStatus {
				t.Fatalf("expected status %d, got %d (%s)", tc.wantStatus, appErr.HTTPStatus, appErr.Message)
			}
			if appErr.Code != tc.wantCode {
				t.Fatalf("expected code %q, got %q (%s)", tc.wantCode, appErr.Code, appErr.Message)
			}
			if tc.wantPart != "" && !strings.Contains(appErr.Message, tc.wantPart) {
				t.Fatalf("expected message containing %q, got %q", tc.wantPart, appErr.Message)
			}
		})
	}
}
