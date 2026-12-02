package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestSingBoxServiceSpecAndComponentAssets(t *testing.T) {
	app := newTestApp(t)

	spec, err := app.Services.spec("singbox")
	if err != nil {
		t.Fatalf("spec(singbox) error: %v", err)
	}
	if spec.DisplayName != "Sing-Box" {
		t.Fatalf("unexpected display name: %q", spec.DisplayName)
	}
	if filepath.Base(spec.Binary) != "sing-box" {
		t.Fatalf("unexpected singbox binary path: %s", spec.Binary)
	}
	if filepath.Base(spec.Config) != "config.json" {
		t.Fatalf("unexpected singbox config path: %s", spec.Config)
	}

	if got := normalizeComponent("sing-box"); got != "singbox" {
		t.Fatalf("normalizeComponent(sing-box) = %q, want singbox", got)
	}
	if url := componentDownloadURLFor("singbox", "linux", "amd64", "meta", false); url == "" {
		t.Fatal("expected non-empty singbox download URL for linux/amd64")
	}

	release := githubRelease{
		TagName: "v1.11.4",
		Assets: []githubAsset{
			{Name: "sing-box-1.11.4-linux-amd64.tar.gz", BrowserDownloadURL: "https://github.com/SagerNet/sing-box/releases/download/v1.11.4/sing-box-1.11.4-linux-amd64.tar.gz"},
			{Name: "sing-box-1.11.4-linux-arm64.tar.gz", BrowserDownloadURL: "https://github.com/SagerNet/sing-box/releases/download/v1.11.4/sing-box-1.11.4-linux-arm64.tar.gz"},
			{Name: "sing-box-1.11.4-darwin-arm64.tar.gz", BrowserDownloadURL: "https://github.com/SagerNet/sing-box/releases/download/v1.11.4/sing-box-1.11.4-darwin-arm64.tar.gz"},
		},
	}
	for _, tc := range []struct {
		goos, goarch, want string
	}{
		{"linux", "amd64", "sing-box-1.11.4-linux-amd64.tar.gz"},
		{"linux", "arm64", "sing-box-1.11.4-linux-arm64.tar.gz"},
		{"darwin", "arm64", "sing-box-1.11.4-darwin-arm64.tar.gz"},
	} {
		asset, ok := componentReleaseAssetFor(release, "singbox", tc.goos, tc.goarch, false, "")
		if !ok || asset.Name != tc.want {
			t.Fatalf("componentReleaseAssetFor(%s/%s) = (%q, %v), want %q", tc.goos, tc.goarch, asset.Name, ok, tc.want)
		}
	}

	tmpDir := t.TempDir()
	subDir := filepath.Join(tmpDir, "sing-box-1.11.4-linux-amd64")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "LICENSE"), []byte("GPL"), 0o644); err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(subDir, "sing-box")
	if err := os.WriteFile(binPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if found := findUploadedBinary(tmpDir, "singbox"); found != binPath {
		t.Fatalf("findUploadedBinary = %q, want %q", found, binPath)
	}
}

func TestSingBoxConfigRenderAndRoutesAndCoreSwitch(t *testing.T) {
	app := newTestApp(t)
	token := tokenForRole(t, app, "admin")

	cfg := SetupConfig{ProxyCore: "singbox", LinuxProxyMode: "tun", EnableIPv6: true}
	rendered := app.renderSingBoxJSON(cfg)
	var doc map[string]any
	if err := json.Unmarshal([]byte(rendered), &doc); err != nil {
		t.Fatalf("renderSingBoxJSON produced invalid JSON: %v", err)
	}
	if _, ok := doc["inbounds"]; !ok {
		t.Fatalf("expected inbounds in rendered sing-box config")
	}

	doReq := func(method, path, authToken string, payload any) (int, map[string]any) {
		t.Helper()
		rec := requestJSON(t, app, method, path, authToken, payload)
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s %s returned non-JSON (%d): %s", method, path, rec.Code, rec.Body.String())
		}
		return rec.Code, out
	}

	// GET /api/v1/singbox/status
	code, body := doReq(http.MethodGet, "/api/v1/singbox/status", token, nil)
	if code != http.StatusOK || body["success"] != true {
		t.Fatalf("singbox status failed: code=%d body=%v", code, body)
	}
	data, _ := body["data"].(map[string]any)
	if data["name"] != "singbox" {
		t.Fatalf("expected status name=singbox, got %v", data["name"])
	}

	// PUT /api/v1/singbox/config & POST /api/v1/singbox/validate
	code, body = doReq(http.MethodPut, "/api/v1/singbox/config", token, map[string]any{
		"content": rendered,
		"comment": "test singbox update",
	})
	if code != http.StatusOK || body["success"] != true {
		t.Fatalf("singbox config put failed: code=%d body=%v", code, body)
	}

	code, body = doReq(http.MethodPost, "/api/v1/singbox/validate", token, map[string]any{
		"content": "{not json",
	})
	if code != http.StatusOK || body["valid"] != false {
		t.Fatalf("expected invalid JSON to return valid=false, got code=%d body=%v", code, body)
	}

	// Component updates list includes singbox
	code, body = doReq(http.MethodGet, "/api/v1/component-updates", token, nil)
	if code != http.StatusOK {
		t.Fatalf("component-updates failed: %d", code)
	}
	foundSingBox := false
	if items, ok := body["data"].([]any); ok {
		for _, item := range items {
			if m, ok := item.(map[string]any); ok && m["component"] == "singbox" {
				foundSingBox = true
			}
		}
	}
	if !foundSingBox {
		t.Fatalf("expected singbox in /api/v1/component-updates, got %v", body["data"])
	}

	// Switch proxy_core to singbox via structured settings and check setup/check + Services.List()
	code, body = doReq(http.MethodPut, "/api/v1/settings/structured", token, map[string]any{
		"setup": map[string]any{
			"proxy_core": "singbox",
		},
	})
	if code != http.StatusOK || body["success"] != true {
		t.Fatalf("structured settings proxy_core=singbox failed: code=%d body=%v", code, body)
	}
	if got := app.activeProxyCore(); got != "singbox" {
		t.Fatalf("activeProxyCore() = %q, want singbox", got)
	}

	code, body = doReq(http.MethodGet, "/api/v1/setup/check", "", nil)
	if code != http.StatusOK || body["proxy_core"] != "singbox" {
		t.Fatalf("setup/check proxy_core = %v, want singbox", body["proxy_core"])
	}

	list := app.Services.List()
	if len(list) != 2 || list[1].Name != "singbox" {
		t.Fatalf("Services.List() = %+v, want mosdns + singbox", list)
	}
}
