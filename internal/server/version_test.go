package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestParseAndCompareSemVer(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.1.0", "0.1.0", 0},
		{"v0.1.0", "0.1.0", 0},
		{"0.1.0-dev", "0.1.0", -1},
		{"0.1.0-alpha.1", "0.1.0-alpha.2", -1},
		{"0.1.0-alpha.2", "0.1.0-beta.1", -1},
		{"0.1.0-rc.1", "0.1.0", -1},
		{"0.1.0", "0.1.1", -1},
		{"0.1.9", "0.2.0", -1},
		{"0.9.9", "1.0.0", -1},
		{"1.0.0+build.1", "1.0.0+build.2", 0},
		{"0.2.0", "0.1.0-dev", 1},
	}

	for _, tc := range cases {
		a, err := ParseSemVer(tc.a)
		if err != nil {
			t.Fatalf("ParseSemVer(%q) failed: %v", tc.a, err)
		}
		b, err := ParseSemVer(tc.b)
		if err != nil {
			t.Fatalf("ParseSemVer(%q) failed: %v", tc.b, err)
		}
		if got := CompareSemVer(a, b); got != tc.want {
			t.Errorf("CompareSemVer(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}

	if _, err := ParseSemVer("45cd333"); err == nil {
		t.Error("expected raw commit hash to fail SemVer parsing")
	}
	if _, err := ParseSemVer("1.2"); err == nil {
		t.Error("expected incomplete semver to fail parsing")
	}
}

func TestVersionChannel(t *testing.T) {
	if got := VersionChannel("0.2.0"); got != "stable" {
		t.Errorf("VersionChannel(0.2.0) = %q, want stable", got)
	}
	if got := VersionChannel("0.2.0-rc.1"); got != "prerelease" {
		t.Errorf("VersionChannel(0.2.0-rc.1) = %q, want prerelease", got)
	}
	if got := VersionChannel("0.2.0-dev"); got != "dev" {
		t.Errorf("VersionChannel(0.2.0-dev) = %q, want dev", got)
	}
	if got := VersionChannel("45cd333"); got != "dev" {
		t.Errorf("VersionChannel(45cd333) = %q, want dev", got)
	}
}

func TestSelectPlatformDownloadURL(t *testing.T) {
	assets := []githubReleaseAsset{
		{Name: "lapwing-desktop-macos.zip", BrowserDownloadURL: "https://example.com/lapwing-desktop-macos.zip"},
		{Name: "lapwing-desktop-windows-x64.zip", BrowserDownloadURL: "https://example.com/lapwing-desktop-windows-x64.zip"},
		{Name: "lapwing-desktop-linux-x64.tar.gz", BrowserDownloadURL: "https://example.com/lapwing-desktop-linux-x64.tar.gz"},
	}

	if got := selectPlatformDownloadURL(assets, "darwin", "arm64", "https://fallback"); got != "https://example.com/lapwing-desktop-macos.zip" {
		t.Errorf("darwin asset mismatch: got %q", got)
	}
	if got := selectPlatformDownloadURL(assets, "windows", "amd64", "https://fallback"); got != "https://example.com/lapwing-desktop-windows-x64.zip" {
		t.Errorf("windows asset mismatch: got %q", got)
	}
	if got := selectPlatformDownloadURL(assets, "linux", "amd64", "https://fallback"); got != "https://example.com/lapwing-desktop-linux-x64.tar.gz" {
		t.Errorf("linux asset mismatch: got %q", got)
	}
	if got := selectPlatformDownloadURL(nil, "darwin", "arm64", "https://fallback"); got != "https://fallback" {
		t.Errorf("empty assets should return fallback, got %q", got)
	}
}

func TestCheckForUpdatesGitHubAndCaching(t *testing.T) {
	origVersion := Version
	Version = "0.1.0-dev"
	defer func() { Version = origVersion }()

	var hits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name":     "v0.2.0",
			"html_url":     "https://github.com/open-free-llm-api/lapwing/releases/tag/v0.2.0",
			"body":         "## Highlights\n- Named routes\n- Vault quota",
			"published_at": "2026-12-05T08:00:00Z",
			"assets": []map[string]string{
				{"name": "lapwing-desktop-macos.zip", "browser_download_url": "https://example.com/lapwing-desktop-macos.zip"},
				{"name": "lapwing-desktop-windows-x64.zip", "browser_download_url": "https://example.com/lapwing-desktop-windows-x64.zip"},
				{"name": "lapwing-desktop-linux-x64.tar.gz", "browser_download_url": "https://example.com/lapwing-desktop-linux-x64.tar.gz"},
			},
		})
	}))
	defer ts.Close()

	srv := &Server{
		updateEndpointURL: ts.URL,
		updateHTTPClient:  ts.Client(),
	}

	first := srv.CheckForUpdates(context.Background(), false)
	if !first.UpdateAvailable || first.Status != "update_available" || first.LatestVersion != "0.2.0" {
		t.Fatalf("unexpected first check result: %+v", first)
	}
	if first.Cached {
		t.Errorf("first check should not be marked cached")
	}

	second := srv.CheckForUpdates(context.Background(), false)
	if !second.Cached {
		t.Errorf("second check within TTL should be cached")
	}
	if hits.Load() != 1 {
		t.Errorf("expected 1 upstream hit due to cache, got %d", hits.Load())
	}

	forced := srv.CheckForUpdates(context.Background(), true)
	if forced.Cached {
		t.Errorf("forced check should bypass cache")
	}
	if hits.Load() != 2 {
		t.Errorf("expected 2 upstream hits after force=true, got %d", hits.Load())
	}
}

