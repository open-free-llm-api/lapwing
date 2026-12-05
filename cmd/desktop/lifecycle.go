package main

import (
	"context"
	"log"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	"github.com/open-free-llm-api/lapwing/internal/eventbus"
	"github.com/open-free-llm-api/lapwing/internal/gateway"
)

const (
	EventShowWindow eventbus.EventKey = "desktop:window:show"
	EventHideWindow eventbus.EventKey = "desktop:window:hide"
	EventQuitApp    eventbus.EventKey = "desktop:app:quit"
)

type AppCoordinator struct {
	bus        *eventbus.EventBus
	gw         *gateway.Gateway
	quitting   atomic.Bool
	quitMu     sync.Mutex
	quitActive bool
	quitCancel context.CancelFunc
	uiMu       sync.Mutex
	win        *mygo.Window
	tray       *mygo.Tray
}

func NewAppCoordinator(bus *eventbus.EventBus, gw *gateway.Gateway) *AppCoordinator {
	c := &AppCoordinator{
		bus: bus,
		gw:  gw,
	}
	c.registerSubscribers()
	return c
}

func (c *AppCoordinator) Bus() *eventbus.EventBus {
	return c.bus
}

func (c *AppCoordinator) SetWindow(w *mygo.Window) {
	c.uiMu.Lock()
	c.win = w
	c.uiMu.Unlock()
}

func (c *AppCoordinator) getWindow() *mygo.Window {
	c.uiMu.Lock()
	defer c.uiMu.Unlock()
	return c.win
}

func (c *AppCoordinator) SetTray(t *mygo.Tray) {
	c.uiMu.Lock()
	c.tray = t
	c.uiMu.Unlock()
}

func (c *AppCoordinator) DestroyTray() {
	c.uiMu.Lock()
	t := c.tray
	c.tray = nil
	c.uiMu.Unlock()
	if t != nil {
		t.Destroy()
	}
}

func (c *AppCoordinator) IsQuitting() bool {
	return c.quitting.Load()
}

func (c *AppCoordinator) SetQuitting(v bool) {
	c.quitting.Store(v)
}

// CancelWatchdog cancels the 5-second forced-exit watchdog once shutdown completes or is aborted.
func (c *AppCoordinator) CancelWatchdog() {
	c.quitMu.Lock()
	if c.quitCancel != nil {
		c.quitCancel()
		c.quitCancel = nil
	}
	c.quitMu.Unlock()
}

// CancelQuit reverts quit state and cancels the forced-exit watchdog when the OS cancels termination.
func (c *AppCoordinator) CancelQuit() {
	c.quitting.Store(false)
	c.quitMu.Lock()
	if c.quitCancel != nil {
		c.quitCancel()
		c.quitCancel = nil
	}
	c.quitActive = false
	c.quitMu.Unlock()
}

func (c *AppCoordinator) EmitShowWindow(source string) {
	if c.quitting.Load() {
		return
	}
	c.bus.Emit(EventShowWindow, source)
}

// EmitQuit initiates shutdown idempotently while a quit sequence is active; can be re-triggered if canceled.
func (c *AppCoordinator) EmitQuit(source string) {
	c.quitMu.Lock()
	if c.quitActive {
		c.quitMu.Unlock()
		return
	}
	c.quitActive = true
	c.quitting.Store(true)
	watchCtx, cancel := context.WithCancel(context.Background())
	c.quitCancel = cancel
	c.quitMu.Unlock()

	c.bus.Emit(EventQuitApp, quitRequest{source: source, ctx: watchCtx})
}

type quitRequest struct {
	source string
	ctx    context.Context
}

func (c *AppCoordinator) registerSubscribers() {
	c.bus.Subscribe(EventShowWindow, func(payload interface{}) {
		mygo.RunOnMain(func() {
			win := c.getWindow()
			if c.quitting.Load() || win == nil || win.IsDestroyed() {
				return
			}
			if mygo.App.IsHidden() {
				mygo.App.Show()
			}
			if win.IsMinimized() {
				win.Restore()
			}
			win.Show()
			win.Focus()
			mygo.App.Focus()
		})
	})

	c.bus.Subscribe(EventHideWindow, func(payload interface{}) {
		mygo.RunOnMain(func() {
			if win := c.getWindow(); win != nil {
				win.Hide()
			}
		})
	})

	c.bus.SubscribeAsync(EventQuitApp, func(payload interface{}) {
		req, ok := payload.(quitRequest)
		source := "unknown"
		watchCtx := context.Background()
		if ok {
			source = req.source
			watchCtx = req.ctx
		}
		log.Printf("[Desktop] quit requested (source=%s), shutting down", source)

		c.quitting.Store(true)

		// Cancelable 5s fallback watchdog so hung UI teardown cannot block process exit;
		// canceled via watchCtx if OnQuit completes normally or OnQuitCanceled fires.
		go func(ctx context.Context) {
			timer := time.NewTimer(5 * time.Second)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				if !c.quitting.Load() {
					return
				}
				log.Println("[Desktop] shutdown timed out, forcing exit")
				shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				_ = c.gw.Shutdown(shutCtx)
				cancel()
				os.Exit(0)
			}
		}(watchCtx)

		mygo.RunOnMain(func() {
			if !c.quitting.Load() {
				return
			}
			c.DestroyTray()
			mygo.App.Quit()
		})
	})
}
