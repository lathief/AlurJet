package domain

import "testing"

func TestDeriveExecutionStatus(t *testing.T) {
	tests := []struct {
		name     string
		stored   string
		attempts uint16
		want     string
	}{
		{"fresh pending", StatusPending, 0, StatusPending},
		{"retried pending", StatusPending, 1, StatusRetryScheduled},
		{"running", StatusRunning, 1, StatusRunning},
		{"succeeded", StatusSucceeded, 2, StatusSucceeded},
		{"dead_letter", StatusDeadLetter, 3, StatusDeadLetter},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := DeriveExecutionStatus(tc.stored, tc.attempts); got != tc.want {
				t.Fatalf("DeriveExecutionStatus(%q, %d) = %q, want %q", tc.stored, tc.attempts, got, tc.want)
			}
		})
	}
}

func TestIsValidUUID(t *testing.T) {
	gen, err := NewUUIDv4()
	if err != nil {
		t.Fatalf("NewUUIDv4: %v", err)
	}

	tests := []struct {
		name string
		in   string
		want bool
	}{
		{"generated v4", gen, true},
		{"valid lowercase", "550e8400-e29b-41d4-a716-446655440000", true},
		{"valid uppercase", "550E8400-E29B-41D4-A716-446655440000", true},
		{"empty", "", false},
		{"too short", "550e8400-e29b-41d4-a716-44665544000", false},
		{"missing hyphens", "550e8400e29b41d4a716446655440000", false},
		{"wrong hyphen pos", "550e840-0e29b-41d4-a716-446655440000", false},
		{"non-hex char", "550e8400-e29b-41d4-a716-44665544000g", false},
		{"arbitrary string", "not-a-uuid", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsValidUUID(tc.in); got != tc.want {
				t.Fatalf("IsValidUUID(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}
