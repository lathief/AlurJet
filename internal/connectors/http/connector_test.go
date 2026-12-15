package httpconnector

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lathief/AlurJet/internal/domain"
	"github.com/lathief/AlurJet/internal/engine"
)

type stubResolver struct {
	mu      sync.Mutex
	calls   int
	results map[string][]net.IPAddr
	err     error
}

func (r *stubResolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	if r.err != nil {
		return nil, r.err
	}
	return r.results[host], nil
}

func (r *stubResolver) CallCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func TestValidateIP(t *testing.T) {
	tests := []struct {
		ip           string
		allowPrivate bool
		wantErr      bool
	}{
		{"93.184.216.34", false, false},
		{"2606:2800:220:1:248:1893:25c8:1946", false, false},
		{"10.0.0.5", false, true},
		{"10.0.0.5", true, false},
		{"172.16.0.2", false, true},
		{"172.16.0.2", true, false},
		{"192.168.1.10", false, true},
		{"192.168.1.10", true, false},
		{"fc00::1", false, true},
		{"fc00::1", true, false},
		// Always blocked even with allowPrivate=true:
		{"127.0.0.1", true, true},
		{"::1", true, true},
		{"169.254.169.254", true, true},
		{"100.64.0.1", true, true},
		{"0.0.0.0", true, true},
		{"224.0.0.1", true, true},
		{"255.255.255.255", true, true},
		{"fe80::1", true, true},
		{"ff02::1", true, true},
		// IPv4-mapped IPv6 normalized before check:
		{"::ffff:127.0.0.1", true, true},
		{"::ffff:169.254.169.254", true, true},
		{"::ffff:10.0.0.1", false, true},
		{"::ffff:10.0.0.1", true, false},
	}

	for _, tc := range tests {
		ip := net.ParseIP(tc.ip)
		err := ValidateIP(ip, tc.allowPrivate)
		if tc.wantErr && err == nil {
			t.Errorf("ValidateIP(%s, allowPrivate=%v) = nil, want error", tc.ip, tc.allowPrivate)
		}
		if !tc.wantErr && err != nil {
			t.Errorf("ValidateIP(%s, allowPrivate=%v) = %v, want nil", tc.ip, tc.allowPrivate, err)
		}
	}
}

func TestConnector_PreDispatchChecksSkipDNSAndDial(t *testing.T) {
	t.Run("outbound payload exceeding limit fails permanently without DNS or dial", func(t *testing.T) {
		res := &stubResolver{}
		dialed := 0
		conn := New(Options{
			AllowedOrigins:   []string{"https://partner.example.com"},
			MaxOutboundBytes: 10,
			Resolver:         res,
			BaseDialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				dialed++
				return nil, net.ErrClosed
			},
		})

		out := conn.Dispatch(context.Background(), DispatchRequest{
			HTTP:           engine.CompiledHTTP{URL: "https://partner.example.com/orders", Origin: "https://partner.example.com"},
			Body:           []byte(`{"12345":1}`), // 11 bytes > 10
			IdempotencyKey: "key-1",
		})
		if out.Outcome != OutcomePermanent || out.ErrorCode != domain.CodeOutboundPayloadTooLarge || out.HTTPStatus != nil {
			t.Fatalf("unexpected result: %+v", out)
		}
		if res.CallCount() != 0 || dialed != 0 {
			t.Fatalf("expected 0 DNS and 0 dial calls, got dns=%d dial=%d", res.CallCount(), dialed)
		}
	})

	t.Run("disallowed origin fails permanently without DNS or dial", func(t *testing.T) {
		res := &stubResolver{}
		conn := New(Options{
			AllowedOrigins: []string{"https://allowed.example.com"},
			Resolver:       res,
		})
		out := conn.Dispatch(context.Background(), DispatchRequest{
			HTTP:           engine.CompiledHTTP{URL: "https://evil.example.com/orders"},
			Body:           []byte(`{}`),
			IdempotencyKey: "key-1",
		})
		if out.Outcome != OutcomePermanent || out.ErrorCode != domain.CodeOriginNotAllowed {
			t.Fatalf("expected ORIGIN_NOT_ALLOWED, got %+v", out)
		}
		if res.CallCount() != 0 {
			t.Fatalf("expected 0 DNS calls, got %d", res.CallCount())
		}
	})

	t.Run("HTTP rejected on non-dev origin", func(t *testing.T) {
		res := &stubResolver{}
		conn := New(Options{
			AllowedOrigins: []string{"http://plain.example.com"},
			Resolver:       res,
		})
		out := conn.Dispatch(context.Background(), DispatchRequest{
			HTTP: engine.CompiledHTTP{URL: "http://plain.example.com/orders"},
			Body: []byte(`{}`),
		})
		if out.Outcome != OutcomePermanent || out.ErrorCode != domain.CodeOriginNotAllowed {
			t.Fatalf("expected ORIGIN_NOT_ALLOWED for non-dev HTTP, got %+v", out)
		}
	})

	t.Run("missing header env var fails with HEADER_RESOLVE_FAILED without leaking secret", func(t *testing.T) {
		res := &stubResolver{}
		conn := New(Options{
			AllowedOrigins: []string{"https://partner.example.com"},
			Resolver:       res,
			LookupEnv:      func(string) (string, bool, error) { return "", false, nil },
		})
		out := conn.Dispatch(context.Background(), DispatchRequest{
			HTTP: engine.CompiledHTTP{
				URL:             "https://partner.example.com/orders",
				HeaderTemplates: map[string]string{"Authorization": "Bearer ${ALURJET_FLOW_SECRET}"},
			},
			Body: []byte(`{}`),
		})
		if out.Outcome != OutcomePermanent || out.ErrorCode != domain.CodeHeaderResolveFailed {
			t.Fatalf("expected HEADER_RESOLVE_FAILED, got %+v", out)
		}
		if res.CallCount() != 0 {
			t.Fatalf("expected 0 DNS calls, got %d", res.CallCount())
		}
	})
}

