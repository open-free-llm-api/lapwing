//go:build !windows

package gateway

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func findPortListeners(port int) []portListener {
	pids := findPortPIDsLsof(port)
	if len(pids) == 0 && runtime.GOOS == "linux" {
		pids = findPortPIDsSS(port)
	}
	if len(pids) == 0 {
		return nil
	}

	res := make([]portListener, 0, len(pids))
	for _, pid := range pids {
		name, cmdline := inspectUnixProcess(pid)
		res = append(res, portListener{
			PID:     pid,
			Name:    name,
			Cmdline: cmdline,
		})
	}
	return res
}

func findPortPIDsLsof(port int) []int {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "lsof", "-t", "-nP", fmt.Sprintf("-iTCP:%d", port), "-sTCP:LISTEN").Output()
	if err != nil {
		return nil
	}
	seen := make(map[int]bool)
	var pids []int
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		pid, err := strconv.Atoi(strings.TrimSpace(line))
		if err == nil && pid > 0 && !seen[pid] {
			seen[pid] = true
			pids = append(pids, pid)
		}
	}
	return pids
}

func findPortPIDsSS(port int) []int {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ss", "-H", "-ltnp", fmt.Sprintf("sport = :%d", port)).Output()
	if err != nil {
		return nil
	}
	seen := make(map[int]bool)
	var pids []int
	text := string(out)
	for {
		idx := strings.Index(text, "pid=")
		if idx == -1 {
			break
		}
		text = text[idx+4:]
		end := 0
		for end < len(text) && text[end] >= '0' && text[end] <= '9' {
			end++
		}
		if end > 0 {
			if pid, err := strconv.Atoi(text[:end]); err == nil && pid > 0 && !seen[pid] {
				seen[pid] = true
				pids = append(pids, pid)
			}
			text = text[end:]
		}
	}
	return pids
}

func inspectUnixProcess(pid int) (name, cmdline string) {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "ps", "-p", strconv.Itoa(pid), "-o", "comm=").Output(); err == nil {
		name = strings.TrimSpace(string(out))
	}
	if out, err := exec.CommandContext(ctx, "ps", "-p", strconv.Itoa(pid), "-o", "command=").Output(); err == nil {
		cmdline = strings.TrimSpace(string(out))
	}
	return name, cmdline
}

func terminateProcess(pid int) error {
	return syscall.Kill(pid, syscall.SIGTERM)
}

func forceKillProcess(pid int) error {
	return syscall.Kill(pid, syscall.SIGKILL)
}

func isProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// ShowDesktopError displays a native OS error alert on desktop startup failure.
func ShowDesktopError(title, message string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	switch runtime.GOOS {
	case "darwin":
		script := fmt.Sprintf("display alert %q message %q as critical", title, message)
		_ = exec.CommandContext(ctx, "osascript", "-e", script).Run()
	case "linux":
		if _, err := exec.LookPath("zenity"); err == nil {
			_ = exec.CommandContext(ctx, "zenity", "--error", "--title", title, "--text", message).Run()
		} else if _, err := exec.LookPath("kdialog"); err == nil {
			_ = exec.CommandContext(ctx, "kdialog", "--error", message, "--title", title).Run()
		}
	}
}
