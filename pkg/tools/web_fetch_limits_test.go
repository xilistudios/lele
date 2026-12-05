package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResolveFetchLimitsClampsMaxChars(t *testing.T) {
	tests := []struct {
		name            string
		configured      int
		argument        int
		wantChars       int
		wantReadLimit   int64
		argumentPresent bool
	}{
		{
			name:          "configured default is kept",
			configured:    50000,
			wantChars:     50000,
			wantReadLimit: minFetchReadBytes,
		},
		{
			name:            "argument raises the limit up to the ceiling",
			configured:      50000,
			argument:        200000,
			argumentPresent: true,
			wantChars:       200000,
			wantReadLimit:   2000000,
		},
		{
			name:            "argument above the ceiling is clamped",
			configured:      50000,
			argument:        200 << 20,
			argumentPresent: true,
			wantChars:       maxFetchTextChars,
			wantReadLimit:   maxFetchReadBytes,
		},
		{
			name:          "oversized configured default is clamped",
			configured:    50 << 20,
			wantChars:     maxFetchTextChars,
			wantReadLimit: maxFetchReadBytes,
		},
		{
			name:            "argument below the minimum is ignored",
			configured:      50000,
			argument:        50,
			argumentPresent: true,
			wantChars:       50000,
			wantReadLimit:   minFetchReadBytes,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			chars, readLimit := resolveFetchLimits(tt.configured, tt.argument, tt.argumentPresent)
			if chars != tt.wantChars {
				t.Errorf("maxChars = %d, want %d", chars, tt.wantChars)
			}
			if readLimit != tt.wantReadLimit {
				t.Errorf("readLimit = %d, want %d", readLimit, tt.wantReadLimit)
			}
		})
	}
}

func TestWebFetchMaxCharsArgumentIsCapped(t *testing.T) {
	body := strings.Repeat("a", 3<<20)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, body)
	}))
	defer server.Close()

	tool := NewWebFetchTool(50000)
	tool.allowPrivate = true

	result := tool.Execute(context.Background(), map[string]interface{}{
		"url":      server.URL,
		"maxChars": float64(200 << 20),
	})
	if result.IsError {
		t.Fatalf("fetch failed: %s", result.ForLLM)
	}

	resultMap := make(map[string]interface{})
	if err := json.Unmarshal([]byte(result.ForUser), &resultMap); err != nil {
		t.Fatalf("result payload is not JSON: %v", err)
	}

	text, _ := resultMap["text"].(string)
	if len(text) > maxFetchTextChars {
		t.Errorf("text length = %d, want at most %d", len(text), maxFetchTextChars)
	}
	truncated, _ := resultMap["truncated"].(bool)
	if !truncated {
		t.Error("truncated = false, want the oversized response to be truncated")
	}
}
func TestWebFetchMaxCharsDescriptionStatesTheCeiling(t *testing.T) {
	tool := NewWebFetchTool(50000)

	props, ok := tool.Parameters()["properties"].(map[string]interface{})
	if !ok {
		t.Fatal("properties should be a map")
	}
	maxChars, ok := props["maxChars"].(map[string]interface{})
	if !ok {
		t.Fatal("maxChars parameter should be a map")
	}
	description, _ := maxChars["description"].(string)

	want := fmt.Sprintf("(max %d)", maxFetchTextChars)
	if !strings.Contains(description, want) {
		t.Errorf("maxChars description = %q, want it to state the %d character ceiling", description, maxFetchTextChars)
	}
}