func TestConnector_SSRFMixedDNSExactIPAndHeaders(t *testing.T) {
	var (
		gotHost       string
		gotAuth       string
		gotIdempKey   string
		gotContentTyp string
		gotBody       string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHost = r.Host
		gotAuth = r.Header.Get("Authorization")
		gotIdempKey = r.Header.Get("Idempotency-Key")
		gotContentTyp = r.Header.Get("Content-Type")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	srvURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse srv url: %v", err)
	}
	targetHost := "mock-api.internal"
	targetPort := srvURL.Port()
	origin := "http://" + targetHost + ":" + targetPort

	// Mixed DNS answer: forbidden loopback first, then allowed private IP (via DevPrivateOrigin).
	resolver := &stubResolver{
		results: map[string][]net.IPAddr{
			targetHost: {
				{IP: net.ParseIP("127.0.0.1")},
				{IP: net.ParseIP("169.254.169.254")},
				{IP: net.ParseIP("172.20.0.5")},
			},
		},
	}

	var dialedAddrs []string
	var dialMu sync.Mutex
	baseDial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialMu.Lock()
		dialedAddrs = append(dialedAddrs, addr)
		dialMu.Unlock()
		// Route validated connection to the local httptest.Server for end-to-end HTTP assertion.
		var d net.Dialer
		return d.DialContext(ctx, network, srvURL.Host)
	}

	const secretVal = "secret-token-never-logged-123456"
	body := []byte(`{"orderNumber":"ORD-1","amount":9007199254740993}`)

	conn := New(Options{
		AllowedOrigins:   []string{origin},
		DevPrivateOrigin: origin,
		MaxOutboundBytes: int64(len(body)), // Exact boundary must be accepted!
		Resolver:         resolver,
		BaseDialContext:  baseDial,
		LookupEnv: func(name string) (string, bool, error) {
			if name == "ALURJET_FLOW_TARGET_TOKEN" {
				return secretVal, true, nil
			}
			return "", false, nil
		},
	})

	out := conn.Dispatch(context.Background(), DispatchRequest{
		HTTP: engine.CompiledHTTP{
			URL:             origin + "/orders",
			Origin:          origin,
			HeaderTemplates: map[string]string{"Authorization": "Bearer ${ALURJET_FLOW_TARGET_TOKEN}"},
		},
		Body:           body,
		IdempotencyKey: "exec-uuid-123",
	})

	if out.Outcome != OutcomeSucceeded || out.HTTPStatus == nil || *out.HTTPStatus != 200 {
		t.Fatalf("expected 200 succeeded, got %+v", out)
	}
	if len(dialedAddrs) != 1 || dialedAddrs[0] != "172.20.0.5:"+targetPort {
		t.Fatalf("expected only validated IP 172.20.0.5:%s to be dialed, got %v", targetPort, dialedAddrs)
	}
	if gotHost != targetHost+":"+targetPort {
		t.Fatalf("expected original Host header %q, got %q", targetHost+":"+targetPort, gotHost)
	}
	if gotAuth != "Bearer "+secretVal || gotIdempKey != "exec-uuid-123" || gotContentTyp != "application/json" {
		t.Fatalf("unexpected headers: auth=%q key=%q ct=%q", gotAuth, gotIdempKey, gotContentTyp)
	}
	if gotBody != string(body) {
		t.Fatalf("body mismatch: got %q want %q", gotBody, string(body))
	}

	// All-forbidden DNS answer must never dial and must return IP_NOT_ALLOWED.
	forbiddenResolver := &stubResolver{
		results: map[string][]net.IPAddr{
			targetHost: {
				{IP: net.ParseIP("127.0.0.1")},
				{IP: net.ParseIP("169.254.169.254")},
			},
		},
	}
	dialedAddrs = nil
	conn2 := New(Options{
		AllowedOrigins:   []string{origin},
		DevPrivateOrigin: origin,
		Resolver:         forbiddenResolver,
		BaseDialContext:  baseDial,
	})
	out2 := conn2.Dispatch(context.Background(), DispatchRequest{
		HTTP: engine.CompiledHTTP{URL: origin + "/orders", Origin: origin},
		Body: []byte(`{}`),
	})
	if out2.Outcome != OutcomePermanent || out2.ErrorCode != domain.CodeIPNotAllowed {
		t.Fatalf("expected permanent IP_NOT_ALLOWED, got %+v", out2)
	}
	if len(dialedAddrs) != 0 {
		t.Fatalf("forbidden IPs must never be dialed, got %v", dialedAddrs)
	}
}

