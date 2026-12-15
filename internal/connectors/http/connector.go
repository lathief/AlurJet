package httpconnector

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/lathief/AlurJet/internal/config"
	"github.com/lathief/AlurJet/internal/domain"
	"github.com/lathief/AlurJet/internal/engine"
)

const (
	maxRetryAfterDelay       = 60 * time.Second
	maxLastErrorLen          = 255
	defaultDialTimeout       = 5 * time.Second
	defaultDialKeepAlive     = 30 * time.Second
	defaultTLSHandshakeLimit = 5 * time.Second
)

var (
	errRedirectRejected = errors.New("outbound HTTP redirect is not allowed")
	placeholderRegex    = regexp.MustCompile(`\$\{([^}]+)\}`)
	flowEnvNameRegex    = regexp.MustCompile(`^ALURJET_FLOW_[A-Z0-9_]+$`)
)

// Outcome classifies an outbound dispatch attempt.
type Outcome string

const (
	OutcomeSucceeded Outcome = "succeeded"
	OutcomeRetryable Outcome = "retryable"
	OutcomePermanent Outcome = "permanent"
)

// IPResolver resolves hostnames to IP addresses (injectable for controlled SSRF tests).
type IPResolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

// DialFunc opens a network connection to an explicit IP:port address.
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// Options configures the hardened outbound HTTP connector.
type Options struct {
	AllowedOrigins         []string
	DevPrivateOrigin       string
	MaxOutboundBytes       int64
	MaxResponseHeaderBytes int64
	LookupEnv              engine.EnvLookup
	Resolver               IPResolver
	BaseDialContext        DialFunc // Optional override for controlled unit tests
	TLSConfig              *tls.Config
	Now                    func() time.Time
}

// DispatchRequest holds all inputs for a single outbound HTTP POST dispatch.
type DispatchRequest struct {
	HTTP           engine.CompiledHTTP
	Body           []byte
	IdempotencyKey string
}

// DispatchResult captures the classified outcome without ever exposing secrets or response bodies.
type DispatchResult struct {
	Outcome    Outcome
	HTTPStatus *uint16
	ErrorCode  string
	LastError  string
	RetryAfter *time.Duration
}

// Connector sends outbound HTTP POST requests with SSRF, size, redirect, proxy, and header hardening.
type Connector struct {
	opts Options
}

// New constructs an outbound HTTP Connector.
func New(opts Options) *Connector {
	if opts.MaxOutboundBytes <= 0 {
		opts.MaxOutboundBytes = 1048576
	}
	if opts.MaxResponseHeaderBytes <= 0 {
		opts.MaxResponseHeaderBytes = 65536
	}
	if opts.LookupEnv == nil {
		opts.LookupEnv = config.LookupFlowVar
	}
	if opts.Resolver == nil {
		opts.Resolver = net.DefaultResolver
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Connector{opts: opts}
}

// Dispatch validates outbound size, active origin policy, and header templates before any DNS/dial,
// then performs a hardened HTTP POST closing the response body without reading it.
func (c *Connector) Dispatch(ctx context.Context, req DispatchRequest) DispatchResult {
	// 1. Verify final outbound JSON size BEFORE DNS or network I/O (ADR-002).
	if int64(len(req.Body)) > c.opts.MaxOutboundBytes {
		return permanentFailure(
			domain.CodeOutboundPayloadTooLarge,
			fmt.Sprintf("outbound payload size %d exceeds limit %d", len(req.Body), c.opts.MaxOutboundBytes),
		)
	}

	// 2. Re-validate target URL and origin against ACTIVE runtime policy (covers retries & replays).
	origin, parsedURL, err := c.validateTargetURL(req.HTTP.URL)
	if err != nil {
		return permanentFailure(domain.CodeOriginNotAllowed, err.Error())
	}
	allowPrivate := c.opts.DevPrivateOrigin != "" && origin == c.opts.DevPrivateOrigin

	// 3. Resolve header templates at dispatch from environment (ADR-003). Never persist/log values.
	resolvedHeaders, err := c.resolveHeaders(req.HTTP.HeaderTemplates)
	if err != nil {
		return permanentFailure(domain.CodeHeaderResolveFailed, err.Error())
	}

	// 4. Build hardened HTTP request & transport (no redirects, no env proxy, bounded response headers).
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, parsedURL.String(), bytes.NewReader(req.Body))
	if err != nil {
		return permanentFailure(domain.CodeTransportError, "failed to construct outbound request")
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Idempotency-Key", req.IdempotencyKey)
	for k, v := range resolvedHeaders {
		httpReq.Header.Set(k, v)
	}

	transport := &http.Transport{
		Proxy:                  nil, // Explicitly disable HTTP_PROXY/HTTPS_PROXY environment proxies.
		DialContext:            c.safeDialContext(allowPrivate),
		MaxResponseHeaderBytes: c.opts.MaxResponseHeaderBytes,
		TLSHandshakeTimeout:    defaultTLSHandshakeLimit,
		DisableKeepAlives:      true, // Short-lived per-attempt transport avoids leaking idle pools.
		TLSClientConfig:        c.opts.TLSConfig,
	}
	defer transport.CloseIdleConnections()

	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return errRedirectRejected
		},
	}

	resp, err := client.Do(httpReq) // #nosec G107 -- target URL validated against ALURJET_ALLOWED_ORIGINS and Dialer.Control CIDR blocklist
	if err != nil {
		return c.classifyTransportError(err)
	}
	// Close response body immediately without reading on MVP (SYSTEM_DESIGN §5).
	_ = resp.Body.Close()

	return c.classifyHTTPResponse(resp.StatusCode, resp.Header.Get("Retry-After"))
}

