//go:build darwin

package config

import (
	"context"
	"os/exec"
	"time"
)

func fetchOSSystemProxy() systemProxyConfig {
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--proxy").Output()
	if err != nil {
		return systemProxyConfig{}
	}
	return parseDarwinScutilProxy(string(out))
}
