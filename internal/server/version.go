package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

var (
	// ReleaseRepo is the GitHub "owner/repo" used for release update checks.
	// Overridden at build time via -ldflags in release CI.
	ReleaseRepo = "open-free-llm-api/lapwing"

	// UpdateFeedURL optionally overrides the GitHub Releases API with a custom
	// JSON feed endpoint (e.g., https://freellm.net/api/v1/lapwing/latest).
	UpdateFeedURL = ""
)

const (
	updateCheckCacheTTL     = 6 * time.Hour
	updateNoReleaseCacheTTL = 1 * time.Hour
	updateHTTPTimeout       = 8 * time.Second
	maxUpdateResponseBytes  = 512 << 10
	maxReleaseNotesRunes    = 1200
)

// SemVer represents a parsed Semantic Versioning 2.0.0 version.
type SemVer struct {
	Major      int
	Minor      int
	Patch      int
	PreRelease []string
	Raw        string
}

// ParseSemVer parses a SemVer 2.0.0 string (with optional leading "v").
func ParseSemVer(raw string) (SemVer, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return SemVer{}, fmt.Errorf("empty version string")
	}
	s := strings.TrimPrefix(strings.TrimPrefix(trimmed, "v"), "V")
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}

	var preParts []string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		pre := strings.TrimSpace(s[idx+1:])
		if pre == "" {
			return SemVer{}, fmt.Errorf("empty prerelease identifier in %q", raw)
		}
		preParts = strings.Split(pre, ".")
		for _, part := range preParts {
			if part == "" {
				return SemVer{}, fmt.Errorf("invalid prerelease identifier in %q", raw)
			}
		}
		s = s[:idx]
	}

	core := strings.Split(s, ".")
	if len(core) != 3 {
		return SemVer{}, fmt.Errorf("invalid semver core %q", raw)
	}
	major, err := parseSemVerUint(core[0])
	if err != nil {
		return SemVer{}, fmt.Errorf("invalid major version in %q", raw)
	}
	minor, err := parseSemVerUint(core[1])
	if err != nil {
		return SemVer{}, fmt.Errorf("invalid minor version in %q", raw)
	}
	patch, err := parseSemVerUint(core[2])
	if err != nil {
		return SemVer{}, fmt.Errorf("invalid patch version in %q", raw)
	}
	return SemVer{
		Major:      major,
		Minor:      minor,
		Patch:      patch,
		PreRelease: preParts,
		Raw:        trimmed,
	}, nil
}

func parseSemVerUint(s string) (int, error) {
	if s == "" {
		return 0, fmt.Errorf("empty")
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, fmt.Errorf("non-digit")
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid int")
	}
	return n, nil
}

// CompareSemVer compares two SemVer values according to SemVer 2.0.0 precedence.
// Returns -1 if a < b, 0 if a == b, and 1 if a > b.
func CompareSemVer(a, b SemVer) int {
	if a.Major != b.Major {
		if a.Major < b.Major {
			return -1
		}
		return 1
	}
	if a.Minor != b.Minor {
		if a.Minor < b.Minor {
			return -1
		}
		return 1
	}
	if a.Patch != b.Patch {
		if a.Patch < b.Patch {
			return -1
		}
		return 1
	}

	aPre := len(a.PreRelease) > 0
	bPre := len(b.PreRelease) > 0
	if !aPre && !bPre {
		return 0
	}
	if aPre && !bPre {
		return -1
	}
	if !aPre && bPre {
		return 1
	}

	minLen := len(a.PreRelease)
	if len(b.PreRelease) < minLen {
		minLen = len(b.PreRelease)
	}
	for i := 0; i < minLen; i++ {
		if a.PreRelease[i] == b.PreRelease[i] {
			continue
		}
		aNum, aErr := parseSemVerUint(a.PreRelease[i])
		bNum, bErr := parseSemVerUint(b.PreRelease[i])
		switch {
		case aErr == nil && bErr == nil:
			if aNum < bNum {
				return -1
			}
			return 1
		case aErr == nil && bErr != nil:
			return -1
		case aErr != nil && bErr == nil:
			return 1
		default:
			if a.PreRelease[i] < b.PreRelease[i] {
				return -1
			}
			return 1
		}
	}
	if len(a.PreRelease) < len(b.PreRelease) {
		return -1
	}
	if len(a.PreRelease) > len(b.PreRelease) {
		return 1
	}
	return 0
}

// VersionChannel returns "stable", "prerelease", or "dev" for a version string.
func VersionChannel(v string) string {
	sv, err := ParseSemVer(v)
	if err != nil {
		return "dev"
	}
	if len(sv.PreRelease) == 0 {
		return "stable"
	}
	for _, part := range sv.PreRelease {
		if strings.EqualFold(part, "dev") || strings.EqualFold(part, "nightly") {
			return "dev"
		}
	}
	return "prerelease"
}