func TestConnector_RedirectStatusHeadersRetryAfterAndTLS(t *testing.T) {
	mux := http.NewServeMux()
	redirectTargetHit := false
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/final", http.StatusFound)
	})
	mux.HandleFunc("/final", func(w http.ResponseWriter, r *http.Request) {
		redirectTargetHit = true
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/bad-request", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	})
	mux.HandleFunc("/rate-limit", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", r.URL.Query().Get("ra"))
		w.WriteHeader(http.StatusTooManyRequests)
	})
	mux.HandleFunc("/unavailable", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", r.URL.Query().Get("ra"))
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	mux.HandleFunc("/big-headers", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Big", strings.Repeat("a", 8192))
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/slow-body", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		// Never finishes streaming quickly — connector must close body without reading.
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()
	srvURL, _ := url.Parse(srv.URL)
	targetHost := "target.internal"
	origin := "http://" + targetHost + ":" + srvURL.Port()

	fixedNow := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	conn := New(Options{
		AllowedOrigins:         []string{origin},
		DevPrivateOrigin:       origin,
		MaxResponseHeaderBytes: 1024,
		Now:                    func() time.Time { return fixedNow },
		Resolver: &stubResolver{
			results: map[string][]net.IPAddr{targetHost: {{IP: net.ParseIP("10.0.0.8")}}},
		},
		BaseDialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, srvURL.Host)
		},
	})

	t.Run("redirect rejected without following", func(t *testing.T) {
		out := conn.Dispatch(context.Background(), DispatchRequest{
			HTTP: engine.CompiledHTTP{URL: origin + "/redirect"},
			Body: []byte(`{}`),
		})
		if out.Outcome != OutcomePermanent || out.ErrorCode != domain.CodeRedirectRejected {
			t.Fatalf("expected REDIRECT_REJECTED, got %+v", out)
		}
		if redirectTargetHit {
			t.Fatalf("redirect target must never be contacted")
		}
	})

	t.Run("400 rejected permanently", func(t *testing.T) {
		out := conn.Dispatch(context.Background(), DispatchRequest{
			HTTP: engine.CompiledHTTP{URL: origin + "/bad-request"},
			Body: []byte(`{}`),
		})
		if out.Outcome != OutcomePermanent || out.ErrorCode != domain.CodeTargetStatusRejected || out.HTTPStatus == nil || *out.HTTPStatus != 400 {
			t.Fatalf("expected permanent 400, got %+v", out)
		}
	})

	t.Run("Retry-After honored and capped at 60s, invalid ignored", func(t *testing.T) {
		// 5 seconds
		out := conn.Dispatch(context.Background(), DispatchRequest{
			HTTP: engine.CompiledHTTP{URL: origin + "/rate-limit?ra=5"},
			Body: []byte(`{}`),
		})
		if out.Outcome != OutcomeRetryable || out.RetryAfter == nil || *out.RetryAfter != 5*time.Second {
			t.Fatalf("expected RetryAfter=5s, got %+v", out)
		}
		// 99999 seconds -> capped at 60s
		outCap := conn.Dispatch(context.Background(), DispatchRequest{
			HTTP: engine.CompiledHTTP{URL: origin + "/unavailable?ra=99999"},
			Body: []byte(`{}`),
		})
		if outCap.Outcome != OutcomeRetryable || outCap.RetryAfter == nil || *outCap.RetryAfter != 60*time.Second {
			t.Fatalf("expected RetryAfter=60s cap, got %+v", outCap)
		}
		// HTTP-date +25s
		httpDate := fixedNow.Add(25 * time.Second).Format(http.TimeFormat)
		outDate := conn.Dispatch(context.Background(), DispatchRequest{
			HTTP: engine.CompiledHTTP{URL: origin + "/unavailable?ra=" + url.QueryEscape(httpDate)},
			Body: []byte(`{}`),
		})
		if outDate.Outcome != OutcomeRetryable || outDate.RetryAfter == nil || *outDate.RetryAfter != 25*time.Second {
			t.Fatalf("expected RetryAfter=25s from HTTP-date, got %+v", outDate)
		}
		// Invalid / negative -> nil
		outBad := conn.Dispatch(context.Background(), DispatchRequest{
			HTTP: engine.CompiledHTTP{URL: origin + "/rate-limit?ra=-10"},
			Body: []byte(`{}`),
		})
		if outBad.Outcome != OutcomeRetryable || outBad.RetryAfter != nil {
			t.Fatalf("expected nil RetryAfter on negative value, got %+v", outBad)
		}
	})

	t.Run("oversized response headers classified as retryable TRANSPORT_ERROR", func(t *testing.T) {
		out := conn.Dispatch(context.Background(), DispatchRequest{
			HTTP: engine.CompiledHTTP{URL: origin + "/big-headers"},
			Body: []byte(`{}`),
		})
		if out.Outcome != OutcomeRetryable || out.ErrorCode != domain.CodeTransportError || out.HTTPStatus != nil {
			t.Fatalf("expected retryable TRANSPORT_ERROR, got %+v", out)
		}
	})

	t.Run("200 succeeds promptly even with slow response body", func(t *testing.T) {
		start := time.Now()
		out := conn.Dispatch(context.Background(), DispatchRequest{
			HTTP: engine.CompiledHTTP{URL: origin + "/slow-body"},
			Body: []byte(`{}`),
		})
		if out.Outcome != OutcomeSucceeded || out.HTTPStatus == nil || *out.HTTPStatus != 200 {
			t.Fatalf("expected 200 succeeded, got %+v", out)
		}
		if time.Since(start) > time.Second {
			t.Fatalf("connector waited too long on response body: %v", time.Since(start))
		}
	})

	t.Run("TLS untrusted certificate returns permanent TLS_ERROR", func(t *testing.T) {
		tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer tlsSrv.Close()
		tlsURL, _ := url.Parse(tlsSrv.URL)
		tlsHost := "selfsigned.example.com"
		tlsOrigin := "https://" + tlsHost + ":" + tlsURL.Port()

		tlsConn := New(Options{
			AllowedOrigins: []string{tlsOrigin},
			Resolver: &stubResolver{
				results: map[string][]net.IPAddr{tlsHost: {{IP: net.ParseIP("93.184.216.34")}}},
			},
			BaseDialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, network, tlsURL.Host)
			},
		})
		out := tlsConn.Dispatch(context.Background(), DispatchRequest{
			HTTP: engine.CompiledHTTP{URL: tlsOrigin + "/orders"},
			Body: []byte(`{}`),
		})
		if out.Outcome != OutcomePermanent || out.ErrorCode != domain.CodeTLSError {
			t.Fatalf("expected permanent TLS_ERROR, got %+v", out)
		}
	})
}