func TestCheckForUpdatesNoReleasesAndUpToDate(t *testing.T) {
	origVersion := Version
	Version = "0.2.0"
	defer func() { Version = origVersion }()

	ts404 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer ts404.Close()

	srv404 := &Server{updateEndpointURL: ts404.URL, updateHTTPClient: ts404.Client()}
	res404 := srv404.CheckForUpdates(context.Background(), true)
	if res404.Status != "no_releases" || res404.UpdateAvailable {
		t.Fatalf("expected no_releases for 404, got %+v", res404)
	}

	tsSame := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version":     "0.2.0",
			"release_url": "https://freellm.net/download",
			"notes":       "Current stable release",
		})
	}))
	defer tsSame.Close()

	srvSame := &Server{updateEndpointURL: tsSame.URL, updateHTTPClient: tsSame.Client()}
	resSame := srvSame.CheckForUpdates(context.Background(), true)
	if resSame.Status != "up_to_date" || resSame.UpdateAvailable || resSame.LatestVersion != "0.2.0" {
		t.Fatalf("expected up_to_date for custom feed, got %+v", resSame)
	}
}

func TestCheckForUpdatesRetriesEOFAndFallsBackToRedirect(t *testing.T) {
	origVersion := Version
	Version = "0.1.0"
	defer func() { Version = origVersion }()

	// 1. First attempt drops connection (EOF); retry with fresh connection succeeds.
	var attempts atomic.Int32
	tsFlaky := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
					return
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name": "v0.1.1",
			"html_url": "https://github.com/open-free-llm-api/lapwing/releases/tag/v0.1.1",
			"body":     "Bug fixes",
		})
	}))
	defer tsFlaky.Close()

	srvFlaky := &Server{updateEndpointURL: tsFlaky.URL, updateHTTPClient: tsFlaky.Client()}
	resFlaky := srvFlaky.CheckForUpdates(context.Background(), true)
	if resFlaky.Status != "update_available" || resFlaky.LatestVersion != "0.1.1" {
		t.Fatalf("expected retry to recover from EOF, got %+v", resFlaky)
	}
	if attempts.Load() != 2 {
		t.Errorf("expected 2 attempts on EOF retry, got %d", attempts.Load())
	}

	// 2. Primary API returns 403 rate limit; falls back to GitHub /releases/latest 302 redirect.
	ts403 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer ts403.Close()

	tsRedirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://github.com/open-free-llm-api/lapwing/releases/tag/v0.1.2")
		w.WriteHeader(http.StatusFound)
	}))
	defer tsRedirect.Close()

	srvFallback := &Server{
		updateEndpointURL: ts403.URL,
		updateFallbackURL: tsRedirect.URL,
		updateHTTPClient:  ts403.Client(),
	}
	resFallback := srvFallback.CheckForUpdates(context.Background(), true)
	if resFallback.Status != "update_available" || resFallback.LatestVersion != "0.1.2" {
		t.Fatalf("expected 302 redirect fallback to succeed on 403, got %+v", resFallback)
	}
	if resFallback.ReleaseURL != "https://github.com/open-free-llm-api/lapwing/releases/tag/v0.1.2" {
		t.Errorf("unexpected fallback ReleaseURL: %q", resFallback.ReleaseURL)
	}
}
