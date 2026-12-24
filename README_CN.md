# gitckpt

**面向 AI 编程 Agent 的零依赖影子 Git 检查点与秒级回退工具——不改动 `HEAD`、不破坏暂存区（`.git/index`）、不污染 `git stash` 与提交历史。**

[English Documentation](README.md)

当 Claude Code、OpenAI Codex、Gemini CLI 或 Cursor 在仓库中连续修改多个文件时，一旦 Agent 改坏代码，使用 `git stash` 或临时提交既容易覆盖暂存区又会弄脏分支历史。`gitckpt` 基于 Git 原生底层命令（临时 `GIT_INDEX_FILE` + `write-tree` + `commit-tree`）将快照存入 `refs/gitckpt/checkpoints/*`，完整记录已跟踪修改与新增未跟踪文件，并支持一步安全回退与防误回退自动备份。

## 核心特性

- **零污染影子快照（`save`）**：~20ms 捕获工作区全部修改、删除与新增文件，完全不碰 `HEAD`、`git log`、已暂存 `.git/index` 与 `git stash`。
- **防误操作安全回退（`rewind`）**：恢复被改/被删文件并清理检查点之后生成的多余文件；回退前自动创建 `pre-rewind` 备份，回退错了也能一键撤回。
- **开箱即用 `PreToolUse` 钩子（`hook` / `init-hook`）**：解析 Claude Code / Codex / Gemini CLI 钩子 stdin JSON，仅在写文件或执行命令前自动创建去重检查点（`--if-changed`）。
- **完整工作区对比（`diff`）**：支持检查点与当前工作区（含未跟踪新文件）或任意两个检查点之间的统一 diff / `--stat`。
- **单二进制零依赖（Go 1.22+）**：纯 Go 标准库实现，自带 `gitckpt gc --keep N` 清理旧引用。

## 快速开始

```bash
go install github.com/zhaizhoux/gitckpt/cmd/gitckpt@v0.1.0
gitckpt init-hook --harness claude   # 同时支持 codex 与 gemini
```

## 真实 CLI 运行示例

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

## 架构概览

```text
工作区 -> 临时 GIT_INDEX_FILE -> git write-tree -> git commit-tree -> refs/gitckpt/checkpoints/ck-XXXX
```

完整命令说明与对比表请参阅 [README.md](README.md)。

## 许可证

[MIT](LICENSE)
