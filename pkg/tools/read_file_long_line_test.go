package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeLongLineFixture(t *testing.T, lines []string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "long-lines.txt")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	return path
}

func TestReadFileRangedReadHandlesLongLines(t *testing.T) {
	longLine := strings.Repeat("x", 100*1024)
	path := writeLongLineFixture(t, []string{"first", longLine, "third"})

	tool := NewReadFileTool(filepath.Dir(path), false, 500)
	result := tool.Execute(context.Background(), map[string]interface{}{
		"path": path,
		"from": float64(1),
		"to":   float64(3),
	})

	if result.IsError {
		t.Fatalf("ranged read of a file with a 100 KiB line failed: %s", result.ForLLM)
	}
	if !strings.Contains(result.ForLLM, longLine) {
		t.Errorf("the 100 KiB line was not returned intact (payload %d bytes)", len(result.ForLLM))
	}
	if !strings.Contains(result.ForLLM, "first") || !strings.Contains(result.ForLLM, "third") {
		t.Errorf("surrounding lines missing from the ranged read")
	}
}

func TestReadFileRangedReadTruncatesHugeLine(t *testing.T) {
	hugeLine := strings.Repeat("y", 3<<20)
	path := writeLongLineFixture(t, []string{"before", hugeLine, "after"})

	tool := NewReadFileTool(filepath.Dir(path), false, 500)
	result := tool.Execute(context.Background(), map[string]interface{}{
		"path": path,
		"from": float64(1),
		"to":   float64(3),
	})

	if result.IsError {
		t.Fatalf("ranged read of a file with a 3 MiB line failed: %s", result.ForLLM)
	}
	if !strings.Contains(result.ForLLM, "line truncated") {
		t.Errorf("the over-long line is not marked as truncated")
	}
	if len(result.ForLLM) > 2*maxReadFileLineBytes {
		t.Errorf("payload = %d bytes, want it bounded by the per-line cap", len(result.ForLLM))
	}
	if !strings.Contains(result.ForLLM, "before") || !strings.Contains(result.ForLLM, "after") {
		t.Errorf("lines after the over-long line were not returned")
	}
}

func TestReadFileRangedReadCountsLinesAfterLongLine(t *testing.T) {
	longLine := strings.Repeat("z", 200*1024)
	path := writeLongLineFixture(t, []string{longLine, "second", "third"})

	tool := NewReadFileTool(filepath.Dir(path), false, 500)
	result := tool.Execute(context.Background(), map[string]interface{}{
		"path": path,
		"from": float64(2),
		"to":   float64(3),
	})

	if result.IsError {
		t.Fatalf("ranged read failed: %s", result.ForLLM)
	}
	if strings.Contains(result.ForLLM, longLine) {
		t.Error("lines before the requested range leaked into the payload")
	}
	if !strings.Contains(result.ForLLM, "second") || !strings.Contains(result.ForLLM, "third") {
		t.Errorf("line numbering is wrong after a long line: %q", result.ForLLM)
	}
}
func writeRawFixture(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	return path
}

func TestReadFileRangedReadHandlesCRLFWithoutTrailingNewline(t *testing.T) {
	path := writeRawFixture(t, "crlf-no-eol.txt", "first\r\nsecond\r\nthird")

	tool := NewReadFileTool(filepath.Dir(path), false, 500)
	result := tool.Execute(context.Background(), map[string]interface{}{
		"path": path,
		"from": float64(1),
		"to":   float64(3),
	})

	if result.IsError {
		t.Fatalf("ranged read of a CRLF file without a trailing newline failed: %s", result.ForLLM)
	}

	want := "(showing lines 1-3)\n\nfirst\nsecond\nthird\n"
	if result.ForLLM != want {
		t.Errorf("payload = %q, want %q", result.ForLLM, want)
	}
}

func TestReadFileRangedReadKeepsLastLineWithoutTrailingNewline(t *testing.T) {
	path := writeRawFixture(t, "no-eol.txt", "alpha\nbeta\ngamma")

	tool := NewReadFileTool(filepath.Dir(path), false, 500)
	result := tool.Execute(context.Background(), map[string]interface{}{
		"path": path,
		"from": float64(3),
		"to":   float64(3),
	})

	if result.IsError {
		t.Fatalf("ranged read of a file without a trailing newline failed: %s", result.ForLLM)
	}

	want := "(showing lines 3-3)\n\ngamma\n"
	if result.ForLLM != want {
		t.Errorf("payload = %q, want %q (the last line has no trailing newline and must still be returned)", result.ForLLM, want)
	}
}
func TestReadFileRangedReadStripsOneLineTerminator(t *testing.T) {
	path := writeRawFixture(t, "cr-before-terminator.txt", "v\r\r\nw\n")

	tool := NewReadFileTool(filepath.Dir(path), false, 500)
	result := tool.Execute(context.Background(), map[string]interface{}{
		"path": path,
		"from": float64(1),
		"to":   float64(2),
	})

	if result.IsError {
		t.Fatalf("ranged read failed: %s", result.ForLLM)
	}

	want := "(showing lines 1-2)\n\nv\r\nw\n"
	if result.ForLLM != want {
		t.Errorf("payload = %q, want %q (a literal CR before the line terminator must survive)", result.ForLLM, want)
	}
}
func TestReadFileRangedReadTruncationBoundaryCountsContentOnly(t *testing.T) {
	tests := []struct {
		name        string
		content     string
		wantLength  int
		wantTruncat bool
	}{
		{
			name:       "content of exactly the cap with LF",
			content:    strings.Repeat("x", maxReadFileLineBytes) + "\n",
			wantLength: maxReadFileLineBytes,
		},
		{
			name:       "content of the cap minus one with CRLF",
			content:    strings.Repeat("y", maxReadFileLineBytes-1) + "\r\n",
			wantLength: maxReadFileLineBytes - 1,
		},
		{
			name:        "content one byte over the cap",
			content:     strings.Repeat("z", maxReadFileLineBytes+1) + "\n",
			wantLength:  maxReadFileLineBytes,
			wantTruncat: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeRawFixture(t, "boundary.txt", tt.content)

			tool := NewReadFileTool(filepath.Dir(path), false, 500)
			result := tool.Execute(context.Background(), map[string]interface{}{
				"path": path,
				"from": float64(1),
				"to":   float64(1),
			})
			if result.IsError {
				t.Fatalf("ranged read failed: %s", result.ForLLM)
			}

			hasMarker := strings.Contains(result.ForLLM, "line truncated")
			if hasMarker != tt.wantTruncat {
				t.Errorf("truncation marker = %v, want %v (the line terminator must not count toward the cap)", hasMarker, tt.wantTruncat)
			}

			want := "(showing lines 1-1)\n\n" + strings.Repeat(string(tt.content[0]), tt.wantLength) + "\n"
			if !tt.wantTruncat && result.ForLLM != want {
				t.Errorf("payload differs from the exactly-%d-byte line (got %d bytes)", tt.wantLength, len(result.ForLLM))
			}
		})
	}
}
