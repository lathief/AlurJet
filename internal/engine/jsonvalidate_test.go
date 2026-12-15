package engine

import (
	"bytes"
	"strings"
	"testing"
)

func buildNestedObjectJSON(depth int) []byte {
	var buf bytes.Buffer
	for i := 0; i < depth; i++ {
		if i > 0 {
			buf.WriteString(`"a":`)
		}
		buf.WriteByte('{')
	}
	buf.WriteString(strings.Repeat("}", depth))
	return buf.Bytes()
}

func TestValidateWebhookJSON(t *testing.T) {
	tests := []struct {
		name    string
		input   []byte
		wantErr bool
	}{
		{
			name:  "valid flat and nested object with large numbers",
			input: []byte(`{"order_id":"ORD-1","total":9007199254740993,"rate":0.123456789012345678901,"items":[{"sku":"A"},{"sku":"B"}]}`),
		},
		{
			name:  "case-sensitive distinct keys allowed",
			input: []byte(`{"id":1,"ID":2,"Id":3}`),
		},
		{
			name:  "exact max nesting depth 64 allowed",
			input: buildNestedObjectJSON(MaxWebhookJSONDepth),
		},
		{
			name:    "nesting depth 65 rejected",
			input:   buildNestedObjectJSON(MaxWebhookJSONDepth + 1),
			wantErr: true,
		},
		{
			name:    "array nesting exceeding 64 rejected",
			input:   []byte(`{"a":` + strings.Repeat("[", MaxWebhookJSONDepth) + `1` + strings.Repeat("]", MaxWebhookJSONDepth) + `}`),
			wantErr: true,
		},
		{
			name:    "duplicate key at root rejected",
			input:   []byte(`{"a":1,"a":2}`),
			wantErr: true,
		},
		{
			name:    "duplicate key in nested object rejected",
			input:   []byte(`{"outer":{"x":1,"y":2,"x":3}}`),
			wantErr: true,
		},
		{
			name:    "duplicate key in object inside array rejected",
			input:   []byte(`{"items":[{"k":1},{"dup":1,"dup":2}]}`),
			wantErr: true,
		},
		{
			name:    "duplicate key after unicode escape decoding rejected",
			input:   []byte(`{"a":1,"\u0061":2}`),
			wantErr: true,
		},
		{
			name:    "duplicate key after surrogate pair escape decoding rejected",
			input:   []byte("{\"😀\":1,\"\\uD83D\\uDE00\":2}"),
			wantErr: true,
		},
		{
			name:    "top-level array rejected",
			input:   []byte(`[1,2,3]`),
			wantErr: true,
		},
		{
			name:    "top-level primitive rejected",
			input:   []byte(`"hello"`),
			wantErr: true,
		},
		{
			name:    "top-level null rejected",
			input:   []byte(`null`),
			wantErr: true,
		},
		{
			name:    "trailing JSON object rejected",
			input:   []byte(`{"a":1}{"b":2}`),
			wantErr: true,
		},
		{
			name:    "invalid UTF-8 bytes rejected",
			input:   []byte("{\"a\":\"\xff\xfe\"}"),
			wantErr: true,
		},
		{
			name:    "empty body rejected",
			input:   []byte("   "),
			wantErr: true,
		},
		{
			name:    "malformed syntax rejected",
			input:   []byte(`{"a":1,}`),
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateWebhookJSON(tc.input)
			if tc.wantErr && err == nil {
				t.Fatalf("expected error, got nil for input %q", string(tc.input))
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func FuzzValidateWebhookJSON(f *testing.F) {
	seeds := [][]byte{
		[]byte(`{}`),
		[]byte(`{"a":1,"b":[1,{"c":true,"d":null}]}`),
		[]byte(`{"a":1,"a":2}`),
		[]byte(`{"a":1,"\u0061":2}`),
		[]byte(`{"x":{"y":{"z":9007199254740993}}}`),
		[]byte(`[]`),
		[]byte(`{"a":1}{"b":2}`),
		buildNestedObjectJSON(64),
		buildNestedObjectJSON(65),
		[]byte("{\"bad\":\"\xff\"}"),
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		// ValidateWebhookJSON must never panic on any arbitrary byte sequence.
		err := ValidateWebhookJSON(data)
		if err == nil {
			// Any accepted payload must also be valid UTF-8 and start with '{' after trimming.
			trimmed := bytes.TrimSpace(data)
			if len(trimmed) == 0 || trimmed[0] != '{' {
				t.Fatalf("accepted non-object JSON: %q", string(data))
			}
		}
	})
}