func (c *Connector) validateTargetURL(rawURL string) (string, *url.URL, error) {
	u, err := url.Parse(rawURL)
	if err != nil || !u.IsAbs() {
		return "", nil, errors.New("target URL is not a valid absolute URL")
	}
	if u.User != nil {
		return "", nil, errors.New("target URL userinfo is not allowed")
	}
	if u.Fragment != "" {
		return "", nil, errors.New("target URL fragment is not allowed")
	}

	origin, err := config.NormalizeOrigin(u.Scheme + "://" + u.Host)
	if err != nil {
		return "", nil, errors.New("target origin is invalid")
	}

	allowed := false
	for _, ao := range c.opts.AllowedOrigins {
		if ao == origin {
			allowed = true
			break
		}
	}
	if !allowed {
		return "", nil, errors.New("target origin is not in ALURJET_ALLOWED_ORIGINS")
	}
	if strings.ToLower(u.Scheme) != "https" && (c.opts.DevPrivateOrigin == "" || origin != c.opts.DevPrivateOrigin) {
		return "", nil, errors.New("target URL must use HTTPS")
	}
	return origin, u, nil
}

func (c *Connector) resolveHeaders(templates map[string]string) (map[string]string, error) {
	if len(templates) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(templates))
	for name, tmpl := range templates {
		lower := strings.ToLower(name)
		if isForbiddenOutboundHeader(lower) {
			return nil, fmt.Errorf("header %q is forbidden", name)
		}
		if strings.ContainsAny(tmpl, "\r\n") {
			return nil, fmt.Errorf("header %q template contains CR or LF", name)
		}
		stripped := placeholderRegex.ReplaceAllString(tmpl, "")
		if strings.Contains(stripped, "${") {
			return nil, fmt.Errorf("header %q has malformed placeholder", name)
		}

		var resolveErr error
		resolved := placeholderRegex.ReplaceAllStringFunc(tmpl, func(match string) string {
			if resolveErr != nil {
				return ""
			}
			varName := placeholderRegex.FindStringSubmatch(match)[1]
			if !flowEnvNameRegex.MatchString(varName) {
				resolveErr = fmt.Errorf("header %q placeholder %q is not allowed", name, varName)
				return ""
			}
			val, ok, err := c.opts.LookupEnv(varName)
			if err != nil {
				resolveErr = fmt.Errorf("header %q failed to resolve %s", name, varName)
				return ""
			}
			if !ok || val == "" {
				resolveErr = fmt.Errorf("header %q variable %s is unset or empty", name, varName)
				return ""
			}
			if strings.ContainsAny(val, "\r\n") {
				resolveErr = fmt.Errorf("header %q variable %s contains CR or LF", name, varName)
				return ""
			}
			return val
		})
		if resolveErr != nil {
			return nil, resolveErr
		}
		out[name] = resolved
	}
	return out, nil
}

func isForbiddenOutboundHeader(lower string) bool {
	if strings.HasPrefix(lower, "proxy-") {
		return true
	}
	switch lower {
	case "host", "content-length", "content-type", "transfer-encoding", "connection", "idempotency-key":
		return true
	default:
		return false
	}
}

func (c *Connector) safeDialContext(allowPrivate bool) DialFunc {
	baseDial := c.opts.BaseDialContext
	if baseDial == nil {
		d := &net.Dialer{
			Timeout:   defaultDialTimeout,
			KeepAlive: defaultDialKeepAlive,
			Control:   DialControl(allowPrivate),
		}
		baseDial = d.DialContext
	}

	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}

		var candidateIPs []net.IP
		if literalIP := net.ParseIP(host); literalIP != nil {
			candidateIPs = []net.IP{literalIP}
		} else {
			resolved, lookupErr := c.opts.Resolver.LookupIPAddr(ctx, host)
			if lookupErr != nil {
				return nil, lookupErr
			}
			candidateIPs = make([]net.IP, 0, len(resolved))
			for _, ipAddr := range resolved {
				candidateIPs = append(candidateIPs, ipAddr.IP)
			}
		}

		if len(candidateIPs) == 0 {
			return nil, &net.DNSError{Err: "no addresses found", Name: host, IsNotFound: true}
		}

		// Filter candidates against CIDR policy so forbidden IPs are never dialed (ADR-006).
		allowedIPs := make([]net.IP, 0, len(candidateIPs))
		for _, ip := range candidateIPs {
			if ValidateIP(ip, allowPrivate) == nil {
				allowedIPs = append(allowedIPs, ip)
			}
		}
		if len(allowedIPs) == 0 {
			return nil, errIPNotAllowed
		}

		var lastErr error
		for _, ip := range allowedIPs {
			targetAddr := net.JoinHostPort(ip.String(), port)
			conn, dialErr := baseDial(ctx, network, targetAddr)
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		return nil, lastErr
	}
}

