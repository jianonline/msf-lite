package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestMihomoProviderGetRuntimeOnlyDoesNotPanic(t *testing.T) {
	app := newTestApp(t)
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/providers/proxies/runtime-only" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"name":"runtime-only","vehicleType":"HTTP","proxies":[]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer controller.Close()
	app.setSetting("mihomo_controller_endpoint", controller.URL)

	res := httptest.NewRecorder()
	app.writeMihomoProviderGet(res, "runtime-only", "proxy-providers", "/providers/proxies/")
	if res.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
	var payload struct {
		Success bool           `json:"success"`
		Data    map[string]any `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if !payload.Success {
		t.Fatalf("expected success=true, got body=%s", res.Body.String())
	}
	if payload.Data["name"] != "runtime-only" || payload.Data["runtime"] == nil {
		t.Fatalf("unexpected data=%#v", payload.Data)
	}
}

func TestSingBoxConfigRollbackRejectsNonSingBoxHistory(t *testing.T) {
	app := newTestApp(t)
	original := `{"inbounds":[],"outbounds":[{"type":"direct","tag":"direct"}]}` + "\n"
	if err := app.writeTextFile(singboxActiveConfigRelPath, original); err != nil {
		t.Fatal(err)
	}

	mihomoID := app.createConfigHistory("mihomo", "configs/mihomo/config.yaml", "mixed-port: 7890\n", "mihomo snapshot", "tester")
	if mihomoID <= 0 {
		t.Fatalf("expected positive history id, got %d", mihomoID)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/singbox/config/"+strconv.FormatInt(mihomoID, 10)+"/rollback", nil)
	req.SetPathValue("id", strconv.FormatInt(mihomoID, 10))
	res := httptest.NewRecorder()
	app.handleSingBoxConfigRollback(res, req)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-singbox history rollback, got %d body=%s", res.Code, res.Body.String())
	}

	got, err := app.readTextFile(singboxActiveConfigRelPath)
	if err != nil {
		t.Fatal(err)
	}
	if got != original {
		t.Fatalf("sing-box active config was overwritten: got %q", got)
	}

	invalidSingBoxID := app.createConfigHistory("singbox", singboxActiveConfigRelPath, "{not-valid-json", "corrupt snapshot", "tester")
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/singbox/config/"+strconv.FormatInt(invalidSingBoxID, 10)+"/rollback", nil)
	req2.SetPathValue("id", strconv.FormatInt(invalidSingBoxID, 10))
	res2 := httptest.NewRecorder()
	app.handleSingBoxConfigRollback(res2, req2)
	if res2.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid sing-box JSON rollback, got %d body=%s", res2.Code, res2.Body.String())
	}
}

func TestConfigRenameProtectsTopLevelDirs(t *testing.T) {
	app := newTestApp(t)
	for _, tc := range []struct {
		source string
		target string
	}{
		{source: "configs", target: "configs_moved"},
		{source: "logs", target: "logs_moved"},
		{source: "backups", target: "backups_moved"},
		{source: ".", target: "moved"},
		{source: "configs/test.yaml", target: "configs"},
	} {
		body, _ := json.Marshal(map[string]string{
			"source": tc.source,
			"target": tc.target,
		})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/config/rename", bytes.NewReader(body))
		res := httptest.NewRecorder()
		app.handleConfigRename(res, req)
		if res.Code != http.StatusBadRequest {
			t.Fatalf("rename %q -> %q: expected 400, got %d body=%s", tc.source, tc.target, res.Code, res.Body.String())
		}
	}
}

func TestSingBoxNodesPutDeduplicatesSubscriptionIDs(t *testing.T) {
	app := newTestApp(t)
	app.setSingBoxConfigMode("custom")

	body := `{
		"subscriptions": [
			{"name": "Airport", "url": "https://example.com/sub1"},
			{"name": "Airport", "url": "https://example.com/sub2"},
			{"name": "Airport", "url": "https://example.com/sub3"}
		],
		"apply": false
	}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/singbox/nodes", strings.NewReader(body))
	res := httptest.NewRecorder()
	app.handleSingBoxNodesPut(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}

	store := app.readSingBoxNodeStore()
	if len(store.Subscriptions) != 3 {
		t.Fatalf("expected 3 subscriptions, got %d", len(store.Subscriptions))
	}
	seen := map[string]bool{}
	for _, sub := range store.Subscriptions {
		if sub.ID == "" {
			t.Fatalf("subscription has empty ID: %+v", sub)
		}
		if seen[sub.ID] {
			t.Fatalf("duplicate subscription ID %q in %+v", sub.ID, store.Subscriptions)
		}
		seen[sub.ID] = true
	}
}

func TestLogStatsCountsFatalAsError(t *testing.T) {
	stats := logStats([]map[string]any{
		{"level": "info"},
		{"level": "warn"},
		{"level": "error"},
		{"level": "fatal"},
		{"level": "FATAL"},
		{"level": "debug"},
	})
	if stats["error"] != 3 {
		t.Fatalf("error count = %v, want 3 (stats=%#v)", stats["error"], stats)
	}
	if stats["info"] != 1 {
		t.Fatalf("info count = %v, want 1 (stats=%#v)", stats["info"], stats)
	}
}

func TestLogsDownloadSanitizesContentDisposition(t *testing.T) {
	app := newTestApp(t)
	logPath := filepath.Join(app.DataDir, "logs", "msf.log")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/logs/msf/download?format=zip", nil)
	req.SetPathValue("service", "msf")
	res := httptest.NewRecorder()
	app.handleLogsDownload(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("status=%d", res.Code)
	}
	cd := res.Header().Get("Content-Disposition")
	if !strings.HasPrefix(cd, "attachment; filename=") {
		t.Fatalf("unexpected Content-Disposition: %q", cd)
	}
}

func TestServiceManagerStabilizingPIDGuard(t *testing.T) {
	app := newTestApp(t)
	sm := app.Services
	sm.mu.Lock()
	sm.stabilizing["singbox"] = 2002
	sm.shuttingDown = true
	sm.mu.Unlock()

	// Watchdog for an older PID (1001) exits immediately because shuttingDown is true;
	// it must NOT erase stabilizing state owned by PID 2002.
	sm.watchProxyCoreStartupWithConfig("singbox", "mihomo", 1001, 50*time.Millisecond, 10*time.Millisecond, 1)

	sm.mu.Lock()
	got := sm.stabilizing["singbox"]
	sm.mu.Unlock()
	if got != 2002 {
		t.Fatalf("stabilizing PID = %d, want 2002", got)
	}
}
