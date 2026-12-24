package ckpt

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// DefaultMutatingTools lists standard mutating tool names across Claude Code, Codex, and Gemini CLI.
var DefaultMutatingTools = map[string]bool{
	"write":                true,
	"edit":                 true,
	"multiedit":            true,
	"notebookedit":         true,
	"bash":                 true,
	"shell":                true,
	"exec":                 true,
	"apply_patch":          true,
	"write_to_file":        true,
	"replace_file_content": true,
	"run_command":          true,
}

// HookPayload represents the JSON passed on stdin by coding agent PreToolUse hooks.
type HookPayload struct {
	HookEventName string         `json:"hook_event_name"`
	ToolName      string         `json:"tool_name"`
	ToolInput     map[string]any `json:"tool_input"`
	Cwd           string         `json:"cwd"`
	SessionID     string         `json:"session_id"`
}

// HookOutcome summarizes what HandleHook did in response to a PreToolUse event.
type HookOutcome struct {
	ToolName   string      `json:"tool_name"`
	Triggered  bool        `json:"triggered"`
	Skipped    bool        `json:"skipped"`
	Reason     string      `json:"reason,omitempty"`
	Checkpoint *Checkpoint `json:"checkpoint,omitempty"`
}

// HandleHook reads a PreToolUse hook JSON payload from r and creates an --if-changed shadow
// checkpoint before mutating tool calls. It is safe to run in any repo and never modifies staged changes.
func HandleHook(repoDir string, stdin io.Reader, customTools map[string]bool) (*HookOutcome, error) {
	raw, err := io.ReadAll(io.LimitReader(stdin, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("read hook stdin: %w", err)
	}

	var payload HookPayload
	if len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &payload); err != nil {
			return &HookOutcome{
				Triggered: false,
				Skipped:   true,
				Reason:    "unrecognized hook JSON payload",
			}, nil
		}
	}

	toolName := strings.TrimSpace(payload.ToolName)
	allowSet := DefaultMutatingTools
	if len(customTools) > 0 {
		allowSet = customTools
	}
	if toolName != "" && !allowSet[strings.ToLower(toolName)] {
		return &HookOutcome{
			ToolName:  toolName,
			Triggered: false,
			Skipped:   true,
			Reason:    fmt.Sprintf("non-mutating tool %q ignored", toolName),
		}, nil
	}

	targetDir := repoDir
	if targetDir == "" {
		targetDir = payload.Cwd
	}
	repo, err := Open(targetDir)
	if err != nil {
		return &HookOutcome{
			ToolName:  toolName,
			Triggered: false,
			Skipped:   true,
			Reason:    "not inside a git repository",
		}, nil
	}

	msg := buildHookMessage(toolName, payload.ToolInput)
	cp, err := repo.Save(SaveOptions{
		Message:   msg,
		Trigger:   "hook",
		Tool:      toolName,
		IfChanged: true,
	})
	if err != nil {
		return nil, err
	}
	return &HookOutcome{
		ToolName:   toolName,
		Triggered:  true,
		Skipped:    cp.Skipped,
		Checkpoint: cp,
	}, nil
}

func buildHookMessage(toolName string, input map[string]any) string {
	if toolName == "" {
		return "auto before tool"
	}
	for _, key := range []string{"file_path", "path", "TargetFile", "command"} {
		if v, ok := input[key]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				s = strings.TrimSpace(s)
				if len(s) > 48 {
					s = s[:45] + "..."
				}
				return fmt.Sprintf("before %s (%s)", toolName, s)
			}
		}
	}
	return fmt.Sprintf("before %s", toolName)
}

// InitHookSnippet returns a ready-to-paste hook configuration snippet for the requested harness.
func InitHookSnippet(harness string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(harness)) {
	case "claude", "claude-code":
		return `{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Write|Edit|MultiEdit|Bash",
        "hooks": [
          {
            "type": "command",
            "command": "gitckpt hook",
            "timeout": 5
          }
        ]
      }
    ]
  }
}`, nil
	case "codex":
		return `# Add to .codex/hooks.json (or ~/.codex/hooks.json)
{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "shell|apply_patch",
        "hooks": [
          {
            "type": "command",
            "command": "gitckpt hook"
          }
        ]
      }
    ]
  }
}`, nil
	case "gemini", "gemini-cli":
		return `// Add to .gemini/settings.json
{
  "hooks": {
    "BeforeTool": [
      {
        "matcher": "write_file|replace|run_shell_command",
        "hooks": [
          {
            "type": "command",
            "command": "gitckpt hook --tools write_file,replace,run_shell_command"
          }
        ]
      }
    ]
  }
}`, nil
	default:
		return "", fmt.Errorf("unsupported harness %q (supported: claude, codex, gemini)", harness)
	}
}
