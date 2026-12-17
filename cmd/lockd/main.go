package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"bluelock/internal/api"
	"bluelock/internal/bridge"
	"bluelock/internal/engine"
	"bluelock/internal/store"
)

func main() {
	var (
		addr        = flag.String("addr", "127.0.0.1:17890", "HTTP listen address (loopback recommended)")
		driver      = flag.String("driver", "auto", "Platform driver: auto | macos | windows | sim")
		helperPath  = flag.String("helper-path", "", "Explicit path to native helper binary")
		dataDir     = flag.String("data-dir", "", "Directory for config & paired device persistence")
		frontendDir = flag.String("frontend-dir", "", "Optional directory containing built frontend/dist files")
		dryRun      = flag.Bool("dry-run", false, "Force Dry-Run mode (simulate screen lock without locking OS)")
		menubar     = flag.Bool("menubar", false, "Enable native OS menu bar / system tray UI in helper")
		consoleURL  = flag.String("console-url", "https://home.zhaoyouning.com/bluelock/", "Web control panel URL opened from tray menu")
	)
	flag.Parse()

	// Auto-enable native menu bar UI when launched inside macOS BlueLock.app bundle.
	exePath, _ := os.Executable()
	inAppBundle := runtime.GOOS == "darwin" && filepath.Base(filepath.Dir(exePath)) == "MacOS"
	enableMenubar := *menubar || inAppBundle

	// Prevent duplicate instances: if daemon is already listening on addr, open console URL and exit cleanly.
	if conn, err := net.DialTimeout("tcp", *addr, 300*time.Millisecond); err == nil {
		_ = conn.Close()
		log.Printf("BlueLock daemon is already running on http://%s; opening console.", *addr)
		openBrowser(*consoleURL)
		return
	}

	helperArgs := buildHelperArgs(enableMenubar, *addr, *consoleURL)
	adapter, err := selectAdapter(*driver, *helperPath, helperArgs)
	if err != nil {
		log.Fatalf("select platform adapter: %v", err)
	}

	resolvedDataDir := *dataDir
	if resolvedDataDir == "" {
		if cfgDir, err := os.UserConfigDir(); err == nil {
			subDir := "BlueLock"
			if adapter.DriverName() == "simulator" {
				subDir = filepath.Join("BlueLock", "simulator")
			}
			resolvedDataDir = filepath.Join(cfgDir, subDir)
		}
	}

	st, err := store.New(resolvedDataDir)
	if err != nil {
		log.Fatalf("initialize store: %v", err)
	}

	if *dryRun {
		cfg := st.GetConfig()
		cfg.DryRun = true
		if err := st.SaveConfig(cfg); err != nil {
			log.Printf("warning: failed to persist dry-run flag: %v", err)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	machine := engine.NewMachine(st, adapter)
	if err := machine.Start(ctx); err != nil {
		log.Fatalf("start engine: %v", err)
	}
	defer func() { _ = machine.Close() }()

	// Auto-detect built frontend/dist (supports both dev checkout and packaged app bundle).
	resolvedFrontend := *frontendDir
	if resolvedFrontend == "" {
		exeDir := filepath.Dir(exePath)
		candidates := []string{
			filepath.Join(exeDir, "..", "Resources", "frontend"),
			filepath.Join(exeDir, "frontend"),
			"../frontend/dist",
			"./frontend/dist",
		}
		for _, candidate := range candidates {
			if info, err := os.Stat(filepath.Join(candidate, "index.html")); err == nil && !info.IsDir() {
				resolvedFrontend = candidate
				break
			}
		}
	}

	srv := api.NewServer(machine, resolvedFrontend)
	defer srv.Close()

	httpServer := &http.Server{
		Addr:              *addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("BlueLock daemon v%s listening on http://%s (driver=%s, menubar=%v, dryRun=%v, dataDir=%s)",
			api.Version, *addr, adapter.DriverName(), enableMenubar, st.GetConfig().DryRun, resolvedDataDir)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http server error: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("Shutting down BlueLock daemon...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
}

func buildHelperArgs(menubar bool, addr, consoleURL string) []string {
	var args []string
	if menubar {
		args = append(args, "--menubar")
	}
	if addr != "" {
		args = append(args, "--api-url", "http://"+addr)
	}
	if consoleURL != "" {
		args = append(args, "--console-url", consoleURL)
	}
	return args
}

func selectAdapter(driver, explicitPath string, helperArgs []string) (bridge.PlatformAdapter, error) {
	switch driver {
	case "sim", "simulator":
		return bridge.NewSimulatorAdapter(), nil
	case "macos":
		p := resolveMacHelper(explicitPath)
		if p == "" {
			return nil, fmt.Errorf("macOS helper binary not found; build it with backend/native/macos/scripts/build.sh or pass --helper-path")
		}
		return bridge.NewProcessAdapter("macos", p, helperArgs...), nil
	case "windows":
		p := resolveWindowsHelper(explicitPath)
		if p == "" {
			return nil, fmt.Errorf("Windows helper binary not found; build it with backend/native/windows/scripts/build.ps1 or pass --helper-path")
		}
		return bridge.NewProcessAdapter("windows", p, helperArgs...), nil
	case "auto":
		if runtime.GOOS == "darwin" {
			if p := resolveMacHelper(explicitPath); p != "" {
				log.Printf("Auto-detected macOS native helper: %s", p)
				return bridge.NewProcessAdapter("macos", p, helperArgs...), nil
			}
		}
		if runtime.GOOS == "windows" {
			if p := resolveWindowsHelper(explicitPath); p != "" {
				log.Printf("Auto-detected Windows native helper: %s", p)
				return bridge.NewProcessAdapter("windows", p, helperArgs...), nil
			}
		}
		log.Printf("Native helper not built yet for %s; falling back to built-in Simulator driver (run native build script for live hardware)", runtime.GOOS)
		return bridge.NewSimulatorAdapter(), nil
	default:
		return nil, fmt.Errorf("unknown driver %q (expected auto, macos, windows, or sim)", driver)
	}
}

func resolveMacHelper(explicit string) string {
	exePath, _ := os.Executable()
	exeDir := filepath.Dir(exePath)
	candidates := []string{
		explicit,
		filepath.Join(exeDir, "BlueLockMacHelper"),
		filepath.Join(exeDir, "..", "Helpers", "BlueLockMacHelper.app", "Contents", "MacOS", "BlueLockMacHelper"),
		"./native/macos/build/BlueLockMacHelper.app/Contents/MacOS/BlueLockMacHelper",
		"./backend/native/macos/build/BlueLockMacHelper.app/Contents/MacOS/BlueLockMacHelper",
		"./native/macos/.build/release/BlueLockMacHelper",
	}
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c
		}
	}
	return ""
}

func resolveWindowsHelper(explicit string) string {
	exePath, _ := os.Executable()
	exeDir := filepath.Dir(exePath)
	candidates := []string{
		explicit,
		filepath.Join(exeDir, "BlueLockWinHelper.exe"),
		"./native/windows/publish/BlueLockWinHelper.exe",
		"./backend/native/windows/publish/BlueLockWinHelper.exe",
	}
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c
		}
	}
	return ""
}

func openBrowser(url string) {
	if url == "" {
		return
	}
	switch runtime.GOOS {
	case "darwin":
		_ = exec.Command("open", url).Start()
	case "windows":
		_ = exec.Command("cmd", "/c", "start", "", url).Start()
	}
}
