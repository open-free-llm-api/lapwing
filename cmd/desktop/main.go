package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/egoist/mygo"

	"github.com/open-free-llm-api/lapwing/internal/cloud"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/eventbus"
	"github.com/open-free-llm-api/lapwing/internal/gateway"
	"github.com/open-free-llm-api/lapwing/internal/server"
)

//go:embed locales.json
var localesJSON []byte

type DesktopLocale struct {
	OpenDashboard      string `json:"open_dashboard"`
	CopyAddress        string `json:"copy_address"`
	StatusRunning      string `json:"status_running"`
	Language           string `json:"language"`
	English            string `json:"english"`
	Chinese            string `json:"chinese"`
	Quit               string `json:"quit"`
	ToolTip            string `json:"tooltip"`
	SettingsMenu       string `json:"settings_menu"`
	StartupErrorTitle    string `json:"startup_error_title"`
	StartupSetupFailed   string `json:"startup_setup_failed"`
	StartupBindFailed    string `json:"startup_bind_failed"`
	StartupUpgradeFailed string `json:"startup_upgrade_failed"`
}

var desktopLocales = loadDesktopLocales()

func loadDesktopLocales() map[string]DesktopLocale {
	locales := make(map[string]DesktopLocale)
	_ = json.Unmarshal(localesJSON, &locales)
	return locales
}

func getDesktopLocale(lang string) DesktopLocale {
	if loc, ok := desktopLocales[lang]; ok {
		return loc
	}
	if loc, ok := desktopLocales["en"]; ok {
		return loc
	}
	return DesktopLocale{
		OpenDashboard:      "Open Dashboard",
		CopyAddress:        "Copy Gateway URL (%s)",
		StatusRunning:      "Status: Running (:%s)",
		Language:           "Language",
		English:            "English",
		Chinese:            "Chinese",
		Quit:               "Quit Lapwing",
		ToolTip:            "Lapwing is running (%s)",
		SettingsMenu:       "Settings...",
		StartupErrorTitle:    "Lapwing Startup Failed",
		StartupSetupFailed:   "Failed to initialize gateway core: %v",
		StartupBindFailed:    "Failed to bind gateway port %s: %v",
		StartupUpgradeFailed: "Could not stop the running older Lapwing (v%s). Please quit the older version from the system tray or menu bar, then relaunch Lapwing v%s.",
	}
}

func settingsMenuLabel(lang string) string {
	return getDesktopLocale(lang).SettingsMenu
}

func installMacSettingsMenu(lang string, win *mygo.Window, app *AppCoordinator) *mygo.MenuItem {
	settings := &mygo.MenuItem{
		Label: settingsMenuLabel(lang), Accelerator: "Cmd+,",
		Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
			app.EmitShowWindow("settings_menu")
			if page := win.Page(); page != nil {
				_, _ = page.Eval("window.dispatchEvent(new Event('lapwing:settings'))")
			}
		},
	}
	mygo.App.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleAppMenu, Submenu: []*mygo.MenuItem{
			{Role: mygo.RoleAbout}, mygo.Separator(), settings, mygo.Separator(),
			{Role: mygo.RoleServices}, mygo.Separator(), {Role: mygo.RoleHide},
			{Role: mygo.RoleHideOthers}, {Role: mygo.RoleUnhide}, mygo.Separator(), {Role: mygo.RoleQuit},
		}},
		{Role: mygo.RoleFileMenu}, {Role: mygo.RoleEditMenu}, {Role: mygo.RoleViewMenu}, {Role: mygo.RoleWindowMenu},
	}))
	return settings
}

