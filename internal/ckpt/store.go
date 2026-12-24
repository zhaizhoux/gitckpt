package ckpt

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	refPrefix       = "refs/gitckpt/checkpoints/"
	metaTrailerMark = "\n---gitckpt-meta---\n"
)

// Checkpoint represents a single immutable shadow-git snapshot of the workspace.
type Checkpoint struct {
	ID           string    `json:"id"`
	Seq          int       `json:"seq"`
	Ref          string    `json:"ref"`
	CommitSHA    string    `json:"commit_sha"`
	TreeSHA      string    `json:"tree_sha"`
	CreatedAt    time.Time `json:"created_at"`
	Branch       string    `json:"branch"`
	HeadSHA      string    `json:"head_sha,omitempty"`
	Trigger      string    `json:"trigger"`
	Message      string    `json:"message"`
	Tool         string    `json:"tool,omitempty"`
	ChangedFiles int       `json:"changed_files"`
	Skipped      bool      `json:"skipped,omitempty"`
}

// SaveOptions controls checkpoint creation behavior.
type SaveOptions struct {
	Message   string
	Trigger   string // "manual", "hook", "pre-rewind"
	Tool      string
	IfChanged bool // skip creating a new checkpoint when tree matches the latest checkpoint
}

// RewindOptions controls workspace rollback behavior.
type RewindOptions struct {
	DryRun        bool
	KeepUntracked bool
	NoBackup      bool
}

// RewindResult summarizes what a rewind changed (or would change under DryRun).
type RewindResult struct {
	Target         Checkpoint  `json:"target"`
	Backup         *Checkpoint `json:"backup,omitempty"`
	RestoredFiles  []string    `json:"restored_files"`
	RemovedFiles   []string    `json:"removed_files"`
	DryRun         bool        `json:"dry_run"`
	AlreadyMatches bool        `json:"already_matches"`
}

type commitMeta struct {
	ID           string    `json:"id"`
	Seq          int       `json:"seq"`
	CreatedAt    time.Time `json:"created_at"`
	Branch       string    `json:"branch"`
	HeadSHA      string    `json:"head_sha,omitempty"`
	Trigger      string    `json:"trigger"`
	Message      string    `json:"message"`
	Tool         string    `json:"tool,omitempty"`
	ChangedFiles int       `json:"changed_files"`
}

// Save captures the current working tree as a shadow checkpoint under refs/gitckpt/checkpoints/.
func (r *Repo) Save(opts SaveOptions) (*Checkpoint, error) {
	treeSHA, err := r.SnapshotWorkingTree()
	if err != nil {
		return nil, err
	}

	existing, err := r.List()
	if err != nil {
		return nil, err
	}

	var prev *Checkpoint
	maxSeq := 0
	if len(existing) > 0 {
		prev = &existing[0]
		maxSeq = prev.Seq
	}

	if opts.IfChanged && prev != nil && prev.TreeSHA == treeSHA {
		skipped := *prev
		skipped.Skipped = true
		return &skipped, nil
	}

	changedCount := 0
	if prev != nil {
		if diffFiles, derr := r.DiffNameOnly(prev.TreeSHA, treeSHA, ""); derr == nil {
			changedCount = len(diffFiles)
		}
	} else if headTree, herr := r.headTreeSHA(); herr == nil && headTree != "" {
		if diffFiles, derr := r.DiffNameOnly(headTree, treeSHA, ""); derr == nil {
			changedCount = len(diffFiles)
		}
	}

	seq := maxSeq + 1
	id := fmt.Sprintf("ck-%04d", seq)
	trigger := opts.Trigger
	if trigger == "" {
		trigger = "manual"
	}
	msg := strings.TrimSpace(opts.Message)
	if msg == "" {
		msg = "checkpoint"
	}

	meta := commitMeta{
		ID:           id,
		Seq:          seq,
		CreatedAt:    time.Now().UTC().Truncate(time.Second),
		Branch:       r.CurrentBranch(),
		HeadSHA:      r.HeadSHA(),
		Trigger:      trigger,
		Message:      msg,
		Tool:         opts.Tool,
		ChangedFiles: changedCount,
	}
	metaBytes, err := json.Marshal(meta)
	if err != nil {
		return nil, err
	}
	commitBody := fmt.Sprintf("[%s] %s%s%s\n", id, msg, metaTrailerMark, string(metaBytes))

	args := []string{"commit-tree", treeSHA}
	if prev != nil {
		args = append(args, "-p", prev.CommitSHA)
	}
	commitOut, err := runGitStdin(r.Root, r.baseEnv(""), commitBody, args...)
	if err != nil {
		return nil, fmt.Errorf("create shadow commit: %w", err)
	}
	commitSHA := strings.TrimSpace(commitOut)

	ref := refPrefix + id
	if _, err := runGit(r.Root, r.baseEnv(""), "update-ref", ref, commitSHA); err != nil {
		return nil, fmt.Errorf("store checkpoint ref: %w", err)
	}

	return &Checkpoint{
		ID:           id,
		Seq:          seq,
		Ref:          ref,
		CommitSHA:    commitSHA,
		TreeSHA:      treeSHA,
		CreatedAt:    meta.CreatedAt,
		Branch:       meta.Branch,
		HeadSHA:      meta.HeadSHA,
		Trigger:      meta.Trigger,
		Message:      meta.Message,
		Tool:         meta.Tool,
		ChangedFiles: meta.ChangedFiles,
	}, nil
}

