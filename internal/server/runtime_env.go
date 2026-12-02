package server

import (
	"context"
	"errors"
	"os"
	"runtime"
	"strings"
)

const dockerUpdateDisabledReason = "Docker containers should be updated by pulling a new image"

func IsDockerRuntime() bool {
	mode := strings.ToLower(strings.TrimSpace(os.Getenv("MSF_RUNTIME")))
	if mode == "docker" || mode == "container" {
		return true
	}
	if mode != "" {
		return false
	}
	if fileExists("/.dockerenv") {
		return true
	}
	for _, path := range []string{"/proc/1/cgroup", "/proc/self/cgroup"} {
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		text := strings.ToLower(string(b))
		if strings.Contains(text, "docker") || strings.Contains(text, "containerd") || strings.Contains(text, "kubepods") || strings.Contains(text, "podman") {
			return true
		}
	}
	return false
}

func IsMacOSRuntime() bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MSF_RUNTIME"))) {
	case "macos", "darwin", "macos-daemon":
		return true
	default:
		return false
	}
}

func DockerCleanupNetworkOnExit() bool {
	value := strings.ToLower(strings.TrimSpace(os.Getenv("MSF_DOCKER_CLEANUP_NETWORK_ON_EXIT")))
	return value == "" || value == "1" || value == "true" || value == "yes" || value == "on"
}

func DockerNetworkMode() string {
	value := strings.ToLower(strings.TrimSpace(os.Getenv("MSF_DOCKER_NETWORK_MODE")))
	switch value {
	case "macvlan", "macvlan-tun":
		return "macvlan-tun"
	case "host", "host-tun", "":
		return "host-tun"
	default:
		return value
	}
}

func DockerUpdateDisabledReason() string {
	return dockerUpdateDisabledReason
}

func (a *App) ShutdownRuntime(ctx context.Context) error {
	a.networkRuntimeMu.Lock()
	defer a.networkRuntimeMu.Unlock()
	var errs []error
	cfg, _ := a.latestSetupConfig()
	cfg.defaults()
	if err := restorePlatformNetwork(ctx, a, cfg); err != nil {
		errs = append(errs, err)
	}
	if err := a.Services.Shutdown(ctx); err != nil {
		errs = append(errs, err)
	}
	// While msf is down its nft redirect target (7877/7896) is gone; leftover
	// rules would blackhole every TCP flow through the gateway until msf
	// returns.  Clear what we own on every exit path we control — systemd's
	// ExecStopPost covers the ones we don't (SIGKILL, crash).  Docker keeps
	// its explicit opt-out for preserving rules across container restarts.
	if runtime.GOOS == "linux" && (!IsDockerRuntime() || DockerCleanupNetworkOnExit()) && a.shouldCleanupDockerNetwork() {
		if _, clearErr := a.clearNFT(ctx); clearErr != nil {
			errs = append(errs, clearErr)
		}
	}
	return errors.Join(errs...)
}

func (a *App) shouldCleanupDockerNetwork() bool {
	if desired := a.setting(nftDesiredKey, ""); desired != "" {
		return desired == "true"
	}
	if cfg, ok := a.latestSetupConfig(); ok {
		cfg.defaults()
		return shouldRestoreNFT(cfg)
	}
	return false
}
