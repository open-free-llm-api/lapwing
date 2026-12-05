//go:build !windows

package agent

import (
	"context"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func isRunningProcessProbeDisabled() bool {
	v := strings.TrimSpace(os.Getenv("GATEWAY_DISABLE_RUNNING_PROCESS_PROBE"))
	return v == "1" || strings.EqualFold(v, "true")
}

// detectRunningAgentSessions runs a single short-timed ps probe to count
// running CLI sessions for codex, claude, opencode, agy, openclaw, and hermes.
func detectRunningAgentSessions() map[string]int {
	if isRunningProcessProbeDisabled() {
		return map[string]int{}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "ps", "-eo", "pid=,comm=,args=")
	cmd.Stdin = nil
	cmd.Stderr = io.Discard

	out, err := cmd.Output()
	if err != nil {
		return map[string]int{}
	}

	return parseUnixPSRunningAgents(string(out), os.Getpid())
}

// parseUnixPSRunningAgents parses `ps -eo pid=,comm=,args=` output into per-agent session counts.
func parseUnixPSRunningAgents(output string, selfPID int) map[string]int {
	counts := make(map[string]int)
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}

		pidEnd := strings.IndexAny(line, " \t")
		if pidEnd <= 0 {
			continue
		}
		pid, err := strconv.Atoi(line[:pidEnd])
		if err != nil || pid <= 0 || (selfPID > 0 && pid == selfPID) {
			continue
		}

		rest := strings.TrimLeft(line[pidEnd:], " \t")
		if rest == "" {
			continue
		}

		var comm, args string
		if commEnd := strings.IndexAny(rest, " \t"); commEnd < 0 {
			comm = rest
		} else {
			comm = rest[:commEnd]
			args = strings.TrimLeft(rest[commEnd:], " \t")
		}

		if agentID := matchRunningAgentProcess(comm, args); agentID != "" {
			counts[agentID]++
		}
	}
	return counts
}

// matchRunningAgentProcess classifies a Unix process into codex, claude, opencode, agy, openclaw, or hermes,
// returning "" for unrelated processes, helpers, proxies, zombies, and inspection commands.
func matchRunningAgentProcess(comm, args string) string {
	trimComm := strings.TrimSpace(comm)
	trimArgs := strings.TrimSpace(args)
	if trimComm == "" && trimArgs == "" {
		return ""
	}

	lowerComm := strings.ToLower(trimComm)
	lowerArgs := strings.ToLower(trimArgs)
	lowerJoined := strings.TrimSpace(lowerComm + " " + lowerArgs)

	// Exclude zombie/defunct processes.
	if strings.Contains(lowerJoined, "<defunct>") ||
		strings.Contains(lowerJoined, "[defunct]") ||
		strings.Contains(lowerComm, "defunct") ||
		lowerArgs == "defunct" ||
		strings.Contains(lowerJoined, "(zombie)") ||
		strings.Contains(lowerComm, "zombie") ||
		(strings.HasPrefix(trimComm, "(") && strings.HasSuffix(trimComm, ")") && (trimArgs == "" || trimArgs == "-")) {
		return ""
	}

	// Always exclude known gateway/helper/MCP false positives.
	for _, excluded := range []string{
		"lapwing",
		"codex-code-mode-host",
		"mcp-server",
		"claude helper",
	} {
		if strings.Contains(lowerJoined, excluded) {
			return ""
		}
	}

	argTokens := splitCommandFields(trimArgs)
	commBase := normalizeProcBasename(trimComm)
	arg0 := ""
	arg0Base := ""
	if len(argTokens) > 0 {
		arg0 = argTokens[0]
		arg0Base = normalizeProcBasename(arg0)
	}

	// Exclude inspection utilities and shell wrappers (including `sh -c`/`zsh -c` probes).
	if isExcludedToolOrShell(commBase) || isExcludedToolOrShell(arg0Base) {
		return ""
	}

	if id := matchAgentBinaryName(commBase); id != "" {
		return id
	}
	if id := matchAgentBinaryName(arg0Base); id != "" {
		return id
	}
	if matchesClaudeNativeVersionPath(trimComm) || matchesClaudeNativeVersionPath(arg0) {
		return "claude"
	}
	if matchesAgyNativePath(trimComm) || matchesAgyNativePath(arg0) {
		return "agy"
	}

	if isJSRuntimeName(commBase) || isJSRuntimeName(arg0Base) {
		return matchJSRuntimeAgentArgs(argTokens, trimArgs)
	}
	if isPythonRuntimeName(commBase) || isPythonRuntimeName(arg0Base) {
		return matchPythonRuntimeAgentArgs(argTokens, trimArgs)
	}

	return ""
}

