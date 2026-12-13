package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
)

func TestExecuteValidateAndTransform(t *testing.T) {
	t.Run("preserves high-precision integer and decimal JSON number tokens", func(t *testing.T) {
		flow := &CompiledFlow{
			Validate: &CompiledValidate{
				ID:       "v",
				Required: []string{"big_id", "precise_amount", "zero_val", "empty_str", "bool_false"},
			},
			Transform: &CompiledTransform{
				ID: "tr",
				Fields: []CompiledTransformItem{
					{Target: "amount", Path: "$.precise_amount", Segments: []string{"precise_amount"}},
					{Target: "customerName", Path: "$.customer.name", Segments: []string{"customer", "name"}},
					{Target: "nullableField", Path: "$.opt", Segments: []string{"opt"}},
					{Target: "orderId", Path: "$.big_id", Segments: []string{"big_id"}},
				},
			},
		}

		payload := []byte(`{
			"big_id": 9007199254740993,
			"precise_amount": 0.123456789012345678901,
			"zero_val": 0,
			"empty_str": "",
			"bool_false": false,
			"opt": null,
			"customer": {"name": "Budi"}
		}`)

		out, err := ExecuteValidateAndTransform(flow, payload)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		// Verify exact JSON number tokens via UseNumber (never float64).
		dec := json.NewDecoder(bytes.NewReader(out))
		dec.UseNumber()
		var parsed map[string]any
		if err := dec.Decode(&parsed); err != nil {
			t.Fatalf("decode output JSON: %v", err)
		}

		orderIDNum, ok := parsed["orderId"].(json.Number)
		if !ok || orderIDNum.String() != "9007199254740993" {
			t.Fatalf("expected json.Number 9007199254740993, got %T %v", parsed["orderId"], parsed["orderId"])
		}
		amountNum, ok := parsed["amount"].(json.Number)
		if !ok || amountNum.String() != "0.123456789012345678901" {
			t.Fatalf("expected json.Number 0.123456789012345678901, got %T %v", parsed["amount"], parsed["amount"])
		}
		if parsed["customerName"] != "Budi" {
			t.Fatalf("expected customerName Budi, got %v", parsed["customerName"])
		}
		if val, exists := parsed["nullableField"]; !exists || val != nil {
			t.Fatalf("expected nullableField to exist with nil value, got exists=%v val=%v", exists, val)
		}
	})

	tests := []struct {
		name     string
		flow     *CompiledFlow
		payload  string
		wantCode string
	}{
		{
			name: "validate fails on missing required field",
			flow: &CompiledFlow{
				Validate: &CompiledValidate{ID: "v", Required: []string{"order_id"}},
			},
			payload:  `{"total": 100}`,
			wantCode: "VALIDATION_FAILED",
		},
		{
			name: "validate fails on null required field",
			flow: &CompiledFlow{
				Validate: &CompiledValidate{ID: "v", Required: []string{"order_id"}},
			},
			payload:  `{"order_id": null}`,
			wantCode: "VALIDATION_FAILED",
		},
		{
			name: "transform fails on missing path",
			flow: &CompiledFlow{
				Transform: &CompiledTransform{
					ID:     "tr",
					Fields: []CompiledTransformItem{{Target: "x", Path: "$.missing", Segments: []string{"missing"}}},
				},
			},
			payload:  `{"other": 1}`,
			wantCode: "MAPPING_PATH_NOT_FOUND",
		},
		{
			name: "transform fails when intermediate segment is null",
			flow: &CompiledFlow{
				Transform: &CompiledTransform{
					ID:     "tr",
					Fields: []CompiledTransformItem{{Target: "x", Path: "$.customer.name", Segments: []string{"customer", "name"}}},
				},
			},
			payload:  `{"customer": null}`,
			wantCode: "MAPPING_PATH_NOT_FOUND",
		},
		{
			name: "transform fails when intermediate segment is array",
			flow: &CompiledFlow{
				Transform: &CompiledTransform{
					ID:     "tr",
					Fields: []CompiledTransformItem{{Target: "x", Path: "$.items.id", Segments: []string{"items", "id"}}},
				},
			},
			payload:  `{"items": [{"id": 1}]}`,
			wantCode: "MAPPING_PATH_NOT_FOUND",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ExecuteValidateAndTransform(tc.flow, []byte(tc.payload))
			if err == nil {
				t.Fatalf("expected StepError %s, got nil", tc.wantCode)
			}
			var stepErr *StepError
			if !errors.As(err, &stepErr) {
				t.Fatalf("expected *StepError, got %T: %v", err, err)
			}
			if stepErr.Code != tc.wantCode {
				t.Fatalf("expected code %s, got %s (%s)", tc.wantCode, stepErr.Code, stepErr.Message)
			}
		})
	}

	t.Run("no transform passes through original payload untouched", func(t *testing.T) {
		flow := &CompiledFlow{
			Validate: &CompiledValidate{ID: "v", Required: []string{"id"}},
		}
		raw := []byte(`{"id":9007199254740993}`)
		out, err := ExecuteValidateAndTransform(flow, raw)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !bytes.Equal(out, raw) {
			t.Fatalf("expected passthrough %s, got %s", raw, out)
		}
	})
}
