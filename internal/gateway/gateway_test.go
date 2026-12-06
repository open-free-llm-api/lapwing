package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPortConflictSecondInstanceDoesNotWipeRunningAgentConfigs(t *testing.T) {
	tmpHome := t.TempDir()
	tmpData := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpHome, ".config"))
	t.Setenv("GATEWAY_DATA_DIR", tmpData)

	codexDir := filepath.Join(tmpHome, ".codex")
	if err := os.MkdirAll(codexDir, 0700); err != nil {
		t.Fatal(err)
	}
	codexPath := filepath.Join(codexDir, "config.toml")
	origContent := "model = \"gpt-4.1\"\n"
	if err := os.WriteFile(codexPath, []byte(origContent), 0600); err != nil {
		t.Fatal(err)
	}

	probeLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	freePort := probeLn.Addr().(*net.TCPAddr).Port
	_ = probeLn.Close()

	cfgPath := filepath.Join(tmpData, "config.toml")
	cfgTOML := fmt.Sprintf(`host = "127.0.0.1"
port = "%d"
default_model = "auto"
db_path = %q
`, freePort, filepath.Join(tmpData, "gateway.db"))
	if err := os.WriteFile(cfgPath, []byte(cfgTOML), 0600); err != nil {
		t.Fatal(err)
	}

	gw1, err := Setup(cfgPath)
	if err != nil {
		t.Fatalf("gw1 Setup failed: %v", err)
	}
	errCh1 := make(chan error, 1)
	go func() {
		errCh1 <- gw1.Start()
	}()

	deadline := time.Now().Add(3 * time.Second)
	for !gw1.IsListening() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !gw1.IsListening() {
		t.Fatal("gw1 failed to enter listening state")
	}

	resp, err := http.Post(
		fmt.Sprintf("http://127.0.0.1:%d/api/agents/apply", freePort),
		"application/json",
		strings.NewReader(`{"agent":"codex","model":"gpt-5"}`),
	)
	if err != nil {
		t.Fatalf("POST /api/agents/apply on gw1 failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected HTTP 200 on /api/agents/apply, got %d", resp.StatusCode)
	}
	activeBytes, err := os.ReadFile(codexPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(activeBytes), "lapwing") {
		t.Fatalf("expected codex to be wired to lapwing, got:\n%s", string(activeBytes))
	}

	gw2, err := Setup(cfgPath)
	if err != nil {
		t.Fatalf("gw2 Setup failed: %v", err)
	}
	if err := gw2.Start(); err == nil {
		t.Fatal("expected gw2.Start() to fail due to port conflict")
	}
	if gw2.IsListening() {
		t.Fatal("gw2 must not mark listening=true when port bind failed")
	}

	// Shutting down the port-conflicted gw2 must not alter gw1's active codex config.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = gw2.Shutdown(ctx)

	afterConflictBytes, err := os.ReadFile(codexPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(afterConflictBytes), "lapwing") {
		t.Fatalf("port-conflicted gw2 wiped running gw1's codex config!\n%s", string(afterConflictBytes))
	}

	// Calling Shutdown twice verifies sync.Once idempotency and restores the original config.
	_ = gw1.Shutdown(ctx)
	_ = gw1.Shutdown(ctx)
	<-errCh1

	restoredBytes, err := os.ReadFile(codexPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(restoredBytes) != origContent {
		t.Fatalf("expected gw1.Shutdown to soft-detach codex back to %q, got %q", origContent, string(restoredBytes))
	}
}

