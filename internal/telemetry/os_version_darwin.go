//go:build darwin

package telemetry

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

func platformOSVersion() string {
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, "sw_vers", "-productVersion").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