func (r *Repo) headTreeSHA() (string, error) {
	out, err := runGit(r.Root, r.baseEnv(""), "rev-parse", "HEAD^{tree}")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// List returns all shadow checkpoints sorted newest-first (descending Seq).
func (r *Repo) List() ([]Checkpoint, error) {
	out, err := runGit(
		r.Root,
		r.baseEnv(""),
		"for-each-ref",
		"--format=%(refname)%00%(objectname)%00%(tree)%00%(contents)%1e",
		refPrefix,
	)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(out) == "" {
		return nil, nil
	}

	var checkpoints []Checkpoint
	for _, rec := range strings.Split(out, "\x1e") {
		rec = strings.TrimLeft(rec, "\r\n")
		if rec == "" {
			continue
		}
		fields := strings.SplitN(rec, "\x00", 4)
		if len(fields) != 4 {
			continue
		}
		ref, commitSHA, treeSHA, body := fields[0], fields[1], fields[2], fields[3]
		cp := parseCheckpoint(ref, commitSHA, treeSHA, body)
		checkpoints = append(checkpoints, cp)
	}

	sort.Slice(checkpoints, func(i, j int) bool {
		if checkpoints[i].Seq != checkpoints[j].Seq {
			return checkpoints[i].Seq > checkpoints[j].Seq
		}
		return checkpoints[i].CreatedAt.After(checkpoints[j].CreatedAt)
	})
	return checkpoints, nil
}

func parseCheckpoint(ref, commitSHA, treeSHA, body string) Checkpoint {
	id := strings.TrimPrefix(ref, refPrefix)
	cp := Checkpoint{
		ID:        id,
		Ref:       ref,
		CommitSHA: commitSHA,
		TreeSHA:   treeSHA,
		Trigger:   "manual",
	}
	if idx := strings.Index(body, metaTrailerMark); idx >= 0 {
		rawJSON := strings.TrimSpace(body[idx+len(metaTrailerMark):])
		var meta commitMeta
		if err := json.Unmarshal([]byte(rawJSON), &meta); err == nil {
			cp.ID = meta.ID
			cp.Seq = meta.Seq
			cp.CreatedAt = meta.CreatedAt
			cp.Branch = meta.Branch
			cp.HeadSHA = meta.HeadSHA
			cp.Trigger = meta.Trigger
			cp.Message = meta.Message
			cp.Tool = meta.Tool
			cp.ChangedFiles = meta.ChangedFiles
			return cp
		}
	}
	if seq, err := strconv.Atoi(strings.TrimPrefix(id, "ck-")); err == nil {
		cp.Seq = seq
	}
	cp.Message = strings.TrimSpace(strings.SplitN(body, "\n", 2)[0])
	return cp
}

// Resolve finds a checkpoint by exact ID ("ck-0003"), numeric suffix ("3"), "latest", or "prev".
func (r *Repo) Resolve(selector string) (*Checkpoint, error) {
	all, err := r.List()
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, errors.New("no checkpoints found (run `gitckpt save` first)")
	}
	sel := strings.TrimSpace(selector)
	if sel == "" || sel == "latest" {
		return &all[0], nil
	}
	if sel == "prev" || sel == "previous" {
		if len(all) < 2 {
			return nil, errors.New("fewer than 2 checkpoints available for `prev`")
		}
		return &all[1], nil
	}
	if n, err := strconv.Atoi(sel); err == nil {
		sel = fmt.Sprintf("ck-%04d", n)
	}
	for i := range all {
		if all[i].ID == sel || strings.HasPrefix(all[i].CommitSHA, sel) {
			return &all[i], nil
		}
	}
	return nil, fmt.Errorf("checkpoint %q not found", selector)
}

