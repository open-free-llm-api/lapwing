package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/cloud"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/server"
)

type portListener struct {
	PID     int
	Name    string
	Cmdline string
}

type localGatewayInfo struct {
	Port    string
	Version string
	Commit  string
}

// IsNewerVersion reports whether currentVersion is strictly greater than runningVersion
// according to SemVer 2.0.0 precedence. Invalid or empty versions fail closed (false).
func IsNewerVersion(currentVersion, runningVersion string) bool {
	cur, err := server.ParseSemVer(currentVersion)
	if err != nil {
		return false
	}
	run, err := server.ParseSemVer(runningVersion)
	if err != nil {
		return false
	}
	return server.CompareSemVer(cur, run) > 0
}

func hasDeepLinkArg(args []string) bool {
	prefix := strings.ToLower(cloud.DeepLinkScheme) + "://"
	for _, arg := range args {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(arg)), prefix) {
			return true
		}
	}
	return false
}

func resolveLocalGatewayPort(configPath string) int {
	portStr := config.DefaultPort
	if cfg, err := config.LoadConfig(configPath); err == nil && cfg != nil && strings.TrimSpace(cfg.Port) != "" {
		portStr = strings.TrimSpace(cfg.Port)
	} else if envPort := strings.TrimSpace(os.Getenv("PORT")); envPort != "" {
		portStr = envPort
	}
	if port, err := strconv.Atoi(portStr); err == nil && port > 0 && port <= 65535 {
		return port
	}
	fallback, _ := strconv.Atoi(config.DefaultPort)
	return fallback
}

// ReclaimOlderDesktopInstance checks before acquiring the desktop single-instance lock whether
// an older Lapwing version is already running on the configured gateway port.
//
// When a strictly older Lapwing instance is detected (and the launch is not a lapwing:// deep-link
// handoff), it requests graceful shutdown via /api/gateway/stop and waits for the old process to
// exit completely (freeing both the TCP port and the desktop single-instance lock) before falling
// back to SIGTERM/SIGKILL.
//
// Return values:
//   - ("", nil): no older version needed to be replaced (normal startup or same/newer instance).
//   - (oldVersion, nil): older version was stopped cleanly and the new version can take over.
//   - (oldVersion, err): an older version was detected but could not be stopped; caller should
//     alert the user to quit the older version manually instead of silently waking it.
func ReclaimOlderDesktopInstance(configPath, currentVersion string, args []string) (upgradedFrom string, err error) {
	if hasDeepLinkArg(args) {
		return "", nil
	}
	port := resolveLocalGatewayPort(configPath)
	if port <= 0 {
		return "", nil
	}
	return reclaimOlderInstanceOnPortWithTimeouts(port, currentVersion, 4500*time.Millisecond, 2000*time.Millisecond, 1500*time.Millisecond)
}

func reclaimOlderInstanceOnPortWithTimeouts(port int, currentVersion string, gracefulWait, termWait, killWait time.Duration) (upgradedFrom string, err error) {
	info, ok := probeLocalGatewayInfo(port)
	if !ok {
		return "", nil
	}
	if !IsNewerVersion(currentVersion, info.Version) {
		return "", nil
	}

	log.Printf("[Gateway] newer Lapwing (%s) detected older running instance (%s) on port %d, requesting graceful handoff", currentVersion, info.Version, port)

	targets := findExternalPortListeners(port)
	pids := make([]int, 0, len(targets))
	for _, pl := range targets {
		pids = append(pids, pl.PID)
	}

	requestLocalGatewayStop(port)
	if waitForOldInstanceExit(port, pids, gracefulWait) {
		log.Printf("[Gateway] older Lapwing (%s) exited cleanly for upgrade to %s", info.Version, currentVersion)
		return info.Version, nil
	}

	// Re-scan in case listeners changed before escalating to OS signals.
	if len(targets) == 0 {
		targets = findExternalPortListeners(port)
		pids = pids[:0]
		for _, pl := range targets {
			pids = append(pids, pl.PID)
		}
	}
	if len(targets) == 0 {
		return info.Version, fmt.Errorf("older Lapwing (%s) on port %d did not exit in time", info.Version, port)
	}

	for _, pl := range targets {
		if !isProcessAlive(pl.PID) {
			continue
		}
		log.Printf("[Gateway] older Lapwing (%s, pid=%d) did not exit in time, terminating", listenerDisplayName(pl), pl.PID)
		_ = terminateProcess(pl.PID)
	}
	if waitForOldInstanceExit(port, pids, termWait) {
		log.Printf("[Gateway] terminated older Lapwing (%s) for upgrade to %s", info.Version, currentVersion)
		return info.Version, nil
	}

	for _, pl := range targets {
		if !isProcessAlive(pl.PID) {
			continue
		}
		log.Printf("[Gateway] older Lapwing (%s, pid=%d) did not exit after terminate, force killing", listenerDisplayName(pl), pl.PID)
		_ = forceKillProcess(pl.PID)
	}
	if waitForOldInstanceExit(port, pids, killWait) {
		log.Printf("[Gateway] force killed older Lapwing (%s) for upgrade to %s", info.Version, currentVersion)
		return info.Version, nil
	}

	log.Printf("[Gateway] failed to stop older Lapwing (%s) on port %d", info.Version, port)
	return info.Version, fmt.Errorf("failed to stop older Lapwing (%s, %s) on port %d", info.Version, formatListeners(targets), port)
}

func findExternalPortListeners(port int) []portListener {
	listeners := findPortListeners(port)
	var external []portListener
	selfPID := os.Getpid()
	for _, pl := range listeners {
		if pl.PID <= 0 || pl.PID == selfPID {
			continue
		}
		external = append(external, pl)
	}
	return external
}

