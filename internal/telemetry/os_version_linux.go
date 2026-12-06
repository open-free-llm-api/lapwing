//go:build linux

package telemetry

import (
	"io"
	"os"
)

func platformOSVersion() string {
	f, err := os.Open("/etc/os-release")
	if err != nil {
		return ""
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 8192))
	if err != nil {
		return ""
	}
	return parseLinuxOSRelease(string(data))
}
