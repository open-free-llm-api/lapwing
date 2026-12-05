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
)

type portListener struct {
	PID     int
	Name    string
	Cmdline string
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
		listeners := findPortListeners(port)
		var foreign []portListener
		selfPID := os.Getpid()
		for _, pl := range listeners {
			if pl.PID <= 0 || pl.PID == selfPID {
				continue
			}
			foreign = append(foreign, pl)
		}
		if len(foreign) > 0 {
			return nil, fmt.Errorf("port %s is already in use by another process (%s); close it or change the gateway port: %w", g.Addr, formatListeners(foreign), err)
		}
		return nil, fmt.Errorf("port %s is already in use by another process: %w", g.Addr, err)
	}

	log.Printf("[Gateway] found existing Lapwing instance on port %d, requesting graceful shutdown", port)
	requestLocalGatewayStop(port)
	if ln2, ok := g.waitAndListen(1800 * time.Millisecond); ok {
		log.Printf("[Gateway] previous Lapwing instance exited cleanly, reclaimed %s", g.Addr)
		return ln2, nil
	}

	// Graceful stop timed out; locate external listener PIDs (never self) to terminate.
	listeners := findPortListeners(port)
	var targets []portListener
	selfPID := os.Getpid()
	for _, pl := range listeners {
		if pl.PID <= 0 || pl.PID == selfPID {
			continue
		}
		targets = append(targets, pl)
	}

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

func probeLocalGatewayHealth(port int) bool {
	client := &http.Client{Timeout: 800 * time.Millisecond}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/api/health", port))
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var payload map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return false
	}
	status, _ := payload["status"].(string)
	_, hasPort := payload["port"]
	return status == "ok" && hasPort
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
