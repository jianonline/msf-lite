package server

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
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

func TestSingBoxCustomModeProtectionAndConversion(t *testing.T) {
	app := newTestApp(t)
	token := tokenForRole(t, app, "admin")

	// 1. Custom mode protection: manual PUT /api/v1/singbox/config must survive writeGeneratedConfigs
	customSentinel := "{\n  \"log\": {\"level\": \"debug\"},\n  \"inbounds\": [],\n  \"outbounds\": [{\"type\": \"direct\", \"tag\": \"custom-sentinel\"}]\n}\n"
	rec := requestJSON(t, app, http.MethodPut, "/api/v1/singbox/config", token, map[string]any{
		"content": customSentinel,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/v1/singbox/config failed: %d %s", rec.Code, rec.Body.String())
	}
	if app.singboxConfigMode() != "custom" {
		t.Fatalf("expected singboxConfigMode=custom after manual PUT, got %q", app.singboxConfigMode())
	}
	if err := app.writeGeneratedConfigs(SetupConfig{ProxyCore: "singbox", LinuxProxyMode: "tun", EnableIPv6: false}); err != nil {
		t.Fatalf("writeGeneratedConfigs failed: %v", err)
	}
	afterRaw, err := os.ReadFile(filepath.Join(app.DataDir, singboxActiveConfigRelPath))
	if err != nil {
		t.Fatal(err)
	}
	if string(afterRaw) != customSentinel {
		t.Fatalf("custom sing-box config was overwritten by writeGeneratedConfigs:\ngot: %s", string(afterRaw))
	}

	// Switch back to generated mode
	rec = requestJSON(t, app, http.MethodPost, "/api/v1/singbox/config-mode", token, map[string]any{
		"mode": "generated",
	})
	if rec.Code != http.StatusOK || app.singboxConfigMode() != "generated" {
		t.Fatalf("failed to switch back to generated mode: %d %s", rec.Code, rec.Body.String())
	}

	// 2. Mihomo .mrs -> .srs mapping & local YAML rule provider -> Sing-Box source JSON
	srs, ok := mapMihomoMRSURLToSingBoxSRS("https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/meta/geo/geosite/cn.mrs")
	if !ok || srs != "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/cn.srs" {
		t.Fatalf("unexpected mrs->srs mapping: %q (ok=%v)", srs, ok)
	}
	localRulePath := filepath.Join(app.DataDir, "configs", "mihomo", "rules", "my-custom.yaml")
	if err := os.MkdirAll(filepath.Dir(localRulePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(localRulePath, []byte("payload:\n  - '+.example.org'\n  - '198.51.100.0/24'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rules, ruleSets, finalOut, _ := app.convertMihomoRulesToSingBox(
		[]string{
			"DOMAIN-SUFFIX,example.com,Proxies",
			"GEOSITE,cn,DIRECT",
			"RULE-SET,my-custom,Proxies",
			"MATCH,Proxies",
		},
		map[string]any{
			"my-custom": map[string]any{
				"type":     "file",
				"behavior": "classical",
				"path":     "rules/my-custom.yaml",
			},
		},
		nil,
	)
	if finalOut != "Proxies" || len(rules) != 3 || len(ruleSets) != 2 {
		t.Fatalf("unexpected conversion result: rules=%d ruleSets=%d final=%q", len(rules), len(ruleSets), finalOut)
	}
	exported := exportSingBoxRulesToMihomo(rules, finalOut)
	if len(exported) != 4 || exported[0] != "DOMAIN-SUFFIX,example.com,Proxies" {
		t.Fatalf("unexpected Mihomo rule export: %+v", exported)
	}

	// 3. Independent node store prevents empty Proxies group; TUN interface name & FakeIP DNS aligned
	if err := app.writeSingBoxNodeStore(SingBoxNodeStore{
		CustomNodes: []map[string]any{
			{
				"type":        "trojan",
				"tag":         "TestNode-1",
				"server":      "node.example.com",
				"server_port": 443,
				"password":    "secret",
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	rendered := app.renderSingBoxJSON(SetupConfig{ProxyCore: "singbox", LinuxProxyMode: "tun", EnableIPv6: true})
	var doc map[string]any
	if err := json.Unmarshal([]byte(rendered), &doc); err != nil {
		t.Fatalf("invalid rendered JSON: %v", err)
	}
	// Check Proxies outbound contains Auto + TestNode-1
	foundProxiesWithNode := false
	if obs, ok := doc["outbounds"].([]any); ok {
		for _, item := range obs {
			if m, ok := item.(map[string]any); ok && m["tag"] == "Proxies" {
				if m["default"] == "Auto" {
					foundProxiesWithNode = true
				}
			}
		}
	}
	if !foundProxiesWithNode {
		t.Fatalf("expected Proxies selector default=Auto when nodes exist; got outbounds=%v", doc["outbounds"])
	}
	// Check Sing-Box 1.14+ typed FakeIP DNS server (no legacy dns.fakeip block)
	dnsCfg, _ := doc["dns"].(map[string]any)
	if _, hasLegacy := dnsCfg["fakeip"]; hasLegacy {
		t.Fatalf("expected legacy dns.fakeip block to be removed for sing-box 1.14+, got %v", dnsCfg)
	}
	foundTypedFakeIP := false
	if servers, ok := dnsCfg["servers"].([]any); ok {
		for _, item := range servers {
			if m, ok := item.(map[string]any); ok && m["type"] == "fakeip" && m["tag"] == "fakeip" && m["inet4_range"] != nil {
				foundTypedFakeIP = true
			}
		}
	}
	if !foundTypedFakeIP {
		t.Fatalf("expected typed fakeip DNS server in dns.servers, got %v", dnsCfg)
	}
	routeCfg, _ := doc["route"].(map[string]any)
	if routeCfg["default_domain_resolver"] != "mosdns-local" {
		t.Fatalf("expected route.default_domain_resolver=mosdns-local, got %v", routeCfg["default_domain_resolver"])
	}
	// Check Linux TUN interface_name unified to dockerHostTunInterface ("mihomo")
	foundUnifiedTUN := false
	if inbs, ok := doc["inbounds"].([]any); ok {
		for _, item := range inbs {
			if m, ok := item.(map[string]any); ok && m["type"] == "tun" && m["interface_name"] == dockerHostTunInterface {
				foundUnifiedTUN = true
			}
		}
	}
	if !foundUnifiedTUN {
		t.Fatalf("expected tun inbound interface_name=%q, got inbounds=%v", dockerHostTunInterface, doc["inbounds"])
	}
}

func TestSingBoxHardeningFixes(t *testing.T) {
	app := newTestApp(t)
	token := tokenForRole(t, app, "admin")

	// 1. External SSH/vim disk edit auto-promotes to custom mode and resists overwrite
	if err := app.writeGeneratedConfigs(SetupConfig{ProxyCore: "singbox", LinuxProxyMode: "tun"}); err != nil {
		t.Fatalf("initial writeGeneratedConfigs failed: %v", err)
	}
	if app.singboxConfigMode() != "generated" {
		t.Fatalf("expected generated mode initially, got %q", app.singboxConfigMode())
	}
	diskEdited := `{"log":{"level":"debug"},"outbounds":[{"type":"direct","tag":"direct"}]}` + "\n"
	sbPath := filepath.Join(app.DataDir, singboxActiveConfigRelPath)
	if err := os.WriteFile(sbPath, []byte(diskEdited), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := app.writeGeneratedConfigs(SetupConfig{ProxyCore: "singbox", LinuxProxyMode: "tun", EnableIPv6: true}); err != nil {
		t.Fatalf("second writeGeneratedConfigs failed: %v", err)
	}
	if app.singboxConfigMode() != "custom" {
		t.Fatalf("expected external disk edit to auto-switch to custom mode, got %q", app.singboxConfigMode())
	}
	gotDisk, _ := os.ReadFile(sbPath)
	if string(gotDisk) != diskEdited {
		t.Fatalf("external disk edit was overwritten: got %s", string(gotDisk))
	}

	// Switch config also marks custom mode
	app.setSingBoxConfigMode("generated")
	rec := requestJSON(t, app, http.MethodPost, "/api/v1/singbox/config", token, map[string]any{
		"content": diskEdited,
	})
	if rec.Code != http.StatusOK || app.singboxConfigMode() != "custom" {
		t.Fatalf("expected switch to set custom mode: status=%d mode=%q body=%s", rec.Code, app.singboxConfigMode(), rec.Body.String())
	}

	// 2. GitHub accelerator prefix applied to .mrs -> .srs and builtinGeoRuleSet
	_, err := app.DB.Exec(`insert into system_setups(created_at,updated_at,username,github_accelerator_enabled,github_accelerator_url,is_initialized) values('2026-01-01','2026-01-01','root',1,'https://ghproxy.example.com',1)`)
	if err != nil {
		t.Fatal(err)
	}
	rules, ruleSets, _, warnings := app.convertMihomoRulesToSingBox(
		[]string{
			"PROCESS-PATH,/usr/bin/curl,DIRECT",
			"SRC-PORT,12345,DIRECT",
			"NETWORK,UDP,Proxies",
			"GEOSITE,cn,DIRECT",
			"RULE-SET,missing-provider,Proxies",
			"IP-ASN,13335,DIRECT",
			"AND,((DOMAIN,a.example.com),(NETWORK,TCP)),Proxies",
		},
		map[string]any{
			"mrs-prov": map[string]any{
				"type": "http",
				"url":  "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/meta/geo/geosite/google.mrs",
			},
			"unsupported-remote": map[string]any{
				"type": "http",
				"url":  "https://example.com/custom.yaml",
			},
		},
		nil,
	)
	if len(rules) != 4 {
		t.Fatalf("expected 4 converted rules (PROCESS-PATH, SRC-PORT, NETWORK, GEOSITE), got %d: %+v", len(rules), rules)
	}
	if len(warnings) < 4 {
		t.Fatalf("expected >=4 warnings for skipped provider/rule-set/unsupported rule types, got %d: %+v", len(warnings), warnings)
	}
	for _, rs := range ruleSets {
		if rs.Type == "remote" && !strings.HasPrefix(rs.URL, "https://ghproxy.example.com/") {
			t.Fatalf("expected accelerated URL for rule_set %s, got %q", rs.Tag, rs.URL)
		}
	}

	// 3. Rule merge preserves user's hand-written rules during syncSingBoxFromMihomo
	if err := app.writeSingBoxRuleStore(SingBoxRuleStore{
		Rules: []SingBoxRuleItem{
			{ID: "user-1", Enabled: true, Type: "domain", Value: "my-private.example.com", Outbound: "direct"},
		},
		Final: "Direct",
	}); err != nil {
		t.Fatal(err)
	}
	mihomoYAML := "rules:\n  - DOMAIN-SUFFIX,openai.com,Proxies\n  - MATCH,Proxies\n"
	mihomoPath := filepath.Join(app.DataDir, mihomoActiveConfigRelPath)
	if err := os.MkdirAll(filepath.Dir(mihomoPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mihomoPath, []byte(mihomoYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	report, err := app.syncSingBoxFromMihomo(context.Background(), false)
	if err != nil {
		t.Fatalf("syncSingBoxFromMihomo failed: %v", err)
	}
	mergedStore := app.readSingBoxRuleStore()
	if len(mergedStore.Rules) != 2 || mergedStore.Rules[0].Value != "my-private.example.com" {
		t.Fatalf("expected user rule preserved + Mihomo rule merged, got %+v", mergedStore.Rules)
	}
	if mergedStore.Final != "Direct" {
		t.Fatalf("expected user Final='Direct' preserved, got %q", mergedStore.Final)
	}
	if report.ImportedNodes != 0 || len(report.Warnings) == 0 {
		t.Fatalf("expected 0-node warning in report, got %+v", report)
	}

	// 4. Stale TUN cleanup calls ip link del when interface exists
	origCmd := dockerHostTunCommand
	defer func() { dockerHostTunCommand = origCmd }()
	var delCalled bool
	dockerHostTunCommand = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		joined := name + " " + strings.Join(args, " ")
		if joined == "ip link show dev "+dockerHostTunInterface {
			return []byte("mihomo: <POINTOPOINT,UP>"), nil
		}
		if joined == "ip link del dev "+dockerHostTunInterface {
			delCalled = true
			return nil, nil
		}
		return nil, nil
	}
	app.cleanupStaleTunInterface(context.Background())
	if runtime.GOOS == "linux" && !delCalled {
		t.Fatalf("expected cleanupStaleTunInterface to invoke ip link del dev %s", dockerHostTunInterface)
	}

	// 5. fmtAny(nil) never produces "<nil>" and legacy "<nil>" in nodes.json auto-heals
	if got := fmtAny(nil); got != "" {
		t.Fatalf("fmtAny(nil) = %q, want empty string", got)
	}
	ob, ok := mihomoProxyToSingBoxOutbound(map[string]any{
		"name":               "CleanVLESS",
		"type":               "vless",
		"server":             "vless.example.com",
		"port":               443,
		"uuid":               "11111111-2222-3333-4444-555555555555",
		"tls":                true,
		"servername":         nil,
		"client-fingerprint": nil,
		"alpn":               nil,
	})
	if !ok {
		t.Fatalf("expected CleanVLESS conversion to succeed")
	}
	obJSON, _ := json.Marshal(ob)
	if strings.Contains(string(obJSON), "<nil>") {
		t.Fatalf("converted outbound still contains <nil>: %s", string(obJSON))
	}
	// Legacy polluted nodes.json auto-heals on collectAllNodes()
	polluted := SingBoxNodeStore{
		CustomNodes: []map[string]any{
			{
				"type":        "trojan",
				"tag":         "LegacyPolluted",
				"server":      "t.example.com",
				"server_port": 443,
				"password":    "pw",
				"tls": map[string]any{
					"enabled":     true,
					"server_name": "<nil>",
					"alpn":        []any{"<nil>"},
					"utls": map[string]any{
						"enabled":     true,
						"fingerprint": "<nil>",
					},
				},
			},
		},
	}
	healed := polluted.collectAllNodes()
	healedJSON, _ := json.Marshal(healed)
	if strings.Contains(string(healedJSON), "<nil>") || strings.Contains(string(healedJSON), `"utls"`) {
		t.Fatalf("legacy polluted outbound was not healed: %s", string(healedJSON))
	}

	// 6. Unknown binary .mrs (zstd) rule-provider files must never be converted as text source JSON,
	// while known 666OS Netflix/Speedtest and MetaCubeX @meta/ jsDelivr .mrs map cleanly to .srs.
	if srs, ok := mapMihomoMRSURLToSingBoxSRS("https://testingcf.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@meta/geo/geosite/cn.mrs"); !ok || !strings.Contains(srs, "@sing/geo/geosite/cn.srs") {
		t.Fatalf("expected jsDelivr @meta/ .mrs to map to @sing/ .srs, got %q (ok=%v)", srs, ok)
	}
	if srs, ok := mapMihomoMRSURLToSingBoxSRS("https://cdn.jsdelivr.net/gh/666OS/rules@refs/heads/release/mihomo/domain/Netflix.mrs"); !ok || !strings.HasSuffix(srs, "/geosite/netflix.srs") {
		t.Fatalf("expected 666OS Netflix.mrs to map to netflix.srs, got %q (ok=%v)", srs, ok)
	}
	if srs, ok := mapMihomoMRSURLToSingBoxSRS("https://cdn.jsdelivr.net/gh/666OS/rules@refs/heads/release/mihomo/domain/Speedtest.mrs"); !ok || !strings.HasSuffix(srs, "/geosite/category-speedtest.srs") {
		t.Fatalf("expected 666OS Speedtest.mrs to map to category-speedtest.srs, got %q (ok=%v)", srs, ok)
	}
	mrsPath := filepath.Join(app.DataDir, "configs", "mihomo", "rules", "UnknownBin.mrs")
	if err := os.MkdirAll(filepath.Dir(mrsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	zstdDummy := []byte{0x28, 0xB5, 0x2F, 0xFD, 0x20, 0x00, 0x01, 0x00, 0x00}
	if err := os.WriteFile(mrsPath, zstdDummy, 0o644); err != nil {
		t.Fatal(err)
	}
	_, converted, warn := app.convertMihomoRuleProviderToSingBox("UnknownBin", map[string]any{
		"type":     "http",
		"format":   "mrs",
		"behavior": "domain",
		"url":      "https://example.com/unknown/custom.mrs",
		"path":     "./rules/UnknownBin.mrs",
	})
	if converted || warn == "" {
		t.Fatalf("expected unknown binary .mrs provider to be skipped with warning, got converted=%v warn=%q", converted, warn)
	}
	if _, ok := convertMihomoRuleFileToSingBoxSourceJSON(string(zstdDummy), "ipcidr"); ok {
		t.Fatalf("expected convertMihomoRuleFileToSingBoxSourceJSON to reject zstd binary payload")
	}

	// 7. Full Mihomo parity: 7890/7891/7892 inbounds + per-app proxy-groups & rule outbounds preserved
	app.setSingBoxConfigMode("generated")
	_ = app.writeSingBoxNodeStore(SingBoxNodeStore{
		CustomNodes: []map[string]any{
			{"type": "trojan", "tag": "HK-01", "server": "hk.example.com", "server_port": 443, "password": "pw"},
			{"type": "trojan", "tag": "US-01", "server": "us.example.com", "server_port": 443, "password": "pw"},
		},
	})
	_ = app.writeSingBoxRuleStore(SingBoxRuleStore{})
	richMihomoYAML := `proxy-groups:
  - {name: Proxies, type: select, proxies: [香港节点, 美国节点, DIRECT]}
  - {name: AI, type: select, proxies: [美国节点, Proxies]}
  - {name: Netflix, type: select, proxies: [香港节点, Proxies]}
  - {name: 香港节点, type: url-test, include-all: true, filter: "HK|香港"}
  - {name: 美国节点, type: url-test, include-all: true, filter: "US|美国"}
  - {name: 日本节点, type: url-test, include-all: true, filter: "JP|日本"}
rules:
  - DOMAIN-SUFFIX,openai.com,AI
  - DOMAIN-SUFFIX,netflix.com,Netflix
  - MATCH,Proxies
`
	if err := os.WriteFile(mihomoPath, []byte(richMihomoYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := app.syncSingBoxFromMihomo(context.Background(), false); err != nil {
		t.Fatalf("syncSingBoxFromMihomo parity failed: %v", err)
	}
	renderedParity := app.renderSingBoxJSON(SetupConfig{ProxyCore: "singbox", LinuxProxyMode: "tun"})
	var parityDoc map[string]any
	if err := json.Unmarshal([]byte(renderedParity), &parityDoc); err != nil {
		t.Fatalf("invalid parity JSON: %v", err)
	}
	// Verify 7890 http, 7891 socks, 7892 mixed
	inboundPorts := map[int]string{}
	for _, item := range parityDoc["inbounds"].([]any) {
		m := item.(map[string]any)
		if p, ok := m["listen_port"].(float64); ok {
			inboundPorts[int(p)] = fmtAny(m["type"])
		}
	}
	if inboundPorts[7890] != "http" || inboundPorts[7891] != "socks" || inboundPorts[7892] != "mixed" {
		t.Fatalf("expected 7890=http, 7891=socks, 7892=mixed, got %+v", inboundPorts)
	}
	// Verify AI and Netflix groups exist and rules target them verbatim
	outboundTags := map[string]bool{}
	for _, item := range parityDoc["outbounds"].([]any) {
		m := item.(map[string]any)
		outboundTags[fmtAny(m["tag"])] = true
	}
	for _, want := range []string{"Proxies", "AI", "Netflix", "香港节点", "美国节点", "日本节点", "HK-01", "US-01"} {
		if !outboundTags[want] {
			t.Fatalf("expected outbound tag %q in parity config, got %v", want, outboundTags)
		}
	}
	foundAIRule := false
	for _, item := range parityDoc["route"].(map[string]any)["rules"].([]any) {
		m := item.(map[string]any)
		if m["outbound"] == "AI" {
			foundAIRule = true
		}
	}
	if !foundAIRule {
		t.Fatalf("expected rule targeting AI outbound group verbatim")
	}

	// 8. P0-1: dirty @meta .srs URLs normalized to @sing everywhere (convert, store heal, render)
	if got := normalizeMetaCubeXSRSBranch("https://testingcf.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@meta/geo/geosite/youtube.srs"); !strings.Contains(got, "@sing/geo/geosite/youtube.srs") {
		t.Fatalf("normalizeMetaCubeXSRSBranch failed on @meta: %q", got)
	}
	if got := normalizeMetaCubeXSRSBranch("https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/refs/heads/meta/geo/geosite/cn.srs"); !strings.Contains(got, "/refs/heads/sing/geo/geosite/cn.srs") {
		t.Fatalf("normalizeMetaCubeXSRSBranch failed on /refs/heads/meta: %q", got)
	}

	// 9. P0-2: TUN mode includes tun-in in dns.rules fakeip AND protocol:dns hijack-dns in route.rules
	dnsRulesParity := parityDoc["dns"].(map[string]any)["rules"].([]any)
	dnsRulesJSON, _ := json.Marshal(dnsRulesParity)
	if !strings.Contains(string(dnsRulesJSON), `"tun-in"`) {
		t.Fatalf("expected tun-in in dns.rules fakeip rule for TUN mode, got %s", string(dnsRulesJSON))
	}
	routeRulesJSON, _ := json.Marshal(parityDoc["route"].(map[string]any)["rules"])
	if !strings.Contains(string(routeRulesJSON), `"hijack-dns"`) || !strings.Contains(string(routeRulesJSON), `"protocol":"dns"`) {
		t.Fatalf("expected protocol:dns hijack-dns in route.rules for TUN mode, got %s", string(routeRulesJSON))
	}

	// 10. P1-4: local rule_set paths rendered as absolute paths regardless of cwd
	_ = app.writeSingBoxRuleStore(SingBoxRuleStore{
		RuleSets: []SingBoxRuleSetItem{
			{Tag: "rel-local", Type: "local", Format: "source", Path: "rule_sets/bahamut.json"},
			{Tag: "dirty-remote", Type: "remote", Format: "binary", URL: "https://testingcf.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@meta/geo/geosite/ai-global.srs"},
		},
	})
	renderedPaths := app.renderSingBoxJSON(SetupConfig{ProxyCore: "singbox", LinuxProxyMode: "tun"})
	var pathsDoc map[string]any
	_ = json.Unmarshal([]byte(renderedPaths), &pathsDoc)
	for _, item := range pathsDoc["route"].(map[string]any)["rule_set"].([]any) {
		m := item.(map[string]any)
		if m["tag"] == "rel-local" && !filepath.IsAbs(fmtAny(m["path"])) {
			t.Fatalf("expected absolute path for local rule_set, got %q", fmtAny(m["path"]))
		}
		if m["tag"] == "dirty-remote" && strings.Contains(fmtAny(m["url"]), "@meta/") {
			t.Fatalf("expected dirty @meta .srs URL to be healed at render time, got %q", fmtAny(m["url"]))
		}
	}

	// 11. P2-7: applyGitHubAcceleratorURL strips pre-existing accelerator prefix before prepending
	stacked := app.applyGitHubAcceleratorURL("https://gh-proxy.com/https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/cn.srs")
	if stacked != "https://ghproxy.example.com/https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/cn.srs" {
		t.Fatalf("expected single clean accelerator prefix without stacking, got %q", stacked)
	}
	stackedNoScheme := app.applyGitHubAcceleratorURL("https://gh-proxy.com/raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/cn.srs")
	if stackedNoScheme != "https://ghproxy.example.com/https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/cn.srs" {
		t.Fatalf("expected stripped mirror host prefix without stacking, got %q", stackedNoScheme)
	}

	// 12. AnyTLS (mixed-case) conversion with server_port and non-empty tls.server_name fallback
	anyOb, ok := mihomoProxyToSingBoxOutbound(map[string]any{
		"name":                        "HK-AnyTLS",
		"type":                        "AnyTLS",
		"server":                      "any.example.com",
		"port":                        8443,
		"password":                    "s3cr3t",
		"skip-cert-verify":            true,
		"idle-session-check-interval": 30,
		"idle-session-timeout":        30,
		"min-idle-session":            5,
	})
	if !ok {
		t.Fatalf("expected AnyTLS conversion to succeed")
	}
	if anyOb["type"] != "anytls" || anyOb["server_port"] != 8443 || anyOb["password"] != "s3cr3t" {
		t.Fatalf("unexpected AnyTLS outbound: %+v", anyOb)
	}
	anyTLS, _ := anyOb["tls"].(map[string]any)
	if anyTLS["enabled"] != true || anyTLS["server_name"] != "any.example.com" {
		t.Fatalf("expected AnyTLS tls.server_name fallback to server, got %+v", anyTLS)
	}

	// 13. LAN and custom CIDR passwordless access
	reqLAN := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	reqLAN.RemoteAddr = "192.168.1.50:54321"
	reqWAN := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	reqWAN.RemoteAddr = "8.8.8.8:54321"
	reqCustom := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	reqCustom.RemoteAddr = "100.64.1.25:54321"

	// Disabled by default
	if app.isPasswordlessRequestAllowed(reqLAN) {
		t.Fatalf("expected LAN bypass disabled by default")
	}
	// Enable LAN bypass
	app.setSetting(settingAuthLANBypassEnabled, "true")
	if !app.isPasswordlessRequestAllowed(reqLAN) {
		t.Fatalf("expected 192.168.1.50 allowed when LAN bypass enabled")
	}
	if app.isPasswordlessRequestAllowed(reqWAN) {
		t.Fatalf("expected public IP 8.8.8.8 denied when only LAN bypass enabled")
	}
	// Add custom CIDR
	app.setSetting(settingAuthLANBypassEnabled, "false")
	app.setSetting(settingAuthBypassCIDRs, "100.64.0.0/10\n203.0.113.5")
	if !app.isPasswordlessRequestAllowed(reqCustom) {
		t.Fatalf("expected 100.64.1.25 allowed by custom CIDR 100.64.0.0/10")
	}
	if app.isPasswordlessRequestAllowed(reqLAN) {
		t.Fatalf("expected 192.168.1.50 denied when LAN bypass off and not in custom CIDRs")
	}
	if id, err := app.authenticateRequest(reqCustom); err != nil || id == nil || id.AuthType != "passwordless" {
		t.Fatalf("expected passwordless authenticateRequest to succeed for custom CIDR, got id=%+v err=%v", id, err)
	}
}

func TestSingBoxControllerTrafficProxiesAndAuth(t *testing.T) {
	app := newTestApp(t)

	// 1. Verify readScopeAllows includes Sing-Box connections, traffic, and proxies endpoints.
	for _, p := range []string{
		"/api/v1/singbox/connections",
		"/api/v1/singbox/traffic",
		"/api/v1/singbox/proxies",
		"/api/v1/sing-box/connections",
		"/api/v1/sing-box/traffic",
		"/api/v1/sing-box/proxies",
	} {
		if !readScopeAllows(http.MethodGet, p) {
			t.Fatalf("expected readScopeAllows(GET, %q) to be true", p)
		}
		if readScopeAllows(http.MethodDelete, p) {
			t.Fatalf("expected readScopeAllows(DELETE, %q) to be false", p)
		}
	}

	// 2. Verify IPv6 wildcard [::]:9090 normalization in singboxControllerBase.
	cfgPath := filepath.Join(app.DataDir, filepath.FromSlash(singboxActiveConfigRelPath))
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatalf("mkdir singbox config dir: %v", err)
	}
	ipv6Cfg := `{"experimental":{"clash_api":{"external_controller":"[::]:9090","secret":"tok"}}}`
	if err := os.WriteFile(cfgPath, []byte(ipv6Cfg), 0o644); err != nil {
		t.Fatalf("write ipv6 singbox config: %v", err)
	}
	base := app.singboxControllerBase()
	if base != "http://127.0.0.1:9090" {
		t.Fatalf("singboxControllerBase() = %q, want http://127.0.0.1:9090", base)
	}

	// 3. Spin up a mock Sing-Box Clash API server with streaming NDJSON /traffic, /connections, and /proxies.
	var switchedGroup, switchedTarget string
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer s3cr3t" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/traffic":
			w.Header().Set("Content-Type", "application/json")
			flusher, _ := w.(http.Flusher)
			_, _ = w.Write([]byte("{\"up\":1234,\"down\":5678}\n"))
			if flusher != nil {
				flusher.Flush()
			}
			// Simulate infinite NDJSON stream until client disconnects.
			<-r.Context().Done()
		case r.Method == http.MethodGet && r.URL.Path == "/connections":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"downloadTotal":100,"uploadTotal":50,"connections":[{"id":"c1","upload":10,"download":20,"chains":["Proxies","HK-01"],"rule":"MATCH","metadata":{"host":"example.com"}}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/proxies":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"proxies":{"Proxies":{"name":"Proxies","type":"Selector","now":"HK-01","all":["HK-01","JP-01"]}}}`))
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/proxies/"):
			switchedGroup = strings.TrimPrefix(r.URL.Path, "/proxies/")
			var body struct {
				Name string `json:"name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			switchedTarget = body.Name
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mock.Close()

	mockHost := strings.TrimPrefix(mock.URL, "http://")
	mockCfg := `{"experimental":{"clash_api":{"external_controller":"` + mockHost + `","secret":"s3cr3t"}}}`
	if err := os.WriteFile(cfgPath, []byte(mockCfg), 0o644); err != nil {
		t.Fatalf("write mock singbox config: %v", err)
	}

	// 4. Test /api/v1/singbox/traffic returns promptly with up/down from first NDJSON line.
	start := time.Now()
	reqTraffic := httptest.NewRequest(http.MethodGet, "/api/v1/singbox/traffic", nil)
	recTraffic := httptest.NewRecorder()
	app.handleSingBoxTraffic(recTraffic, reqTraffic)
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("handleSingBoxTraffic took too long (%v); streaming /traffic likely hung", elapsed)
	}
	if recTraffic.Code != http.StatusOK {
		t.Fatalf("handleSingBoxTraffic status = %d, body = %s", recTraffic.Code, recTraffic.Body.String())
	}
	var trafficResp struct {
		Success bool           `json:"success"`
		Data    map[string]any `json:"data"`
	}
	if err := json.Unmarshal(recTraffic.Body.Bytes(), &trafficResp); err != nil {
		t.Fatalf("decode traffic response: %v", err)
	}
	if !trafficResp.Success || trafficResp.Data["up"] != float64(1234) || trafficResp.Data["down"] != float64(5678) {
		t.Fatalf("unexpected traffic payload: %+v", trafficResp)
	}

	// 5. Test /api/v1/singbox/connections includes both connections and items.
	reqConn := httptest.NewRequest(http.MethodGet, "/api/v1/singbox/connections", nil)
	recConn := httptest.NewRecorder()
	app.handleSingBoxConnections(recConn, reqConn)
	if recConn.Code != http.StatusOK {
		t.Fatalf("handleSingBoxConnections status = %d, body = %s", recConn.Code, recConn.Body.String())
	}
	var connResp struct {
		Success bool           `json:"success"`
		Data    map[string]any `json:"data"`
	}
	if err := json.Unmarshal(recConn.Body.Bytes(), &connResp); err != nil {
		t.Fatalf("decode connections response: %v", err)
	}
	items, ok := connResp.Data["items"].([]any)
	if !ok || len(items) != 1 {
		t.Fatalf("expected items array of len 1 in connections payload, got %+v", connResp.Data["items"])
	}

	// 6. Test /api/v1/singbox/proxies and PUT /api/v1/singbox/proxies/{name}.
	reqProxies := httptest.NewRequest(http.MethodGet, "/api/v1/singbox/proxies", nil)
	recProxies := httptest.NewRecorder()
	app.handleSingBoxProxies(recProxies, reqProxies)
	if recProxies.Code != http.StatusOK {
		t.Fatalf("handleSingBoxProxies status = %d, body = %s", recProxies.Code, recProxies.Body.String())
	}
	var proxiesResp struct {
		Success bool           `json:"success"`
		Data    map[string]any `json:"data"`
	}
	if err := json.Unmarshal(recProxies.Body.Bytes(), &proxiesResp); err != nil {
		t.Fatalf("decode proxies response: %v", err)
	}
	if _, ok := proxiesResp.Data["proxies"].(map[string]any); !ok {
		t.Fatalf("expected proxies map, got %+v", proxiesResp.Data)
	}

	reqSwitch := httptest.NewRequest(http.MethodPut, "/api/v1/singbox/proxies/Proxies", strings.NewReader(`{"name":"JP-01"}`))
	reqSwitch.SetPathValue("name", "Proxies")
	recSwitch := httptest.NewRecorder()
	app.handleSingBoxProxySwitch(recSwitch, reqSwitch)
	if recSwitch.Code != http.StatusOK {
		t.Fatalf("handleSingBoxProxySwitch status = %d, body = %s", recSwitch.Code, recSwitch.Body.String())
	}
	if switchedGroup != "Proxies" || switchedTarget != "JP-01" {
		t.Fatalf("expected switch Proxies -> JP-01, got %q -> %q", switchedGroup, switchedTarget)
	}
}

func TestSecurityAndSingBoxReviewFixes(t *testing.T) {
	app := newTestApp(t)

	// 1. Cross-origin requests must never pass passwordless auth or get wildcard CORS.
	app.setSetting(settingAuthLANBypassEnabled, "true")

	sameOriginReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	sameOriginReq.RemoteAddr = "192.168.1.50:54321"
	sameOriginReq.Host = "192.168.1.1:7777"
	sameOriginReq.Header.Set("Origin", "http://192.168.1.1:7777")
	if !app.isPasswordlessRequestAllowed(sameOriginReq) {
		t.Fatalf("expected same-origin LAN request to be allowed")
	}

	crossOriginReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	crossOriginReq.RemoteAddr = "192.168.1.50:54321"
	crossOriginReq.Host = "192.168.1.1:7777"
	crossOriginReq.Header.Set("Origin", "https://evil.example")
	if app.isPasswordlessRequestAllowed(crossOriginReq) {
		t.Fatalf("expected cross-origin LAN request to be denied passwordless auth")
	}
	crossRec := httptest.NewRecorder()
	app.Router().ServeHTTP(crossRec, crossOriginReq)
	if crossRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for cross-origin passwordless request, got %d", crossRec.Code)
	}
	if acao := crossRec.Header().Get("Access-Control-Allow-Origin"); acao != "" {
		t.Fatalf("expected empty Access-Control-Allow-Origin for cross-origin request while passwordless enabled, got %q", acao)
	}

	crossPreflight := httptest.NewRequest(http.MethodOptions, "/api/v1/settings", nil)
	crossPreflight.RemoteAddr = "192.168.1.50:54321"
	crossPreflight.Host = "192.168.1.1:7777"
	crossPreflight.Header.Set("Origin", "https://evil.example")
	preflightRec := httptest.NewRecorder()
	app.Router().ServeHTTP(preflightRec, crossPreflight)
	if preflightRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin OPTIONS while passwordless enabled, got %d", preflightRec.Code)
	}

	secFetchReq := httptest.NewRequest(http.MethodPost, "/api/v1/settings", nil)
	secFetchReq.RemoteAddr = "192.168.1.50:54321"
	secFetchReq.Header.Set("Sec-Fetch-Site", "cross-site")
	if app.isPasswordlessRequestAllowed(secFetchReq) {
		t.Fatalf("expected Sec-Fetch-Site: cross-site request to be denied passwordless auth")
	}

	// 2. X-Forwarded-For behind loopback proxy must use rightmost valid IP to prevent spoofing.
	spoofedXFF := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	spoofedXFF.RemoteAddr = "127.0.0.1:41234"
	spoofedXFF.Header.Set("X-Forwarded-For", "192.168.1.10, 203.0.113.99")
	if addr, ok := authClientAddr(spoofedXFF); !ok || addr.String() != "203.0.113.99" {
		t.Fatalf("expected rightmost XFF IP 203.0.113.99, got %v (ok=%v)", addr, ok)
	}
	if app.isPasswordlessRequestAllowed(spoofedXFF) {
		t.Fatalf("expected spoofed leftmost XFF private IP to be rejected")
	}

	// 3. auth.bypass_cidrs validation rejects /0 wildcards and malformed entries.
	for _, bad := range []string{"0.0.0.0/0", "::/0", "not-an-ip", "192.168.1.0/99"} {
		if err := validateBypassCIDRs(bad); err == nil {
			t.Fatalf("expected validateBypassCIDRs(%q) to fail", bad)
		}
	}
	if err := validateBypassCIDRs("192.168.1.0/24\n100.64.0.0/10, 10.0.0.5"); err != nil {
		t.Fatalf("expected valid bypass CIDRs to pass, got %v", err)
	}
	badSettingsReq := httptest.NewRequest(http.MethodPut, "/api/v1/settings", strings.NewReader(`{"auth.bypass_cidrs":"0.0.0.0/0"}`))
	badSettingsRec := httptest.NewRecorder()
	app.handleSettingsPut(badSettingsRec, badSettingsReq)
	if badSettingsRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when saving 0.0.0.0/0 bypass CIDR, got %d (%s)", badSettingsRec.Code, badSettingsRec.Body.String())
	}

	// 4. revertSetupProxyCore updates latest system_setups.proxy_core so activeProxyCore stays aligned after rollback.
	cfg := SetupConfig{Username: "root", ProxyCore: "singbox"}
	cfg.defaults()
	if _, err := app.insertSetupSnapshot(cfg, true); err != nil {
		t.Fatalf("insertSetupSnapshot: %v", err)
	}
	if got := app.activeProxyCore(); got != "singbox" {
		t.Fatalf("activeProxyCore() = %q, want singbox", got)
	}
	app.revertSetupProxyCore("mihomo")
	if got := app.activeProxyCore(); got != "mihomo" {
		t.Fatalf("activeProxyCore() after revert = %q, want mihomo", got)
	}

	// 5. Sing-Box converter edge cases: SS obfs plugin, unsupported SS plugin, VLESS reality without tls:true, HTTP transport.
	ssOb, ok := mihomoProxyToSingBoxOutbound(map[string]any{
		"name":        "SS-Obfs",
		"type":        "ss",
		"server":      "ss.example.com",
		"port":        443,
		"cipher":      "aes-128-gcm",
		"password":    "pass",
		"plugin":      "obfs",
		"plugin-opts": map[string]any{"mode": "tls", "host": "cdn.example.com"},
	})
	if !ok || ssOb["plugin"] != "obfs-local" || ssOb["plugin_opts"] != "obfs=tls;obfs-host=cdn.example.com" {
		t.Fatalf("unexpected SS obfs conversion: ok=%v ob=%+v", ok, ssOb)
	}
	if _, ok := mihomoProxyToSingBoxOutbound(map[string]any{
		"name":     "SS-ShadowTLS",
		"type":     "ss",
		"server":   "ss.example.com",
		"port":     443,
		"cipher":   "aes-128-gcm",
		"password": "pass",
		"plugin":   "shadow-tls",
	}); ok {
		t.Fatalf("expected unsupported SS plugin shadow-tls to be skipped")
	}

	vlessOb, ok := mihomoProxyToSingBoxOutbound(map[string]any{
		"name":         "VLESS-Reality",
		"type":         "vless",
		"server":       "v.example.com",
		"port":         443,
		"uuid":         "11111111-2222-3333-4444-555555555555",
		"servername":   "www.microsoft.com",
		"reality-opts": map[string]any{"public-key": "pub123", "short-id": "ab"},
	})
	if !ok {
		t.Fatalf("expected VLESS reality conversion to succeed")
	}
	vTLS, _ := vlessOb["tls"].(map[string]any)
	vReality, _ := vTLS["reality"].(map[string]any)
	if vTLS["enabled"] != true || vReality["enabled"] != true || vReality["public_key"] != "pub123" {
		t.Fatalf("expected reality-opts to auto-enable TLS, got %+v", vlessOb["tls"])
	}

	vmessHTTP, ok := mihomoProxyToSingBoxOutbound(map[string]any{
		"name":    "VMess-HTTP",
		"type":    "vmess",
		"server":  "m.example.com",
		"port":    80,
		"uuid":    "11111111-2222-3333-4444-555555555555",
		"network": "http",
		"http-opts": map[string]any{
			"path":    []any{"/api"},
			"headers": map[string]any{"Host": []any{"a.example.com"}},
		},
	})
	if !ok {
		t.Fatalf("expected VMess HTTP conversion to succeed")
	}
	tr, _ := vmessHTTP["transport"].(map[string]any)
	if tr["type"] != "http" || tr["path"] != "/api" {
		t.Fatalf("expected http-opts transport mapping, got %+v", tr)
	}

	// 6. buildSingBoxOutbounds must never emit duplicate tags when a node shares a name with a proxy group.
	nodes := []map[string]any{
		{"type": "trojan", "tag": "Google", "server": "g.example.com", "server_port": 443, "password": "pw"},
		{"type": "trojan", "tag": "HK-01", "server": "hk.example.com", "server_port": 443, "password": "pw"},
	}
	groups := []SingBoxProxyGroup{
		{Tag: "Google", Type: "selector", IncludeAllNodes: true},
	}
	outbounds, _ := buildSingBoxOutbounds(nodes, []string{"Google", "HK-01"}, groups)
	seenTags := map[string]bool{}
	for _, ob := range outbounds {
		tag := fmtAny(ob["tag"])
		if seenTags[tag] {
			t.Fatalf("duplicate outbound tag %q in buildSingBoxOutbounds output", tag)
		}
		seenTags[tag] = true
	}
	if !seenTags["Google"] || !seenTags["Google-node"] {
		t.Fatalf("expected group Google and renamed node Google-node, got tags=%+v", seenTags)
	}
}

func TestSingBoxOverviewAnyTLSLinkAndDelayModes(t *testing.T) {
	app := newTestApp(t)

	// 1. Verify readScopeAllows includes Sing-Box overview and group delay.
	for _, p := range []string{
		"/api/v1/singbox/overview",
		"/api/v1/sing-box/overview",
		"/api/v1/singbox/group/Auto/delay",
		"/api/v1/sing-box/group/Auto/delay",
	} {
		if !readScopeAllows(http.MethodGet, p) {
			t.Fatalf("expected readScopeAllows(GET, %q) to be true", p)
		}
	}

	// 2. Parse manual anytls:// share link and convert to Sing-Box outbound.
	parsed, ok := parseMihomoManualProxyLink("anytls://s3cr3t@any.example.com:8443?sni=sni.example.com&insecure=1&fp=chrome#HK-AnyTLS")
	if !ok {
		t.Fatalf("expected parseMihomoManualProxyLink to parse anytls:// link")
	}
	sbOb, ok := mihomoProxyToSingBoxOutbound(parsed)
	if !ok {
		t.Fatalf("expected mihomoProxyToSingBoxOutbound to convert parsed anytls link: %+v", parsed)
	}
	if sbOb["type"] != "anytls" || sbOb["tag"] != "HK-AnyTLS" || sbOb["server_port"] != 8443 || sbOb["password"] != "s3cr3t" {
		t.Fatalf("unexpected converted anytls outbound: %+v", sbOb)
	}
	sbTLS, _ := sbOb["tls"].(map[string]any)
	if sbTLS["server_name"] != "sni.example.com" || sbTLS["insecure"] != true {
		t.Fatalf("unexpected anytls tls config: %+v", sbTLS)
	}

	// 3. Start a local TCP listener to test TCP Ping (without ICMP) and a mock Sing-Box Clash API for URL Test & overview.
	tcpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	defer tcpLn.Close()
	go func() {
		for {
			conn, aErr := tcpLn.Accept()
			if aErr != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	tcpAddr := tcpLn.Addr().(*net.TCPAddr)

	if err := app.writeSingBoxNodeStore(SingBoxNodeStore{
		CustomNodes: []map[string]any{
			{
				"type":        "anytls",
				"tag":         "AnyTLS-URL",
				"server":      "127.0.0.1",
				"server_port": tcpAddr.Port,
				"password":    "pw",
				"tls":         map[string]any{"enabled": true, "server_name": "any.example.com"},
			},
			{
				"type":        "anytls",
				"tag":         "AnyTLS-TCPFallback",
				"server":      "127.0.0.1",
				"server_port": tcpAddr.Port,
				"password":    "pw",
				"tls":         map[string]any{"enabled": true, "server_name": "any.example.com"},
			},
		},
	}); err != nil {
		t.Fatalf("writeSingBoxNodeStore: %v", err)
	}

	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/traffic":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{\"up\":321,\"down\":654}\n"))
		case r.Method == http.MethodGet && r.URL.Path == "/connections":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"downloadTotal":200,"uploadTotal":100,"connections":[{"id":"c1"},{"id":"c2"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/proxies/AnyTLS-URL/delay":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"delay":88}`))
		case r.Method == http.MethodGet && r.URL.Path == "/proxies/AnyTLS-TCPFallback/delay":
			http.Error(w, "timeout", http.StatusGatewayTimeout)
		case r.Method == http.MethodGet && r.URL.Path == "/group/Auto/delay":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"AnyTLS-URL":88}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mock.Close()

	cfgPath := filepath.Join(app.DataDir, filepath.FromSlash(singboxActiveConfigRelPath))
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatalf("mkdir singbox config dir: %v", err)
	}
	mockHost := strings.TrimPrefix(mock.URL, "http://")
	if err := os.WriteFile(cfgPath, []byte(`{"experimental":{"clash_api":{"external_controller":"`+mockHost+`"}}}`), 0o644); err != nil {
		t.Fatalf("write mock singbox config: %v", err)
	}

	// 4. Test /api/v1/singbox/overview
	recOverview := httptest.NewRecorder()
	app.handleSingBoxOverview(recOverview, httptest.NewRequest(http.MethodGet, "/api/v1/singbox/overview", nil))
	if recOverview.Code != http.StatusOK {
		t.Fatalf("handleSingBoxOverview status = %d, body = %s", recOverview.Code, recOverview.Body.String())
	}
	var ov struct {
		Success bool           `json:"success"`
		Data    map[string]any `json:"data"`
	}
	if err := json.Unmarshal(recOverview.Body.Bytes(), &ov); err != nil || !ov.Success {
		t.Fatalf("decode overview: %v body=%s", err, recOverview.Body.String())
	}
	if ov.Data["active_connections"] != float64(2) || ov.Data["download_speed"] != float64(654) || ov.Data["upload_speed"] != float64(321) {
		t.Fatalf("unexpected overview payload: %+v", ov.Data)
	}

	// 5. Test single proxy delay: URL Test mode
	reqURL := httptest.NewRequest(http.MethodGet, "/api/v1/singbox/proxies/AnyTLS-URL/delay?mode=url", nil)
	reqURL.SetPathValue("name", "AnyTLS-URL")
	recURL := httptest.NewRecorder()
	app.handleSingBoxProxyDelay(recURL, reqURL)
	var urlRes struct {
		Success bool           `json:"success"`
		Data    map[string]any `json:"data"`
	}
	if err := json.Unmarshal(recURL.Body.Bytes(), &urlRes); err != nil || !urlRes.Success || urlRes.Data["delay"] != float64(88) || urlRes.Data["method"] != "url_test" {
		t.Fatalf("unexpected url_test delay response: %s", recURL.Body.String())
	}

	// 6. Test single proxy delay: auto mode falls back to TCP Ping when URL Test fails
	reqAuto := httptest.NewRequest(http.MethodGet, "/api/v1/singbox/proxies/AnyTLS-TCPFallback/delay?mode=auto", nil)
	reqAuto.SetPathValue("name", "AnyTLS-TCPFallback")
	recAuto := httptest.NewRecorder()
	app.handleSingBoxProxyDelay(recAuto, reqAuto)
	var autoRes struct {
		Success bool           `json:"success"`
		Data    map[string]any `json:"data"`
	}
	if err := json.Unmarshal(recAuto.Body.Bytes(), &autoRes); err != nil || !autoRes.Success || autoRes.Data["method"] != "tcp_ping" {
		t.Fatalf("expected auto mode fallback to tcp_ping, got: %s", recAuto.Body.String())
	}

	// 7. Test batch POST /api/v1/singbox/nodes/test in auto mode (one url_test + one tcp_ping)
	reqBatch := httptest.NewRequest(http.MethodPost, "/api/v1/singbox/nodes/test", strings.NewReader(`{"mode":"auto","timeout":3000}`))
	recBatch := httptest.NewRecorder()
	app.handleSingBoxNodesTest(recBatch, reqBatch)
	var batchRes struct {
		Success bool `json:"success"`
		Data    struct {
			Results []map[string]any `json:"results"`
			Summary map[string]any   `json:"summary"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recBatch.Body.Bytes(), &batchRes); err != nil || !batchRes.Success {
		t.Fatalf("batch test failed: %s", recBatch.Body.String())
	}
	if batchRes.Data.Summary["total"] != float64(2) || batchRes.Data.Summary["alive"] != float64(2) {
		t.Fatalf("expected 2/2 alive nodes in batch test, got %+v", batchRes.Data)
	}
}

func TestSingBoxControllerSecretAndZashboardAutoBackend(t *testing.T) {
	app := newTestApp(t)
	adminToken := tokenForRole(t, app, "admin")
	readToken := createAPITokenForTest(t, app, adminToken, map[string]any{"name": "ro-monitor", "scope": "read"})

	// Switch active proxy core to singbox.
	cfg := SetupConfig{Username: "root", ProxyCore: "singbox"}
	cfg.defaults()
	if _, err := app.insertSetupSnapshot(cfg, true); err != nil {
		t.Fatalf("insertSetupSnapshot: %v", err)
	}

	// 1. Admin GET /api/v1/singbox/status includes controller_secret & zashboard_url; read-scoped token does NOT receive controller_secret.
	recAdmin := requestJSON(t, app, http.MethodGet, "/api/v1/singbox/status", adminToken, nil)
	if recAdmin.Code != http.StatusOK {
		t.Fatalf("admin singbox status code=%d body=%s", recAdmin.Code, recAdmin.Body.String())
	}
	var adminStatus struct {
		Success bool           `json:"success"`
		Data    map[string]any `json:"data"`
	}
	if err := json.Unmarshal(recAdmin.Body.Bytes(), &adminStatus); err != nil || !adminStatus.Success {
		t.Fatalf("decode admin status: %v body=%s", err, recAdmin.Body.String())
	}
	if adminStatus.Data["zashboard_url"] != "/ui/" {
		t.Fatalf("expected zashboard_url=/ui/, got %v", adminStatus.Data["zashboard_url"])
	}
	if adminStatus.Data["can_manage_secret"] != true {
		t.Fatalf("expected can_manage_secret=true for admin, got %v", adminStatus.Data["can_manage_secret"])
	}
	initialSecret, _ := adminStatus.Data["controller_secret"].(string)
	if strings.TrimSpace(initialSecret) == "" {
		t.Fatalf("expected non-empty initial controller_secret for admin, got %v", adminStatus.Data["controller_secret"])
	}

	recRead := requestJSON(t, app, http.MethodGet, "/api/v1/singbox/status", readToken, nil)
	if recRead.Code != http.StatusOK {
		t.Fatalf("read token singbox status code=%d body=%s", recRead.Code, recRead.Body.String())
	}
	var readStatus struct {
		Success bool           `json:"success"`
		Data    map[string]any `json:"data"`
	}
	if err := json.Unmarshal(recRead.Body.Bytes(), &readStatus); err != nil || !readStatus.Success {
		t.Fatalf("decode read token status: %v body=%s", err, recRead.Body.String())
	}
	if _, leaked := readStatus.Data["controller_secret"]; leaked {
		t.Fatalf("read-scoped token must not receive controller_secret, got %v", readStatus.Data["controller_secret"])
	}

	// 2. Read-scoped token cannot update controller secret; invalid secret with newline is rejected.
	recDenied := requestJSON(t, app, http.MethodPut, "/api/v1/singbox/controller-secret", readToken, map[string]any{
		"secret":  "nope",
		"restart": false,
	})
	if recDenied.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for read token PUT controller-secret, got %d body=%s", recDenied.Code, recDenied.Body.String())
	}
	recBad := requestJSON(t, app, http.MethodPut, "/api/v1/singbox/controller-secret", adminToken, map[string]any{
		"secret":  "bad\nsecret",
		"restart": false,
	})
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for newline in secret, got %d body=%s", recBad.Code, recBad.Body.String())
	}

	// 3. Admin updates controller secret in generated mode; config.json updates and stays generated.
	recGen := requestJSON(t, app, http.MethodPut, "/api/v1/singbox/controller-secret", adminToken, map[string]any{
		"secret":  "my-singbox-secret-9090",
		"restart": false,
	})
	if recGen.Code != http.StatusOK {
		t.Fatalf("PUT controller-secret (generated) code=%d body=%s", recGen.Code, recGen.Body.String())
	}
	if got := app.singboxEffectiveSecret(); got != "my-singbox-secret-9090" {
		t.Fatalf("singboxEffectiveSecret = %q, want my-singbox-secret-9090", got)
	}
	if got := app.singboxConfigMode(); got != "generated" {
		t.Fatalf("expected config_mode to stay generated, got %q", got)
	}

	// 4. Zashboard setup query & auto-backend script:
	//    - unauthenticated request must NOT leak secret
	//    - authenticated request (Bearer or msf_ui_auth cookie via POST /api/v1/ui/session) includes Sing-Box secret & port.
	reqUnauth := httptest.NewRequest(http.MethodGet, "http://192.168.1.50:8080/ui", nil)
	unauthQuery := app.zashboardSetupQuery(reqUnauth)
	if strings.Contains(unauthQuery, "my-singbox-secret-9090") || strings.Contains(unauthQuery, "secret=") {
		t.Fatalf("unauthenticated zashboardSetupQuery leaked secret: %q", unauthQuery)
	}
	unauthScript := app.zashboardAutoBackendScript(reqUnauth)
	if strings.Contains(unauthScript, "my-singbox-secret-9090") {
		t.Fatalf("unauthenticated zashboardAutoBackendScript leaked secret")
	}

	recSession := requestJSON(t, app, http.MethodPost, "/api/v1/ui/session", adminToken, nil)
	if recSession.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/ui/session code=%d body=%s", recSession.Code, recSession.Body.String())
	}
	cookies := recSession.Result().Cookies()
	var uiCookie *http.Cookie
	for _, c := range cookies {
		if c.Name == uiAuthCookieName {
			uiCookie = c
		}
	}
	if uiCookie == nil || uiCookie.Value == "" || !uiCookie.HttpOnly {
		t.Fatalf("expected HttpOnly %s cookie from /api/v1/ui/session, got %+v", uiAuthCookieName, cookies)
	}

	reqUI := httptest.NewRequest(http.MethodGet, "http://192.168.1.50:8080/ui", nil)
	reqUI.AddCookie(uiCookie)
	query := app.zashboardSetupQuery(reqUI)
	if !strings.Contains(query, "hostname=192.168.1.50") || !strings.Contains(query, "port=9090") || !strings.Contains(query, "secret=my-singbox-secret-9090") {
		t.Fatalf("unexpected authenticated zashboardSetupQuery under singbox: %q", query)
	}
	script := app.zashboardAutoBackendScript(reqUI)
	if !strings.Contains(script, "my-singbox-secret-9090") || !strings.Contains(script, `"9090"`) {
		t.Fatalf("expected singbox secret and port in authenticated zashboardAutoBackendScript, got: %s", script)
	}

	// 5. Custom mode: preserve custom JSON fields + custom port, and allow setting / clearing / omitting secret.
	app.setSingBoxConfigMode("custom")
	cfgPath := filepath.Join(app.DataDir, filepath.FromSlash(singboxActiveConfigRelPath))
	customDoc := `{"experimental":{"clash_api":{"external_controller":"0.0.0.0:9095","secret":"old-secret"}},"outbounds":[{"type":"direct","tag":"custom-direct"}]}`
	if err := os.WriteFile(cfgPath, []byte(customDoc), 0o644); err != nil {
		t.Fatalf("write custom singbox config: %v", err)
	}

	recCustom := requestJSON(t, app, http.MethodPut, "/api/v1/singbox/controller-secret", adminToken, map[string]any{
		"secret":  "custom-pass-9095",
		"restart": false,
	})
	if recCustom.Code != http.StatusOK {
		t.Fatalf("PUT controller-secret (custom) code=%d body=%s", recCustom.Code, recCustom.Body.String())
	}
	if got := app.activeControllerPort(); got != "9095" {
		t.Fatalf("activeControllerPort = %q, want 9095", got)
	}
	if got := app.activeControllerSecret(); got != "custom-pass-9095" {
		t.Fatalf("activeControllerSecret = %q, want custom-pass-9095", got)
	}
	rawCfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read updated custom config: %v", err)
	}
	if !strings.Contains(string(rawCfg), `"custom-direct"`) || !strings.Contains(string(rawCfg), `"custom-pass-9095"`) {
		t.Fatalf("expected custom outbound preserved and secret updated, got: %s", string(rawCfg))
	}

	// Omitting "secret" key inside clash_api must NOT fall back to stale DB secret.
	omittedDoc := `{"experimental":{"clash_api":{"external_controller":"0.0.0.0:9095"}},"outbounds":[{"type":"direct","tag":"custom-direct"}]}`
	if err := os.WriteFile(cfgPath, []byte(omittedDoc), 0o644); err != nil {
		t.Fatalf("write omitted-secret config: %v", err)
	}
	if got := app.singboxEffectiveSecret(); got != "" {
		t.Fatalf("expected empty singboxEffectiveSecret when clash_api omits secret, got %q", got)
	}

	// Clearing secret via API sets empty string (passwordless controller) without falling back.
	recClear := requestJSON(t, app, http.MethodPut, "/api/v1/singbox/controller-secret", adminToken, map[string]any{
		"secret":  "",
		"restart": false,
	})
	if recClear.Code != http.StatusOK {
		t.Fatalf("PUT controller-secret (clear) code=%d body=%s", recClear.Code, recClear.Body.String())
	}
	if got := app.activeControllerSecret(); got != "" {
		t.Fatalf("expected empty secret after clearing, got %q", got)
	}
}

func TestAuditFixesAndOptimizationsV0216(t *testing.T) {
	app := newTestApp(t)
	adminToken := tokenForRole(t, app, "admin")
	viewerToken := tokenForRole(t, app, "viewer")

	// 1. Legacy disk Zashboard script is stripped by serveZashboardIndex and disk script does not clobber existing password.
	stripped := stripLegacyZashboardDiskScript(`<html><head>` + zashboardDiskAutoBackendScript + `</head><body>ok</body></html>`)
	if strings.Contains(stripped, "msf-zashboard-disk-backend") {
		t.Fatalf("expected legacy disk script to be stripped, got: %s", stripped)
	}
	if strings.Contains(zashboardDiskAutoBackendScript, "Object.assign(existing") {
		t.Fatalf("zashboardDiskAutoBackendScript must not overwrite existing localStorage entries")
	}

	// 2. Log rotation includes singbox.out.log & singbox.err.log.
	logPaths := strings.Join(app.managedLogPaths(), "\n")
	if !strings.Contains(logPaths, "singbox.out.log") || !strings.Contains(logPaths, "singbox.err.log") {
		t.Fatalf("managedLogPaths missing singbox logs: %s", logPaths)
	}

	// 3. Port health matches "sing-box" process name against "singbox" service name.
	if !listenerOwnedByService(
		[]setupPortListener{{Port: 7877, Protocol: "tcp", Process: "sing-box"}},
		7877, "tcp", ServiceStatus{Name: "singbox", Running: true},
	) {
		t.Fatal("expected listenerOwnedByService to match process sing-box for service singbox")
	}

	// 4. Monitor connection summary + Sing-Box controller proxy + local loop diagnostics under Sing-Box.
	cfg := SetupConfig{Username: "root", ProxyCore: "singbox", LinuxProxyMode: "tun", FakeIPRangeV4: "198.18.0.1/16"}
	cfg.defaults()
	if _, err := app.insertSetupSnapshot(cfg, true); err != nil {
		t.Fatalf("insertSetupSnapshot: %v", err)
	}

	var gotProxyAuth, gotProxyQuery string
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/connections":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"connections":[{"id":"s1"},{"id":"s2"},{"id":"s3"}],"downloadTotal":4096,"uploadTotal":1024}`))
		case "/version":
			gotProxyAuth = r.Header.Get("Authorization")
			gotProxyQuery = r.URL.RawQuery
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"version":"1.11.4"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mock.Close()

	cfgPath := filepath.Join(app.DataDir, filepath.FromSlash(singboxActiveConfigRelPath))
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	mockHost := strings.TrimPrefix(mock.URL, "http://")
	sbDoc := `{"inbounds":[{"type":"direct","tag":"dns-in","listen":"0.0.0.0","listen_port":6666}],"outbounds":[{"type":"direct","tag":"direct"}],"dns":{"servers":[{"type":"fakeip","tag":"fakeip","inet4_range":"198.18.0.0/16"}]},"experimental":{"clash_api":{"external_controller":"` + mockHost + `","secret":"sb-proxy-secret"}}}`
	if err := os.WriteFile(cfgPath, []byte(sbDoc), 0o644); err != nil {
		t.Fatal(err)
	}

	conns, dl, ul := app.monitorMihomoConnectionSummary()
	if conns != 3 || dl != 4096 || ul != 1024 {
		t.Fatalf("monitorMihomoConnectionSummary under singbox = (%v,%v,%v), want (3,4096,1024)", conns, dl, ul)
	}

	recProxy := requestJSON(t, app, http.MethodGet, "/api/v1/singbox/controller/version?token=should-be-stripped&foo=bar", adminToken, nil)
	if recProxy.Code != http.StatusOK || !strings.Contains(recProxy.Body.String(), "1.11.4") {
		t.Fatalf("singbox controller proxy failed: code=%d body=%s", recProxy.Code, recProxy.Body.String())
	}
	if gotProxyAuth != "Bearer sb-proxy-secret" || strings.Contains(gotProxyQuery, "token=") {
		t.Fatalf("singbox controller proxy header/query mismatch: auth=%q query=%q", gotProxyAuth, gotProxyQuery)
	}

	// Sing-Box diagnostics include config, dns_handoff, fakeip, and controller checks.
	diag := app.runLocalLoopDiagnostics(context.Background(), nil)
	foundChecks := map[string]string{}
	for _, c := range diag.Checks {
		foundChecks[c.Key] = c.Status
	}
	for _, wantKey := range []string{"proxy.singbox.config", "proxy.singbox.dns_handoff", "proxy.singbox.fakeip", "proxy.singbox.controller"} {
		if _, ok := foundChecks[wantKey]; !ok {
			t.Fatalf("expected Sing-Box diagnostic check %q, got keys=%v", wantKey, foundChecks)
		}
	}
	if foundChecks["proxy.singbox.config"] != "passed" || foundChecks["proxy.singbox.fakeip"] != "passed" || foundChecks["proxy.singbox.controller"] != "passed" {
		t.Fatalf("expected Sing-Box config/fakeip/controller checks to pass, got %v", foundChecks)
	}

	// 5. Subscription URL scheme validation rejects file:// and accepts https://.
	if err := validateSingBoxSubscriptionURL("file:///etc/passwd"); err == nil {
		t.Fatal("expected file:// subscription URL to be rejected")
	}
	if err := validateSingBoxSubscriptionURL("https://example.com/sub.yaml"); err != nil {
		t.Fatalf("expected https:// subscription URL to pass, got: %v", err)
	}
	recBadSub := requestJSON(t, app, http.MethodPut, "/api/v1/singbox/nodes", adminToken, map[string]any{
		"subscriptions": []map[string]any{{"id": "bad", "name": "bad", "url": "file:///etc/passwd"}},
	})
	if recBadSub.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-http subscription URL, got %d body=%s", recBadSub.Code, recBadSub.Body.String())
	}

	// 6. PUT /api/v1/mihomo/controller-secret updates YAML secret cleanly and enforces admin RBAC.
	if err := app.writeTextFileDirect(mihomoActiveConfigRelPath, "external-controller: 0.0.0.0:9090\nsecret: old-mihomo\n"); err != nil {
		t.Fatal(err)
	}
	recMihomoDenied := requestJSON(t, app, http.MethodPut, "/api/v1/mihomo/controller-secret", viewerToken, map[string]any{"secret": "nope", "restart": false})
	if recMihomoDenied.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for viewer PUT mihomo controller-secret, got %d", recMihomoDenied.Code)
	}
	recMihomoOK := requestJSON(t, app, http.MethodPut, "/api/v1/mihomo/controller-secret", adminToken, map[string]any{"secret": "mihomo-new-pass", "restart": false})
	if recMihomoOK.Code != http.StatusOK || app.mihomoSecret() != "mihomo-new-pass" {
		t.Fatalf("PUT mihomo controller-secret failed: code=%d secret=%q body=%s", recMihomoOK.Code, app.mihomoSecret(), recMihomoOK.Body.String())
	}

	// 7. Login brute-force protection increments failed_attempts and returns 429 after 5 wrong attempts.
	var adminUsername string
	if err := app.DB.QueryRow(`select username from users where lower(role)='admin' limit 1`).Scan(&adminUsername); err != nil {
		t.Fatalf("query admin username: %v", err)
	}
	for i := 0; i < loginMaxUserFailures; i++ {
		recFail := requestJSON(t, app, http.MethodPost, "/api/v1/auth/login", "", map[string]any{
			"username": adminUsername,
			"password": "wrong-password",
		})
		if recFail.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d expected 401, got %d body=%s", i+1, recFail.Code, recFail.Body.String())
		}
	}
	var failedAttempts int
	if err := app.DB.QueryRow(`select failed_attempts from users where username=?`, adminUsername).Scan(&failedAttempts); err != nil {
		t.Fatalf("query failed_attempts: %v", err)
	}
	if failedAttempts < loginMaxUserFailures {
		t.Fatalf("expected failed_attempts >= %d, got %d", loginMaxUserFailures, failedAttempts)
	}
	recLocked := requestJSON(t, app, http.MethodPost, "/api/v1/auth/login", "", map[string]any{
		"username": adminUsername,
		"password": "wrong-password",
	})
	if recLocked.Code != http.StatusTooManyRequests || recLocked.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 429 with Retry-After after brute force, got code=%d retry=%q body=%s", recLocked.Code, recLocked.Header().Get("Retry-After"), recLocked.Body.String())
	}
}

func TestSingleAdminAndUnifiedProxyRoutesV0217(t *testing.T) {
	app := newTestApp(t)
	adminToken := tokenForRole(t, app, "admin")

	// 1. Single-admin model validation.
	if !validUserRole("admin") || validUserRole("operator") || validUserRole("viewer") || validUserRole("guest") {
		t.Fatal("validUserRole must only accept admin")
	}
	recExtra := requestJSON(t, app, http.MethodPost, "/api/v1/users", adminToken, map[string]any{
		"username": "second_admin",
		"password": "password1234",
		"role":     "admin",
	})
	if recExtra.Code != http.StatusBadRequest || !strings.Contains(recExtra.Body.String(), "single_admin_only") {
		t.Fatalf("expected 400 single_admin_only when creating extra user, got %d body=%s", recExtra.Code, recExtra.Body.String())
	}

	// 2. activeManagedServiceNames and batch start/restart only target mosdns + active proxy core.
	cfg := SetupConfig{Username: "root", ProxyCore: "singbox", LinuxProxyMode: "tun"}
	cfg.defaults()
	if _, err := app.insertSetupSnapshot(cfg, true); err != nil {
		t.Fatalf("insertSetupSnapshot: %v", err)
	}
	activeNames := app.activeManagedServiceNames()
	if len(activeNames) != 2 || activeNames[0] != "mosdns" || activeNames[1] != "singbox" {
		t.Fatalf("activeManagedServiceNames under singbox = %v, want [mosdns singbox]", activeNames)
	}

	recStartAll := requestJSON(t, app, http.MethodPost, "/api/v1/services/start-all", adminToken, nil)
	if recStartAll.Code != http.StatusOK && recStartAll.Code != http.StatusInternalServerError {
		t.Fatalf("start-all unexpected status=%d body=%s", recStartAll.Code, recStartAll.Body.String())
	}
	var startAllBody struct {
		Services []struct {
			Name string `json:"name"`
		} `json:"services"`
	}
	if err := json.Unmarshal(recStartAll.Body.Bytes(), &startAllBody); err != nil {
		t.Fatalf("decode start-all body: %v (%s)", err, recStartAll.Body.String())
	}
	seenServices := map[string]bool{}
	for _, svc := range startAllBody.Services {
		seenServices[svc.Name] = true
	}
	if seenServices["mihomo"] {
		t.Fatalf("start-all under singbox must not attempt to start mihomo: %v", seenServices)
	}
	if !seenServices["singbox"] || !seenServices["mosdns"] {
		t.Fatalf("start-all under singbox should include mosdns and singbox: %v", seenServices)
	}

	// 3. Unified /api/v1/proxy/* routes dispatch dynamically to Sing-Box when active.
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			_, _ = w.Write([]byte(`{"version":"1.11.4"}`))
		case "/traffic":
			_, _ = w.Write([]byte("{\"up\":512,\"down\":2048}\n"))
		case "/connections":
			_, _ = w.Write([]byte(`{"connections":[{"id":"sb-conn-1"}],"downloadTotal":2048,"uploadTotal":512}`))
		case "/proxies":
			_, _ = w.Write([]byte(`{"proxies":{"PROXY":{"name":"PROXY","type":"Selector","now":"SB-JP","all":["SB-JP"]}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mock.Close()

	cfgPath := filepath.Join(app.DataDir, filepath.FromSlash(singboxActiveConfigRelPath))
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	mockHost := strings.TrimPrefix(mock.URL, "http://")
	sbDoc := `{"inbounds":[{"type":"mixed","tag":"mixed-in","listen":"0.0.0.0","listen_port":7877}],"outbounds":[{"type":"direct","tag":"direct"}],"experimental":{"clash_api":{"external_controller":"` + mockHost + `","secret":"sb-test-secret"}}}`
	if err := os.WriteFile(cfgPath, []byte(sbDoc), 0o644); err != nil {
		t.Fatal(err)
	}

	recOverview := requestJSON(t, app, http.MethodGet, "/api/v1/proxy/overview", adminToken, nil)
	if recOverview.Code != http.StatusOK || !strings.Contains(recOverview.Body.String(), `"core":"singbox"`) {
		t.Fatalf("GET /api/v1/proxy/overview under singbox failed: code=%d body=%s", recOverview.Code, recOverview.Body.String())
	}
	recConns := requestJSON(t, app, http.MethodGet, "/api/v1/proxy/connections", adminToken, nil)
	if recConns.Code != http.StatusOK || !strings.Contains(recConns.Body.String(), "sb-conn-1") {
		t.Fatalf("GET /api/v1/proxy/connections under singbox failed: code=%d body=%s", recConns.Code, recConns.Body.String())
	}
	recProxies := requestJSON(t, app, http.MethodGet, "/api/v1/proxy/proxies", adminToken, nil)
	if recProxies.Code != http.StatusOK || !strings.Contains(recProxies.Body.String(), "SB-JP") {
		t.Fatalf("GET /api/v1/proxy/proxies under singbox failed: code=%d body=%s", recProxies.Code, recProxies.Body.String())
	}
	recTraffic := requestJSON(t, app, http.MethodGet, "/api/v1/proxy/traffic", adminToken, nil)
	if recTraffic.Code != http.StatusOK || !strings.Contains(recTraffic.Body.String(), "2048") {
		t.Fatalf("GET /api/v1/proxy/traffic under singbox failed: code=%d body=%s", recTraffic.Code, recTraffic.Body.String())
	}
}

func TestAuditFixesAndOptimizationsV0218(t *testing.T) {
	app := newTestApp(t)
	adminToken := tokenForRole(t, app, "admin")

	// 1. SQLite busy_timeout pragma & unsupported service message.
	var busyTimeout int
	if err := app.DB.QueryRow(`pragma busy_timeout`).Scan(&busyTimeout); err != nil {
		t.Fatalf("query busy_timeout: %v", err)
	}
	if busyTimeout != 5000 {
		t.Fatalf("pragma busy_timeout = %d, want 5000", busyTimeout)
	}
	unsupported := app.enhancedServiceStatus("nonexistent_svc")
	if got := fmtAny(unsupported["error"]); got != "unsupported service: nonexistent_svc" {
		t.Fatalf("unsupported service error = %q, want generic message", got)
	}

	// 2. restoreZipToDir skips symlinks, strips setuid/setgid bits, and restores regular files.
	zipPath := filepath.Join(t.TempDir(), "backup.zip")
	zf, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	symHdr := &zip.FileHeader{Name: "configs/evil-link"}
	symHdr.SetMode(os.ModeSymlink | 0o777)
	sw, err := zw.CreateHeader(symHdr)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = sw.Write([]byte("/etc/passwd"))

	suidHdr := &zip.FileHeader{Name: "configs/safe.txt"}
	suidHdr.SetMode(os.ModeSetuid | os.ModeSetgid | 0o644)
	fw, err := zw.CreateHeader(suidHdr)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte("hello-backup"))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zf.Close(); err != nil {
		t.Fatal(err)
	}

	destDir := t.TempDir()
	if err := restoreZipToDir(zipPath, destDir); err != nil {
		t.Fatalf("restoreZipToDir failed: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(destDir, "configs", "evil-link")); !os.IsNotExist(err) {
		t.Fatalf("expected symlink entry to be skipped, got err=%v", err)
	}
	info, err := os.Stat(filepath.Join(destDir, "configs", "safe.txt"))
	if err != nil {
		t.Fatalf("expected safe.txt to be restored: %v", err)
	}
	if info.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 {
		t.Fatalf("expected setuid/setgid bits stripped, got mode=%v", info.Mode())
	}

	// 3. Proxy alias resolves dynamically to singbox in service & log handlers, and config validate checks config.json.
	cfg := SetupConfig{Username: "root", ProxyCore: "singbox", LinuxProxyMode: "tun"}
	cfg.defaults()
	if _, err := app.insertSetupSnapshot(cfg, true); err != nil {
		t.Fatalf("insertSetupSnapshot: %v", err)
	}
	if got := app.resolveServiceName("proxy"); got != "singbox" {
		t.Fatalf("resolveServiceName(proxy) under singbox = %q, want singbox", got)
	}
	recSvc := requestJSON(t, app, http.MethodGet, "/api/v1/services/proxy", adminToken, nil)
	if recSvc.Code != http.StatusOK || !strings.Contains(recSvc.Body.String(), `"name":"singbox"`) {
		t.Fatalf("GET /api/v1/services/proxy under singbox failed: code=%d body=%s", recSvc.Code, recSvc.Body.String())
	}
	recLogs := requestJSON(t, app, http.MethodGet, "/api/v1/logs/proxy", adminToken, nil)
	if recLogs.Code != http.StatusOK || !strings.Contains(recLogs.Body.String(), `"service":"singbox"`) {
		t.Fatalf("GET /api/v1/logs/proxy under singbox failed: code=%d body=%s", recLogs.Code, recLogs.Body.String())
	}

	sbCfgPath := filepath.Join(app.DataDir, filepath.FromSlash(singboxActiveConfigRelPath))
	if err := os.MkdirAll(filepath.Dir(sbCfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sbCfgPath, []byte(`{"broken": `), 0o644); err != nil {
		t.Fatal(err)
	}
	recValInvalid := requestJSON(t, app, http.MethodPost, "/api/v1/config/validate", adminToken, map[string]any{
		"service": "singbox",
	})
	if recValInvalid.Code != http.StatusOK || !strings.Contains(recValInvalid.Body.String(), `"valid":false`) {
		t.Fatalf("POST /api/v1/config/validate for invalid singbox config.json should report valid:false, got code=%d body=%s", recValInvalid.Code, recValInvalid.Body.String())
	}

	// 4. singboxProbeNode immediately honors cancelled context.
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	probeRes := app.singboxProbeNode(cancelledCtx, "Node-A", "auto", defaultMihomoProxyTestURL, 5000, map[string]singboxNodeTarget{
		"Node-A": {Tag: "Node-A", Type: "anytls", Server: "127.0.0.1", Port: 443},
	})
	if alive, _ := probeRes["alive"].(bool); alive || fmtAny(probeRes["method"]) != "cancelled" {
		t.Fatalf("expected cancelled probe result, got %+v", probeRes)
	}
}

func TestAuditFixesAndOptimizationsV0219(t *testing.T) {
	app := newTestApp(t)
	adminToken := tokenForRole(t, app, "admin")

	// 1. Global security headers on API responses.
	recVer := requestJSON(t, app, http.MethodGet, "/api/v1/version", "", nil)
	if recVer.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/version code=%d", recVer.Code)
	}
	if got := recVer.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := recVer.Header().Get("Referrer-Policy"); got != "same-origin" {
		t.Fatalf("Referrer-Policy = %q, want same-origin", got)
	}

	// 2. Sing-Box runtime mode sync (PATCH /configs) & cached live traffic in networkRuntimeSnapshot.
	cfg := SetupConfig{Username: "root", ProxyCore: "singbox", LinuxProxyMode: "tun"}
	cfg.defaults()
	if _, err := app.insertSetupSnapshot(cfg, true); err != nil {
		t.Fatalf("insertSetupSnapshot: %v", err)
	}
	var patchedMode string
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/configs":
			if r.Method == http.MethodPatch {
				b, _ := io.ReadAll(r.Body)
				patchedMode = string(b)
				w.WriteHeader(http.StatusNoContent)
				return
			}
		case "/traffic":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{\"up\":1234,\"down\":5678}\n"))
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
	sbDoc := `{"experimental":{"clash_api":{"external_controller":"` + mockHost + `","secret":"sb-mode-secret"}}}`
	if err := os.WriteFile(sbCfgPath, []byte(sbDoc), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := app.setProxyRuntimeMode("singbox", "direct"); err != nil {
		t.Fatalf("setProxyRuntimeMode(singbox, direct) failed: %v", err)
	}
	if !strings.Contains(patchedMode, `"mode":"direct"`) {
		t.Fatalf("expected PATCH /configs mode=direct on Sing-Box, got %q", patchedMode)
	}
	if err := app.setProxyRuntimeMode("singbox", "rule"); err != nil {
		t.Fatalf("setProxyRuntimeMode(singbox, rule) failed: %v", err)
	}
	if !strings.Contains(patchedMode, `"mode":"rule"`) {
		t.Fatalf("expected PATCH /configs mode=rule on Sing-Box, got %q", patchedMode)
	}

	trafficPayload, ok := app.fetchActiveProxyTrafficPayloadResult()
	if !ok || numericMapValue(trafficPayload, "up") != 1234 || numericMapValue(trafficPayload, "down") != 5678 {
		t.Fatalf("fetchActiveProxyTrafficPayloadResult under singbox = (%v, %t), want up=1234 down=5678", trafficPayload, ok)
	}
	app.storeMihomoTraffic(trafficPayload)
	recNet := requestJSON(t, app, http.MethodGet, "/api/v1/network/runtime", adminToken, nil)
	if recNet.Code != http.StatusOK || !strings.Contains(recNet.Body.String(), `"down_bps":5678`) || !strings.Contains(recNet.Body.String(), `"up_bps":1234`) {
		t.Fatalf("GET /api/v1/network/runtime under singbox missing live traffic: code=%d body=%s", recNet.Code, recNet.Body.String())
	}

	// 3. extractZipPreserve & extractTarGzPreserve skip symlinks and strip setuid/setgid bits.
	zipFile := filepath.Join(t.TempDir(), "comp.zip")
	zf, err := os.Create(zipFile)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	symZ := &zip.FileHeader{Name: "bad-link"}
	symZ.SetMode(os.ModeSymlink | 0o777)
	w1, _ := zw.CreateHeader(symZ)
	_, _ = w1.Write([]byte("/etc/shadow"))
	binZ := &zip.FileHeader{Name: "bin/tool"}
	binZ.SetMode(os.ModeSetuid | 0o755)
	w2, _ := zw.CreateHeader(binZ)
	_, _ = w2.Write([]byte("tool-bytes"))
	_ = zw.Close()
	_ = zf.Close()

	zipDest := t.TempDir()
	if err := extractZipPreserve(zipFile, zipDest); err != nil {
		t.Fatalf("extractZipPreserve failed: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(zipDest, "bad-link")); !os.IsNotExist(err) {
		t.Fatalf("extractZipPreserve must skip symlinks, got err=%v", err)
	}
	zInfo, err := os.Stat(filepath.Join(zipDest, "bin", "tool"))
	if err != nil {
		t.Fatalf("extractZipPreserve missing regular file: %v", err)
	}
	if zInfo.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 {
		t.Fatalf("extractZipPreserve kept setuid/setgid bits: %v", zInfo.Mode())
	}

	tarFile := filepath.Join(t.TempDir(), "comp.tar.gz")
	tf, err := os.Create(tarFile)
	if err != nil {
		t.Fatal(err)
	}
	gw := gzip.NewWriter(tf)
	tw := tar.NewWriter(gw)
	_ = tw.WriteHeader(&tar.Header{Name: "bad-tar-link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"})
	payload := []byte("tar-tool-bytes")
	_ = tw.WriteHeader(&tar.Header{Name: "sing-box", Typeflag: tar.TypeReg, Mode: 0o4755, Size: int64(len(payload))})
	_, _ = tw.Write(payload)
	_ = tw.Close()
	_ = gw.Close()
	_ = tf.Close()

	tarDest := t.TempDir()
	if err := extractTarGzPreserve(tarFile, tarDest); err != nil {
		t.Fatalf("extractTarGzPreserve failed: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(tarDest, "bad-tar-link")); !os.IsNotExist(err) {
		t.Fatalf("extractTarGzPreserve must skip symlinks, got err=%v", err)
	}
	tInfo, err := os.Stat(filepath.Join(tarDest, "sing-box"))
	if err != nil {
		t.Fatalf("extractTarGzPreserve missing regular file: %v", err)
	}
	if tInfo.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 {
		t.Fatalf("extractTarGzPreserve kept setuid/setgid bits: %v", tInfo.Mode())
	}
}

func TestWatchdogAndEngineSwitchSyncV0235(t *testing.T) {
	app := newTestApp(t)
	adminToken := tokenForRole(t, app, "admin")

	// 1. Watchdog constants: 8-10s stabilization window and >=3 consecutive failures required.
	if proxyCoreStartupWatchWindow < 8*time.Second || proxyCoreStartupWatchWindow > 10*time.Second {
		t.Fatalf("proxyCoreStartupWatchWindow = %v, want within 8s..10s", proxyCoreStartupWatchWindow)
	}
	if proxyCoreStartupMaxFailures < 3 {
		t.Fatalf("proxyCoreStartupMaxFailures = %d, want >= 3", proxyCoreStartupMaxFailures)
	}

	// Watchdog must not roll back when the watched PID is alive (even if PID file is absent).
	cfg := SetupConfig{Username: "root", ProxyCore: "singbox", LinuxProxyMode: "tun"}
	cfg.defaults()
	if _, err := app.insertSetupSnapshot(cfg, true); err != nil {
		t.Fatalf("insertSetupSnapshot: %v", err)
	}
	app.Services.setDesired("singbox", true)
	app.Services.mu.Lock()
	app.Services.stabilizing["singbox"] = os.Getpid()
	app.Services.mu.Unlock()
	app.Services.watchProxyCoreStartupWithConfig("singbox", "mihomo", os.Getpid(), 90*time.Millisecond, 25*time.Millisecond, 3)
	if got := app.activeProxyCore(); got != "singbox" {
		t.Fatalf("watchdog rolled back healthy process: activeProxyCore = %q, want singbox", got)
	}

	// Watchdog requires maxFailures consecutive failures before attempting rollback:
	// with maxFailures=3, interval=30ms, and window=75ms (only 2 ticks at 30ms and 60ms),
	// rollback must NOT trigger.
	app.Services.mu.Lock()
	app.Services.stabilizing["singbox"] = 99999999
	app.Services.mu.Unlock()
	app.Services.watchProxyCoreStartupWithConfig("singbox", "mihomo", 99999999, 75*time.Millisecond, 30*time.Millisecond, 3)
	if app.setting(serviceDesiredKey("singbox"), "") != "true" || app.activeProxyCore() != "singbox" {
		t.Fatalf("watchdog rolled back before reaching consecutive failure threshold")
	}

	// Once consecutive failures reach maxFailures (3 ticks within 140ms at 30ms interval), rollback MUST trigger.
	app.Services.mu.Lock()
	app.Services.stabilizing["singbox"] = 99999999
	app.Services.mu.Unlock()
	app.Services.watchProxyCoreStartupWithConfig("singbox", "mihomo", 99999999, 140*time.Millisecond, 30*time.Millisecond, 3)
	if app.setting(serviceDesiredKey("singbox"), "") != "false" {
		t.Fatalf("expected watchdog to trigger rollback after 3 consecutive failures, desired=%q", app.setting(serviceDesiredKey("singbox"), ""))
	}

	// 2. Switching Mihomo -> Sing-Box refreshes cached nodes & imports new subscriptions even when Sing-Box store is non-empty.
	if err := app.writeSingBoxNodeStore(SingBoxNodeStore{
		Subscriptions: []SingBoxSubscription{
			{
				ID:        "airport_a",
				Name:      "AirportA",
				URL:       "https://sub.example.invalid/a",
				NodeCount: 1,
				Nodes: []map[string]any{
					{"type": "trojan", "tag": "Old-Node", "server": "old.example.invalid", "server_port": 443, "password": "pw"},
				},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := app.writeSingBoxRuleStore(SingBoxRuleStore{
		Rules: []SingBoxRuleItem{
			{ID: "keep-user-rule", Enabled: true, Type: "domain", Value: "keep.example.invalid", Outbound: "direct"},
		},
		Final: "Proxies",
	}); err != nil {
		t.Fatal(err)
	}

	provCachePath := filepath.Join(app.DataDir, "configs", "mihomo", "proxy_providers", "airport_a.yaml")
	if err := os.MkdirAll(filepath.Dir(provCachePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(provCachePath, []byte("proxies:\n  - {name: Fresh-HK-01, type: trojan, server: hk.example.invalid, port: 443, password: pw}\n  - {name: Fresh-JP-01, type: trojan, server: jp.example.invalid, port: 443, password: pw}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mihomoYAML := `proxy-providers:
  AirportA:
    type: http
    url: https://sub.example.invalid/a
    path: ./proxy_providers/airport_a.yaml
rules:
  - DOMAIN-SUFFIX,claude.ai,Proxies
  - MATCH,Proxies
`
	mihomoPath := filepath.Join(app.DataDir, mihomoActiveConfigRelPath)
	if err := os.WriteFile(mihomoPath, []byte(mihomoYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	app.syncProxyCoreOnSwitch(context.Background(), "mihomo", "singbox", nil)
	sbNodes := app.readSingBoxNodeStore()
	if len(sbNodes.Subscriptions) != 1 || sbNodes.Subscriptions[0].NodeCount != 2 {
		t.Fatalf("expected Mihomo -> Sing-Box switch sync to refresh cached nodes to 2, got %+v", sbNodes.Subscriptions)
	}
	sbRules := app.readSingBoxRuleStore()
	if len(sbRules.Rules) < 2 || sbRules.Rules[0].Value != "keep.example.invalid" {
		t.Fatalf("expected user Sing-Box rule preserved and Mihomo rule merged, got %+v", sbRules.Rules)
	}

	// 3. Switching Sing-Box -> Mihomo via structured settings syncs Sing-Box subscriptions & manual links into Mihomo setup & config.
	if err := app.writeSingBoxNodeStore(SingBoxNodeStore{
		Subscriptions: []SingBoxSubscription{
			{ID: "sb_sub_1", Name: "SBSub", URL: "https://sub.example.invalid/from-singbox"},
		},
		ManualLinks: []string{
			"trojan://secret@sb-manual.example.invalid:443#SB-Manual-1",
		},
	}); err != nil {
		t.Fatal(err)
	}
	rec := requestJSON(t, app, http.MethodPut, "/api/v1/settings/structured", adminToken, map[string]any{
		"setup": map[string]any{
			"proxy_core": "mihomo",
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/v1/settings/structured (singbox -> mihomo) failed: %d %s", rec.Code, rec.Body.String())
	}
	latestCfg, ok := app.latestSetupConfig()
	if !ok {
		t.Fatal("expected latestSetupConfig after switching to mihomo")
	}
	if !strings.Contains(latestCfg.SubscriptionURLs, "https://sub.example.invalid/from-singbox") {
		t.Fatalf("expected Sing-Box subscription synced into SetupConfig.SubscriptionURLs, got %q", latestCfg.SubscriptionURLs)
	}
	if !strings.Contains(latestCfg.MihomoProxies, "trojan://secret@sb-manual.example.invalid:443#SB-Manual-1") {
		t.Fatalf("expected Sing-Box manual link synced into SetupConfig.MihomoProxies, got %q", latestCfg.MihomoProxies)
	}
	updatedMihomoRaw, err := os.ReadFile(mihomoPath)
	if err != nil {
		t.Fatalf("read mihomo config after switch: %v", err)
	}
	if !strings.Contains(string(updatedMihomoRaw), "https://sub.example.invalid/from-singbox") {
		t.Fatalf("expected synced subscription in regenerated Mihomo config.yaml, got:\n%s", string(updatedMihomoRaw))
	}
}
