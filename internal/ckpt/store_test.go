package ckpt

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func initTestRepo(t *testing.T) *Repo {
	t.Helper()
	dir := t.TempDir()
	mustGit(t, dir, "init", "-b", "main")
	mustGit(t, dir, "config", "user.name", "Tester")
	mustGit(t, dir, "config", "user.email", "tester@example.com")

	writeFile(t, filepath.Join(dir, "README.md"), "# Demo\n")
	writeFile(t, filepath.Join(dir, "app.txt"), "v1\n")
	writeFile(t, filepath.Join(dir, ".gitignore"), "ignored.log\n")
	mustGit(t, dir, "add", ".")
	mustGit(t, dir, "commit", "-m", "initial commit")

	repo, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return repo
}

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := runGit(dir, nil, args...)
	if err != nil {
		t.Fatalf("git %v failed: %v", args, err)
	}
	return out
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

func TestSaveListDiffRewindPreservesRealGitIndexAndHead(t *testing.T) {
	repo := initTestRepo(t)
	headBefore := mustGit(t, repo.Root, "rev-parse", "HEAD")

	// Stage a real change in .git/index before any checkpointing so we verify gitckpt NEVER clobbers it.
	writeFile(t, filepath.Join(repo.Root, "staged.txt"), "keep-me-staged\n")
	mustGit(t, repo.Root, "add", "staged.txt")
	stagedBefore := mustGit(t, repo.Root, "diff", "--cached", "--name-only")

	// Also create a gitignored file that must never be deleted by rewind.
	writeFile(t, filepath.Join(repo.Root, "ignored.log"), "build-log\n")

	// Checkpoint 1: clean v1 + staged.txt
	cp1, err := repo.Save(SaveOptions{Message: "baseline"})
	if err != nil {
		t.Fatalf("Save cp1: %v", err)
	}
	if cp1.ID != "ck-0001" {
		t.Fatalf("expected ck-0001, got %s", cp1.ID)
	}

	// Simulate an AI agent editing app.txt, deleting README.md, and creating a nested new file.
	writeFile(t, filepath.Join(repo.Root, "app.txt"), "v2-broken-by-agent\n")
	if err := os.Remove(filepath.Join(repo.Root, "README.md")); err != nil {
		t.Fatalf("remove README: %v", err)
	}
	writeFile(t, filepath.Join(repo.Root, "tmpgen/new_file.txt"), "untracked-agent-file\n")

	// Diff against ck-0001 should show all three changes (including untracked file!).
	diffOut, err := repo.Diff("ck-0001", "", false)
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	for _, want := range []string{"v2-broken-by-agent", "README.md", "tmpgen/new_file.txt"} {
		if !strings.Contains(diffOut, want) {
			t.Fatalf("diff missing %q:\n%s", want, diffOut)
		}
	}

	// Dry-run rewind must report planned changes without mutating disk.
	dry, err := repo.Rewind("ck-0001", RewindOptions{DryRun: true})
	if err != nil {
		t.Fatalf("Rewind dry-run: %v", err)
	}
	if len(dry.RestoredFiles) != 2 || len(dry.RemovedFiles) != 1 {
		t.Fatalf("unexpected dry-run plan: restored=%v removed=%v", dry.RestoredFiles, dry.RemovedFiles)
	}
	if got := readFile(t, filepath.Join(repo.Root, "app.txt")); got != "v2-broken-by-agent\n" {
		t.Fatalf("dry-run mutated app.txt: %q", got)
	}

	// Real rewind restores app.txt + README.md, removes tmpgen/new_file.txt + empty tmpgen/,
	// preserves ignored.log, creates a pre-rewind safety backup, and leaves HEAD + real index untouched!
	res, err := repo.Rewind("ck-0001", RewindOptions{})
	if err != nil {
		t.Fatalf("Rewind: %v", err)
	}
	if res.Backup == nil || res.Backup.Trigger != "pre-rewind" {
		t.Fatalf("expected pre-rewind safety backup, got %+v", res.Backup)
	}
	if got := readFile(t, filepath.Join(repo.Root, "app.txt")); got != "v1\n" {
		t.Fatalf("app.txt not restored: %q", got)
	}
	if got := readFile(t, filepath.Join(repo.Root, "README.md")); got != "# Demo\n" {
		t.Fatalf("README.md not restored: %q", got)
	}
	if _, err := os.Stat(filepath.Join(repo.Root, "tmpgen")); !os.IsNotExist(err) {
		t.Fatalf("expected empty post-checkpoint dir tmpgen to be removed")
	}
	if got := readFile(t, filepath.Join(repo.Root, "ignored.log")); got != "build-log\n" {
		t.Fatalf("ignored.log was modified or removed: %q", got)
	}

	// Verify real Git HEAD, log, and staged index were completely untouched!
	if headAfter := mustGit(t, repo.Root, "rev-parse", "HEAD"); headAfter != headBefore {
		t.Fatalf("HEAD changed: %s -> %s", headBefore, headAfter)
	}
	if stagedAfter := mustGit(t, repo.Root, "diff", "--cached", "--name-only"); stagedAfter != stagedBefore {
		t.Fatalf("real git index mutated: %q -> %q", stagedBefore, stagedAfter)
	}

	// Undo the rewind by rewinding to the automatic safety backup!
	if _, err := repo.Rewind(res.Backup.ID, RewindOptions{NoBackup: true}); err != nil {
		t.Fatalf("undo rewind: %v", err)
	}
	if got := readFile(t, filepath.Join(repo.Root, "app.txt")); got != "v2-broken-by-agent\n" {
		t.Fatalf("undo rewind failed to restore v2: %q", got)
	}
}

