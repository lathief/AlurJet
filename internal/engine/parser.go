package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/lathief/AlurJet/internal/config"
	"github.com/lathief/AlurJet/internal/domain"
)

const (
	supportedAPIVersion = "alurjet/v1"
	supportedKind       = "Flow"
	maxTransformFields  = 64
	maxHTTPHeaders      = 10
	defaultHTTPTimeout  = 5 * time.Second
	defaultMaxAttempts  = 3
	minMaxAttempts      = 1
	maxMaxAttempts      = 10
	defaultInitialDelay = 2 * time.Second
	minInitialDelay     = time.Millisecond
	maxInitialDelay     = 60 * time.Second
)

var (
	slugPattern        = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	placeholderPattern = regexp.MustCompile(`\$\{([^}]+)\}`)
	envVarNamePattern  = regexp.MustCompile(`^ALURJET_FLOW_[A-Z0-9_]+$`)
	httpTokenPattern   = regexp.MustCompile(`^[!#$%&'*+\-.^_` + "`" + `|~0-9A-Za-z]+$`)
)

// EnvLookup resolves an environment variable (such as ALURJET_FLOW_*) without exposing secrets in errors.
type EnvLookup func(name string) (value string, ok bool, err error)

// CompileOptions configures strict YAML flow parsing and validation.
type CompileOptions struct {
	AllowedOrigins    []string
	DevPrivateOrigin  string
	MaxFlowYAMLBytes  int64
	MaxAttemptTimeout time.Duration
	LookupEnv         EnvLookup
}

// CompiledFlow is the validated, deterministic flow definition stored in DB and execution snapshots.
// Header templates remain unresolved here so secrets are never persisted (ADR-003).
type CompiledFlow struct {
	APIVersion string             `json:"apiVersion"`
	Kind       string             `json:"kind"`
	Name       string             `json:"name"`
	Slug       string             `json:"slug"`
	Trigger    string             `json:"trigger"`
	Validate   *CompiledValidate  `json:"validate,omitempty"`
	Transform  *CompiledTransform `json:"transform,omitempty"`
	HTTP       CompiledHTTP       `json:"http"`
	Retry      CompiledRetry      `json:"retry"`
}

// CompiledValidate stores the optional validate step configuration.
type CompiledValidate struct {
	ID       string   `json:"id"`
	Required []string `json:"required"`
}

// CompiledTransform stores the optional transform step configuration with sorted field mappings.
type CompiledTransform struct {
	ID     string                  `json:"id"`
	Fields []CompiledTransformItem `json:"fields"`
}

// CompiledTransformItem maps an output JSON key to a validated $.a.b path.
type CompiledTransformItem struct {
	Target   string   `json:"target"`
	Path     string   `json:"path"`
	Segments []string `json:"segments"`
}

// CompiledHTTP stores the required final HTTP POST step with resolved URL and raw header templates.
type CompiledHTTP struct {
	ID              string            `json:"id"`
	Method          string            `json:"method"`
	URL             string            `json:"url"`
	Origin          string            `json:"origin"`
	HeaderTemplates map[string]string `json:"header_templates,omitempty"`
	TimeoutMS       int64             `json:"timeout_ms"`
}

// CompiledRetry stores validated retry policy parameters.
type CompiledRetry struct {
	MaxAttempts    int   `json:"max_attempts"`
	InitialDelayMS int64 `json:"initial_delay_ms"`
}

type rawFlowDocument struct {
	APIVersion string          `yaml:"apiVersion"`
	Kind       string          `yaml:"kind"`
	Metadata   rawFlowMetadata `yaml:"metadata"`
	Spec       rawFlowSpec     `yaml:"spec"`
}

type rawFlowMetadata struct {
	Name string `yaml:"name"`
	Slug string `yaml:"slug"`
}

type rawFlowSpec struct {
	Trigger rawFlowTrigger `yaml:"trigger"`
	Steps   []rawFlowStep  `yaml:"steps"`
	Retry   *rawFlowRetry  `yaml:"retry"`
}

