//go:build !windows

package config

func syncWindowsLaunchAtLogin(exe string, enabled bool) error {
	return nil
}
