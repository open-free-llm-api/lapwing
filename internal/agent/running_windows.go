//go:build windows

package agent

import (
	"context"
	"encoding/csv"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func isRunningProcessProbeDisabled() bool {
	v := strings.TrimSpace(os.Getenv("GATEWAY_DISABLE_RUNNING_PROCESS_PROBE"))
	return v == "1" || strings.EqualFold(v, "true")
}

// detectRunningAgentSessions runs a single hidden tasklist probe to count
// running CLI sessions for codex, claude, opencode, agy, openclaw, and hermes.
func detectRunningAgentSessions() map[string]int {
	if isRunningProcessProbeDisabled() {
		return map[string]int{}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "tasklist", "/FO", "CSV", "/NH")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.Stdin = nil
	cmd.Stderr = io.Discard

	out, err := cmd.Output()
	if err != nil {
		return map[string]int{}
	}

	return parseWindowsTasklistRunningAgents(string(out), os.Getpid())
}

// parseWindowsTasklistRunningAgents parses `tasklist /FO CSV /NH` output into per-agent session counts.
func parseWindowsTasklistRunningAgents(output string, selfPID int) map[string]int {
	counts := make(map[string]int)
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}

		r := csv.NewReader(strings.NewReader(line))
		rec, err := r.Read()
		if err != nil || len(rec) < 2 {
			continue
		}

		pid, err := strconv.Atoi(strings.TrimSpace(rec[1]))
		if err != nil || pid <= 0 || (selfPID > 0 && pid == selfPID) {
			continue
		}

		switch strings.ToLower(strings.TrimSpace(rec[0])) {
		case "codex.exe":
			counts["codex"]++
		case "claude.exe":
			counts["claude"]++
		case "opencode.exe":
			counts["opencode"]++
		case "agy.exe", "antigravity-cli.exe":
			counts["agy"]++
		case "openclaw.exe":
			counts["openclaw"]++
		case "hermes.exe":
			counts["hermes"]++
		case "pi.exe":
			counts["pi"]++
		}
	}
	return counts
}