func isExcludedToolOrShell(base string) bool {
	switch base {
	case "grep", "egrep", "fgrep", "rg",
		"ps", "lsof", "pgrep", "pkill",
		"awk", "gawk", "mawk", "sed", "gsed",
		"sh", "zsh", "bash", "dash", "fish", "ksh", "csh", "tcsh":
		return true
	default:
		return false
	}
}

func matchAgentBinaryName(base string) string {
	switch base {
	case "codex":
		return "codex"
	case "claude":
		return "claude"
	case "opencode":
		return "opencode"
	case "agy", "antigravity-cli":
		return "agy"
	case "openclaw":
		return "openclaw"
	case "hermes":
		return "hermes"
	case "pi":
		return "pi"
	default:
		return ""
	}
}

func isJSRuntimeName(base string) bool {
	switch base {
	case "node", "nodejs", "bun", "deno":
		return true
	default:
		return false
	}
}

func normalizeSlashLower(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, `"'`)
	s = strings.ReplaceAll(s, "\\", "/")
	return strings.ToLower(s)
}

func normalizeProcBasename(token string) string {
	norm := normalizeSlashLower(token)
	norm = strings.TrimRight(norm, "/")
	if norm == "" {
		return ""
	}
	if idx := strings.LastIndex(norm, "/"); idx >= 0 {
		norm = norm[idx+1:]
	}
	return strings.TrimSuffix(norm, ".exe")
}

func matchesClaudeNativeVersionPath(s string) bool {
	return strings.Contains(normalizeSlashLower(s), "/claude/versions/")
}

func matchesAgyNativePath(s string) bool {
	norm := normalizeSlashLower(s)
	return strings.Contains(norm, "/.gemini/antigravity-cli/bin/agy") ||
		strings.Contains(norm, "/antigravity-cli/versions/")
}

func containsPackagePath(normPath, pkg string) bool {
	return strings.Contains(normPath, "/"+pkg+"/") ||
		strings.HasSuffix(normPath, "/"+pkg) ||
		strings.HasPrefix(normPath, pkg+"/") ||
		normPath == pkg
}

func matchJSPackagePath(token string) string {
	norm := normalizeSlashLower(token)
	switch {
	case containsPackagePath(norm, "@openai/codex"):
		return "codex"
	case containsPackagePath(norm, "@anthropic-ai/claude-code"):
		return "claude"
	case containsPackagePath(norm, "opencode-ai"):
		return "opencode"
	case containsPackagePath(norm, "@google/antigravity-cli"):
		return "agy"
	case containsPackagePath(norm, "openclaw"):
		return "openclaw"
	case containsPackagePath(norm, "@earendil-works/pi-coding-agent"),
		containsPackagePath(norm, "@mariozechner/pi-coding-agent"):
		return "pi"
	default:
		return ""
	}
}

