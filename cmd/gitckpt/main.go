package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/zhaizhoux/gitckpt/internal/ckpt"
)

const version = "0.1.0"

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stdout)
		return 0
	}

	cmd := args[0]
	rest := args[1:]

	switch cmd {
	case "-h", "--help", "help":
		printUsage(stdout)
		return 0
	case "-v", "--version", "version":
		fmt.Fprintf(stdout, "gitckpt %s\n", version)
		return 0
	case "save":
		return runSave(rest, stdout, stderr)
	case "list", "ls":
		return runList(rest, stdout, stderr)
	case "diff":
		return runDiff(rest, stdout, stderr)
	case "rewind", "restore":
		return runRewind(rest, stdout, stderr)
	case "hook":
		return runHook(rest, stdin, stdout, stderr)
	case "init-hook":
		return runInitHook(rest, stdout, stderr)
	case "gc":
		return runGC(rest, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "gitckpt: unknown command %q\n\n", cmd)
		printUsage(stderr)
		return 2
	}
}

func printUsage(w io.Writer) {
	fmt.Fprint(w, `gitckpt — zero-dependency shadow-git checkpoints and instant rewind for AI coding agents

Usage:
  gitckpt <command> [flags]

Commands:
  save       Capture a shadow checkpoint (tracked + untracked files, zero git-index mutation)
  list       List checkpoints newest-first
  diff       Show diff from a checkpoint to the live working tree (or between two checkpoints)
  rewind     Restore working tree to a checkpoint (auto-saves a pre-rewind safety backup)
  hook       PreToolUse hook handler (reads Claude Code / Codex / Gemini hook JSON on stdin)
  init-hook  Print ready-to-paste hook config for claude, codex, or gemini
  gc         Prune older shadow checkpoints

Examples:
  gitckpt save -m "before agent refactor"
  gitckpt list
  gitckpt diff ck-0001 --stat
  gitckpt rewind ck-0001
  gitckpt init-hook --harness claude
`)
}

func writeJSON(w io.Writer, v any) int {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return 1
	}
	return 0
}

func runSave(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("save", flag.ContinueOnError)
	fs.SetOutput(stderr)
	msg := fs.String("m", "", "Checkpoint message")
	ifChanged := fs.Bool("if-changed", false, "Skip if working tree matches latest checkpoint")
	repoDir := fs.String("C", "", "Repository path (default: current directory)")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	repo, err := ckpt.Open(*repoDir)
	if err != nil {
		fmt.Fprintf(stderr, "gitckpt: %v\n", err)
		return 1
	}
	cp, err := repo.Save(ckpt.SaveOptions{
		Message:   *msg,
		Trigger:   "manual",
		IfChanged: *ifChanged,
	})
	if err != nil {
		fmt.Fprintf(stderr, "gitckpt: %v\n", err)
		return 1
	}
	if *asJSON {
		return writeJSON(stdout, cp)
	}
	if cp.Skipped {
		fmt.Fprintf(stdout, "Unchanged (matches %s)\n", cp.ID)
		return 0
	}
	fmt.Fprintf(stdout, "Saved %s (%s, %d changed file(s)) — %s\n", cp.ID, cp.Branch, cp.ChangedFiles, cp.Message)
	return 0
}

func runList(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repoDir := fs.String("C", "", "Repository path (default: current directory)")
	limit := fs.Int("n", 20, "Maximum checkpoints to display (0 = all)")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	repo, err := ckpt.Open(*repoDir)
	if err != nil {
		fmt.Fprintf(stderr, "gitckpt: %v\n", err)
		return 1
	}
	all, err := repo.List()
	if err != nil {
		fmt.Fprintf(stderr, "gitckpt: %v\n", err)
		return 1
	}
	if *limit > 0 && len(all) > *limit {
		all = all[:*limit]
	}
	if *asJSON {
		if all == nil {
			all = []ckpt.Checkpoint{}
		}
		return writeJSON(stdout, all)
	}
	if len(all) == 0 {
		fmt.Fprintln(stdout, "No checkpoints yet. Run `gitckpt save -m \"...\"` to create one.")
		return 0
	}

	fmt.Fprintf(stdout, "%-8s  %-19s  %-10s  %-10s  %6s  %s\n", "ID", "TIMESTAMP (UTC)", "BRANCH", "TRIGGER", "FILES", "MESSAGE")
	fmt.Fprintln(stdout, strings.Repeat("-", 78))
	for _, cp := range all {
		ts := cp.CreatedAt.UTC().Format("2006-01-02 15:04:05")
		branch := cp.Branch
		if len(branch) > 10 {
			branch = branch[:9] + "…"
		}
		fmt.Fprintf(stdout, "%-8s  %-19s  %-10s  %-10s  %6d  %s\n", cp.ID, ts, branch, cp.Trigger, cp.ChangedFiles, cp.Message)
	}
	return 0
}

func normalizeFlagArgs(args []string, valueFlags map[string]bool) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			flags = append(flags, a)
			name := strings.TrimLeft(a, "-")
			if !strings.Contains(name, "=") && valueFlags[name] && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		pos = append(pos, a)
	}
	return append(flags, pos...)
}

