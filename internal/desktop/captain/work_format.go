package captain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// FormatWorkerPrompt mirrors formatWorkerPrompt in worktree-runner.js: the
// task text, then Done Means, the verification command and the effective
// working directory so the worker knows exactly what done means.
func FormatWorkerPrompt(spec Spec, effectiveCwd string) string {
	sections := []string{strings.TrimSpace(spec.Prompt)}
	if strings.TrimSpace(spec.DoneMeans) != "" {
		sections = append(sections, "## Done Means\n"+strings.TrimSpace(spec.DoneMeans))
	}
	if len(spec.VerifyArgv) > 0 {
		sections = append(sections, "## Verification Command\n`"+FormatVerifyCommand(spec.VerifyArgv)+"`")
	}
	sections = append(sections, "## Working Directory\n`"+effectiveCwd+"`")
	return strings.Join(sections, "\n\n")
}

// FormatVerifyCommand mirrors formatVerifyCommand: a display string only —
// execution never uses it.
func FormatVerifyCommand(argv []string) string {
	quoted := make([]string, len(argv))
	for i, arg := range argv {
		if strings.ContainsAny(arg, " \t") {
			quoted[i] = fmt.Sprintf("%q", arg)
		} else {
			quoted[i] = arg
		}
	}
	return strings.Join(quoted, " ")
}

// FormatRetainedWorktreeNote mirrors formatRetainedWorktreeNote.
func FormatRetainedWorktreeNote(worktree *WorktreeReceipt) string {
	if worktree == nil || !worktree.Retained || worktree.Path == "" {
		return ""
	}
	note := fmt.Sprintf("\n已保留隔离 Worktree：`%s`", worktree.Path)
	if summary := worktreeChangeSummary(worktree); summary != "" {
		note += fmt.Sprintf("（%s）", summary)
	}
	return note
}

// worktreeChangeSummary mirrors formatWorktreeChangeSummary.
func worktreeChangeSummary(worktree *WorktreeReceipt) string {
	parts := []string{}
	if worktree.Branch != "" {
		parts = append(parts, "branch="+worktree.Branch)
	}
	if worktree.Ahead > 0 {
		parts = append(parts, fmt.Sprintf("%d new commit(s)", worktree.Ahead))
	} else if worktree.Head != "" && worktree.BaseSHA != "" && worktree.Head != worktree.BaseSHA {
		parts = append(parts, "HEAD moved from base")
	}
	if worktree.DiffStat != "" {
		parts = append(parts, worktree.DiffStat)
	}
	if len(parts) == 0 {
		return "clean (no commits or file edits)"
	}
	return strings.Join(parts, "; ")
}

// FormatWorkerOutcomeComment mirrors formatWorkerOutcomeComment in
// worktree-runner.js, including the exact Chinese copy the owner reads.
func FormatWorkerOutcomeComment(passed bool, verify *VerifyResult, verifyDisplay, verifyStatus, turnError, dispatchID string, worktree *WorktreeReceipt) string {
	worktreeNote := FormatRetainedWorktreeNote(worktree)
	if verifyStatus == "unsupported" {
		return fmt.Sprintf("当前环境不支持验证：%s%s", verifyDisplay, worktreeNote)
	}
	if verifyStatus == "not_run" {
		return fmt.Sprintf("验证未执行或缺少执行记录：%s。%s%s", verifyDisplay, turnError, worktreeNote)
	}
	if !passed {
		var base string
		if verify != nil {
			tail := verify.Tail
			if tail == "" {
				tail = "(无输出)"
			}
			base = fmt.Sprintf("Worker 实证校验失败（exitCode=%d，命令：`%s`）：\n%s", verify.ExitCode, verifyDisplay, tail)
		} else {
			if turnError == "" {
				turnError = "worker_turn_failed"
			}
			base = fmt.Sprintf("Worker 执行失败：%s", turnError)
		}
		return base + worktreeNote
	}
	var base string
	if verify != nil {
		base = fmt.Sprintf("Worker 实证校验通过（exitCode=0，命令：`%s`）。", verifyDisplay)
	} else {
		base = fmt.Sprintf("Worker 已完成执行（dispatchId=%s）。", dispatchID)
	}
	return base + worktreeNote
}

// EvaluateTurnOutcome mirrors evaluateTurnOutcome in execution-engine.js:
// pass means the worker succeeded and verification passed or was not
// requested.
func EvaluateTurnOutcome(workerSucceeded bool, workerError string, verify *VerifyResult, verifyRequested bool) (passed bool, verifyStatus string, errText string) {
	switch {
	case !verifyRequested:
		verifyStatus = "not_requested"
	case verify == nil:
		verifyStatus = "not_run"
	case verify.Error != "":
		verifyStatus = "error"
	case verify.ExitCode == 0:
		verifyStatus = "passed"
	default:
		verifyStatus = "failed"
	}
	passed = workerSucceeded && (verifyStatus == "not_requested" || verifyStatus == "passed")
	if passed {
		return true, verifyStatus, ""
	}
	if workerSucceeded {
		exitCode := -1
		if verify != nil {
			exitCode = verify.ExitCode
		}
		return false, verifyStatus, fmt.Sprintf("verify_%s(exit=%d)", verifyStatus, exitCode)
	}
	if workerError == "" {
		workerError = "worker_turn_failed"
	}
	return false, verifyStatus, workerError
}

// ComputeTreeDigest mirrors computeTreeDigest in execution-engine.js: prefer
// the tree/commit/head object id, falling back to a sha256 of the evidence.
func ComputeTreeDigest(worktree *WorktreeReceipt, reply string) string {
	if worktree != nil {
		if worktree.Head != "" {
			return "git-head:" + worktree.Head
		}
	}
	fallback, _ := json.Marshal(map[string]string{
		"cwd":   worktreePathOrEmpty(worktree),
		"reply": truncateRunes(reply, 200),
	})
	sum := sha256.Sum256(fallback)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func worktreePathOrEmpty(worktree *WorktreeReceipt) string {
	if worktree == nil {
		return ""
	}
	return worktree.Path
}

func truncateRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

// FormatWorkerPromptSSH extends formatWorkerPrompt for the ssh carrier: the
// worker session is bound to the remote worktree through its mirror, and the
// prompt tells the worker to operate through the rw_* tools against the
// remote path and never to merge or push.
func FormatWorkerPromptSSH(spec Spec, machine *SSHMachine, remoteWorktree string) string {
	sections := []string{strings.TrimSpace(spec.Prompt)}
	if strings.TrimSpace(spec.DoneMeans) != "" {
		sections = append(sections, "## Done Means\n"+strings.TrimSpace(spec.DoneMeans))
	}
	if len(spec.VerifyArgv) > 0 {
		sections = append(sections, "## Verification Command\n`"+FormatVerifyCommand(spec.VerifyArgv)+"`")
	}
	sections = append(sections, "## Remote Worktree\n`"+remoteWorktree+"` on "+machine.Username+"@"+machine.Host)
	sections = append(sections, "This task runs on a remote machine over SSH. Use the rw_* tools (rw_exec, rw_read_file, rw_write_file, rw_edit, rw_list_dir, rw_search) against the remote worktree path above for every file and command operation. Do not merge or push anything.")
	return strings.Join(sections, "\n\n")
}
