package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"sync"
	"syscall"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/gateway"
	"github.com/open-free-llm-api/lapwing/internal/server"
)

func main() {
	configPath := flag.String("c", "config.toml", "Path to config.toml")
	configPathLong := flag.String("config", "", "Path to config.toml")
	showVer := flag.Bool("v", false, "Show version")
	showVerLong := flag.Bool("version", false, "Show version")
	flag.Parse()

	if *showVer || *showVerLong {
		fmt.Printf("Lapwing v%s (%s/%s)\n", server.FullVersion(), runtime.GOOS, runtime.GOARCH)
		return
	}

	targetConfig := *configPath
	if *configPathLong != "" {
		targetConfig = *configPathLong
	}

	gw, err := gateway.SetupWithOptions(targetConfig, gateway.Options{AppMode: "cli"})
	if err != nil {
		log.Fatalf("[Server] gateway setup failed: %v", err)
	}

	shutdownDone := make(chan struct{})
	var stopOnce sync.Once
	triggerShutdown := func(reason string) {
		stopOnce.Do(func() {
			defer close(shutdownDone)
			log.Printf("[Server] %s, shutting down gateway and restoring agent configs", reason)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = gw.Shutdown(ctx)
		})
	}

	if gw.Server != nil {
		gw.Server.SetOnStopRequest(func() {
			triggerShutdown("web API stop request received")
		})
	}

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigChan)
	go func() {
		<-sigChan
		triggerShutdown("termination signal received")
	}()

	ln, err := gw.ListenOrReclaim()
	if err != nil {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = gw.Shutdown(shutCtx)
		cancel()
		log.Fatalf("[Server] gateway startup failed: %v", err)
	}

	if err := gw.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = gw.Shutdown(shutCtx)
		cancel()
		log.Fatalf("[Server] gateway exited: %v", err)
	}
	<-shutdownDone
}
