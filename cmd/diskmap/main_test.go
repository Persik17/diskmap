package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func seed(t *testing.T) string {
	t.Helper()

	root := t.TempDir()
	for rel, size := range map[string]int{
		filepath.Join("proj", "node_modules", "big.bin"): 40000,
		filepath.Join("Documents", "notes.txt"):          2000,
	} {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	return root
}

func TestRunPrintsAReport(t *testing.T) {
	t.Parallel()

	var out, errBuf bytes.Buffer
	code := run([]string{"-quiet", seed(t)}, &out, &errBuf)

	if code != exitOK && code != exitPartial {
		t.Fatalf("exit code = %d, stderr: %s", code, errBuf.String())
	}
	for _, want := range []string{"WHAT IT IS", "BIGGEST FOLDERS", "recoverable", "rebuildable"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output is missing %q", want)
		}
	}
}

func TestRunJSONIsValid(t *testing.T) {
	t.Parallel()

	var out, errBuf bytes.Buffer
	if code := run([]string{"-quiet", "-json", seed(t)}, &out, &errBuf); code == exitError {
		t.Fatalf("exit code = %d, stderr: %s", code, errBuf.String())
	}

	var got map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("output is not valid JSON: %v", err)
	}
	for _, key := range []string{"version", "total", "categories", "tree"} {
		if _, ok := got[key]; !ok {
			t.Errorf("JSON is missing %q", key)
		}
	}
}

func TestRunMissingFolder(t *testing.T) {
	t.Parallel()

	var out, errBuf bytes.Buffer
	code := run([]string{"-quiet", filepath.Join(t.TempDir(), "nope")}, &out, &errBuf)

	if code != exitError {
		t.Errorf("exit code = %d, want %d", code, exitError)
	}
	// Nothing on stdout: a caller piping into jq must not get half a report.
	if out.Len() != 0 {
		t.Errorf("stdout = %q, want empty", out.String())
	}
}

func TestRunVersion(t *testing.T) {
	t.Parallel()

	var out, errBuf bytes.Buffer
	if code := run([]string{"-version"}, &out, &errBuf); code != exitOK {
		t.Errorf("exit code = %d", code)
	}
	if !strings.Contains(out.String(), "diskmap") {
		t.Errorf("stdout = %q", out.String())
	}
}

func TestRunRejectsUnknownFlag(t *testing.T) {
	t.Parallel()

	var out, errBuf bytes.Buffer
	if code := run([]string{"-nope"}, &out, &errBuf); code != exitError {
		t.Errorf("exit code = %d, want %d", code, exitError)
	}
}

func TestBytes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in   int64
		want string
	}{
		{0, "0 B"},
		{512, "512 B"},
		{1024, "1.0 KB"},
		{1536, "1.5 KB"},
		{1024 * 1024, "1.0 MB"},
		{150 * 1024 * 1024, "150 MB"},
		{3 * 1024 * 1024 * 1024, "3.0 GB"},
	}
	for _, tc := range tests {
		if got := humanBytes(tc.in); got != tc.want {
			t.Errorf("humanBytes(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestCount(t *testing.T) {
	t.Parallel()

	tests := map[int64]string{
		0: "0", 42: "42", 999: "999", 1000: "1 000",
		1284991: "1 284 991",
	}
	for in, want := range tests {
		if got := count(in); got != want {
			t.Errorf("count(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestTrimPathKeepsBothEnds(t *testing.T) {
	t.Parallel()

	const long = `C:\Users\somebody\AppData\Local\Packages\Something\LocalCache\deep`

	got := trimPath(long, 40)
	if len(got) > 42 {
		t.Errorf("trimPath produced %d characters: %q", len(got), got)
	}
	// Both ends carry the meaning: the drive, and the folder being named.
	if !strings.HasPrefix(got, `C:\Users`) || !strings.HasSuffix(got, "deep") {
		t.Errorf("trimPath lost an end: %q", got)
	}
	if short := trimPath(`C:\x`, 40); short != `C:\x` {
		t.Errorf("a short path was altered: %q", short)
	}
}

func TestBarClamps(t *testing.T) {
	t.Parallel()

	if got := bar(-5, 10); got != "" {
		t.Errorf("bar(-5) = %q, want empty", got)
	}
	if got := len([]rune(bar(150, 10))); got != 10 {
		t.Errorf("bar(150) has %d cells, want 10", got)
	}
	if got := len([]rune(bar(50, 10))); got != 5 {
		t.Errorf("bar(50) has %d cells, want 5", got)
	}
}
