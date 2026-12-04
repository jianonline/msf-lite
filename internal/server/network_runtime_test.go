package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestNetworkRuntimeLifecycle(t *testing.T) {
	t.Setenv("MSF_RUNTIME", "native")
	app := newTestApp(t)
	cfg := SetupConfig{
		Username:          "root",
		SelectedInterface: "en0",
		LinuxProxyMode:    "tun",
		ProxyCore:         "mihomo",
		MosDNSEnabled:     true,
	}
	cfg.defaults()
	if _, err := app.insertInitializedSetup(cfg); err != nil {
		t.Fatal(err)
	}
	installRuntimeTestBinary(t, app, "mihomo")
	installRuntimeTestBinary(t, app, "mosdns")

	var modesMu sync.Mutex
	var modes []string
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/configs":
			if r.Method == http.MethodPatch {
				var body map[string]string
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				modesMu.Lock()
				modes = append(modes, body["mode"])
				modesMu.Unlock()
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"mode": "rule"})
		case "/traffic":
			_ = json.NewEncoder(w).Encode(map[string]any{"up": 1024, "down": 4096})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(controller.Close)
	app.setSetting("mihomo_controller_endpoint", controller.URL)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = app.Services.StopAll(ctx)
	})

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := app.performNetworkRuntimeAction(ctx, "enable"); err != nil {
		t.Fatalf("enable runtime: %v", err)
	}
	if !app.Services.Status("mihomo").Running || !app.Services.Status("mosdns").Running {
		t.Fatalf("enable should start both services: %#v", app.Services.List())
	}
	if got := app.networkRuntimeDesired(); got != runtimeStateEnabled {
		t.Fatalf("desired state after enable = %q, want %q", got, runtimeStateEnabled)
	}
	if got := app.networkRuntimeSnapshot(ctx)["effective_state"]; got != runtimeStateEnabled {
		t.Fatalf("effective state after enable = %#v, want %q", got, runtimeStateEnabled)
	}

	if err := app.performNetworkRuntimeAction(ctx, "disable"); err != nil {
		t.Fatalf("safe disable runtime: %v", err)
	}
	if !app.Services.Status("mihomo").Running || !app.Services.Status("mosdns").Running {
		t.Fatal("safe disable must keep Mihomo and MosDNS running")
	}
	if got := app.networkRuntimeDesired(); got != runtimeStateDirect {
		t.Fatalf("desired state after safe disable = %q, want %q", got, runtimeStateDirect)
	}

	if err := app.performNetworkRuntimeAction(ctx, "restart"); err != nil {
		t.Fatalf("restart runtime: %v", err)
	}
	if !app.Services.Status("mihomo").Running || !app.Services.Status("mosdns").Running {
		t.Fatal("restart should leave both services running")
	}
	if got := app.networkRuntimeDesired(); got != runtimeStateDirect {
		t.Fatalf("restart should preserve direct desired state, got %q", got)
	}

	if err := app.performNetworkRuntimeAction(ctx, "stop"); err != nil {
		t.Fatalf("full stop runtime: %v", err)
	}
	if app.Services.Status("mihomo").Running || app.Services.Status("mosdns").Running {
		t.Fatalf("full stop should stop both services: %#v", app.Services.List())
	}
	if got := app.networkRuntimeDesired(); got != runtimeStateStopped {
		t.Fatalf("desired state after full stop = %q, want %q", got, runtimeStateStopped)
	}

	modesMu.Lock()
	gotModes := strings.Join(modes, ",")
	modesMu.Unlock()
	if gotModes != "rule,direct,direct" {
		t.Fatalf("Mihomo runtime mode changes = %q, want rule,direct,direct", gotModes)
	}
}

func TestNetworkRuntimeRequiresInitializationAndAuthorization(t *testing.T) {
	app := newTestApp(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := app.performNetworkRuntimeAction(ctx, "enable"); err == nil || !strings.Contains(err.Error(), "尚未完成初始化") {
		t.Fatalf("uninitialized enable error = %v", err)
	}

	admin := tokenForRole(t, app, "admin")
	readToken := createAPITokenForTest(t, app, admin, map[string]any{"name": "net-read", "scope": "read"})
	if res := requestJSON(t, app, http.MethodGet, "/api/v1/network/runtime", readToken, nil); res.Code != http.StatusOK {
		t.Fatalf("read token should read runtime state: status=%d body=%s", res.Code, res.Body.String())
	}
	if res := requestJSON(t, app, http.MethodPost, "/api/v1/network/runtime/enable", readToken, nil); res.Code != http.StatusForbidden {
		t.Fatalf("read token should not mutate runtime state: status=%d body=%s", res.Code, res.Body.String())
	}
	operateToken := createAPITokenForTest(t, app, admin, map[string]any{"name": "net-operate", "scope": "operate"})
	if res := requestJSON(t, app, http.MethodPost, "/api/v1/network/runtime/enable", operateToken, nil); res.Code != http.StatusConflict {
		t.Fatalf("operate token should reach runtime action handler: status=%d body=%s", res.Code, res.Body.String())
	}
}

func installRuntimeTestBinary(t *testing.T, app *App, component string) {
	t.Helper()
	path := filepath.Join(app.DataDir, "data/binaries", component, component)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ntrap 'exit 0' TERM INT\nwhile :; do sleep 1; done\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}
