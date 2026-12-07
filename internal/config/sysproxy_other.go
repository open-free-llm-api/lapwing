//go:build !darwin && !windows

package config

func fetchOSSystemProxy() systemProxyConfig {
	return systemProxyConfig{}
}