func (c *Connector) classifyHTTPResponse(statusCode int, retryAfterHeader string) DispatchResult {
	var statusPtr *uint16
	if statusCode >= 0 && statusCode <= 65535 {
		s := uint16(statusCode)
		statusPtr = &s
	}

	if statusCode >= 200 && statusCode < 300 {
		return DispatchResult{
			Outcome:    OutcomeSucceeded,
			HTTPStatus: statusPtr,
		}
	}

	if statusCode == http.StatusRequestTimeout || statusCode == http.StatusTooManyRequests || statusCode >= 500 {
		var retryAfter *time.Duration
		if statusCode == http.StatusTooManyRequests || statusCode == http.StatusServiceUnavailable {
			retryAfter = parseRetryAfter(retryAfterHeader, c.opts.Now())
		}
		return DispatchResult{
			Outcome:    OutcomeRetryable,
			HTTPStatus: statusPtr,
			ErrorCode:  domain.CodeTargetStatusRetryable,
			LastError:  truncateLastError(fmt.Sprintf("%s: target returned %d", domain.CodeTargetStatusRetryable, statusCode)),
			RetryAfter: retryAfter,
		}
	}

	return DispatchResult{
		Outcome:    OutcomePermanent,
		HTTPStatus: statusPtr,
		ErrorCode:  domain.CodeTargetStatusRejected,
		LastError:  truncateLastError(fmt.Sprintf("%s: target returned %d", domain.CodeTargetStatusRejected, statusCode)),
	}
}

func (c *Connector) classifyTransportError(err error) DispatchResult {
	if errors.Is(err, errRedirectRejected) {
		return permanentFailure(domain.CodeRedirectRejected, "target attempted HTTP redirect")
	}
	if errors.Is(err, errIPNotAllowed) {
		return permanentFailure(domain.CodeIPNotAllowed, "target resolved to a disallowed IP address")
	}
	if isTLSError(err) {
		return permanentFailure(domain.CodeTLSError, "TLS verification failed")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return retryableFailure(domain.CodeTargetTimeout, "target request timed out")
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return retryableFailure(domain.CodeTargetTimeout, "target request timed out")
	}
	if isTransientTransportError(err) {
		return retryableFailure(domain.CodeTransportError, "transient network transport error")
	}
	// Unclassified transport errors are treated as permanent per docs/reference/errors.md.
	return permanentFailure(domain.CodeTransportError, "non-retryable transport error")
}

func isTLSError(err error) bool {
	var (
		unknownAuth x509.UnknownAuthorityError
		certInvalid x509.CertificateInvalidError
		hostErr     x509.HostnameError
		sysRootsErr x509.SystemRootsError
		recHdrErr   tls.RecordHeaderError
		alertErr    tls.AlertError
	)
	return errors.As(err, &unknownAuth) ||
		errors.As(err, &certInvalid) ||
		errors.As(err, &hostErr) ||
		errors.As(err, &sysRootsErr) ||
		errors.As(err, &recHdrErr) ||
		errors.As(err, &alertErr)
}

func isTransientTransportError(err error) bool {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return true
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return true
	}
	// Response headers exceeding Transport.MaxResponseHeaderBytes.
	if strings.Contains(err.Error(), "response headers exceeded") {
		return true
	}
	return false
}

// parseRetryAfter parses RFC 7231 Retry-After (delta-seconds or HTTP-date) with a hard 60s cap (ADR-009).
// Negative or unparseable values return nil so callers fall back to exponential backoff.
func parseRetryAfter(raw string, now time.Time) *time.Duration {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	if secs, err := strconv.ParseInt(s, 10, 64); err == nil {
		if secs < 0 {
			return nil
		}
		d := time.Duration(secs) * time.Second
		if d > maxRetryAfterDelay {
			d = maxRetryAfterDelay
		}
		return &d
	}
	if t, err := http.ParseTime(s); err == nil {
		d := t.Sub(now)
		if d < 0 {
			return nil
		}
		if d > maxRetryAfterDelay {
			d = maxRetryAfterDelay
		}
		return &d
	}
	return nil
}

func permanentFailure(code, msg string) DispatchResult {
	return DispatchResult{
		Outcome:   OutcomePermanent,
		ErrorCode: code,
		LastError: truncateLastError(code + ": " + msg),
	}
}

func retryableFailure(code, msg string) DispatchResult {
	return DispatchResult{
		Outcome:   OutcomeRetryable,
		ErrorCode: code,
		LastError: truncateLastError(code + ": " + msg),
	}
}

func truncateLastError(s string) string {
	if len(s) <= maxLastErrorLen {
		return s
	}
	return s[:maxLastErrorLen]
}
