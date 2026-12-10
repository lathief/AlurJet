package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// StepError represents a permanent DSL execution failure mapped to an attempt error code.
type StepError struct {
	Code    string
	Message string
}

func (e *StepError) Error() string {
	return e.Code + ": " + e.Message
}

// ExecuteValidateAndTransform runs the optional validate and transform steps against raw JSON payload bytes.
// JSON number tokens are preserved verbatim without float64 conversion.
func ExecuteValidateAndTransform(flow *CompiledFlow, payloadJSON []byte) ([]byte, error) {
	root, err := decodeRawObject(payloadJSON)
	if err != nil {
		return nil, &StepError{Code: "VALIDATION_FAILED", Message: "payload must be a JSON object"}
	}

	if flow.Validate != nil {
		if err := runValidate(flow.Validate, root); err != nil {
			return nil, err
		}
	}

	if flow.Transform == nil {
		return payloadJSON, nil
	}
	return runTransform(flow.Transform, root)
}

func runValidate(step *CompiledValidate, root map[string]json.RawMessage) error {
	for _, field := range step.Required {
		raw, exists := root[field]
		if !exists || isJSONNull(raw) {
			return &StepError{
				Code:    "VALIDATION_FAILED",
				Message: fmt.Sprintf("required field %q is missing or null", field),
			}
		}
	}
	return nil
}

func runTransform(step *CompiledTransform, root map[string]json.RawMessage) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')

	// step.Fields is already sorted by Target key during compilation for deterministic output.
	for i, item := range step.Fields {
		rawVal, ok := resolvePath(root, item.Segments)
		if !ok {
			return nil, &StepError{
				Code:    "MAPPING_PATH_NOT_FOUND",
				Message: fmt.Sprintf("path %q not found", item.Path),
			}
		}

		if i > 0 {
			buf.WriteByte(',')
		}
		keyBytes, err := json.Marshal(item.Target)
		if err != nil {
			return nil, fmt.Errorf("marshal target key %q: %w", item.Target, err)
		}
		buf.Write(keyBytes)
		buf.WriteByte(':')
		buf.Write(bytes.TrimSpace(rawVal))
	}

	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func resolvePath(root map[string]json.RawMessage, segments []string) (json.RawMessage, bool) {
	current := root
	for i, seg := range segments {
		raw, exists := current[seg]
		if !exists {
			return nil, false
		}
		if i == len(segments)-1 {
			return raw, true
		}
		// Intermediate segment must be a JSON object (not null, primitive, or array).
		nextObj, err := decodeRawObject(raw)
		if err != nil {
			return nil, false
		}
		current = nextObj
	}
	return nil, false
}

func decodeRawObject(raw []byte) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, fmt.Errorf("not a JSON object")
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return nil, err
	}
	if obj == nil {
		return nil, fmt.Errorf("null JSON object")
	}
	return obj, nil
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}