type rawFlowTrigger struct {
	Type string `yaml:"type"`
}

type rawFlowStep struct {
	ID       string            `yaml:"id"`
	Type     string            `yaml:"type"`
	Required []string          `yaml:"required"`
	Fields   map[string]string `yaml:"fields"`
	Method   string            `yaml:"method"`
	URL      string            `yaml:"url"`
	Headers  map[string]string `yaml:"headers"`
	Timeout  string            `yaml:"timeout"`
}

type rawFlowRetry struct {
	MaxAttempts  *int   `yaml:"maxAttempts"`
	InitialDelay string `yaml:"initialDelay"`
}

// Compile strictly parses, validates, resolves URL placeholders, validates header templates,
// and serializes a YAML flow definition into its compiled JSON form.
func Compile(rawYAML []byte, opts CompileOptions) (*CompiledFlow, string, error) {
	if opts.MaxFlowYAMLBytes > 0 && int64(len(rawYAML)) > opts.MaxFlowYAMLBytes {
		return nil, "", domain.NewAppError(http.StatusRequestEntityTooLarge, domain.CodePayloadTooLarge, "flow YAML exceeds maximum allowed size", nil)
	}
	if len(bytes.TrimSpace(rawYAML)) == 0 {
		return nil, "", domain.NewAppError(http.StatusBadRequest, domain.CodeInvalidYAML, "empty YAML body", nil)
	}

	if opts.LookupEnv == nil {
		opts.LookupEnv = config.LookupFlowVar
	}
	if opts.MaxAttemptTimeout <= 0 {
		opts.MaxAttemptTimeout = 15 * time.Second
	}

	// Pass 1: inspect AST for syntax errors, multi-document streams, and anchors/aliases.
	if err := inspectYAMLStructure(rawYAML); err != nil {
		return nil, "", err
	}

	// Pass 2: strict decode rejecting unknown fields.
	var doc rawFlowDocument
	dec := yaml.NewDecoder(bytes.NewReader(rawYAML))
	dec.KnownFields(true)
	if err := dec.Decode(&doc); err != nil {
		return nil, "", classifyYAMLDecodeError(err)
	}

	compiled, err := validateAndCompile(&doc, opts)
	if err != nil {
		return nil, "", err
	}

	encoded, err := json.Marshal(compiled)
	if err != nil {
		return nil, "", domain.InternalError(fmt.Errorf("marshal compiled flow: %w", err))
	}
	return compiled, string(encoded), nil
}

func inspectYAMLStructure(rawYAML []byte) error {
	dec := yaml.NewDecoder(bytes.NewReader(rawYAML))
	var root yaml.Node
	if err := dec.Decode(&root); err != nil {
		return domain.NewAppError(http.StatusBadRequest, domain.CodeInvalidYAML, fmt.Sprintf("invalid YAML syntax: %v", err), err)
	}

	// Reject multi-document YAML streams.
	var second yaml.Node
	if err := dec.Decode(&second); !errors.Is(err, io.EOF) {
		if err != nil {
			return domain.NewAppError(http.StatusBadRequest, domain.CodeInvalidYAML, fmt.Sprintf("invalid YAML syntax: %v", err), err)
		}
		return invalidFlow("multiple YAML documents are not allowed")
	}

	if root.Kind != yaml.DocumentNode || len(root.Content) == 0 || root.Content[0].Kind != yaml.MappingNode {
		return invalidFlow("root YAML document must be a mapping object")
	}

	return walkYAMLForForbiddenConstructs(&root)
}