func buildTrayMenu(currentLang, endpointURL, port string, win *mygo.Window, onLangChange func(string), app *AppCoordinator) *mygo.Menu {
	t := getDesktopLocale(currentLang)

	return mygo.NewMenu([]*mygo.MenuItem{
		{
			Label: t.OpenDashboard,
			Click: func(item *mygo.MenuItem, w *mygo.Window) {
				app.EmitShowWindow("tray_menu")
			},
		},
		{
			Label: fmt.Sprintf(t.CopyAddress, endpointURL),
			Click: func(item *mygo.MenuItem, w *mygo.Window) {
				mygo.Clipboard.WriteText(endpointURL)
			},
		},
		mygo.Separator(),
		{
			Label:    fmt.Sprintf(t.StatusRunning, port),
			Disabled: true,
		},
		mygo.Separator(),
		{
			Label: t.Language,
			Submenu: []*mygo.MenuItem{
				{
					Label:   t.English,
					Checked: currentLang == "en",
					Click: func(item *mygo.MenuItem, w *mygo.Window) {
						onLangChange("en")
					},
				},
				{
					Label:   t.Chinese,
					Checked: currentLang == "zh",
					Click: func(item *mygo.MenuItem, w *mygo.Window) {
						onLangChange("zh")
					},
				},
			},
		},
		mygo.Separator(),
		{
			Label: t.Quit,
			Click: func(item *mygo.MenuItem, w *mygo.Window) {
				app.EmitQuit("tray_menu")
			},
		},
	})
}

