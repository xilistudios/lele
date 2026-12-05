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
	if len(result.ForLLM) > 2*maxReadFileLineChars {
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
