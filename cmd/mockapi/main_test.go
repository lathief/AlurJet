package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMockReceiver_Modes(t *testing.T) {
	t.Run("success mode returns 200 and records payload", func(t *testing.T) {
		rec := newMockReceiver("success")
		h := rec.handler()

		req := httptest.NewRequest(http.MethodPost, "/orders", bytes.NewBufferString(`{"orderNumber":"ORD-1","amount":9007199254740993}`))
		req.Header.Set("Idempotency-Key", "key-1")
		req.Header.Set("Authorization", "Bearer secret-value")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", w.Code)
		}

		getReq := httptest.NewRequest(http.MethodGet, "/_received", nil)
		getW := httptest.NewRecorder()
		h.ServeHTTP(getW, getReq)

		if getW.Code != http.StatusOK {
			t.Fatalf("expected 200 on /_received, got %d", getW.Code)
		}
		if bytes.Contains(getW.Body.Bytes(), []byte("secret-value")) {
			t.Fatalf("/_received leaked Authorization token")
		}

		var out struct {
			Data []receivedRequest `json:"data"`
		}
		if err := json.Unmarshal(getW.Body.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal /_received: %v", err)
		}
		if len(out.Data) != 1 || out.Data[0].IdempotencyKey != "key-1" || !out.Data[0].AuthorizationPresent {
			t.Fatalf("unexpected recorded request: %+v", out.Data)
		}
		if !bytes.Contains(out.Data[0].Body, []byte("9007199254740993")) {
			t.Fatalf("expected preserved integer token, got %s", string(out.Data[0].Body))
		}
	})

	t.Run("fail_once returns 500 first then 200 per key", func(t *testing.T) {
		rec := newMockReceiver("fail_once")
		h := rec.handler()

		doPost := func(key string) int {
			req := httptest.NewRequest(http.MethodPost, "/orders", bytes.NewBufferString(`{"ok":true}`))
			req.Header.Set("Idempotency-Key", key)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			return w.Code
		}

		if got := doPost("k1"); got != http.StatusInternalServerError {
			t.Fatalf("first k1 expected 500, got %d", got)
		}
		if got := doPost("k1"); got != http.StatusOK {
			t.Fatalf("second k1 expected 200, got %d", got)
		}
		if got := doPost("k2"); got != http.StatusInternalServerError {
			t.Fatalf("first k2 expected 500, got %d", got)
		}
	})

	t.Run("always_fail always returns 500", func(t *testing.T) {
		rec := newMockReceiver("always_fail")
		h := rec.handler()

		for i := 0; i < 2; i++ {
			req := httptest.NewRequest(http.MethodPost, "/orders", bytes.NewBufferString(`{}`))
			req.Header.Set("Idempotency-Key", "k1")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != http.StatusInternalServerError {
				t.Fatalf("attempt %d expected 500, got %d", i+1, w.Code)
			}
		}
	})
}