func TestSaveIfChangedDeduplicatesAndGCPrunes(t *testing.T) {
	repo := initTestRepo(t)
	cp1, err := repo.Save(SaveOptions{Message: "first", IfChanged: true})
	if err != nil {
		t.Fatalf("Save 1: %v", err)
	}
	if cp1.Skipped {
		t.Fatalf("first save should not be skipped")
	}
	cp2, err := repo.Save(SaveOptions{Message: "dup", IfChanged: true})
	if err != nil {
		t.Fatalf("Save 2: %v", err)
	}
	if !cp2.Skipped || cp2.ID != cp1.ID {
		t.Fatalf("expected skipped matching %s, got %+v", cp1.ID, cp2)
	}

	writeFile(t, filepath.Join(repo.Root, "app.txt"), "v2\n")
	if _, err := repo.Save(SaveOptions{Message: "second", IfChanged: true}); err != nil {
		t.Fatalf("Save 3: %v", err)
	}
	writeFile(t, filepath.Join(repo.Root, "app.txt"), "v3\n")
	if _, err := repo.Save(SaveOptions{Message: "third", IfChanged: true}); err != nil {
		t.Fatalf("Save 4: %v", err)
	}

	pruned, err := repo.GC(1, false)
	if err != nil {
		t.Fatalf("GC: %v", err)
	}
	if pruned != 2 {
		t.Fatalf("expected 2 pruned, got %d", pruned)
	}
	remaining, err := repo.List()
	if err != nil || len(remaining) != 1 || remaining[0].ID != "ck-0003" {
		t.Fatalf("unexpected remaining checkpoints: %+v (err=%v)", remaining, err)
	}
}

func TestHandleHookFiltersToolsAndDeduplicates(t *testing.T) {
	repo := initTestRepo(t)

	// Read-only tool should be ignored.
	outRead, err := HandleHook(repo.Root, strings.NewReader(`{"tool_name":"Read","tool_input":{"file_path":"app.txt"}}`), nil)
	if err != nil {
		t.Fatalf("HandleHook Read: %v", err)
	}
	if outRead.Triggered || !outRead.Skipped {
		t.Fatalf("expected Read tool to be skipped, got %+v", outRead)
	}

	// Mutating Write tool should create a shadow checkpoint.
	outWrite, err := HandleHook(repo.Root, strings.NewReader(`{"tool_name":"Write","tool_input":{"file_path":"app.txt"}}`), nil)
	if err != nil {
		t.Fatalf("HandleHook Write: %v", err)
	}
	if !outWrite.Triggered || outWrite.Skipped || outWrite.Checkpoint == nil {
		t.Fatalf("expected Write tool to trigger checkpoint, got %+v", outWrite)
	}
	if !strings.Contains(outWrite.Checkpoint.Message, "before Write (app.txt)") {
		t.Fatalf("unexpected hook message: %q", outWrite.Checkpoint.Message)
	}

	// Repeated mutating call with unchanged working tree should deduplicate cleanly.
	outDup, err := HandleHook(repo.Root, strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"go test ./..."}}`), nil)
	if err != nil {
		t.Fatalf("HandleHook dup: %v", err)
	}
	if !outDup.Skipped {
		t.Fatalf("expected unchanged workspace hook call to skip duplicate checkpoint")
	}
}
