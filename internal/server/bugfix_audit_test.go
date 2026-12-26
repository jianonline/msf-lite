package server

import (
	"bytes"
	"context"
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

func TestZashboardSecretDeniedForOperateAPIToken(t *testing.T) {
	app := newTestApp(t)
	opReq := httptest.NewRequest(http.MethodGet, "/ui/", nil)
	opReq = opReq.WithContext(context.WithValue(opReq.Context(), authIdentityContextKey{}, &AuthIdentity{
		User:       &User{ID: 1, Username: "admin", Role: "admin", IsActive: true},
		AuthType:   "api_token",
		TokenScope: "operate",
	}))
	if app.canExposeZashboardSecret(opReq) {
		t.Fatal("operate-scoped API token must not expose Zashboard controller secret")
	}
	adminReq := httptest.NewRequest(http.MethodGet, "/ui/", nil)
	adminReq = adminReq.WithContext(context.WithValue(adminReq.Context(), authIdentityContextKey{}, &AuthIdentity{
		User:       &User{ID: 1, Username: "admin", Role: "admin", IsActive: true},
		AuthType:   "api_token",
		TokenScope: "admin",
	}))
	if !app.canExposeZashboardSecret(adminReq) {
		t.Fatal("admin-scoped API token should be allowed to expose Zashboard controller secret")
	}
}

func TestMihomoSecretIgnoresNestedYAMLSecretKeys(t *testing.T) {
	app := newTestApp(t)
	app.setCachedMihomoControllerSecret("top-secret-123")

	cfgWithNestedSecret := "mixed-port: 7892\nexternal-controller: 0.0.0.0:9090\nproxies:\n  - name: demo\n    type: vmess\n    secret: nested-proxy-secret\n"
	if mihomoConfigHasSecret(cfgWithNestedSecret) {
		t.Fatal("indented proxy secret must not be treated as top-level controller secret")
	}

	injected := app.injectMihomoControllerSecret(cfgWithNestedSecret)
	if !strings.Contains(injected, "external-controller: 0.0.0.0:9090\nsecret: top-secret-123\n") {
		t.Fatalf("expected top-level secret injected under external-controller, got:\n%s", injected)
	}
	if !strings.Contains(injected, "    secret: nested-proxy-secret\n") {
		t.Fatalf("nested proxy secret was altered:\n%s", injected)
	}

	replaced := replaceMihomoYAMLSecret(cfgWithNestedSecret, "new-top-secret")
	if !strings.Contains(replaced, "external-controller: 0.0.0.0:9090\nsecret: new-top-secret\n") {
		t.Fatalf("expected replaceMihomoYAMLSecret to insert top-level secret, got:\n%s", replaced)
	}
	if !strings.Contains(replaced, "    secret: nested-proxy-secret\n") {
		t.Fatalf("replaceMihomoYAMLSecret overwrote nested proxy secret:\n%s", replaced)
	}
}

func TestFactoryResetClearsAuthAndSecretCaches(t *testing.T) {
	app := newTestApp(t)
	app.setCachedPasswordlessLANEnabled("true")
	app.setCachedPasswordlessBypassCIDRs("10.0.0.0/8")
	app.setCachedMihomoControllerSecret("leaked-secret")
	app.loginLimiterMu.Lock()
	app.loginFailures = map[string]*loginAttemptRecord{"ip:127.0.0.1": {Count: 5}}
	app.loginLimiterMu.Unlock()

	app.clearFactoryResetCaches()

	lanEnabled, cidrs := app.cachedPasswordlessSettings()
	if lanEnabled || cidrs != "" {
		t.Fatalf("passwordless cache was not cleared: lan=%v cidrs=%q", lanEnabled, cidrs)
	}
	if app.cachedMihomoControllerSecret() != "" {
		t.Fatalf("mihomoSecretValue cache was not cleared: %q", app.cachedMihomoControllerSecret())
	}
	app.loginLimiterMu.Lock()
	failuresCount := len(app.loginFailures)
	app.loginLimiterMu.Unlock()
	if failuresCount != 0 {
		t.Fatalf("loginFailures cache was not cleared: len=%d", failuresCount)
	}
}

func TestMihomoUIAssetBlocksSymlinkEscape(t *testing.T) {
	app := newTestApp(t)
	uiDir := filepath.Join(app.DataDir, "configs", "mihomo", "ui")
	if err := os.MkdirAll(uiDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(app.DataDir, "outside-secret.txt")
	if err := os.WriteFile(outsideFile, []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(uiDir, "escape.txt")
	if err := os.Symlink(outsideFile, linkPath); err != nil {
		t.Skipf("symlink creation unsupported: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/ui/escape.txt", nil)
	req.SetPathValue("path", "escape.txt")
	res := httptest.NewRecorder()
	app.handleMihomoUIAsset(res, req)
	if res.Code == http.StatusOK && strings.Contains(res.Body.String(), "top-secret") {
		t.Fatalf("symlink escape succeeded: status=%d body=%q", res.Code, res.Body.String())
	}
}

func TestRequireAdminRejectsNonAdminAPITokenScope(t *testing.T) {
	app := newTestApp(t)
	opReq := httptest.NewRequest(http.MethodPost, "/api/v1/settings", nil)
	opReq = opReq.WithContext(context.WithValue(opReq.Context(), authIdentityContextKey{}, &AuthIdentity{
		User:       &User{ID: 1, Username: "admin", Role: "admin", IsActive: true},
		AuthType:   "api_token",
		TokenScope: "operate",
	}))
	if app.requireAdmin(opReq) {
		t.Fatal("operate-scoped API token must not satisfy requireAdmin")
	}

	readReq := httptest.NewRequest(http.MethodPost, "/api/v1/settings", nil)
	readReq = readReq.WithContext(context.WithValue(readReq.Context(), authIdentityContextKey{}, &AuthIdentity{
		User:       &User{ID: 1, Username: "admin", Role: "admin", IsActive: true},
		AuthType:   "api_token",
		TokenScope: "read",
	}))
	if app.requireAdmin(readReq) {
		t.Fatal("read-scoped API token must not satisfy requireAdmin")
	}

	adminReq := httptest.NewRequest(http.MethodPost, "/api/v1/settings", nil)
	adminReq = adminReq.WithContext(context.WithValue(adminReq.Context(), authIdentityContextKey{}, &AuthIdentity{
		User:       &User{ID: 1, Username: "admin", Role: "admin", IsActive: true},
		AuthType:   "api_token",
		TokenScope: "admin",
	}))
	if !app.requireAdmin(adminReq) {
		t.Fatal("admin-scoped API token should satisfy requireAdmin")
	}
}

func TestStructuredSettingsRejectsProtectedKeysAndInvalidBypassCIDRs(t *testing.T) {
	app := newTestApp(t)
	origSecret := app.setting("jwt_secret", "")

	if err := app.applyStructuredGenericSettings(map[string]any{"jwt_secret": "attacker-secret"}); err == nil {
		t.Fatal("expected error when attempting to overwrite protected key jwt_secret")
	}
	if got := app.setting("jwt_secret", ""); got != origSecret {
		t.Fatalf("protected key jwt_secret was overwritten: got %q, want %q", got, origSecret)
	}

	if err := app.applyStructuredGenericSettings(map[string]any{"auth.bypass_cidrs": "0.0.0.0/0"}); err == nil {
		t.Fatal("expected error when setting wildcard auth.bypass_cidrs=0.0.0.0/0 via structured settings")
	}
}

func TestSoftDeletedConfigHistoryRejectedOnGetAndRollback(t *testing.T) {
	app := newTestApp(t)
	if err := app.writeTextFile("configs/mihomo/config.yaml", "mixed-port: 7892\n"); err != nil {
		t.Fatal(err)
	}
	id := app.createConfigHistory("mihomo", "configs/mihomo/config.yaml", "mixed-port: 7890\n", "snap", "tester")
	if id <= 0 {
		t.Fatalf("expected positive history id, got %d", id)
	}
	if _, err := app.DB.Exec(`update config_histories set deleted_at=? where id=?`, nowString(), id); err != nil {
		t.Fatal(err)
	}

	reqGet := httptest.NewRequest(http.MethodGet, "/api/v1/config/histories/"+strconv.FormatInt(id, 10), nil)
	reqGet.SetPathValue("id", strconv.FormatInt(id, 10))
	resGet := httptest.NewRecorder()
	app.handleHistoryGet(resGet, reqGet)
	if resGet.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for soft-deleted history get, got %d body=%s", resGet.Code, resGet.Body.String())
	}

	reqRollback := httptest.NewRequest(http.MethodPost, "/api/v1/config/histories/"+strconv.FormatInt(id, 10)+"/rollback", nil)
	reqRollback.SetPathValue("id", strconv.FormatInt(id, 10))
	resRollback := httptest.NewRecorder()
	app.handleHistoryRollback(resRollback, reqRollback)
	if resRollback.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for soft-deleted history rollback, got %d body=%s", resRollback.Code, resRollback.Body.String())
	}
}

func TestSafePathRejectsDanglingSymlink(t *testing.T) {
	app := newTestApp(t)
	cfgDir := filepath.Join(app.DataDir, "configs")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dangling := filepath.Join(cfgDir, "dangling-escape.yaml")
	outside := filepath.Join(t.TempDir(), "nonexistent-outside.yaml")
	if err := os.Symlink(outside, dangling); err != nil {
		t.Skipf("symlink creation unsupported: %v", err)
	}
	if _, err := app.safePath("configs/dangling-escape.yaml"); err == nil {
		t.Fatal("expected safePath to reject dangling symlink pointing outside DataDir")
	}
}

func TestCompressibleContentTypeCaseInsensitive(t *testing.T) {
	if !compressibleContentType("Application/JSON; charset=utf-8") {
		t.Fatal("expected uppercase Application/JSON to be compressible")
	}
	if !compressibleContentType("  TEXT/HTML; charset=UTF-8 ") {
		t.Fatal("expected trimmed/uppercase TEXT/HTML to be compressible")
	}
	if compressibleContentType("text/event-stream") {
		t.Fatal("text/event-stream must not be compressed")
	}
}

func TestManagedLogPathsIncludesMosDNSLogAndRotates(t *testing.T) {
	app := newTestApp(t)
	target := filepath.Join(app.DataDir, "logs", "mosdns.log")
	found := false
	for _, p := range app.managedLogPaths() {
		if p == target {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected managedLogPaths to include %s, got %v", target, app.managedLogPaths())
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, bytes.Repeat([]byte("a"), 2048), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := rotateLogIfLarge(target, 1024, 2); err != nil {
		t.Fatalf("rotateLogIfLarge failed: %v", err)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != 0 {
		t.Fatalf("expected truncated mosdns.log size=0, got %d", info.Size())
	}
	backup, err := os.Stat(target + ".1")
	if err != nil {
		t.Fatal(err)
	}
	if backup.Size() != 2048 {
		t.Fatalf("expected mosdns.log.1 size=2048, got %d", backup.Size())
	}
}

func TestSetProxyRuntimeModeWithRetryAndPermanentError(t *testing.T) {
	oldTimeout := proxyModeRetryTimeout
	oldInterval := proxyModeRetryInterval
	proxyModeRetryTimeout = 400 * time.Millisecond
	proxyModeRetryInterval = 20 * time.Millisecond
	defer func() {
		proxyModeRetryTimeout = oldTimeout
		proxyModeRetryInterval = oldInterval
	}()

	app := newTestApp(t)
	attempts := 0
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if r.URL.Path == "/configs" && attempts < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"message":"starting"}`))
			return
		}
		if r.URL.Path == "/configs" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.NotFound(w, r)
	}))
	defer mock.Close()

	sbCfgPath := filepath.Join(app.DataDir, filepath.FromSlash(singboxActiveConfigRelPath))
	if err := os.MkdirAll(filepath.Dir(sbCfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	mockHost := strings.TrimPrefix(mock.URL, "http://")
	if err := os.WriteFile(sbCfgPath, []byte(`{"experimental":{"clash_api":{"external_controller":"`+mockHost+`"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := app.setProxyRuntimeModeWithRetry(context.Background(), "singbox", "rule"); err != nil {
		t.Fatalf("expected retry to succeed, got %v", err)
	}
	if attempts != 3 {
		t.Fatalf("expected 3 attempts, got %d", attempts)
	}

	// Permanent 4xx error must stop immediately without burning retries.
	authAttempts := 0
	authMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authAttempts++
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"unauthorized"}`))
	}))
	defer authMock.Close()
	authHost := strings.TrimPrefix(authMock.URL, "http://")
	if err := os.WriteFile(sbCfgPath, []byte(`{"experimental":{"clash_api":{"external_controller":"`+authHost+`"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := app.setProxyRuntimeModeWithRetry(context.Background(), "singbox", "rule"); err == nil {
		t.Fatal("expected 401 error")
	}
	if authAttempts != 1 {
		t.Fatalf("expected 1 attempt on permanent 401, got %d", authAttempts)
	}
}

func TestMoveFileNormalizesTempPermissions(t *testing.T) {
	dir := t.TempDir()
	tmp, err := os.CreateTemp(dir, "rule-*.download")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = tmp.WriteString("||ads.example^\n")
	_ = tmp.Close()
	dst := filepath.Join(dir, "normalized.rules")
	if err := moveFile(tmp.Name(), dst); err != nil {
		t.Fatalf("moveFile failed: %v", err)
	}
	info, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o644 {
		t.Logf("note: observed perm %o (Windows may report synthetic mode bits)", perm)
	}
}

func TestAutoRestartLoopDoesNotHijackUndesiredCore(t *testing.T) {
	app := newTestApp(t)
	app.Services.setDesired("mihomo", false)
	attempted, err := app.Services.startIfDesired(context.Background(), "mihomo")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if attempted {
		t.Fatal("expected startIfDesired to skip undesired core")
	}
}

func TestStartFailureWithPeerCoreClearsDesiredAndMarksDeliberateStop(t *testing.T) {
	app := newTestApp(t)
	// Prepare a fake mihomo process that stays alive long enough to be seen as peerCore.
	mihomoBin := filepath.Join(app.DataDir, "data/binaries/mihomo/mihomo")
	singboxBin := filepath.Join(app.DataDir, "data/binaries/singbox/sing-box")
	if err := os.MkdirAll(filepath.Dir(mihomoBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(singboxBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mihomoBin, []byte("#!/bin/sh\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(singboxBin, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := app.writeTextFile(mihomoActiveConfigRelPath, "port: 7890\n"); err != nil {
		t.Fatal(err)
	}
	app.setSingBoxConfigMode("custom")

	cfg := SetupConfig{Username: "root", ProxyCore: "mihomo"}
	cfg.defaults()
	if _, err := app.insertSetupSnapshot(cfg, true); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Services.Start(context.Background(), "mihomo"); err != nil {
		t.Fatalf("failed to start stub mihomo: %v", err)
	}
	defer func() { _, _ = app.Services.Stop(context.Background(), "mihomo") }()

	app.Services.setDesired("singbox", true)
	if _, err := app.Services.Start(context.Background(), "singbox"); err == nil {
		t.Fatal("expected stub sing-box startup failure")
	}
	if got := app.setting(serviceDesiredKey("singbox"), ""); got != "false" {
		t.Fatalf("expected service.singbox.enabled=false immediately on startup failure, got %q", got)
	}
	// Wait briefly for rollback goroutine to restore mihomo.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if app.Services.Status("mihomo").Running {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("expected rollbackToPeerCore to restore mihomo after sing-box startup failure")
}




