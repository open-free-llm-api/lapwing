//go:build windows

package gateway

import (
	"context"
	"encoding/csv"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

func hideWindowCmd(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd
}

func findPortListeners(port int) []portListener {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := hideWindowCmd(ctx, "netstat", "-ano", "-p", "tcp").Output()
	if err != nil {
		return nil
	}
	suffix := fmt.Sprintf(":%d", port)
	seen := make(map[int]bool)
	var pids []int
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		if !strings.EqualFold(fields[0], "TCP") || !strings.EqualFold(fields[3], "LISTENING") {
			continue
		}
		if !strings.HasSuffix(fields[1], suffix) {
			continue
		}
		pid, err := strconv.Atoi(fields[4])
		if err == nil && pid > 0 && !seen[pid] {
			seen[pid] = true
			pids = append(pids, pid)
		}
	}
	if len(pids) == 0 {
		return nil
	}
	res := make([]portListener, 0, len(pids))
	for _, pid := range pids {
		name := inspectWindowsProcessName(pid)
		res = append(res, portListener{PID: pid, Name: name})
	}
	return res
}

func inspectWindowsProcessName(pid int) string {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	out, err := hideWindowCmd(ctx, "tasklist", "/FI", fmt.Sprintf("PID eq %d", pid), "/FO", "CSV", "/NH").Output()
	if err != nil {
		return ""
	}
	r := csv.NewReader(strings.NewReader(strings.TrimSpace(string(out))))
	rec, err := r.Read()
	if err != nil || len(rec) == 0 {
		return ""
	}
	return strings.TrimSpace(rec[0])
}

func terminateProcess(pid int) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return hideWindowCmd(ctx, "taskkill", "/PID", strconv.Itoa(pid), "/T").Run()
}

func forceKillProcess(pid int) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return hideWindowCmd(ctx, "taskkill", "/F", "/PID", strconv.Itoa(pid), "/T").Run()
}

func isProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	const processSynchronize = 0x00100000
	h, err := syscall.OpenProcess(processSynchronize, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	state, err := syscall.WaitForSingleObject(h, 0)
	return err == nil && state == syscall.WAIT_TIMEOUT
}

// ShowDesktopError displays a native Windows MessageBox alert on desktop startup failure.
func ShowDesktopError(title, message string) {
	user32 := syscall.NewLazyDLL("user32.dll")
	msgBox := user32.NewProc("MessageBoxW")
	tPtr, err1 := syscall.UTF16PtrFromString(title)
	mPtr, err2 := syscall.UTF16PtrFromString(message)
	if err1 != nil || err2 != nil {
		return
	}
	const mbOK = 0x00000000
	const mbIconError = 0x00000010
	_, _, _ = msgBox.Call(0, uintptr(unsafe.Pointer(mPtr)), uintptr(unsafe.Pointer(tPtr)), uintptr(mbOK|mbIconError))
}