// UpdateCheckResult is returned by GET /api/update/check.
type UpdateCheckResult struct {
	CurrentVersion  string `json:"current_version"`
	Channel         string `json:"channel"`
	LatestVersion   string `json:"latest_version,omitempty"`
	UpdateAvailable bool   `json:"update_available"`
	Status          string `json:"status"` // "up_to_date" | "update_available" | "no_releases" | "error"
	ReleaseURL      string `json:"release_url,omitempty"`
	DownloadURL     string `json:"download_url,omitempty"`
	ReleaseNotes    string `json:"release_notes,omitempty"`
	PublishedAt     string `json:"published_at,omitempty"`
	CheckedAt       string `json:"checked_at"`
	Cached          bool   `json:"cached,omitempty"`
	Error           string `json:"error,omitempty"`
}

type githubReleaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type githubLatestRelease struct {
	TagName     string               `json:"tag_name"`
	Name        string               `json:"name"`
	HTMLURL     string               `json:"html_url"`
	Body        string               `json:"body"`
	Draft       bool                 `json:"draft"`
	Prerelease  bool                 `json:"prerelease"`
	PublishedAt string               `json:"published_at"`
	Assets      []githubReleaseAsset `json:"assets"`
}

type customUpdateFeedPayload struct {
	Version      string               `json:"version"`
	TagName      string               `json:"tag_name"`
	ReleaseURL   string               `json:"release_url"`
	DownloadURL  string               `json:"download_url"`
	ReleaseNotes string               `json:"release_notes"`
	Notes        string               `json:"notes"`
	PublishedAt  string               `json:"published_at"`
	Assets       []githubReleaseAsset `json:"assets"`
}

func (s *Server) resolveUpdateEndpoint() (endpoint string, fallbackReleasePage string) {
	if s.updateEndpointURL != "" {
		return s.updateEndpointURL, "https://github.com/" + s.resolveReleaseRepo() + "/releases"
	}
	if envURL := strings.TrimSpace(os.Getenv("LAPWING_UPDATE_URL")); envURL != "" {
		return envURL, "https://github.com/" + s.resolveReleaseRepo() + "/releases"
	}
	if strings.TrimSpace(UpdateFeedURL) != "" {
		return strings.TrimSpace(UpdateFeedURL), "https://github.com/" + s.resolveReleaseRepo() + "/releases"
	}
	repo := s.resolveReleaseRepo()
	return fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", repo),
		fmt.Sprintf("https://github.com/%s/releases", repo)
}

func (s *Server) resolveReleaseRepo() string {
	if envRepo := strings.TrimSpace(os.Getenv("LAPWING_RELEASE_REPO")); envRepo != "" {
		return envRepo
	}
	if strings.TrimSpace(ReleaseRepo) != "" {
		return strings.TrimSpace(ReleaseRepo)
	}
	return "open-free-llm-api/lapwing"
}

func (s *Server) updateClient() *http.Client {
	if s.updateHTTPClient != nil {
		return s.updateHTTPClient
	}
	s.mu.RLock()
	baseClient := s.client
	s.mu.RUnlock()

	client := &http.Client{Timeout: updateHTTPTimeout}
	if baseClient != nil && baseClient.Transport != nil {
		client.Transport = baseClient.Transport
	}
	return client
}

func selectPlatformDownloadURL(assets []githubReleaseAsset, goos, goarch, fallback string) string {
	if len(assets) == 0 {
		return fallback
	}
	var patterns []string
	switch goos {
	case "darwin":
		patterns = []string{"macos.dmg", "macos.zip", "darwin-" + goarch, "macos"}
	case "windows":
		patterns = []string{"windows-" + goarch + ".msi", "windows-" + goarch + ".zip", "windows-" + goarch + ".exe", "windows"}
	case "linux":
		patterns = []string{"linux-" + goarch + ".appimage", "linux-" + goarch + ".tar.gz", "linux-" + goarch + ".deb", "linux-" + goarch}
	}
	for _, pat := range patterns {
		for _, a := range assets {
			nameLower := strings.ToLower(strings.TrimSpace(a.Name))
			if nameLower != "" && strings.Contains(nameLower, pat) && strings.TrimSpace(a.BrowserDownloadURL) != "" {
				return strings.TrimSpace(a.BrowserDownloadURL)
			}
		}
	}
	return fallback
}

func truncateReleaseNotes(raw string) string {
	trimmed := strings.TrimSpace(raw)
	runes := []rune(trimmed)
	if len(runes) <= maxReleaseNotesRunes {
		return trimmed
	}
	return strings.TrimSpace(string(runes[:maxReleaseNotesRunes])) + "..."
}

func isUpdateAvailable(currentRaw, latestRaw string) bool {
	latestSV, err := ParseSemVer(latestRaw)
	if err != nil {
		return false
	}
	currentSV, err := ParseSemVer(currentRaw)
	if err != nil {
		return false
	}
	return CompareSemVer(latestSV, currentSV) > 0
}

