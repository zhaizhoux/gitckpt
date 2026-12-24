package ckpt

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Repo holds resolved Git repository paths used by all plumbing operations.
type Repo struct {
	Root   string
	GitDir string
}

// Open locates the Git repository enclosing dir (or current working directory if empty).
func Open(dir string) (*Repo, error) {
	if dir == "" {
		var err error
		dir, err = os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("getwd: %w", err)
		}
	}
	rootOut, err := runGit(dir, nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("not inside a git repository: %w", err)
	}
	gitDirOut, err := runGit(dir, nil, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, fmt.Errorf("resolve git dir: %w", err)
	}
	return &Repo{
		Root:   strings.TrimSpace(rootOut),
		GitDir: strings.TrimSpace(gitDirOut),
	}, nil
}

func runGit(dir string, extraEnv []string, args ...string) (string, error) {
	return runGitStdin(dir, extraEnv, "", args...)
}

func runGitStdin(dir string, extraEnv []string, stdin string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return stdout.String(), fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return stdout.String(), nil
}

func (r *Repo) baseEnv(indexFile string) []string {
	env := []string{
		"GIT_DIR=" + r.GitDir,
		"GIT_WORK_TREE=" + r.Root,
		"GIT_AUTHOR_NAME=gitckpt",
		"GIT_AUTHOR_EMAIL=gitckpt@local",
		"GIT_COMMITTER_NAME=gitckpt",
		"GIT_COMMITTER_EMAIL=gitckpt@local",
	}
	if indexFile != "" {
		env = append(env, "GIT_INDEX_FILE="+indexFile)
	}
	return env
}

func newTempIndexPath() (string, error) {
	f, err := os.CreateTemp("", "gitckpt-index-*")
	if err != nil {
		return "", err
	}
	p := f.Name()
	_ = f.Close()
	// Git expects either a valid index or a non-existent path; remove the 0-byte placeholder.
	_ = os.Remove(p)
	return p, nil
}

// CurrentBranch returns the active branch name, or "HEAD" when detached / unborn.
func (r *Repo) CurrentBranch() string {
	out, err := runGit(r.Root, nil, "symbolic-ref", "--short", "HEAD")
	if err == nil {
		if name := strings.TrimSpace(out); name != "" {
			return name
		}
	}
	return "HEAD"
}

// HeadSHA returns the short HEAD commit SHA, or "" for an unborn repository.
func (r *Repo) HeadSHA() string {
	out, err := runGit(r.Root, nil, "rev-parse", "--short=12", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// SnapshotWorkingTree captures the entire working tree (tracked edits + untracked non-ignored files)
// into a Git tree object using an isolated temporary GIT_INDEX_FILE, leaving .git/index untouched.
func (r *Repo) SnapshotWorkingTree() (string, error) {
	tmpIdx, err := newTempIndexPath()
	if err != nil {
		return "", fmt.Errorf("create temp index: %w", err)
	}
	defer func() { _ = os.Remove(tmpIdx) }()

	env := r.baseEnv(tmpIdx)
	if _, err := runGit(r.Root, env, "add", "-A", "--", "."); err != nil {
		return "", fmt.Errorf("stage working tree into shadow index: %w", err)
	}
	treeOut, err := runGit(r.Root, env, "write-tree")
	if err != nil {
		return "", fmt.Errorf("write shadow tree: %w", err)
	}
	return strings.TrimSpace(treeOut), nil
}

// TreeHasFiles reports whether treeSHA contains at least one entry.
func (r *Repo) TreeHasFiles(treeSHA string) (bool, error) {
	out, err := runGit(r.Root, r.baseEnv(""), "ls-tree", "--name-only", treeSHA)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) != "", nil
}

// CheckoutTreeToWorktree restores all files in treeSHA into Repo.Root without touching .git/index.
func (r *Repo) CheckoutTreeToWorktree(treeSHA string) error {
	hasFiles, err := r.TreeHasFiles(treeSHA)
	if err != nil {
		return err
	}
	if !hasFiles {
		return nil
	}
	tmpIdx, err := newTempIndexPath()
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmpIdx) }()

	env := r.baseEnv(tmpIdx)
	if _, err := runGit(r.Root, env, "checkout", treeSHA, "--", "."); err != nil {
		return fmt.Errorf("checkout shadow tree: %w", err)
	}
	return nil
}

// DiffNameStatus returns file paths changed between treeA and treeB matching filter (e.g. "A", "MDTC").
func (r *Repo) DiffNameOnly(treeA, treeB, diffFilter string) ([]string, error) {
	args := []string{"diff-tree", "-r", "--name-only", "-z"}
	if diffFilter != "" {
		args = append(args, "--diff-filter="+diffFilter)
	}
	args = append(args, treeA, treeB)
	out, err := runGit(r.Root, r.baseEnv(""), args...)
	if err != nil {
		return nil, err
	}
	if out == "" {
		return nil, nil
	}
	parts := strings.Split(out, "\x00")
	var files []string
	for _, p := range parts {
		if p != "" {
			files = append(files, p)
		}
	}
	return files, nil
}

// RemoveEmptyParents removes empty directories upward from startDir while staying strictly inside root.
func RemoveEmptyParents(root, startDir string) {
	cleanRoot := filepath.Clean(root)
	cur := filepath.Clean(startDir)
	for cur != cleanRoot && strings.HasPrefix(cur, cleanRoot+string(filepath.Separator)) {
		err := os.Remove(cur)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				cur = filepath.Dir(cur)
				continue
			}
			return
		}
		cur = filepath.Dir(cur)
	}
}
