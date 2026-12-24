package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func setupCLIRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.name", "Tester"},
		{"config", "user.email", "tester@example.com"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "."}, {"commit", "-m", "init"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	return dir
}

func TestCLIEndToEndWorkflow(t *testing.T) {
	dir := setupCLIRepo(t)
	var out, errBuf bytes.Buffer

	if code := run([]string{"--version"}, nil, &out, &errBuf); code != 0 || !strings.Contains(out.String(), version) {
		t.Fatalf("version failed: code=%d out=%q", code, out.String())
	}

	out.Reset()
	if code := run([]string{"save", "-C", dir, "-m", "before edit"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("save failed: %d %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "Saved ck-0001") {
		t.Fatalf("unexpected save output: %q", out.String())
	}

	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n// broken\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	if code := run([]string{"list", "-C", dir, "--json"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("list failed: %d %s", code, errBuf.String())
	}
	var listed []map[string]any
	if err := json.Unmarshal(out.Bytes(), &listed); err != nil || len(listed) != 1 {
		t.Fatalf("invalid list JSON: %v %s", err, out.String())
	}

	out.Reset()
	if code := run([]string{"diff", "-C", dir, "ck-0001"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("diff failed: %d %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "+// broken") {
		t.Fatalf("diff missing change: %s", out.String())
	}

	out.Reset()
	if code := run([]string{"rewind", "-C", dir, "ck-0001"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("rewind failed: %d %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "Rewound to ck-0001") {
		t.Fatalf("unexpected rewind output: %q", out.String())
	}

	out.Reset()
	if code := run([]string{"init-hook", "--harness", "claude"}, nil, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "PreToolUse") {
		t.Fatalf("init-hook failed: %d %s", code, out.String())
	}

	out.Reset()
	if code := run([]string{"gc", "-C", dir, "--all"}, nil, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "Pruned 2") {
		t.Fatalf("gc failed: %d %s %s", code, out.String(), errBuf.String())
	}
}