func walkYAMLForForbiddenConstructs(n *yaml.Node) error {
	if n.Anchor != "" {
		return invalidFlow(fmt.Sprintf("line %d: YAML anchors are not allowed", n.Line))
	}
	if n.Kind == yaml.AliasNode {
		return invalidFlow(fmt.Sprintf("line %d: YAML aliases are not allowed", n.Line))
	}
	// Reject duplicate keys in YAML mappings (yaml.v3 MappingNode stores key, val pairs).
	if n.Kind == yaml.MappingNode {
		seen := make(map[string]struct{}, len(n.Content)/2)
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i]
			if _, dup := seen[k.Value]; dup {
				return invalidFlow(fmt.Sprintf("line %d: duplicate YAML key %q", k.Line, k.Value))
			}
			seen[k.Value] = struct{}{}
		}
	}
	for _, child := range n.Content {
		if err := walkYAMLForForbiddenConstructs(child); err != nil {
			return err
		}
	}
	return nil
}

func classifyYAMLDecodeError(err error) error {
	var typeErr *yaml.TypeError
	if errors.As(err, &typeErr) {
		return invalidFlow(strings.Join(typeErr.Errors, "; "))
	}
	return domain.NewAppError(http.StatusBadRequest, domain.CodeInvalidYAML, fmt.Sprintf("invalid YAML: %v", err), err)
}

func validateAndCompile(doc *rawFlowDocument, opts CompileOptions) (*CompiledFlow, error) {
	if doc.APIVersion != supportedAPIVersion {
		return nil, invalidFlow(fmt.Sprintf("apiVersion: must be %q", supportedAPIVersion))
	}
	if doc.Kind != supportedKind {
		return nil, invalidFlow(fmt.Sprintf("kind: must be %q", supportedKind))
	}

	name := strings.TrimSpace(doc.Metadata.Name)
	if name == "" || len(name) > 255 {
		return nil, invalidFlow("metadata.name: must be 1-255 characters")
	}

	slug := doc.Metadata.Slug
	if len(slug) < 1 || len(slug) > 64 || !slugPattern.MatchString(slug) {
		return nil, invalidFlow("metadata.slug: must be 1-64 lowercase alphanumeric characters separated by single hyphens")
	}

	if doc.Spec.Trigger.Type != "webhook" {
		return nil, invalidFlow("spec.trigger.type: must be \"webhook\"")
	}

	if len(doc.Spec.Steps) < 1 || len(doc.Spec.Steps) > 3 {
		return nil, invalidFlow("spec.steps: must contain 1-3 steps in fixed order (validate? -> transform? -> http)")
	}

	compiled := &CompiledFlow{
		APIVersion: doc.APIVersion,
		Kind:       doc.Kind,
		Name:       name,
		Slug:       slug,
		Trigger:    doc.Spec.Trigger.Type,
	}

	seenIDs := make(map[string]struct{}, len(doc.Spec.Steps))
	var seenValidate, seenTransform, seenHTTP bool

	for i, step := range doc.Spec.Steps {
		prefix := fmt.Sprintf("spec.steps[%d]", i)
		id := strings.TrimSpace(step.ID)
		if id == "" {
			return nil, invalidFlow(prefix + ".id: must not be empty")
		}
		if _, dup := seenIDs[id]; dup {
			return nil, invalidFlow(fmt.Sprintf("%s.id: duplicate step id %q", prefix, id))
		}
		seenIDs[id] = struct{}{}

		isLast := i == len(doc.Spec.Steps)-1
		switch step.Type {
		case "validate":
			if seenValidate {
				return nil, invalidFlow(prefix + ": at most one validate step is allowed")
			}
			if seenTransform || seenHTTP {
				return nil, invalidFlow(prefix + ": validate step must come before transform and http")
			}
			if isLast {
				return nil, invalidFlow(prefix + ": last step must be of type http")
			}
			v, err := compileValidateStep(prefix, id, step)
			if err != nil {
				return nil, err
			}
			compiled.Validate = v
			seenValidate = true

		case "transform":
			if seenTransform {
				return nil, invalidFlow(prefix + ": at most one transform step is allowed")
			}
			if seenHTTP {
				return nil, invalidFlow(prefix + ": transform step must come before http")
			}
			if isLast {
				return nil, invalidFlow(prefix + ": last step must be of type http")
			}
			tr, err := compileTransformStep(prefix, id, step)
			if err != nil {
				return nil, err
			}
			compiled.Transform = tr
			seenTransform = true

		case "http":
			if seenHTTP || !isLast {
				return nil, invalidFlow(prefix + ": exactly one http step is allowed and it must be the last step")
			}
			h, err := compileHTTPStep(prefix, id, step, opts)
			if err != nil {
				return nil, err
			}
			compiled.HTTP = *h
			seenHTTP = true

		default:
			return nil, invalidFlow(fmt.Sprintf("%s.type: unknown step type %q", prefix, step.Type))
		}
	}

	if !seenHTTP {
		return nil, invalidFlow("spec.steps: must end with an http step")
	}

	retryCfg, err := compileRetry(doc.Spec.Retry)
	if err != nil {
		return nil, err
	}
	compiled.Retry = retryCfg

	return compiled, nil
}

