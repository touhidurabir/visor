package doctor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLogTail(t *testing.T) {
	p := filepath.Join(t.TempDir(), "supervisord.log")
	var b strings.Builder
	for i := 1; i <= 50; i++ {
		b.WriteString("line ")
		b.WriteString(strings.Repeat("x", i%3))
		b.WriteString("\n")
	}
	b.WriteString("CRIT the last line\n")
	if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	got := LogTail(p, 3)
	if lines := strings.Split(got, "\n"); len(lines) != 3 || lines[2] != "CRIT the last line" {
		t.Errorf("LogTail = %q", got)
	}
	if LogTail(filepath.Join(t.TempDir(), "missing.log"), 3) != "" || LogTail("", 3) != "" {
		t.Error("a missing log should read as empty")
	}
}

// Only what was written after the start: an old run's lines don't explain
// this failure.
func TestLogSince(t *testing.T) {
	p := filepath.Join(t.TempDir(), "supervisord.log")
	if err := os.WriteFile(p, []byte("old 1\nold 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mark := LogSize(p)
	if got := LogSince(p, mark, 20); got != "" {
		t.Errorf("nothing new: %q", got)
	}
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.WriteString("new 1\nCRIT new 2\n")
	_ = f.Close()
	if got := LogSince(p, mark, 20); got != "new 1\nCRIT new 2" {
		t.Errorf("LogSince = %q", got)
	}
	if got := LogSince(p, 1<<20, 20); got != "new 1\nCRIT new 2" && got != "old 1\nold 2\nnew 1\nCRIT new 2" {
		t.Errorf("a log that shrank (rotated) = %q", got)
	}
}