func matchJSRuntimeAgentArgs(argTokens []string, rawArgs string) string {
	startIdx := 0
	if len(argTokens) > 0 && isJSRuntimeName(normalizeProcBasename(argTokens[0])) {
		startIdx = 1
	}

	skipNext := false
	for i := startIdx; i < len(argTokens); i++ {
		tok := argTokens[i]
		if skipNext {
			skipNext = false
			continue
		}
		if strings.HasPrefix(tok, "-") {
			if tok == "-e" || tok == "--eval" || tok == "-p" || tok == "--print" ||
				tok == "-r" || tok == "--require" || tok == "--import" || tok == "--loader" {
				skipNext = true
			}
			continue
		}
		if id := matchJSPackagePath(tok); id != "" {
			return id
		}
		if id := matchAgentBinaryName(normalizeProcBasename(tok)); id != "" {
			return id
		}
		break
	}

	// Fallback for unquoted paths containing spaces (e.g. /Users/John Doe/.../@google/antigravity-cli/...).
	normRaw := normalizeSlashLower(rawArgs)
	for _, pkg := range []struct {
		pattern string
		agentID string
	}{
		{"/@openai/codex/", "codex"},
		{"/@anthropic-ai/claude-code/", "claude"},
		{"/opencode-ai/", "opencode"},
		{"/@google/antigravity-cli/", "agy"},
		{"/openclaw/", "openclaw"},
		{"/@earendil-works/pi-coding-agent/", "pi"},
		{"/@mariozechner/pi-coding-agent/", "pi"},
	} {
		if strings.Contains(normRaw, pkg.pattern) {
			return pkg.agentID
		}
	}
	return ""
}

func isPythonRuntimeName(base string) bool {
	if base == "python" || base == "python3" {
		return true
	}
	if strings.HasPrefix(base, "python3.") {
		rest := strings.TrimPrefix(base, "python3.")
		if rest != "" {
			_, err := strconv.Atoi(rest)
			return err == nil
		}
	}
	return false
}

func matchPythonRuntimeAgentArgs(argTokens []string, rawArgs string) string {
	startIdx := 0
	if len(argTokens) > 0 && isPythonRuntimeName(normalizeProcBasename(argTokens[0])) {
		startIdx = 1
	}

	skipNext := false
	expectModule := false
	for i := startIdx; i < len(argTokens); i++ {
		tok := argTokens[i]
		if skipNext {
			skipNext = false
			continue
		}
		if expectModule {
			mod := strings.ToLower(strings.TrimSpace(tok))
			if mod == "hermes_agent" || strings.HasPrefix(mod, "hermes_agent.") {
				return "hermes"
			}
			return ""
		}
		if strings.HasPrefix(tok, "-") {
			if tok == "-c" || strings.HasPrefix(tok, "-c") {
				return ""
			}
			if tok == "-m" {
				expectModule = true
				continue
			}
			if tok == "-W" || tok == "-X" || tok == "--check-hash-based-pycs" {
				skipNext = true
			}
			continue
		}
		norm := normalizeSlashLower(tok)
		if containsPackagePath(norm, "hermes_agent") ||
			containsPackagePath(norm, "hermes-agent") ||
			matchAgentBinaryName(normalizeProcBasename(tok)) == "hermes" {
			return "hermes"
		}
		break
	}

	normRaw := normalizeSlashLower(rawArgs)
	if strings.Contains(normRaw, "/hermes_agent/") || strings.Contains(normRaw, "/hermes-agent/") {
		return "hermes"
	}
	return ""
}

func splitCommandFields(s string) []string {
	var fields []string
	var cur strings.Builder
	var quote byte
	inToken := false

	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
				continue
			}
			if ch == '\\' && quote == '"' && i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '\\') {
				i++
				cur.WriteByte(s[i])
				continue
			}
			cur.WriteByte(ch)
			continue
		}
		if ch == '\'' || ch == '"' {
			quote = ch
			inToken = true
			continue
		}
		if ch == ' ' || ch == '\t' {
			if inToken {
				fields = append(fields, cur.String())
				cur.Reset()
				inToken = false
			}
			continue
		}
		cur.WriteByte(ch)
		inToken = true
	}
	if inToken {
		fields = append(fields, cur.String())
	}
	return fields
}
