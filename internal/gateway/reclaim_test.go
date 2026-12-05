package gateway

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestHelperForeignPortHolder runs as a subprocess holding a TCP port for TestListenOrReclaimRefusesForeignProcess.
func TestHelperForeignPortHolder(t *testing.T) {
	if os.Getenv("GW_TEST_HOLD_PORT") != "1" {
		return
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		os.Exit(2)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	fmt.Printf("PORT=%d\n", port)
	srv := &http.Server{Handler: http.NotFoundHandler()}
	_ = srv.Serve(ln)
}

func TestListenOrReclaimGracefulStopOldGateway(t *testing.T) {
	tmpHome := t.TempDir()
	tmpData := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpHome, ".config"))
	t.Setenv("GATEWAY_DATA_DIR", tmpData)

	oldLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := oldLn.Addr().(*net.TCPAddr).Port

	var stopCalled atomic.Bool
	var oldSrv *http.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"status":"ok","port":"%d"}`, port)
	})
	mux.HandleFunc("/api/gateway/stop", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		stopCalled.Store(true)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"success":true}`))
		go func() {
			_ = oldSrv.Close()
		}()
	})
	oldSrv = &http.Server{Handler: mux}
	go func() {
		_ = oldSrv.Serve(oldLn)
	}()
	t.Cleanup(func() {
		_ = oldSrv.Close()
	})

	cfgPath := filepath.Join(tmpData, "config.toml")
	cfgTOML := fmt.Sprintf("host = \"127.0.0.1\"\nport = \"%d\"\ndb_path = %q\n", port, filepath.Join(tmpData, "gateway.db"))
	if err := os.WriteFile(cfgPath, []byte(cfgTOML), 0600); err != nil {
		t.Fatal(err)
	}

	gw, err := Setup(cfgPath)
	if err != nil {
		t.Fatalf("Setup failed: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = gw.Shutdown(ctx)
	})

	ln, err := gw.ListenOrReclaim()
	if err != nil {
		t.Fatalf("expected ListenOrReclaim to gracefully stop old gateway and take over port, got error: %v", err)
	}
	defer ln.Close()
	if !stopCalled.Load() {
		t.Fatal("expected /api/gateway/stop to be invoked on old gateway")
	}
	if !gw.IsListening() {
		t.Fatal("expected gw.IsListening() == true after reclaim")
	}
}

func TestListenOrReclaimRefusesForeignProcess(t *testing.T) {
	tmpHome := t.TempDir()
	tmpData := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpHome, ".config"))
	t.Setenv("GATEWAY_DATA_DIR", tmpData)

	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperForeignPortHolder$")
	cmd.Env = append(os.Environ(), "GW_TEST_HOLD_PORT=1")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("failed to start foreign port holder subprocess: %v", err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})

	scanner := bufio.NewScanner(stdout)
	var port int
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "PORT=") {
			port, _ = strconv.Atoi(strings.TrimPrefix(line, "PORT="))
			break
		}
	}
	if port <= 0 {
		t.Fatal("failed to read port from foreign port holder subprocess")
	}

	cfgPath := filepath.Join(tmpData, "config.toml")
	cfgTOML := fmt.Sprintf("host = \"127.0.0.1\"\nport = \"%d\"\ndb_path = %q\n", port, filepath.Join(tmpData, "gateway.db"))
	if err := os.WriteFile(cfgPath, []byte(cfgTOML), 0600); err != nil {
		t.Fatal(err)
	}

	gw, err := Setup(cfgPath)
	if err != nil {
		t.Fatalf("Setup failed: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = gw.Shutdown(ctx)
	})

	ln, err := gw.ListenOrReclaim()
	if err == nil {
		_ = ln.Close()
		t.Fatalf("expected ListenOrReclaim to refuse killing foreign process on port %d", port)
	}
	if gw.IsListening() {
		t.Fatal("expected gw.IsListening() == false when port is occupied by foreign process")
	}
	// Confirm the third-party subprocess is still alive.
	conn, dialErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 500*time.Millisecond)
	if dialErr != nil {
		t.Fatalf("expected foreign port holder to remain alive, dial failed: %v", dialErr)
	}
	_ = conn.Close()
}

func TestListenOrReclaimNeverKillsSelfPID(t *testing.T) {
	tmpHome := t.TempDir()
	tmpData := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpHome, ".config"))
	t.Setenv("GATEWAY_DATA_DIR", tmpData)

	selfLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = selfLn.Close() })
	port := selfLn.Addr().(*net.TCPAddr).Port

	cfgPath := filepath.Join(tmpData, "config.toml")
	cfgTOML := fmt.Sprintf("host = \"127.0.0.1\"\nport = \"%d\"\ndb_path = %q\n", port, filepath.Join(tmpData, "gateway.db"))
	if err := os.WriteFile(cfgPath, []byte(cfgTOML), 0600); err != nil {
		t.Fatal(err)
	}

	gw, err := Setup(cfgPath)
	if err != nil {
		t.Fatalf("Setup failed: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = gw.Shutdown(ctx)
	})

	ln, err := gw.ListenOrReclaim()
	if err == nil {
		_ = ln.Close()
		t.Fatal("expected ListenOrReclaim to return error when port is held by current process itself")
	}
	if gw.IsListening() {
		t.Fatal("gw.IsListening() must stay false")
	}
}
