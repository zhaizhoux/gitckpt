# gitckpt

**Zero-dependency shadow-Git checkpoints and instant rewind for AI coding agents — without touching `HEAD`, your staging index, or `git stash`.**

[中文文档](README_CN.md)

When Claude Code, OpenAI Codex, Gemini CLI, or Cursor rewrites multiple files across a repository, rewinding a bad edit shouldn't require messy `git stash` gymnastics or polluting your commit history. `gitckpt` stores lightweight snapshots inside Git's own object database under `refs/gitckpt/checkpoints/*` using an isolated temporary `GIT_INDEX_FILE`—leaving your branch, staged changes, and `.gitignore` rules 100% untouched.

## Core Features

- **Zero-Pollution Shadow Snapshots (`save`)** — Captures modified tracked files, deleted files, and new untracked files in ~20 ms using native Git plumbing (`GIT_INDEX_FILE` + `write-tree` + `commit-tree`) without altering `HEAD`, `git log`, `.git/index`, or `git stash`.
- **Safe Instant Rewind with Auto-Backup (`rewind`)** — Restores modified/deleted files and removes post-checkpoint generated files while automatically saving a `pre-rewind` safety snapshot first (so even a rewind can be undone with one command).
- **Drop-In `PreToolUse` Agent Hook (`hook` & `init-hook`)** — Reads Claude Code, Codex, and Gemini CLI hook JSON on stdin, filters to mutating tools (`Write`, `Edit`, `Bash`, `apply_patch`), and deduplicates unchanged working trees automatically (`--if-changed`).
- **Full Working-Tree Diffs Including Untracked Files (`diff`)** — Compares any checkpoint against the live workspace (including newly created untracked files) or diffs two checkpoints directly.
- **Single Static Go Binary, Zero Dependencies** — Pure Go 1.22+ standard library + `git`; clean lifecycle pruning via `gitckpt gc --keep N`.

## Quick Start

Install with Go:

```bash
go install github.com/zhaizhoux/gitckpt/cmd/gitckpt@v0.1.0
```

Or build from source:

```bash
git clone https://github.com/zhaizhoux/gitckpt.git
cd gitckpt && go build -o /usr/local/bin/gitckpt ./cmd/gitckpt
```

Wire automatic checkpoints before every agent file edit or shell command:

```bash
gitckpt init-hook --harness claude   # also supports --harness codex | gemini
```

## Real CLI Output

```text
$ gitckpt save -m "before agent refactor"
Saved ck-0001 (main, 0 changed file(s)) — before agent refactor

$ gitckpt list
ID        TIMESTAMP (UTC)      BRANCH      TRIGGER      FILES  MESSAGE
------------------------------------------------------------------------------
ck-0002   2026-12-24 14:46:14  main        hook             2  before Write (main.go)
ck-0001   2026-12-24 14:46:14  main        manual           0  before agent refactor

$ gitckpt diff ck-0001 --stat
 main.go     | 2 +-
 scratch.txt | 1 +
 2 files changed, 2 insertions(+), 1 deletion(-)

$ gitckpt rewind ck-0001
Rewound to ck-0001 (before agent refactor)
  safety backup: ck-0002 (undo with `gitckpt rewind ck-0002`)
  restored: 1 file(s) | removed: 1 file(s)
    ~ main.go
    - scratch.txt
```

## Commands

| Command | Description |
| --- | --- |
| `gitckpt save [-m "msg"] [--if-changed] [--json]` | Create a shadow checkpoint of the current working tree |
| `gitckpt list [-n 20] [--json]` | List shadow checkpoints newest-first |
| `gitckpt diff [id] [id2] [--stat]` | Diff a checkpoint against the live working tree (or between two checkpoints) |
| `gitckpt rewind <id\|latest\|prev> [--dry-run] [--keep-untracked] [--no-backup]` | Restore workspace to a checkpoint with automatic `pre-rewind` backup |
| `gitckpt hook [--tools list] [--json]` | `PreToolUse` hook handler reading agent JSON on stdin |
| `gitckpt init-hook --harness claude\|codex\|gemini` | Print ready-to-paste hook configuration |
| `gitckpt gc [--keep 20 \| --all]` | Prune older shadow checkpoint refs |

## Architecture & Comparison

```text
Working Tree -> temp GIT_INDEX_FILE -> git write-tree -> git commit-tree -> refs/gitckpt/checkpoints/ck-XXXX
(HEAD, refs/heads/*, .git/index, refs/stash, and .gitignore'd files are never modified)
```

| Capability | `git stash` | WIP commits on branch | `gitckpt` |
| --- | --- | --- | --- |
| Keeps `git log` & `HEAD` completely clean | Yes | No | Yes |
| Preserves your staged `.git/index` changes | No (resets index) | No | Yes (isolated temp index) |
| Captures & cleans up untracked new files | Only with `-u` | Only after `git add` | Automatic (`.gitignore`-aware) |
| Safe undo of a rewind (`pre-rewind` backup) | No | Manual reflog | Automatic |
| Built-in Claude Code / Codex / Gemini hook | No | No | Yes (`gitckpt hook`) |

## Development

```bash
go vet ./...
go test -v -race ./...
go build ./cmd/gitckpt
```

## License

[MIT](LICENSE)
