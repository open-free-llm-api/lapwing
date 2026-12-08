package gateway

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
	"github.com/open-free-llm-api/lapwing/internal/router"
	"github.com/open-free-llm-api/lapwing/internal/server"
)

type Gateway struct {
	Config       *config.Config
	ConfigPath   string
	HttpServer   *http.Server
	Server       *server.Server
	MetricsMgr   *metrics.Manager
	Addr         string
	logFile      *os.File
	listening    atomic.Bool
	shuttingDown atomic.Bool
	rewireMu     sync.Mutex
	rewireDone   chan struct{}
	cloudCancel     context.CancelFunc
	cloudDone       chan struct{}
	telemetryCancel context.CancelFunc
	shutdownOnce    sync.Once
	shutdownErr     error
}

// Options configures optional gateway runtime metadata.
type Options struct {
	AppMode      string // "desktop" or "cli" (defaults to "cli")
	UpgradedFrom string // Previous version replaced during desktop upgrade handoff
}

func Setup(configPath string) (*Gateway, error) {
	return SetupWithOptions(configPath, Options{})
}

func SetupWithOptions(configPath string, opts Options) (*Gateway, error) {
	logPath := config.GetDefaultLogPath()
	_ = os.MkdirAll(filepath.Dir(logPath), 0700)
	var logFile *os.File
	if file, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600); err == nil {
		logFile = file
		log.SetOutput(io.MultiWriter(os.Stderr, file))
	}
	log.SetFlags(log.Ldate | log.Ltime | log.Lmicroseconds | log.LUTC)
	closeLog := func() {
		if logFile != nil {
			log.SetOutput(os.Stderr)
			_ = logFile.Close()
			logFile = nil
		}
	}

	resolvedConfigPath := config.ResolveConfigPath(configPath)
	cfg, err := config.LoadConfig(resolvedConfigPath)
	if err != nil {
		closeLog()
		return nil, fmt.Errorf("load config: %w", err)
	}

	// Omit Client.Timeout so long SSE streams rely on ResponseHeaderTimeout and request contexts.
	httpClient := &http.Client{
		Transport: config.NewDynamicTransport(cfg.ProxyURL),
	}

	metricsMgr, err := metrics.InitMetrics(cfg.DBPath)
	if err != nil {
		closeLog()
		return nil, fmt.Errorf("init SQLite metrics: %w", err)
	}

	if err := config.SyncStoreOnBoot(metricsMgr.DB(), cfg.DBPath, resolvedConfigPath, cfg); err != nil {
		metricsMgr.Close()
		closeLog()
		return nil, fmt.Errorf("sync SQLite credential store: %w", err)
	}
	if cfg.SanitizeActiveProviders() {
		log.Printf("[Gateway] deactivated providers missing credentials; active providers=%v", cfg.ActiveProviders)
		if err := config.SaveSecretsAndProvidersToDB(metricsMgr.DB(), cfg.DBPath, cfg, false); err != nil {
			log.Printf("[Gateway] failed to persist sanitized active_providers: %v", err)
		}
	}

	adapter.InitSignatureStore(metricsMgr.DB())
	adapters := adapter.NewRegistry()
	smartRouter := router.NewRouter(cfg, httpClient, metricsMgr, adapters)
	srv := server.NewServer(cfg, smartRouter, nil, httpClient, adapters, resolvedConfigPath)
	srv.AttachMetrics(metricsMgr)
	srv.SetAppMode(opts.AppMode)
	if opts.UpgradedFrom != "" {
		srv.SetUpgradedFrom(opts.UpgradedFrom)
	}

	addr := cfg.GetListenAddr()
	port := cfg.Port
	if port == "" {
		port = config.DefaultPort
	}
	lanStatus := "localhost only (127.0.0.1)"
	if cfg.AllowLAN || cfg.Host == "0.0.0.0" {
		lanStatus = "LAN enabled (0.0.0.0)"
	}
	log.Printf("[Gateway] listening on %s (%s)", addr, lanStatus)
	log.Printf("[Gateway] active providers=%v policy=%s", cfg.ActiveProviders, cfg.AffinityPolicy)
	log.Printf("[Gateway] dashboard ready at http://127.0.0.1:%s/", port)

	httpServer := &http.Server{
		Addr:              addr,
		Handler:           srv.Routes(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	return &Gateway{
		Config:     cfg,
		ConfigPath: resolvedConfigPath,
		HttpServer: httpServer,
		Server:     srv,
		MetricsMgr: metricsMgr,
		Addr:       addr,
		logFile:    logFile,
	}, nil
}

// Listen binds the TCP address synchronously so port conflicts fail before modifying agent configs.
func (g *Gateway) Listen() (net.Listener, error) {
	ln, err := net.Listen("tcp", g.Addr)
	if err != nil {
		return nil, err
	}
	g.listening.Store(true)
	return ln, nil
}

// Serve serves HTTP on ln and runs boot-time agent rewiring and cloud auto-sync asynchronously.
func (g *Gateway) Serve(ln net.Listener) error {
	if ln == nil {
		return fmt.Errorf("listener cannot be nil")
	}
	g.listening.Store(true)
	if g.Server != nil && !g.shuttingDown.Load() {
		done := make(chan struct{})
		g.rewireMu.Lock()
		if !g.shuttingDown.Load() {
			g.rewireDone = done
			g.rewireMu.Unlock()
			go func() {
				defer close(done)
				g.Server.RewireAgentsOnBoot()
			}()
		} else {
			g.rewireMu.Unlock()
		}
	}
	g.rewireMu.Lock()
	if !g.shuttingDown.Load() && g.cloudCancel == nil && g.Server != nil {
		ctx, cancel := context.WithCancel(context.Background())
		g.cloudCancel = cancel
		g.cloudDone = make(chan struct{})
		go func() { defer close(g.cloudDone); g.Server.RunCloudAutoSync(ctx) }()
	}
	if !g.shuttingDown.Load() && g.telemetryCancel == nil && g.Server != nil {
		tCtx, tCancel := context.WithCancel(context.Background())
		g.telemetryCancel = tCancel
		g.Server.StartTelemetry(tCtx)
	}
	g.rewireMu.Unlock()
	return g.HttpServer.Serve(ln)
}

func (g *Gateway) Start() error {
	ln, err := g.Listen()
	if err != nil {
		return err
	}
	return g.Serve(ln)
}

func (g *Gateway) IsListening() bool {
	return g.listening.Load()
}

func (g *Gateway) Shutdown(ctx context.Context) error {
	g.shutdownOnce.Do(func() {
		g.shuttingDown.Store(true)
		g.rewireMu.Lock()
		done := g.rewireDone
		cloudCancel, cloudDone := g.cloudCancel, g.cloudDone
		telemetryCancel := g.telemetryCancel
		g.rewireMu.Unlock()
		if cloudCancel != nil {
			cloudCancel()
			select {
			case <-cloudDone:
			case <-ctx.Done():
			}
		}
		if done != nil {
			select {
			case <-done:
			case <-ctx.Done():
			}
		}
		if g.listening.Load() && g.Server != nil {
			g.Server.GracefulRestoreAgentsOnQuit()
		}
		if g.HttpServer != nil {
			g.shutdownErr = g.HttpServer.Shutdown(ctx)
		}
		if telemetryCancel != nil {
			telemetryCancel()
		}
		if g.Server != nil {
			g.Server.CloseTelemetry()
		}
		if g.MetricsMgr != nil {
			g.MetricsMgr.Close()
		}
		if g.logFile != nil {
			log.SetOutput(os.Stderr)
			_ = g.logFile.Close()
			g.logFile = nil
		}
	})
	return g.shutdownErr
}
