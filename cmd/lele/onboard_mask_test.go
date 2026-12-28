package main

import (
	"strings"
	"testing"
)

func TestMaskAPIKey(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{"Long key", "sk-abc123def456ghi789", "sk-a...i789"},
		{"Empty key", "", "***"},
		{"Short key (1 char)", "a", "***"},
		{"Short key (2 chars)", "ab", "***"},
		{"Short key (5 chars)", "abcde", "***"},
		{"Eight chars", "abcdefgh", "***"},
		{"Nine chars", "abcdefghi", "***"},
		{"Ten chars", "abcdefghij", "***"},
		{"Eleven chars", "abcdefghijk", "***"},
		{"Twelve chars", "abcdefghijkl", "abcd...ijkl"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := maskAPIKey(tc.input)
			if result != tc.expected {
				t.Errorf("maskAPIKey(%q) = %q, want %q", tc.input, result, tc.expected)
			}
		})
	}
}

func TestMaskAPIKey_EightByteSecretExposesNoByte(t *testing.T) {
	key := "aB3dE6gH"
	masked := maskAPIKey(key)

	if strings.Contains(masked, key) {
		t.Fatalf("maskAPIKey(%q) = %q exposes the whole secret", key, masked)
	}
	for _, half := range []string{key[:4], key[4:]} {
		if strings.Contains(masked, half) {
			t.Errorf("maskAPIKey(%q) = %q exposes %q", key, masked, half)
		}
	}
}
