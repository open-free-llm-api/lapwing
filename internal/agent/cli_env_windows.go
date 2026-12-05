//go:build windows

package agent

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows/registry"
)

const cliPathCacheTTL = 30 * time.Second

var (
	cliPathCacheMu        sync.Mutex
	cliPathCacheDirs      []string
	cliPathCacheExpiresAt time.Time
	cliPathCacheValid     bool
	cliPathCacheGen       uint64
)

// ResetCLISearchCache clears the cached system PATH directories.
func ResetCLISearchCache() {
	cliPathCacheMu.Lock()
	cliPathCacheDirs = nil
	cliPathCacheExpiresAt = time.Time{}
	cliPathCacheValid = false
	cliPathCacheGen++
	cliPathCacheMu.Unlock()
}

func isShellPathProbeDisabled() bool {
	v := strings.TrimSpace(os.Getenv("GATEWAY_DISABLE_SHELL_PATH_PROBE"))
	return v == "1" || strings.EqualFold(v, "true")
}

// getSystemUserPATHDirs reads expanded User and System PATH values from the Windows registry with a 30s cache.
func getSystemUserPATHDirs() []string {
	if isShellPathProbeDisabled() {
		return nil
	}

	now := time.Now()
	cliPathCacheMu.Lock()
	if cliPathCacheValid && now.Before(cliPathCacheExpiresAt) {
		cached := append([]string(nil), cliPathCacheDirs...)
		cliPathCacheMu.Unlock()
		return cached
	}
	gen := cliPathCacheGen
	cliPathCacheMu.Unlock()

	dirs := probeWindowsRegistryPATH()

	cliPathCacheMu.Lock()
	if cliPathCacheGen == gen {
		cliPathCacheDirs = append([]string(nil), dirs...)
		cliPathCacheExpiresAt = time.Now().Add(cliPathCacheTTL)
		cliPathCacheValid = true
	}
	cliPathCacheMu.Unlock()

	return dirs
}

func probeWindowsRegistryPATH() []string {
	var dirs []string
	seen := make(map[string]bool)
	appendExpanded := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		if expanded, err := registry.ExpandString(raw); err == nil && strings.TrimSpace(expanded) != "" {
			raw = expanded
		}
		for _, p := range filepath.SplitList(raw) {
			p = strings.TrimSpace(p)
			if p == "" || p == "." {
				continue
			}
			clean := filepath.Clean(p)
			key := strings.ToLower(clean)
			if !seen[key] {
				seen[key] = true
				dirs = append(dirs, clean)
			}
		}
	}

	if userPath := readRegistryPathValue(registry.CURRENT_USER, `Environment`, "Path"); userPath != "" {
		appendExpanded(userPath)
	}
	if sysPath := readRegistryPathValue(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`, "Path"); sysPath != "" {
		appendExpanded(sysPath)
	}
	return dirs
}

func readRegistryPathValue(root registry.Key, subKey, valueName string) string {
	k, err := registry.OpenKey(root, subKey, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()

	val, _, err := k.GetStringValue(valueName)
	if err != nil {
		return ""
	}
	return val
}
