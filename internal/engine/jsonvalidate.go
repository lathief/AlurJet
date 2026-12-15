package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
)

// MaxWebhookJSONDepth is the maximum allowed JSON nesting depth for webhook payloads (ADR-009).
const MaxWebhookJSONDepth = 64

// ValidateWebhookJSON validates that raw is valid UTF-8 containing a single JSON object,
// with nesting depth <= MaxWebhookJSONDepth and no duplicate keys in any object
// (root, nested objects, or objects inside arrays) compared case-sensitively after escape decoding.
func ValidateWebhookJSON(raw []byte) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return errors.New("empty JSON body")
	}
	if !utf8.Valid(raw) {
		return errors.New("payload must be valid UTF-8")
	}
	if !json.Valid(raw) {
		return errors.New("invalid JSON syntax")
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	tok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("invalid JSON: %w", err)
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return errors.New("payload must be a single JSON object")
	}

	if err := validateJSONObject(dec, 1); err != nil {
		return err
	}

	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("payload must contain a single JSON object without trailing data")
	}
	return nil
}

func validateJSONObject(dec *json.Decoder, depth int) error {
	if depth > MaxWebhookJSONDepth {
		return fmt.Errorf("JSON nesting depth exceeds maximum of %d", MaxWebhookJSONDepth)
	}

	seen := make(map[string]struct{})
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return fmt.Errorf("invalid JSON object key: %w", err)
		}
		key, ok := keyTok.(string)
		if !ok {
			return errors.New("JSON object key must be a string")
		}
		if _, dup := seen[key]; dup {
			return fmt.Errorf("duplicate JSON key %q", key)
		}
		seen[key] = struct{}{}

		if err := validateJSONValue(dec, depth); err != nil {
			return err
		}
	}

	endTok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("unterminated JSON object: %w", err)
	}
	if d, ok := endTok.(json.Delim); !ok || d != '}' {
		return errors.New("expected closing brace for JSON object")
	}
	return nil
}

func validateJSONArray(dec *json.Decoder, depth int) error {
	if depth > MaxWebhookJSONDepth {
		return fmt.Errorf("JSON nesting depth exceeds maximum of %d", MaxWebhookJSONDepth)
	}

	for dec.More() {
		if err := validateJSONValue(dec, depth); err != nil {
			return err
		}
	}

	endTok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("unterminated JSON array: %w", err)
	}
	if d, ok := endTok.(json.Delim); !ok || d != ']' {
		return errors.New("expected closing bracket for JSON array")
	}
	return nil
}

func validateJSONValue(dec *json.Decoder, parentDepth int) error {
	tok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("invalid JSON value: %w", err)
	}
	if delim, ok := tok.(json.Delim); ok {
		switch delim {
		case '{':
			return validateJSONObject(dec, parentDepth+1)
		case '[':
			return validateJSONArray(dec, parentDepth+1)
		default:
			return fmt.Errorf("unexpected JSON delimiter %q", delim)
		}
	}
	return nil
}