func main() {
	for _, arg := range os.Args[1:] {
		if arg == "-v" || arg == "--version" || arg == "version" {
			fmt.Printf("Lapwing Desktop v%s (%s/%s)\n", server.FullVersion(), runtime.GOOS, runtime.GOARCH)
			return
		}
	}

	startupLocale := getDesktopLocale(config.LoadUISettings().Language)

	// Acquire cross-platform single-instance lock so relaunching while minimized to tray
	// forwards activation to the existing instance via OnSecondInstance.
	// If a strictly older Lapwing version is currently running (and this is not a deep-link launch),
	// gracefully stop the older instance first so launching a newly downloaded version seamlessly
	// upgrades instead of waking the old window and exiting.
	mygo.App.SetName("Lapwing")
	upgradedFrom, upgradeErr := gateway.ReclaimOlderDesktopInstance("config.toml", server.Version, os.Args[1:])
	if upgradeErr != nil {
		errMsg := fmt.Sprintf(startupLocale.StartupUpgradeFailed, strings.TrimPrefix(upgradedFrom, "v"), strings.TrimPrefix(server.Version, "v"))
		gateway.ShowDesktopError(startupLocale.StartupErrorTitle, errMsg)
		log.Printf("[Desktop] failed to replace older Lapwing (%s -> %s): %v", upgradedFrom, server.Version, upgradeErr)
		os.Exit(1)
	}
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}
	_ = cloud.RegisterURLScheme()

	gw, err := gateway.SetupWithOptions("config.toml", gateway.Options{
		AppMode:      "desktop",
		UpgradedFrom: upgradedFrom,
	})
	if err != nil {
		errMsg := fmt.Sprintf(startupLocale.StartupSetupFailed, err)
		gateway.ShowDesktopError(startupLocale.StartupErrorTitle, errMsg)
		log.Fatalf("[Desktop] gateway setup failed: %v", err)
	}

	// Bind the TCP port synchronously before opening the WebView; reclaim an existing
	// Lapwing instance or surface a native error dialog if a third-party process holds it.
	ln, err := gw.ListenOrReclaim()
	if err != nil {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = gw.Shutdown(shutCtx)
		cancel()
		errMsg := fmt.Sprintf(startupLocale.StartupBindFailed, gw.Addr, err)
		gateway.ShowDesktopError(startupLocale.StartupErrorTitle, errMsg)
		log.Fatalf("[Desktop] failed to bind gateway address %s: %v", gw.Addr, err)
	}
	if gw.Server != nil && gw.Server.GetConfig().IsLaunchAtLoginEnabled() {
		if exe, err := os.Executable(); err == nil && !strings.Contains(exe, "go-build") {
			if err := config.SyncLaunchAtLogin(true); err != nil {
				log.Printf("[Desktop] launch-at-login startup sync warning: %v", err)
			}
		}
	}

	bus := eventbus.New()
	app := NewAppCoordinator(bus, gw)
	if gw.Server != nil {
		gw.Server.SetOnStopRequest(func() {
			app.EmitQuit("web_api_stop")
		})
		gw.Server.SetOnCloudLoginComplete(func() {
			app.EmitShowWindow("cloud_oauth_callback")
		})
		gw.Server.SetClipboardWriter(func(text string) error {
			mygo.Clipboard.WriteText(text)
			return nil
		})
	}

	// On Unix, mygo.App.Run handles SIGINT/SIGTERM directly; register manually only on Windows.
	if runtime.GOOS == "windows" {
		sigChan := make(chan os.Signal, 1)
		signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)
		go func() {
			<-sigChan
			app.EmitQuit("os_signal_interrupt")
		}()
	}

	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
		app.SetQuitting(true)
		app.DestroyTray()
	})
	mygo.App.OnQuitCanceled(func() {
		app.CancelQuit()
	})
	mygo.App.OnQuit(func() {
		app.CancelWatchdog()
		log.Println("[Desktop] OnQuit received, shutting down gateway gracefully")
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = gw.Shutdown(ctx)
	})
	handleDeepLink := func(rawURL string) {
		if gw.Server == nil {
			return
		}
		if err := gw.Server.EnqueueDeepLink(rawURL); err != nil {
			log.Printf("[Desktop] ignored invalid deep link: %v", err)
			return
		}
		app.EmitShowWindow("deep_link")
	}

	for _, arg := range os.Args[1:] {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(arg)), cloud.DeepLinkScheme+"://") {
			handleDeepLink(arg)
			break
		}
	}

	mygo.App.OnActivate(func(hasVisibleWindows bool) {
		app.EmitShowWindow("dock_reopen")
	})
	mygo.App.OnOpenURL(func(rawURL string) {
		handleDeepLink(rawURL)
	})
	mygo.App.OnSecondInstance(func(args []string, workingDir string) {
		for _, arg := range args {
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(arg)), cloud.DeepLinkScheme+"://") {
				handleDeepLink(arg)
				return
			}
		}
		app.EmitShowWindow("second_instance")
	})

	go func() {
		if err := gw.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("[Desktop] gateway HTTP server exited: %v", err)
		}
	}()

	uiPort := gw.Config.Port
	if uiPort == "" {
		uiPort = config.DefaultPort
	}
	uiHost := "127.0.0.1"
	if !gw.Config.AllowLAN && gw.Config.Host != "" && gw.Config.Host != "0.0.0.0" {
		uiHost = gw.Config.Host
	}
	dashboardURL := fmt.Sprintf("http://%s:%s/", uiHost, uiPort)
	endpointURL := fmt.Sprintf("http://%s:%s", uiHost, uiPort)

	mygo.App.WhenReady(func() {
		appIcon := generateAppIcon512()
		if mygo.App.Dock != nil && len(appIcon) > 0 {
			_ = mygo.App.Dock.SetIcon(appIcon)
		}

		devToolsMode := mygo.DevToolsDisabled
		if v := strings.TrimSpace(os.Getenv("LAPWING_DEVTOOLS")); v == "1" || strings.EqualFold(v, "true") {
			devToolsMode = mygo.DevToolsEnabled
		}

		win := mygo.NewWindow(mygo.WindowOptions{
			Title:         "Lapwing",
			URL:           dashboardURL,
			Width:         1320,
			Height:        860,
			MinWidth:      1000,
			MinHeight:     650,
			TitleBarStyle: mygo.TitleBarDefault,
			Page: mygo.PageOptions{
				DevTools: devToolsMode,
			},
		})
		if devToolsMode != mygo.DevToolsEnabled && win.Page() != nil {
			// Suppress browser context menu on non-editable areas without a text selection.
			win.Page().OnContextMenu(func(e *mygo.ContextMenuEvent) {
				if !e.Editable && strings.TrimSpace(e.SelectionText) == "" {
					e.PreventDefault()
				}
			})
		}
		if len(appIcon) > 0 {
			_ = win.SetIcon(appIcon)
		}
		app.SetWindow(win)

		win.OnClose(func(e *mygo.CloseEvent) {
			if app.IsQuitting() {
				return
			}
			// Route window close through EmitQuit when minimize-to-tray is disabled to avoid
			// racing native window teardown against gateway shutdown.
			if gw.Server != nil && !gw.Server.GetConfig().IsMinimizeToTrayEnabled() {
				e.PreventDefault()
				app.EmitQuit("window_x_close_app")
				return
			}
			e.PreventDefault()
			app.Bus().Emit(EventHideWindow, "window_x_click")
		})

		iconBytes := generateTrayIcon()

		currentLang := config.LoadUISettings().Language

		var settingsMenu *mygo.MenuItem
		if runtime.GOOS == "darwin" {
			settingsMenu = installMacSettingsMenu(currentLang, win, app)
		}

		var tray *mygo.Tray
		var updateTray func(lang string)
		updateTray = func(lang string) {
			currentLang = lang
			if settingsMenu != nil {
				settingsMenu.SetLabel(settingsMenuLabel(lang))
			}
			t := getDesktopLocale(lang)
			if tray != nil {
				tray.SetToolTip(fmt.Sprintf(t.ToolTip, endpointURL))
				tray.SetMenu(buildTrayMenu(lang, endpointURL, uiPort, win, func(selectedLang string) {
					if selectedLang == currentLang {
						return
					}
					_ = config.SaveUISettings(config.UISettings{Language: selectedLang})
					if gw.Server != nil {
						gw.Server.SetUILanguage(selectedLang)
					}
					updateTray(selectedLang)
					if win != nil && win.Page() != nil {
						_, _ = win.Page().Eval(fmt.Sprintf("window.__setLanguage && window.__setLanguage('%s')", selectedLang))
					}
				}, app))
			}
		}

		initialMenu := buildTrayMenu(currentLang, endpointURL, uiPort, win, func(selectedLang string) {
			if selectedLang == currentLang {
				return
			}
			_ = config.SaveUISettings(config.UISettings{Language: selectedLang})
			if gw.Server != nil {
				gw.Server.SetUILanguage(selectedLang)
			}
			updateTray(selectedLang)
			if win != nil && win.Page() != nil {
				_, _ = win.Page().Eval(fmt.Sprintf("window.__setLanguage && window.__setLanguage('%s')", selectedLang))
			}
		}, app)

		initTexts := getDesktopLocale(currentLang)
		trayOpts := mygo.TrayOptions{
			ID:      "lapwing-tray",
			Title:   "Lapwing",
			ToolTip: fmt.Sprintf(initTexts.ToolTip, endpointURL),
			Menu:    initialMenu,
		}
		if len(iconBytes) > 0 {
			trayOpts.Icon = iconBytes
			trayOpts.IconIsTemplate = false
		}

		createdTray, err := mygo.NewTray(trayOpts)
		if err != nil {
			log.Printf("[Desktop] failed to create system tray: %v", err)
		} else {
			tray = createdTray
			app.SetTray(tray)
			tray.OnClick(func() {
				app.EmitShowWindow("tray_click")
			})
		}

		if gw.Server != nil {
			gw.Server.SetOnLanguageChange(func(newLang string) {
				mygo.RunOnMain(func() {
					updateTray(newLang)
				})
			})
		}

		log.Printf("[Desktop] started (lang=%s, url=%s)", currentLang, dashboardURL)
	})

	runErr := mygo.App.Run()
	log.Println("[Desktop] main loop exited, shutting down")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	_ = gw.Shutdown(ctx)
	cancel()
	if runErr != nil {
		log.Fatalf("[Desktop] exited with error: %v", runErr)
	}
	os.Exit(0)
}