// CheckForUpdates checks for a newer Lapwing release with in-memory TTL caching.
func (s *Server) CheckForUpdates(ctx context.Context, force bool) UpdateCheckResult {
	now := time.Now().UTC()
	current := strings.TrimPrefix(strings.TrimSpace(Version), "v")
	if current == "" {
		current = "0.1.0"
	}
	channel := VersionChannel(current)

	s.updateMu.Lock()
	if !force && s.updateCache != nil {
		ttl := updateCheckCacheTTL
		if s.updateCache.Status == "no_releases" {
			ttl = updateNoReleaseCacheTTL
		}
		if now.Sub(s.updateCheckedAt) < ttl {
			cached := *s.updateCache
			cached.Cached = true
			s.updateMu.Unlock()
			return cached
		}
	}
	s.updateMu.Unlock()

	endpoint, fallbackReleasePage := s.resolveUpdateEndpoint()
	res := UpdateCheckResult{
		CurrentVersion: current,
		Channel:        channel,
		Status:         "error",
		ReleaseURL:     fallbackReleasePage,
		CheckedAt:      now.Format(time.RFC3339),
	}

	reqCtx, cancel := context.WithTimeout(ctx, updateHTTPTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		res.Error = "invalid update endpoint"
		return res
	}
	req.Header.Set("User-Agent", "Lapwing/"+current)
	req.Header.Set("Accept", "application/vnd.github+json, application/json")

	resp, err := s.updateClient().Do(req)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		res.Status = "no_releases"
		res.UpdateAvailable = false
		s.storeUpdateCache(res, now)
		return res
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		res.Error = fmt.Sprintf("update server returned HTTP %d", resp.StatusCode)
		return res
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxUpdateResponseBytes))
	if err != nil {
		res.Error = err.Error()
		return res
	}

	latestVersion, releaseURL, downloadURL, notes, publishedAt, err := parseUpdatePayload(body, fallbackReleasePage)
	if err != nil {
		res.Error = err.Error()
		return res
	}

	res.LatestVersion = strings.TrimPrefix(strings.TrimSpace(latestVersion), "v")
	res.ReleaseURL = releaseURL
	res.DownloadURL = downloadURL
	res.ReleaseNotes = truncateReleaseNotes(notes)
	res.PublishedAt = strings.TrimSpace(publishedAt)
	if isUpdateAvailable(current, res.LatestVersion) {
		res.UpdateAvailable = true
		res.Status = "update_available"
	} else {
		res.UpdateAvailable = false
		res.Status = "up_to_date"
	}

	s.storeUpdateCache(res, now)
	return res
}

func (s *Server) storeUpdateCache(res UpdateCheckResult, at time.Time) {
	copyRes := res
	copyRes.Cached = false
	s.updateMu.Lock()
	s.updateCache = &copyRes
	s.updateCheckedAt = at
	s.updateMu.Unlock()
}

func parseUpdatePayload(body []byte, fallbackReleasePage string) (version, releaseURL, downloadURL, notes, publishedAt string, err error) {
	var gh githubLatestRelease
	if err := json.Unmarshal(body, &gh); err == nil && strings.TrimSpace(gh.TagName) != "" {
		ver := strings.TrimPrefix(strings.TrimSpace(gh.TagName), "v")
		relURL := strings.TrimSpace(gh.HTMLURL)
		if relURL == "" {
			relURL = fallbackReleasePage
		}
		dlURL := selectPlatformDownloadURL(gh.Assets, runtime.GOOS, runtime.GOARCH, relURL)
		return ver, relURL, dlURL, gh.Body, gh.PublishedAt, nil
	}

	var custom customUpdateFeedPayload
	if err := json.Unmarshal(body, &custom); err == nil {
		ver := strings.TrimSpace(custom.Version)
		if ver == "" {
			ver = strings.TrimSpace(custom.TagName)
		}
		ver = strings.TrimPrefix(ver, "v")
		if ver != "" {
			relURL := strings.TrimSpace(custom.ReleaseURL)
			if relURL == "" {
				relURL = fallbackReleasePage
			}
			dlURL := strings.TrimSpace(custom.DownloadURL)
			if dlURL == "" {
				dlURL = selectPlatformDownloadURL(custom.Assets, runtime.GOOS, runtime.GOARCH, relURL)
			}
			note := custom.ReleaseNotes
			if strings.TrimSpace(note) == "" {
				note = custom.Notes
			}
			return ver, relURL, dlURL, note, custom.PublishedAt, nil
		}
	}

	return "", "", "", "", "", fmt.Errorf("invalid release metadata response")
}

func (s *Server) handleAPIUpdateCheck(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	force := r.URL.Query().Get("force") == "1" || strings.EqualFold(r.URL.Query().Get("force"), "true")
	res := s.CheckForUpdates(r.Context(), force)
	_ = json.NewEncoder(w).Encode(res)
}