func TestGatewayListenServeAndIdempotentShutdown(t *testing.T) {
	tmpHome := t.TempDir()
	tmpData := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpHome, ".config"))
	t.Setenv("GATEWAY_DATA_DIR", tmpData)

	probeLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	freePort := probeLn.Addr().(*net.TCPAddr).Port
	_ = probeLn.Close()

	cfgPath := filepath.Join(tmpData, "explicit-config.toml")
	cfgTOML := fmt.Sprintf(`host = "127.0.0.1"
port = "%d"
default_model = "auto"
db_path = %q
`, freePort, filepath.Join(tmpData, "gateway.db"))
	if err := os.WriteFile(cfgPath, []byte(cfgTOML), 0600); err != nil {
		t.Fatal(err)
	}

	gw1, err := Setup(cfgPath)
	if err != nil {
		t.Fatalf("gw1 Setup failed: %v", err)
	}
	if gw1.ConfigPath != cfgPath {
		t.Fatalf("expected gw1.ConfigPath=%q, got %q", cfgPath, gw1.ConfigPath)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = gw1.Shutdown(ctx)
	})

	ln, err := gw1.Listen()
	if err != nil {
		t.Fatalf("gw1.Listen failed: %v", err)
	}
	if !gw1.IsListening() {
		t.Fatal("expected gw1.IsListening() == true immediately after Listen()")
	}

	gw2, err := Setup(cfgPath)
	if err != nil {
		t.Fatalf("gw2 Setup failed: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = gw2.Shutdown(ctx)
	})
	if ln2, err := gw2.Listen(); err == nil {
		_ = ln2.Close()
		t.Fatal("expected gw2.Listen() to fail fast on occupied port")
	}
	if gw2.IsListening() {
		t.Fatal("gw2.IsListening() must stay false after Listen() failure")
	}

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- gw1.Serve(ln)
	}()

	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/api/health", freePort))
	if err != nil {
		t.Fatalf("GET /api/health failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected HTTP 200 on /api/health, got %d", resp.StatusCode)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := gw1.Shutdown(ctx); err != nil {
		t.Fatalf("first Shutdown failed: %v", err)
	}
	if err := gw1.Shutdown(ctx); err != nil {
		t.Fatalf("second Shutdown failed: %v", err)
	}
	if gw1.logFile != nil {
		t.Fatal("expected gw1.logFile to be closed and cleared in Shutdown")
	}
	<-serveErr
}

func TestGatewaySetupWithOptionsWiresAppModeAndTelemetryLifecycle(t *testing.T) {
	tmpHome := t.TempDir()
	tmpData := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpHome, ".config"))
	t.Setenv("GATEWAY_HOME", tmpData)
	t.Setenv("GATEWAY_DATA_DIR", tmpData)
	t.Setenv("DO_NOT_TRACK", "")
	t.Setenv("LAPWING_TELEMETRY", "")
	t.Setenv("LAPWING_TELEMETRY_ENDPOINT", "")

	probeLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	freePort := probeLn.Addr().(*net.TCPAddr).Port
	_ = probeLn.Close()

	cfgPath := filepath.Join(tmpData, "config.toml")
	cfgTOML := fmt.Sprintf("host = \"127.0.0.1\"\nport = \"%d\"\ndefault_model = \"auto\"\ndb_path = %q\n",
		freePort, filepath.Join(tmpData, "gateway.db"))
	if err := os.WriteFile(cfgPath, []byte(cfgTOML), 0600); err != nil {
		t.Fatal(err)
	}

	gw, err := SetupWithOptions(cfgPath, Options{AppMode: "desktop"})
	if err != nil {
		t.Fatalf("SetupWithOptions failed: %v", err)
	}
	ln, err := gw.Listen()
	if err != nil {
		t.Fatalf("Listen failed: %v", err)
	}
	serveErr := make(chan error, 1)
	go func() { serveErr <- gw.Serve(ln) }()

	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/api/telemetry/preview", freePort))
	if err != nil {
		t.Fatalf("GET /api/telemetry/preview failed: %v", err)
	}
	var preview struct {
		InstallID     string `json:"install_id"`
		SamplePayload struct {
			Properties map[string]interface{} `json:"properties"`
		} `json:"sample_payload"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&preview); err != nil {
		_ = resp.Body.Close()
		t.Fatalf("decode preview: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	if preview.InstallID == "" {
		t.Fatal("expected non-empty install_id")
	}
	if preview.SamplePayload.Properties["app_mode"] != "desktop" {
		t.Fatalf("expected app_mode=desktop, got %v", preview.SamplePayload.Properties["app_mode"])
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := gw.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	<-serveErr
}