// Diff returns unified diff (or --stat) between selectorA and selectorB (or live working tree if selectorB == "").
func (r *Repo) Diff(selectorA, selectorB string, statOnly bool) (string, error) {
	cpA, err := r.Resolve(selectorA)
	if err != nil {
		return "", err
	}
	var treeB string
	if selectorB == "" {
		treeB, err = r.SnapshotWorkingTree()
		if err != nil {
			return "", err
		}
	} else {
		cpB, err := r.Resolve(selectorB)
		if err != nil {
			return "", err
		}
		treeB = cpB.TreeSHA
	}

	args := []string{"diff"}
	if statOnly {
		args = append(args, "--stat")
	}
	args = append(args, cpA.TreeSHA, treeB)
	return runGit(r.Root, r.baseEnv(""), args...)
}

// Rewind restores the workspace to the state captured in selector, leaving .git/index and HEAD untouched.
func (r *Repo) Rewind(selector string, opts RewindOptions) (*RewindResult, error) {
	target, err := r.Resolve(selector)
	if err != nil {
		return nil, err
	}
	currentTree, err := r.SnapshotWorkingTree()
	if err != nil {
		return nil, err
	}

	if currentTree == target.TreeSHA {
		return &RewindResult{
			Target:         *target,
			DryRun:         opts.DryRun,
			AlreadyMatches: true,
		}, nil
	}

	// Files added after target (present in currentTree, absent from target.TreeSHA).
	addedAfter, err := r.DiffNameOnly(target.TreeSHA, currentTree, "A")
	if err != nil {
		return nil, err
	}
	// Files modified, deleted, or type-changed relative to target (must be checked out from target).
	restored, err := r.DiffNameOnly(target.TreeSHA, currentTree, "MDTC")
	if err != nil {
		return nil, err
	}

	var toRemove []string
	if !opts.KeepUntracked {
		toRemove = addedAfter
	}

	res := &RewindResult{
		Target:        *target,
		RestoredFiles: restored,
		RemovedFiles:  toRemove,
		DryRun:        opts.DryRun,
	}
	if opts.DryRun {
		return res, nil
	}

	if !opts.NoBackup {
		backup, berr := r.Save(SaveOptions{
			Message:   fmt.Sprintf("pre-rewind before %s", target.ID),
			Trigger:   "pre-rewind",
			IfChanged: true,
		})
		if berr != nil {
			return nil, fmt.Errorf("create pre-rewind safety checkpoint: %w", berr)
		}
		res.Backup = backup
	}

	if err := r.CheckoutTreeToWorktree(target.TreeSHA); err != nil {
		return nil, err
	}

	for _, rel := range toRemove {
		abs := filepath.Join(r.Root, filepath.FromSlash(rel))
		if err := os.Remove(abs); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("remove post-checkpoint file %s: %w", rel, err)
		}
		RemoveEmptyParents(r.Root, filepath.Dir(abs))
	}

	return res, nil
}

// GC deletes older checkpoint refs, keeping the newest keep entries (or all when dropAll is true).
func (r *Repo) GC(keep int, dropAll bool) (int, error) {
	all, err := r.List()
	if err != nil {
		return 0, err
	}
	if !dropAll && (keep < 0 || len(all) <= keep) {
		return 0, nil
	}
	start := keep
	if dropAll {
		start = 0
	}
	deleted := 0
	for _, cp := range all[start:] {
		if _, err := runGit(r.Root, r.baseEnv(""), "update-ref", "-d", cp.Ref); err != nil {
			return deleted, fmt.Errorf("delete ref %s: %w", cp.Ref, err)
		}
		deleted++
	}
	return deleted, nil
}
