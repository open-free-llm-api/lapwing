//go:build !windows

package agent

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const cliPathCacheTTL = 30 * time.Second

var (
	cliPathCacheMu        sync.Mutex
	cliPathCacheDirs      []string
	cliPathCacheExpiresAt time.Time
	cliPathCacheShell     string
	cliPathCacheValid     bool
	cliPathCacheGen       uint64
)

// ResetCLISearchCache clears the cached system PATH directories.
func ResetCLISearchCache() {
	cliPathCacheMu.Lock()
	cliPathCacheDirs = nil
	cliPathCacheExpiresAt = time.Time{}
	cliPathCacheShell = ""
	cliPathCacheValid = false
	cliPathCacheGen++
	cliPathCacheMu.Unlock()
}

func isShellPathProbeDisabled() bool {
	v := strings.TrimSpace(os.Getenv("GATEWAY_DISABLE_SHELL_PATH_PROBE"))
	return v == "1" || strings.EqualFold(v, "true")
}

func resolveLoginShellPath() string {
	if sh := strings.TrimSpace(os.Getenv("SHELL")); sh != "" {
		return sh
	}
	if runtime.GOOS == "darwin" {
		return "/bin/zsh"
	}
	if _, err := os.Stat("/bin/bash"); err == nil {
		return "/bin/bash"
	}
	return "/bin/sh"
}

// getSystemUserPATHDirs probes the user's login shell PATH with a 30s cache and 1500ms timeout.
func getSystemUserPATHDirs() []string {
	if isShellPathProbeDisabled() {
		return nil
	}

	shell := resolveLoginShellPath()
	now := time.Now()

	cliPathCacheMu.Lock()
	if cliPathCacheValid && now.Before(cliPathCacheExpiresAt) && cliPathCacheShell == shell {
		cached := append([]string(nil), cliPathCacheDirs...)
		cliPathCacheMu.Unlock()
		return cached
	}
	gen := cliPathCacheGen
	cliPathCacheMu.Unlock()

	dirs := probeUnixLoginShellPATH(shell)

	cliPathCacheMu.Lock()
	if cliPathCacheGen == gen {
		cliPathCacheDirs = append([]string(nil), dirs...)
		cliPathCacheExpiresAt = time.Now().Add(cliPathCacheTTL)
		cliPathCacheShell = shell
		cliPathCacheValid = true
	}
	cliPathCacheMu.Unlock()

	return dirs
}

func probeUnixLoginShellPATH(shell string) []string {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()

	var cmd *exec.Cmd
	if strings.EqualFold(filepath.Base(shell), "fish") {
		cmd = exec.CommandContext(ctx, shell, "-lc", "string join : $PATH")
	} else {
		cmd = exec.CommandContext(ctx, shell, "-lc", `printf %s "$PATH"`)
	}
	cmd.Stdin = nil
	cmd.Stderr = io.Discard

	out, err := cmd.Output()
	if err != nil {
		return nil
	}

	raw := strings.TrimRight(string(out), "\r\n")
	if strings.Contains(raw, "\n") {
		lines := strings.Split(raw, "\n")
		raw = ""
		for i := len(lines) - 1; i >= 0; i-- {
			trimmed := strings.TrimSpace(lines[i])
			if trimmed != "" {
				raw = trimmed
				break
			}
		}
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}

	parts := filepath.SplitList(raw)
	dirs := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || p == "." {
			continue
		}
		clean := filepath.Clean(p)
		if !seen[clean] {
			seen[clean] = true
			dirs = append(dirs, clean)
		}
	}
	return dirs
}
