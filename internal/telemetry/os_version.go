package telemetry

import (
	"strings"
	"sync"
)

var (
	osVersionOnce   sync.Once
	cachedOSVersion string
)

// detectOSVersion returns the sanitized OS version string, detected once per process.
func detectOSVersion() string {
	osVersionOnce.Do(func() {
		cachedOSVersion = SanitizeOSVersion(platformOSVersion())
	})
	return cachedOSVersion
}

// parseLinuxOSRelease extracts a clean distro/version string from /etc/os-release content.
// Prefers PRETTY_NAME; falls back to NAME + VERSION_ID (or either alone).
func parseLinuxOSRelease(content string) string {
	var prettyName, name, versionID string
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = unquoteOSReleaseValue(strings.TrimSpace(v))
		switch k {
		case "PRETTY_NAME":
			prettyName = v
		case "NAME":
			name = v
		case "VERSION_ID":
			versionID = v
		}
	}
	if prettyName != "" {
		return SanitizeOSVersion(prettyName)
	}
	if name != "" && versionID != "" {
		return SanitizeOSVersion(name + " " + versionID)
	}
	if name != "" {
		return SanitizeOSVersion(name)
	}
	return SanitizeOSVersion(versionID)
}

func unquoteOSReleaseValue(s string) string {
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			s = s[1 : len(s)-1]
		}
	}
	s = strings.ReplaceAll(s, `\"`, `"`)
	s = strings.ReplaceAll(s, `\\`, `\`)
	return strings.TrimSpace(s)
}