func runDiff(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("diff", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repoDir := fs.String("C", "", "Repository path (default: current directory)")
	statOnly := fs.Bool("stat", false, "Show diffstat summary only")
	if err := fs.Parse(normalizeFlagArgs(args, map[string]bool{"C": true})); err != nil {
		return 2
	}
	pos := fs.Args()
	selA := "latest"
	selB := ""
	if len(pos) >= 1 {
		selA = pos[0]
	}
	if len(pos) >= 2 {
		selB = pos[1]
	}

	repo, err := ckpt.Open(*repoDir)
	if err != nil {
		fmt.Fprintf(stderr, "gitckpt: %v\n", err)
		return 1
	}
	out, err := repo.Diff(selA, selB, *statOnly)
	if err != nil {
		fmt.Fprintf(stderr, "gitckpt: %v\n", err)
		return 1
	}
	if strings.TrimSpace(out) == "" {
		fmt.Fprintln(stdout, "No differences.")
		return 0
	}
	fmt.Fprint(stdout, out)
	return 0
}

func runRewind(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("rewind", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repoDir := fs.String("C", "", "Repository path (default: current directory)")
	dryRun := fs.Bool("dry-run", false, "Preview files to restore/remove without modifying workspace")
	keepUntracked := fs.Bool("keep-untracked", false, "Keep files created after the target checkpoint")
	noBackup := fs.Bool("no-backup", false, "Skip automatic pre-rewind safety checkpoint")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(normalizeFlagArgs(args, map[string]bool{"C": true})); err != nil {
		return 2
	}
	sel := "latest"
	if fs.NArg() >= 1 {
		sel = fs.Arg(0)
	}

	repo, err := ckpt.Open(*repoDir)
	if err != nil {
		fmt.Fprintf(stderr, "gitckpt: %v\n", err)
		return 1
	}
	res, err := repo.Rewind(sel, ckpt.RewindOptions{
		DryRun:        *dryRun,
		KeepUntracked: *keepUntracked,
		NoBackup:      *noBackup,
	})
	if err != nil {
		fmt.Fprintf(stderr, "gitckpt: %v\n", err)
		return 1
	}
	if *asJSON {
		return writeJSON(stdout, res)
	}
	if res.AlreadyMatches {
		fmt.Fprintf(stdout, "Working tree already matches %s.\n", res.Target.ID)
		return 0
	}
	verb := "Rewound to"
	if res.DryRun {
		verb = "Dry-run rewind to"
	}
	fmt.Fprintf(stdout, "%s %s (%s)\n", verb, res.Target.ID, res.Target.Message)
	if res.Backup != nil {
		fmt.Fprintf(stdout, "  safety backup: %s (undo with `gitckpt rewind %s`)\n", res.Backup.ID, res.Backup.ID)
	}
	fmt.Fprintf(stdout, "  restored: %d file(s) | removed: %d file(s)\n", len(res.RestoredFiles), len(res.RemovedFiles))
	for _, f := range res.RestoredFiles {
		fmt.Fprintf(stdout, "    ~ %s\n", f)
	}
	for _, f := range res.RemovedFiles {
		fmt.Fprintf(stdout, "    - %s\n", f)
	}
	return 0
}

func runHook(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("hook", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repoDir := fs.String("C", "", "Repository path (default: payload cwd or current directory)")
	toolsCSV := fs.String("tools", "", "Comma-separated tool names to checkpoint before")
	asJSON := fs.Bool("json", false, "Emit JSON outcome on stdout")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	var custom map[string]bool
	if strings.TrimSpace(*toolsCSV) != "" {
		custom = make(map[string]bool)
		for _, part := range strings.Split(*toolsCSV, ",") {
			if p := strings.ToLower(strings.TrimSpace(part)); p != "" {
				custom[p] = true
			}
		}
	}

	outcome, err := ckpt.HandleHook(*repoDir, stdin, custom)
	if err != nil {
		// Fail-open gracefully so an unexpected git error does not lock up the agent.
		fmt.Fprintf(stderr, "gitckpt hook warning: %v\n", err)
		return 0
	}
	if *asJSON {
		return writeJSON(stdout, outcome)
	}
	return 0
}

func runInitHook(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("init-hook", flag.ContinueOnError)
	fs.SetOutput(stderr)
	harness := fs.String("harness", "claude", "Target agent harness: claude, codex, or gemini")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	snippet, err := ckpt.InitHookSnippet(*harness)
	if err != nil {
		fmt.Fprintf(stderr, "gitckpt: %v\n", err)
		return 2
	}
	fmt.Fprintln(stdout, snippet)
	return 0
}

func runGC(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("gc", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repoDir := fs.String("C", "", "Repository path (default: current directory)")
	keep := fs.Int("keep", 20, "Number of most recent checkpoints to keep")
	dropAll := fs.Bool("all", false, "Delete all shadow checkpoints")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	repo, err := ckpt.Open(*repoDir)
	if err != nil {
		fmt.Fprintf(stderr, "gitckpt: %v\n", err)
		return 1
	}
	deleted, err := repo.GC(*keep, *dropAll)
	if err != nil {
		fmt.Fprintf(stderr, "gitckpt: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Pruned %d checkpoint(s).\n", deleted)
	return 0
}
