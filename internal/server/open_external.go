package server

import (
	"fmt"
	"net/url"
	"strings"
)

// validateExternalHTTPURL strictly validates that raw is an HTTP(S) URL with a non-empty host
// and contains no ASCII control characters before handing it to OS launchers.
func validateExternalHTTPURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("invalid url: empty")
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] < 0x20 || trimmed[i] == 0x7f {
			return "", fmt.Errorf("invalid url: control characters are not allowed")
		}
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" || (!strings.EqualFold(parsed.Scheme, "http") && !strings.EqualFold(parsed.Scheme, "https")) {
		return "", fmt.Errorf("invalid url: only http and https URLs are allowed")
	}
	return parsed.String(), nil
}