func compileValidateStep(prefix, id string, step rawFlowStep) (*CompiledValidate, error) {
	if len(step.Fields) > 0 || step.Method != "" || step.URL != "" || len(step.Headers) > 0 || step.Timeout != "" {
		return nil, invalidFlow(prefix + ": validate step only allows id, type, and required")
	}
	if len(step.Required) == 0 {
		return nil, invalidFlow(prefix + ".required: must contain at least one field")
	}
	seen := make(map[string]struct{}, len(step.Required))
	req := make([]string, 0, len(step.Required))
	for idx, f := range step.Required {
		if strings.TrimSpace(f) == "" {
			return nil, invalidFlow(fmt.Sprintf("%s.required[%d]: field name must not be empty", prefix, idx))
		}
		if _, dup := seen[f]; dup {
			return nil, invalidFlow(fmt.Sprintf("%s.required[%d]: duplicate field %q", prefix, idx, f))
		}
		seen[f] = struct{}{}
		req = append(req, f)
	}
	return &CompiledValidate{ID: id, Required: req}, nil
}

func compileTransformStep(prefix, id string, step rawFlowStep) (*CompiledTransform, error) {
	if len(step.Required) > 0 || step.Method != "" || step.URL != "" || len(step.Headers) > 0 || step.Timeout != "" {
		return nil, invalidFlow(prefix + ": transform step only allows id, type, and fields")
	}
	if len(step.Fields) == 0 {
		return nil, invalidFlow(prefix + ".fields: must contain at least one field mapping")
	}
	if len(step.Fields) > maxTransformFields {
		return nil, invalidFlow(fmt.Sprintf("%s.fields: exceeds maximum of %d fields", prefix, maxTransformFields))
	}

	keys := make([]string, 0, len(step.Fields))
	for k := range step.Fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	items := make([]CompiledTransformItem, 0, len(keys))
	for _, target := range keys {
		if target == "" {
			return nil, invalidFlow(prefix + ".fields: target field name must not be empty")
		}
		pathExpr := step.Fields[target]
		segments, err := parseJSONPath(pathExpr)
		if err != nil {
			return nil, invalidFlow(fmt.Sprintf("%s.fields.%s: %v", prefix, target, err))
		}
		items = append(items, CompiledTransformItem{
			Target:   target,
			Path:     pathExpr,
			Segments: segments,
		})
	}
	return &CompiledTransform{ID: id, Fields: items}, nil
}

func parseJSONPath(expr string) ([]string, error) {
	if !strings.HasPrefix(expr, "$.") {
		return nil, fmt.Errorf("path %q must start with \"$.\"", expr)
	}
	rest := strings.TrimPrefix(expr, "$.")
	if rest == "" {
		return nil, fmt.Errorf("path %q must reference a field", expr)
	}
	if strings.ContainsAny(rest, "[] \t\r\n") {
		return nil, fmt.Errorf("path %q contains unsupported characters (arrays and whitespace are not supported)", expr)
	}
	segments := strings.Split(rest, ".")
	for _, seg := range segments {
		if seg == "" {
			return nil, fmt.Errorf("path %q contains an empty segment", expr)
		}
	}
	return segments, nil
}