func waitForOldInstanceExit(port int, pids []int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		allExited := true
		if len(pids) > 0 {
			for _, pid := range pids {
				if isProcessAlive(pid) {
					allExited = false
					break
				}
			}
		} else {
			ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
			if err != nil {
				allExited = false
			} else {
				_ = ln.Close()
			}
		}
		if allExited && !probeLocalGatewayHealth(port) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// ListenOrReclaim binds the gateway TCP port. If already in use:
//   - When /api/health confirms an existing Lapwing instance, requests graceful stop via
//     /api/gateway/stop and falls back to SIGTERM/SIGKILL if it fails to exit.
//   - When held by a third-party process, returns an error with process details without killing it.
func (g *Gateway) ListenOrReclaim() (net.Listener, error) {
	ln, err := g.Listen()
	if err == nil {
		return ln, nil
	}
	if !isAddrInUse(err) {
		return nil, err
	}

	_, portStr, splitErr := net.SplitHostPort(g.Addr)
	if splitErr != nil || portStr == "" {
		return nil, err
	}
	port, convErr := strconv.Atoi(portStr)
	if convErr != nil || port <= 0 {
		return nil, err
	}

	log.Printf("[Gateway] port %s is already in use, inspecting listener", g.Addr)

	// Only reclaim the port when /api/health confirms the listener is a Lapwing instance.
	if !probeLocalGatewayHealth(port) {
		foreign := findExternalPortListeners(port)
		if len(foreign) > 0 {
			return nil, fmt.Errorf("port %s is already in use by another process (%s); close it or change the gateway port: %w", g.Addr, formatListeners(foreign), err)
		}
		return nil, fmt.Errorf("port %s is already in use by another process: %w", g.Addr, err)
	}

	log.Printf("[Gateway] found existing Lapwing instance on port %d, requesting graceful shutdown", port)
	requestLocalGatewayStop(port)
	if ln2, ok := g.waitAndListen(3000 * time.Millisecond); ok {
		log.Printf("[Gateway] previous Lapwing instance exited cleanly, reclaimed %s", g.Addr)
		return ln2, nil
	}

	// Graceful stop timed out; locate external listener PIDs (never self) to terminate.
	targets := findExternalPortListeners(port)

	if len(targets) == 0 {
		return nil, fmt.Errorf("port %s is still in use and no external listener process was found: %w", g.Addr, err)
	}

	for _, pl := range targets {
		log.Printf("[Gateway] previous Lapwing instance did not exit in time, terminating (%s, pid=%d)", listenerDisplayName(pl), pl.PID)
		_ = terminateProcess(pl.PID)
	}
	if ln2, ok := g.waitAndListen(2000 * time.Millisecond); ok {
		log.Printf("[Gateway] terminated previous Lapwing instance (%s), reclaimed %s", formatListeners(targets), g.Addr)
		return ln2, nil
	}

	for _, pl := range targets {
		log.Printf("[Gateway] process (%s, pid=%d) did not exit in time, force killing", listenerDisplayName(pl), pl.PID)
		_ = forceKillProcess(pl.PID)
	}
	if ln2, ok := g.waitAndListen(1500 * time.Millisecond); ok {
		log.Printf("[Gateway] force killed previous Lapwing instance (%s), reclaimed %s", formatListeners(targets), g.Addr)
		return ln2, nil
	}

	return nil, fmt.Errorf("failed to reclaim port %s after terminating previous Lapwing process (%s): %w", g.Addr, formatListeners(targets), err)
}

func (g *Gateway) waitAndListen(timeout time.Duration) (net.Listener, bool) {
	deadline := time.Now().Add(timeout)
	for {
		if ln, err := g.Listen(); err == nil {
			return ln, true
		}
		if time.Now().After(deadline) {
			return nil, false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func isAddrInUse(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.EADDRINUSE) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "address already in use") ||
		strings.Contains(msg, "only one usage of each socket address")
}

func probeLocalGatewayInfo(port int) (localGatewayInfo, bool) {
	client := &http.Client{Timeout: 600 * time.Millisecond}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/api/health", port))
	if err != nil {
		return localGatewayInfo{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return localGatewayInfo{}, false
	}
	var payload map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return localGatewayInfo{}, false
	}
	status, _ := payload["status"].(string)
	rawPort, hasPort := payload["port"]
	if status != "ok" || !hasPort {
		return localGatewayInfo{}, false
	}
	ver, _ := payload["version"].(string)
	commit, _ := payload["commit"].(string)
	return localGatewayInfo{
		Port:    fmt.Sprint(rawPort),
		Version: strings.TrimSpace(ver),
		Commit:  strings.TrimSpace(commit),
	}, true
}

func probeLocalGatewayHealth(port int) bool {
	_, ok := probeLocalGatewayInfo(port)
	return ok
}

func requestLocalGatewayStop(port int) {
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/api/gateway/stop", port), nil)
	if err != nil {
		return
	}
	client := &http.Client{Timeout: 1200 * time.Millisecond}
	resp, err := client.Do(req)
	if err == nil && resp != nil {
		_ = resp.Body.Close()
	}
}

func listenerDisplayName(pl portListener) string {
	if pl.Name != "" {
		return pl.Name
	}
	if pl.Cmdline != "" {
		return pl.Cmdline
	}
	return "unknown"
}

func formatListeners(list []portListener) string {
	parts := make([]string, 0, len(list))
	for _, pl := range list {
		parts = append(parts, fmt.Sprintf("%s PID=%d", listenerDisplayName(pl), pl.PID))
	}
	return strings.Join(parts, ", ")
}