func compileHTTPStep(prefix, id string, step rawFlowStep, opts CompileOptions) (*CompiledHTTP, error) {
	if len(step.Required) > 0 || len(step.Fields) > 0 {
		return nil, invalidFlow(prefix + ": http step does not allow required or fields")
	}
	if step.Method != http.MethodPost {
		return nil, invalidFlow(prefix + ".method: must be \"POST\"")
	}

	timeout := defaultHTTPTimeout
	if strings.TrimSpace(step.Timeout) != "" {
		d, err := time.ParseDuration(strings.TrimSpace(step.Timeout))
		if err != nil || d <= 0 {
			return nil, invalidFlow(prefix + ".timeout: must be a positive Go duration (e.g. 5s)")
		}
		timeout = d
	}
	if timeout > opts.MaxAttemptTimeout {
		return nil, invalidFlow(fmt.Sprintf("%s.timeout: must not exceed ALURJET_WORKER_ATTEMPT_TIMEOUT (%s)", prefix, opts.MaxAttemptTimeout))
	}

	if strings.TrimSpace(step.URL) == "" {
		return nil, invalidFlow(prefix + ".url: must not be empty")
	}
	resolvedURL, err := resolvePlaceholders(prefix+".url", step.URL, opts.LookupEnv, false)
	if err != nil {
		return nil, err
	}
	origin, err := validateResolvedURL(prefix+".url", resolvedURL, opts.AllowedOrigins, opts.DevPrivateOrigin)
	if err != nil {
		return nil, err
	}

	headerTemplates, err := validateHeaderTemplates(prefix+".headers", step.Headers, opts.LookupEnv)
	if err != nil {
		return nil, err
	}

	return &CompiledHTTP{
		ID:              id,
		Method:          step.Method,
		URL:             resolvedURL,
		Origin:          origin,
		HeaderTemplates: headerTemplates,
		TimeoutMS:       timeout.Milliseconds(),
	}, nil
}

func resolvePlaceholders(fieldPath, template string, lookup EnvLookup, checkCRLF bool) (string, error) {
	if strings.ContainsAny(template, "\r\n") {
		return "", invalidFlow(fieldPath + ": must not contain CR or LF")
	}
	// Reject unclosed "${" syntax.
	stripped := placeholderPattern.ReplaceAllString(template, "")
	if strings.Contains(stripped, "${") {
		return "", invalidFlow(fieldPath + ": malformed placeholder syntax")
	}

	var firstErr error
	resolved := placeholderPattern.ReplaceAllStringFunc(template, func(match string) string {
		if firstErr != nil {
			return ""
		}
		sub := placeholderPattern.FindStringSubmatch(match)
		varName := sub[1]
		if !envVarNamePattern.MatchString(varName) {
			firstErr = invalidFlow(fmt.Sprintf("%s: placeholder %q must start with ALURJET_FLOW_", fieldPath, varName))
			return ""
		}
		val, ok, err := lookup(varName)
		if err != nil {
			firstErr = invalidFlow(fmt.Sprintf("%s: failed to resolve %s", fieldPath, varName))
			return ""
		}
		if !ok || val == "" {
			firstErr = invalidFlow(fmt.Sprintf("%s: environment variable %s is unset or empty", fieldPath, varName))
			return ""
		}
		if checkCRLF && strings.ContainsAny(val, "\r\n") {
			firstErr = invalidFlow(fmt.Sprintf("%s: environment variable %s contains CR or LF", fieldPath, varName))
			return ""
		}
		return val
	})
	if firstErr != nil {
		return "", firstErr
	}
	return resolved, nil
}

func validateResolvedURL(fieldPath, rawURL string, allowedOrigins []string, devPrivateOrigin string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil || !u.IsAbs() {
		return "", invalidFlow(fieldPath + ": resolved URL must be a valid absolute URL")
	}
	if u.User != nil {
		return "", invalidFlow(fieldPath + ": URL userinfo is not allowed")
	}
	if u.Fragment != "" {
		return "", invalidFlow(fieldPath + ": URL fragment is not allowed")
	}

	originRaw := u.Scheme + "://" + u.Host
	origin, err := config.NormalizeOrigin(originRaw)
	if err != nil {
		return "", invalidFlow(fmt.Sprintf("%s: invalid origin (%v)", fieldPath, err))
	}

	allowed := false
	for _, ao := range allowedOrigins {
		if ao == origin {
			allowed = true
			break
		}
	}
	if !allowed {
		return "", invalidFlow(fieldPath + ": target origin is not in ALURJET_ALLOWED_ORIGINS")
	}

	if strings.ToLower(u.Scheme) != "https" && origin != devPrivateOrigin {
		return "", invalidFlow(fieldPath + ": target URL must use HTTPS (unless matching ALURJET_DEV_PRIVATE_ORIGIN)")
	}
	return origin, nil
}

func validateHeaderTemplates(fieldPath string, headers map[string]string, lookup EnvLookup) (map[string]string, error) {
	if len(headers) == 0 {
		return nil, nil
	}
	if len(headers) > maxHTTPHeaders {
		return nil, invalidFlow(fmt.Sprintf("%s: exceeds maximum of %d headers", fieldPath, maxHTTPHeaders))
	}

	templates := make(map[string]string, len(headers))
	seenLower := make(map[string]struct{}, len(headers))
	for name, tmpl := range headers {
		if !httpTokenPattern.MatchString(name) {
			return nil, invalidFlow(fmt.Sprintf("%s.%s: invalid HTTP header name", fieldPath, name))
		}
		lower := strings.ToLower(name)
		if _, dup := seenLower[lower]; dup {
			return nil, invalidFlow(fmt.Sprintf("%s.%s: duplicate header name (case-insensitive)", fieldPath, name))
		}
		seenLower[lower] = struct{}{}

		if isForbiddenHeader(lower) {
			return nil, invalidFlow(fmt.Sprintf("%s.%s: header is forbidden", fieldPath, name))
		}
		if strings.ContainsAny(tmpl, "\r\n") {
			return nil, invalidFlow(fmt.Sprintf("%s.%s: header value must not contain CR or LF", fieldPath, name))
		}
		// Validate placeholders exist and are non-empty, but discard resolved value (ADR-003).
		if _, err := resolvePlaceholders(fieldPath+"."+name, tmpl, lookup, true); err != nil {
			return nil, err
		}
		templates[name] = tmpl
	}
	return templates, nil
}

func isForbiddenHeader(lowerName string) bool {
	if strings.HasPrefix(lowerName, "proxy-") {
		return true
	}
	switch lowerName {
	case "host", "content-length", "content-type", "transfer-encoding", "connection", "idempotency-key":
		return true
	default:
		return false
	}
}

func compileRetry(r *rawFlowRetry) (CompiledRetry, error) {
	out := CompiledRetry{
		MaxAttempts:    defaultMaxAttempts,
		InitialDelayMS: defaultInitialDelay.Milliseconds(),
	}
	if r == nil {
		return out, nil
	}
	if r.MaxAttempts != nil {
		if *r.MaxAttempts < minMaxAttempts || *r.MaxAttempts > maxMaxAttempts {
			return out, invalidFlow(fmt.Sprintf("spec.retry.maxAttempts: must be between %d and %d", minMaxAttempts, maxMaxAttempts))
		}
		out.MaxAttempts = *r.MaxAttempts
	}
	if strings.TrimSpace(r.InitialDelay) != "" {
		d, err := time.ParseDuration(strings.TrimSpace(r.InitialDelay))
		if err != nil || d < minInitialDelay || d > maxInitialDelay {
			return out, invalidFlow("spec.retry.initialDelay: must be between 1ms and 60s")
		}
		out.InitialDelayMS = d.Milliseconds()
	}
	return out, nil
}

func invalidFlow(msg string) error {
	return domain.NewAppError(http.StatusUnprocessableEntity, domain.CodeInvalidFlow, msg, nil)
}
