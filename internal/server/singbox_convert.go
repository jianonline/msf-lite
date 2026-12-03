package server

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// SingBoxRuleItem represents a managed routing rule editable in the UI and
// convertible between Mihomo and Sing-Box formats.
type SingBoxRuleItem struct {
	ID       string `json:"id"`
	Enabled  bool   `json:"enabled"`
	Type     string `json:"type"` // domain, domain_suffix, domain_keyword, domain_regex, ip_cidr, source_ip_cidr, port, source_port, network, process_name, process_path, rule_set
	Value    string `json:"value"`
	Outbound string `json:"outbound"` // Proxies, Direct, block, Final, etc.
	Comment  string `json:"comment,omitempty"`
}

// SingBoxRuleSetItem represents a Sing-Box 1.11+ route.rule_set entry.
type SingBoxRuleSetItem struct {
	Tag            string `json:"tag"`
	Type           string `json:"type"`   // remote | local
	Format         string `json:"format"` // binary (.srs) | source (.json)
	URL            string `json:"url,omitempty"`
	Path           string `json:"path,omitempty"`
	DownloadDetour string `json:"download_detour,omitempty"`
	UpdateInterval string `json:"update_interval,omitempty"`
	SourceProvider string `json:"source_provider,omitempty"`
}

// SingBoxProxyGroup represents a managed selector/urltest outbound group
// imported from Mihomo proxy-groups or defined for Sing-Box routing.
type SingBoxProxyGroup struct {
	Tag             string   `json:"tag"`
	Type            string   `json:"type"` // selector | urltest
	Outbounds       []string `json:"outbounds,omitempty"`
	Filter          string   `json:"filter,omitempty"`
	ExcludeFilter   string   `json:"exclude_filter,omitempty"`
	IncludeAllNodes bool     `json:"include_all_nodes,omitempty"`
	Default         string   `json:"default,omitempty"`
	URL             string   `json:"url,omitempty"`
	Interval        string   `json:"interval,omitempty"`
	Tolerance       int      `json:"tolerance,omitempty"`
}

// mihomoProxyToSingBoxOutbound converts a Clash/Mihomo proxy map into a
// Sing-Box outbound object. Returns (nil, false) for unsupported types.
func mihomoProxyToSingBoxOutbound(proxy map[string]any) (map[string]any, bool) {
	if len(proxy) == 0 {
		return nil, false
	}
	typ := strings.ToLower(strings.TrimSpace(fmtAny(proxy["type"])))
	name := strings.TrimSpace(fmtAny(proxy["name"]))
	server := strings.TrimSpace(fmtAny(proxy["server"]))
	port := parseProxyPort(fmtAny(proxy["port"]), 0)
	if name == "" || server == "" || port <= 0 {
		return nil, false
	}

	buildTLS := func(defaultEnabled bool) map[string]any {
		tlsEnabled := defaultEnabled
		if raw, ok := proxy["tls"]; ok {
			tlsEnabled = isTruthy(fmtAny(raw))
		}
		if ro, ok := proxy["reality-opts"].(map[string]any); ok && strings.TrimSpace(fmtAny(ro["public-key"])) != "" {
			tlsEnabled = true
		}
		if !tlsEnabled {
			return nil
		}
		tlsCfg := map[string]any{"enabled": true}
		if sni := firstNonEmpty(fmtAny(proxy["servername"]), fmtAny(proxy["sni"])); sni != "" {
			tlsCfg["server_name"] = sni
		}
		if isTruthy(fmtAny(proxy["skip-cert-verify"])) {
			tlsCfg["insecure"] = true
		}
		if alpn := stringSliceAny(proxy["alpn"]); len(alpn) > 0 {
			tlsCfg["alpn"] = alpn
		}
		fp := strings.TrimSpace(fmtAny(proxy["client-fingerprint"]))
		if fp == "" {
			if cand := strings.ToLower(strings.TrimSpace(fmtAny(proxy["fingerprint"]))); isKnownUTLSFingerprint(cand) {
				fp = cand
			}
		}
		if fp != "" {
			tlsCfg["utls"] = map[string]any{"enabled": true, "fingerprint": fp}
		}
		if ro, ok := proxy["reality-opts"].(map[string]any); ok && len(ro) > 0 {
			pub := strings.TrimSpace(fmtAny(ro["public-key"]))
			if pub != "" {
				reality := map[string]any{"enabled": true, "public_key": pub}
				if sid := strings.TrimSpace(fmtAny(ro["short-id"])); sid != "" {
					reality["short_id"] = sid
				}
				tlsCfg["reality"] = reality
				if _, hasUTLS := tlsCfg["utls"]; !hasUTLS {
					tlsCfg["utls"] = map[string]any{"enabled": true, "fingerprint": "chrome"}
				}
			}
		}
		return tlsCfg
	}

	buildTransport := func() map[string]any {
		netType := strings.ToLower(strings.TrimSpace(fmtAny(proxy["network"])))
		switch netType {
		case "ws":
			t := map[string]any{"type": "ws"}
			if ws, ok := proxy["ws-opts"].(map[string]any); ok {
				if p := strings.TrimSpace(fmtAny(ws["path"])); p != "" {
					t["path"] = p
				}
				if hdrs, ok := ws["headers"].(map[string]any); ok && len(hdrs) > 0 {
					t["headers"] = hdrs
				}
			}
			return t
		case "grpc":
			t := map[string]any{"type": "grpc"}
			if g, ok := proxy["grpc-opts"].(map[string]any); ok {
				if sn := strings.TrimSpace(fmtAny(g["grpc-service-name"])); sn != "" {
					t["service_name"] = sn
				}
			}
			return t
		case "h2", "http":
			t := map[string]any{"type": "http"}
			if h, ok := proxy["h2-opts"].(map[string]any); ok {
				if p := strings.TrimSpace(fmtAny(h["path"])); p != "" {
					t["path"] = p
				}
				if hosts := stringSliceAny(h["host"]); len(hosts) > 0 {
					t["host"] = hosts
				}
			} else if h, ok := proxy["http-opts"].(map[string]any); ok {
				if paths := stringSliceAny(h["path"]); len(paths) > 0 {
					t["path"] = paths[0]
				}
				if hdrs, ok := h["headers"].(map[string]any); ok {
					if hosts := stringSliceAny(hdrs["Host"]); len(hosts) > 0 {
						t["host"] = hosts
					}
				}
			}
			return t
		case "httpupgrade":
			t := map[string]any{"type": "httpupgrade"}
			if ws, ok := proxy["ws-opts"].(map[string]any); ok {
				if p := strings.TrimSpace(fmtAny(ws["path"])); p != "" {
					t["path"] = p
				}
				if hdrs, ok := ws["headers"].(map[string]any); ok && len(hdrs) > 0 {
					if host := strings.TrimSpace(fmtAny(hdrs["Host"])); host != "" {
						t["host"] = host
					}
				}
			}
			return t
		default:
			return nil
		}
	}

	switch typ {
	case "ss", "shadowsocks":
		method := firstNonEmpty(fmtAny(proxy["cipher"]), fmtAny(proxy["method"]))
		password := fmtAny(proxy["password"])
		if method == "" || password == "" {
			return nil, false
		}
		out := map[string]any{
			"type":        "shadowsocks",
			"tag":         name,
			"server":      server,
			"server_port": port,
			"method":      method,
			"password":    password,
		}
		if plugin := strings.ToLower(strings.TrimSpace(fmtAny(proxy["plugin"]))); plugin != "" {
			mappedPlugin, mappedOpts, supported := mapShadowsocksPluginForSingBox(plugin, proxy["plugin-opts"])
			if !supported {
				return nil, false
			}
			out["plugin"] = mappedPlugin
			if mappedOpts != "" {
				out["plugin_opts"] = mappedOpts
			}
		}
		return out, true

	case "vmess":
		uuid := strings.TrimSpace(fmtAny(proxy["uuid"]))
		if uuid == "" {
			return nil, false
		}
		out := map[string]any{
			"type":        "vmess",
			"tag":         name,
			"server":      server,
			"server_port": port,
			"uuid":        uuid,
			"security":    firstNonEmpty(fmtAny(proxy["cipher"]), "auto"),
			"alter_id":    parseProxyPort(fmtAny(proxy["alterId"]), 0),
		}
		if tlsCfg := buildTLS(false); tlsCfg != nil {
			out["tls"] = tlsCfg
		}
		if tr := buildTransport(); tr != nil {
			out["transport"] = tr
		}
		return out, true

	case "vless":
		uuid := strings.TrimSpace(fmtAny(proxy["uuid"]))
		if uuid == "" {
			return nil, false
		}
		out := map[string]any{
			"type":        "vless",
			"tag":         name,
			"server":      server,
			"server_port": port,
			"uuid":        uuid,
		}
		if flow := strings.TrimSpace(fmtAny(proxy["flow"])); flow != "" {
			out["flow"] = flow
		}
		if tlsCfg := buildTLS(false); tlsCfg != nil {
			out["tls"] = tlsCfg
		}
		if tr := buildTransport(); tr != nil {
			out["transport"] = tr
		}
		return out, true

	case "trojan":
		password := fmtAny(proxy["password"])
		if password == "" {
			return nil, false
		}
		out := map[string]any{
			"type":        "trojan",
			"tag":         name,
			"server":      server,
			"server_port": port,
			"password":    password,
		}
		if tlsCfg := buildTLS(true); tlsCfg != nil {
			out["tls"] = tlsCfg
		}
		if tr := buildTransport(); tr != nil {
			out["transport"] = tr
		}
		return out, true

	case "hysteria2", "hy2":
		password := firstNonEmpty(fmtAny(proxy["password"]), fmtAny(proxy["auth"]))
		if password == "" {
			return nil, false
		}
		out := map[string]any{
			"type":        "hysteria2",
			"tag":         name,
			"server":      server,
			"server_port": port,
			"password":    password,
		}
		if obfs := strings.TrimSpace(fmtAny(proxy["obfs"])); obfs != "" {
			obfsMap := map[string]any{"type": obfs}
			if pw := strings.TrimSpace(fmtAny(proxy["obfs-password"])); pw != "" {
				obfsMap["password"] = pw
			}
			out["obfs"] = obfsMap
		}
		if tlsCfg := buildTLS(true); tlsCfg != nil {
			out["tls"] = tlsCfg
		}
		return out, true

	case "tuic":
		uuid := strings.TrimSpace(fmtAny(proxy["uuid"]))
		if uuid == "" {
			return nil, false
		}
		out := map[string]any{
			"type":               "tuic",
			"tag":                name,
			"server":             server,
			"server_port":        port,
			"uuid":               uuid,
			"password":           fmtAny(proxy["password"]),
			"congestion_control": firstNonEmpty(fmtAny(proxy["congestion-controller"]), "bbr"),
		}
		if tlsCfg := buildTLS(true); tlsCfg != nil {
			out["tls"] = tlsCfg
		}
		return out, true

	case "anytls":
		password := strings.TrimSpace(fmtAny(proxy["password"]))
		if password == "" {
			return nil, false
		}
		out := map[string]any{
			"type":        "anytls",
			"tag":         name,
			"server":      server,
			"server_port": port,
			"password":    password,
		}
		if v := strings.TrimSpace(fmtAny(proxy["idle-session-check-interval"])); v != "" {
			if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
				out["idle_session_check_interval"] = fmt.Sprintf("%ds", secs)
			} else {
				out["idle_session_check_interval"] = v
			}
		}
		if v := strings.TrimSpace(fmtAny(proxy["idle-session-timeout"])); v != "" {
			if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
				out["idle_session_timeout"] = fmt.Sprintf("%ds", secs)
			} else {
				out["idle_session_timeout"] = v
			}
		}
		if v, err := strconv.Atoi(strings.TrimSpace(fmtAny(proxy["min-idle-session"]))); err == nil && v > 0 {
			out["min_idle_session"] = v
		}
		tlsCfg := buildTLS(true)
		if tlsCfg == nil {
			tlsCfg = map[string]any{"enabled": true}
		}
		if strings.TrimSpace(fmtAny(tlsCfg["server_name"])) == "" {
			tlsCfg["server_name"] = server
		}
		out["tls"] = tlsCfg
		return out, true

	case "socks5", "socks":
		out := map[string]any{
			"type":        "socks",
			"tag":         name,
			"server":      server,
			"server_port": port,
		}
		if u := strings.TrimSpace(fmtAny(proxy["username"])); u != "" {
			out["username"] = u
		}
		if p := fmtAny(proxy["password"]); p != "" {
			out["password"] = p
		}
		return out, true

	case "http":
		out := map[string]any{
			"type":        "http",
			"tag":         name,
			"server":      server,
			"server_port": port,
		}
		if u := strings.TrimSpace(fmtAny(proxy["username"])); u != "" {
			out["username"] = u
		}
		if p := fmtAny(proxy["password"]); p != "" {
			out["password"] = p
		}
		if tlsCfg := buildTLS(false); tlsCfg != nil {
			out["tls"] = tlsCfg
		}
		return out, true

	default:
		return nil, false
	}
}

// mapShadowsocksPluginForSingBox maps Mihomo Shadowsocks plugin + plugin-opts
// to Sing-Box's supported plugin names (obfs-local, v2ray-plugin) and semicolon
// delimited plugin_opts string. Returns supported=false for plugins Sing-Box
// does not support, avoiding startup FATAL errors.
func mapShadowsocksPluginForSingBox(plugin string, rawOpts any) (string, string, bool) {
	plugin = strings.ToLower(strings.TrimSpace(plugin))
	switch plugin {
	case "obfs", "simple-obfs", "obfs-local":
		var parts []string
		if m, ok := rawOpts.(map[string]any); ok {
			if mode := strings.TrimSpace(fmtAny(m["mode"])); mode != "" {
				parts = append(parts, "obfs="+mode)
			}
			if host := strings.TrimSpace(fmtAny(m["host"])); host != "" {
				parts = append(parts, "obfs-host="+host)
			}
		} else if s := strings.TrimSpace(fmtAny(rawOpts)); s != "" {
			parts = append(parts, s)
		}
		return "obfs-local", strings.Join(parts, ";"), true
	case "v2ray-plugin":
		var parts []string
		if m, ok := rawOpts.(map[string]any); ok {
			if mode := strings.TrimSpace(fmtAny(m["mode"])); mode != "" {
				parts = append(parts, "mode="+mode)
			}
			if isTruthy(fmtAny(m["tls"])) {
				parts = append(parts, "tls")
			}
			if host := strings.TrimSpace(fmtAny(m["host"])); host != "" {
				parts = append(parts, "host="+host)
			}
			if path := strings.TrimSpace(fmtAny(m["path"])); path != "" {
				parts = append(parts, "path="+path)
			}
			if v, ok := m["mux"]; ok && !isTruthy(fmtAny(v)) {
				parts = append(parts, "mux=0")
			}
		} else if s := strings.TrimSpace(fmtAny(rawOpts)); s != "" {
			parts = append(parts, s)
		}
		return "v2ray-plugin", strings.Join(parts, ";"), true
	default:
		return "", "", false
	}
}

func isKnownUTLSFingerprint(fp string) bool {
	switch strings.ToLower(strings.TrimSpace(fp)) {
	case "chrome", "firefox", "edge", "safari", "360", "qq", "ios", "android", "random", "randomized":
		return true
	default:
		return false
	}
}

func stringSliceAny(v any) []string {
	if v == nil {
		return nil
	}
	switch arr := v.(type) {
	case []string:
		out := make([]string, 0, len(arr))
		for _, s := range arr {
			s = strings.TrimSpace(s)
			if s != "" && s != "<nil>" {
				out = append(out, s)
			}
		}
		return uniqueStrings(out)
	case []any:
		out := make([]string, 0, len(arr))
		for _, item := range arr {
			if s := strings.TrimSpace(fmtAny(item)); s != "" && s != "<nil>" {
				out = append(out, s)
			}
		}
		return uniqueStrings(out)
	default:
		if s := strings.TrimSpace(fmtAny(v)); s != "" && s != "<nil>" {
			return []string{s}
		}
		return nil
	}
}

// parseSingBoxSubscriptionContent parses raw subscription content (Sing-Box JSON,
// Clash/Mihomo YAML, or Base64/plain share links) into Sing-Box outbounds.
func parseSingBoxSubscriptionContent(raw string) []map[string]any {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	// 1. Sing-Box JSON
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		var doc map[string]any
		if err := json.Unmarshal([]byte(trimmed), &doc); err == nil {
			if list, ok := doc["outbounds"].([]any); ok {
				return filterUsableSingBoxNodeOutbounds(list)
			}
		}
		var arr []any
		if err := json.Unmarshal([]byte(trimmed), &arr); err == nil {
			return filterUsableSingBoxNodeOutbounds(arr)
		}
	}
	// 2. Clash / Mihomo YAML (proxies: [...] or bare YAML sequence of proxy maps)
	var yamlDoc map[string]any
	if err := yaml.Unmarshal([]byte(trimmed), &yamlDoc); err == nil {
		if list, ok := yamlDoc["proxies"].([]any); ok && len(list) > 0 {
			out := make([]map[string]any, 0, len(list))
			for _, item := range list {
				if m, ok := item.(map[string]any); ok {
					if ob, ok := mihomoProxyToSingBoxOutbound(m); ok {
						out = append(out, ob)
					}
				}
			}
			if len(out) > 0 {
				return out
			}
		}
	}
	var yamlList []any
	if err := yaml.Unmarshal([]byte(trimmed), &yamlList); err == nil && len(yamlList) > 0 {
		out := make([]map[string]any, 0, len(yamlList))
		for _, item := range yamlList {
			if m, ok := item.(map[string]any); ok {
				if ob, ok := mihomoProxyToSingBoxOutbound(m); ok {
					out = append(out, ob)
				}
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	// 3. Plain or Base64 share links
	text := trimmed
	if !strings.Contains(text, "://") {
		if decoded, ok := decodeBase64Subscription(text); ok {
			text = decoded
		}
	}
	proxies := parseMihomoManualProxyLinks(text)
	out := make([]map[string]any, 0, len(proxies))
	for _, p := range proxies {
		if ob, ok := mihomoProxyToSingBoxOutbound(p); ok {
			out = append(out, ob)
		}
	}
	return out
}

func decodeBase64Subscription(raw string) (string, bool) {
	cleaned := strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(raw), "\r", ""), "\n", "")
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(cleaned); err == nil && strings.Contains(string(b), "://") {
			return string(b), true
		}
	}
	return "", false
}

func filterUsableSingBoxNodeOutbounds(raw []any) []map[string]any {
	skipTypes := map[string]bool{
		"direct": true, "block": true, "dns": true, "selector": true, "urltest": true,
	}
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		typ := strings.ToLower(strings.TrimSpace(fmtAny(m["type"])))
		tag := strings.TrimSpace(fmtAny(m["tag"]))
		if typ == "" || tag == "" || skipTypes[typ] {
			continue
		}
		out = append(out, m)
	}
	return out
}

// convertMihomoProxyGroupsToSingBox translates Mihomo proxy-groups into
// SingBoxProxyGroup entries so per-app and regional routing groups (Google, AI,
// Netflix, BiliBili, 香港节点, etc.) survive switching to Sing-Box.
func convertMihomoProxyGroupsToSingBox(rawGroups []any) []SingBoxProxyGroup {
	out := make([]SingBoxProxyGroup, 0, len(rawGroups))
	seen := map[string]bool{}
	for _, item := range rawGroups {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		tag := strings.TrimSpace(fmtAny(m["name"]))
		if tag == "" || seen[tag] {
			continue
		}
		seen[tag] = true
		rawType := strings.ToLower(strings.TrimSpace(fmtAny(m["type"])))
		sbType := "selector"
		if rawType == "url-test" || rawType == "urltest" || rawType == "fallback" || rawType == "load-balance" {
			sbType = "urltest"
		}
		rawProxies := stringSliceAny(m["proxies"])
		members := make([]string, 0, len(rawProxies))
		for _, p := range rawProxies {
			switch strings.ToUpper(strings.TrimSpace(p)) {
			case "DIRECT":
				members = append(members, "direct")
			case "REJECT", "REJECT-DROP", "BLOCK":
				continue
			default:
				members = append(members, strings.TrimSpace(p))
			}
		}
		filter := strings.TrimSpace(fmtAny(m["filter"]))
		excludeFilter := strings.TrimSpace(fmtAny(m["exclude-filter"]))
		includeAll := isTruthy(fmtAny(m["include-all"])) || isTruthy(fmtAny(m["include-all-proxies"])) || isTruthy(fmtAny(m["include-all-providers"])) || len(stringSliceAny(m["use"])) > 0 || (sbType == "urltest" && len(members) == 0)
		interval := strings.TrimSpace(fmtAny(m["interval"]))
		if interval != "" {
			if secs, err := strconv.Atoi(interval); err == nil && secs > 0 {
				interval = fmt.Sprintf("%ds", secs)
			}
		}
		tol, _ := strconv.Atoi(strings.TrimSpace(fmtAny(m["tolerance"])))
		g := SingBoxProxyGroup{
			Tag:             tag,
			Type:            sbType,
			Outbounds:       uniqueStrings(members),
			Filter:          filter,
			ExcludeFilter:   excludeFilter,
			IncludeAllNodes: includeAll,
			URL:             strings.TrimSpace(fmtAny(m["url"])),
			Interval:        interval,
			Tolerance:       tol,
		}
		if len(g.Outbounds) > 0 && sbType == "selector" {
			g.Default = g.Outbounds[0]
		}
		out = append(out, g)
	}
	return out
}

// mapMihomoTargetToSingBoxOutbound normalizes a Mihomo rule target to a
// Sing-Box outbound tag, preserving any known proxy-group name verbatim.
func mapMihomoTargetToSingBoxOutbound(target string, knownGroups map[string]bool) string {
	t := strings.TrimSpace(target)
	if t == "" {
		return "Proxies"
	}
	if knownGroups != nil && knownGroups[t] {
		return t
	}
	switch strings.ToUpper(t) {
	case "DIRECT":
		return "direct"
	case "REJECT", "REJECT-DROP", "BLOCK":
		return "block"
	case "PROXY", "PROXIES":
		return "Proxies"
	case "FINAL":
		return "Final"
	default:
		return "Proxies"
	}
}

func mapSingBoxOutboundToMihomoTarget(outbound string) string {
	t := strings.TrimSpace(outbound)
	switch strings.ToLower(t) {
	case "direct":
		return "DIRECT"
	case "block", "reject":
		return "REJECT"
	case "":
		return "Proxies"
	default:
		return t
	}
}

// stripGitHubAcceleratorPrefix removes any existing proxy/mirror prefix before
// github.com or raw.githubusercontent.com so accelerator prefixes never stack.
func stripGitHubAcceleratorPrefix(rawURL string) string {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return u
	}
	lower := strings.ToLower(u)
	for _, anchor := range []string{"https://raw.githubusercontent.com/", "https://github.com/"} {
		if idx := strings.Index(lower, anchor); idx > 0 {
			return u[idx:]
		}
	}
	for _, host := range []string{"/raw.githubusercontent.com/", "/github.com/"} {
		if idx := strings.Index(lower, host); idx > 0 && !strings.HasPrefix(lower, "https://raw.githubusercontent.com/") && !strings.HasPrefix(lower, "https://github.com/") {
			return "https://" + u[idx+1:]
		}
	}
	return u
}

// normalizeMetaCubeXSRSBranch fixes dirty MetaCubeX/meta-rules-dat .srs URLs
// pointing at the meta branch (.mrs only) so they always target the sing branch.
func normalizeMetaCubeXSRSBranch(rawURL string) string {
	u := strings.TrimSpace(rawURL)
	lower := strings.ToLower(u)
	if !strings.Contains(lower, "metacubex/meta-rules-dat") || !strings.HasSuffix(lower, ".srs") {
		return u
	}
	replacements := [][2]string{
		{"@refs/heads/meta/", "@refs/heads/sing/"},
		{"@meta/", "@sing/"},
		{"/refs/heads/meta/", "/refs/heads/sing/"},
		{"/meta/", "/sing/"},
	}
	for _, pair := range replacements {
		if strings.Contains(u, pair[0]) {
			return strings.Replace(u, pair[0], pair[1], 1)
		}
	}
	return u
}

// applyGitHubAcceleratorURL strips any pre-existing proxy prefix and prepends
// the operator's configured manual GitHub accelerator prefix (if any).
func (a *App) applyGitHubAcceleratorURL(rawURL string) string {
	u := stripGitHubAcceleratorPrefix(rawURL)
	if u == "" || a == nil {
		return u
	}
	prefix := a.manualAcceleratorPrefix()
	if prefix == "" {
		return u
	}
	if strings.HasPrefix(u, prefix+"/") {
		return u
	}
	lower := strings.ToLower(u)
	if strings.HasPrefix(lower, "https://raw.githubusercontent.com/") || strings.HasPrefix(lower, "https://github.com/") {
		return prefix + "/" + u
	}
	return u
}

// convertMihomoRuleProviderToSingBox converts a single Mihomo rule-provider entry
// (remote .mrs/.yaml or local file) into a Sing-Box rule_set entry. For local
// YAML/text rule files it writes a Sing-Box headless source JSON under
// configs/singbox/rule_sets/<tag>.json using an absolute path.
func (a *App) convertMihomoRuleProviderToSingBox(tag string, provider map[string]any) (SingBoxRuleSetItem, bool, string) {
	origTag := tag
	tag = sanitizeRuleSetTag(tag)
	if tag == "" {
		return SingBoxRuleSetItem{}, false, fmt.Sprintf("规则集 provider %q 名称无效，已跳过", origTag)
	}
	rawURL := strings.TrimSpace(fmtAny(provider["url"]))
	rawPath := strings.TrimSpace(fmtAny(provider["path"]))
	behavior := strings.ToLower(strings.TrimSpace(fmtAny(provider["behavior"])))

	// 1. Remote .srs directly supported (always normalize MetaCubeX meta->sing branch)
	if strings.HasSuffix(strings.ToLower(rawURL), ".srs") {
		fixedURL := normalizeMetaCubeXSRSBranch(rawURL)
		return SingBoxRuleSetItem{
			Tag:            tag,
			Type:           "remote",
			Format:         "binary",
			URL:            a.applyGitHubAcceleratorURL(fixedURL),
			DownloadDetour: "Proxies",
			UpdateInterval: "24h",
			SourceProvider: tag,
		}, true, ""
	}

	// 2. Map MetaCubeX/meta-rules-dat & known third-party .mrs URLs to sing-box .srs
	if srsURL, ok := mapMihomoMRSURLToSingBoxSRS(rawURL); ok {
		fixedURL := normalizeMetaCubeXSRSBranch(srsURL)
		return SingBoxRuleSetItem{
			Tag:            tag,
			Type:           "remote",
			Format:         "binary",
			URL:            a.applyGitHubAcceleratorURL(fixedURL),
			DownloadDetour: "Proxies",
			UpdateInterval: "24h",
			SourceProvider: tag,
		}, true, ""
	}

	// 3. Try local Mihomo text rule file (.yaml / .txt / .list) and convert to Sing-Box source JSON.
	// Never read binary .mrs (zstd) files as text.
	providerFormat := strings.ToLower(strings.TrimSpace(fmtAny(provider["format"])))
	isBinaryMRS := providerFormat == "mrs" ||
		strings.HasSuffix(strings.ToLower(rawPath), ".mrs") ||
		strings.HasSuffix(strings.ToLower(rawURL), ".mrs")
	if rawPath != "" && !isBinaryMRS {
		candidates := []string{rawPath}
		if !filepath.IsAbs(rawPath) {
			candidates = append(candidates,
				filepath.Join(a.DataDir, "configs", "mihomo", rawPath),
				filepath.Join(a.DataDir, rawPath),
			)
		}
		for _, p := range candidates {
			if body, err := os.ReadFile(p); err == nil && len(body) > 0 {
				if sourceJSON, ok := convertMihomoRuleFileToSingBoxSourceJSON(string(body), behavior); ok {
					dst := filepath.Join(a.DataDir, "configs", "singbox", "rule_sets", tag+".json")
					if absDst, absErr := filepath.Abs(dst); absErr == nil {
						dst = absDst
					}
					if err := os.MkdirAll(filepath.Dir(dst), 0o755); err == nil {
						if err := os.WriteFile(dst, sourceJSON, 0o644); err == nil {
							return SingBoxRuleSetItem{
								Tag:            tag,
								Type:           "local",
								Format:         "source",
								Path:           dst,
								SourceProvider: tag,
							}, true, ""
						}
					}
				}
			}
		}
	}

	reason := fmt.Sprintf("规则集 provider %q 无法转换（url=%q, path=%q）：仅支持 .srs、MetaCubeX .mrs 或可读的本地文本 .yaml/.txt/.list 缓存，已跳过", origTag, rawURL, rawPath)
	return SingBoxRuleSetItem{}, false, reason
}

// mapMihomoMRSURLToSingBoxSRS rewrites MetaCubeX/meta-rules-dat .mrs URLs
// (including jsDelivr @meta/ URLs) and known 666OS/rules .mrs entries to the
// matching official MetaCubeX sing-box .srs URL.
func mapMihomoMRSURLToSingBoxSRS(rawURL string) (string, bool) {
	u := strings.TrimSpace(rawURL)
	lower := strings.ToLower(u)
	if !strings.HasSuffix(lower, ".mrs") {
		return "", false
	}
	if strings.Contains(lower, "metacubex/meta-rules-dat") {
		converted := strings.TrimSuffix(u, ".mrs") + ".srs"
		return normalizeMetaCubeXSRSBranch(converted), true
	}
	if strings.Contains(lower, "666os/rules") {
		base := strings.TrimSuffix(strings.ToLower(filepath.Base(u)), ".mrs")
		isIP := strings.Contains(lower, "/ip/")
		knownMap := map[string]string{
			"netflix":   "netflix",
			"speedtest": "category-speedtest",
			"youtube":   "youtube",
			"google":    "google",
			"openai":    "openai",
			"telegram":  "telegram",
			"apple":     "apple",
			"microsoft": "microsoft",
			"tiktok":    "tiktok",
			"spotify":   "spotify",
			"github":    "github",
			"disney":    "disney",
			"bilibili":  "bilibili",
			"cn":        "cn",
			"private":   "private",
		}
		if mapped, ok := knownMap[base]; ok {
			kind := "geosite"
			if isIP {
				kind = "geoip"
			}
			return fmt.Sprintf("https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/%s/%s.srs", kind, mapped), true
		}
	}
	return "", false
}

func isBinaryRulePayload(content string) bool {
	if len(content) >= 4 && content[0] == 0x28 && content[1] == 0xB5 && content[2] == 0x2F && content[3] == 0xFD {
		return true // zstd magic (.mrs)
	}
	if strings.IndexByte(content, 0) >= 0 {
		return true
	}
	if !utf8.ValidString(content) {
		return true
	}
	return false
}

func normalizeValidCIDR(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	if p, err := netip.ParsePrefix(s); err == nil {
		return p.String(), true
	}
	if addr, err := netip.ParseAddr(s); err == nil {
		bits := 32
		if addr.Is6() {
			bits = 128
		}
		return netip.PrefixFrom(addr, bits).String(), true
	}
	return "", false
}

// convertMihomoRuleFileToSingBoxSourceJSON converts a Clash/Mihomo YAML
// (payload: [...]) or line-based text rule provider into Sing-Box headless
// rule-set source JSON (version 2).
func convertMihomoRuleFileToSingBoxSourceJSON(content, behavior string) ([]byte, bool) {
	if isBinaryRulePayload(content) {
		return nil, false
	}
	var entries []string
	var doc struct {
		Payload []string `yaml:"payload"`
	}
	if err := yaml.Unmarshal([]byte(content), &doc); err == nil && len(doc.Payload) > 0 {
		entries = doc.Payload
	} else {
		for _, line := range strings.Split(content, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "payload:") {
				continue
			}
			line = strings.TrimPrefix(line, "- ")
			line = strings.Trim(line, `"' `)
			if line != "" {
				entries = append(entries, line)
			}
		}
	}
	if len(entries) == 0 {
		return nil, false
	}

	domains := []string{}
	suffixes := []string{}
	keywords := []string{}
	cidrs := []string{}

	for _, entry := range entries {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if strings.Contains(entry, ",") {
			parts := strings.Split(entry, ",")
			if len(parts) >= 2 {
				kind := strings.ToUpper(strings.TrimSpace(parts[0]))
				val := strings.TrimSpace(parts[1])
				switch kind {
				case "DOMAIN":
					if val != "" {
						domains = append(domains, val)
					}
				case "DOMAIN-SUFFIX":
					if v := strings.TrimPrefix(val, "."); v != "" {
						suffixes = append(suffixes, v)
					}
				case "DOMAIN-KEYWORD":
					if val != "" {
						keywords = append(keywords, val)
					}
				case "IP-CIDR", "IP-CIDR6":
					if c, ok := normalizeValidCIDR(val); ok {
						cidrs = append(cidrs, c)
					}
				}
				continue
			}
		}
		switch behavior {
		case "ipcidr":
			if c, ok := normalizeValidCIDR(entry); ok {
				cidrs = append(cidrs, c)
			}
		default:
			if c, ok := normalizeValidCIDR(entry); ok {
				cidrs = append(cidrs, c)
			} else if strings.HasPrefix(entry, "+.") {
				if v := strings.TrimPrefix(entry, "+."); v != "" {
					suffixes = append(suffixes, v)
				}
			} else if strings.HasPrefix(entry, ".") {
				if v := strings.TrimPrefix(entry, "."); v != "" {
					suffixes = append(suffixes, v)
				}
			} else if !strings.ContainsAny(entry, " \t\r\n") {
				domains = append(domains, entry)
			}
		}
	}

	rule := map[string]any{}
	if len(domains) > 0 {
		rule["domain"] = uniqueStrings(domains)
	}
	if len(suffixes) > 0 {
		rule["domain_suffix"] = uniqueStrings(suffixes)
	}
	if len(keywords) > 0 {
		rule["domain_keyword"] = uniqueStrings(keywords)
	}
	if len(cidrs) > 0 {
		rule["ip_cidr"] = uniqueStrings(cidrs)
	}
	if len(rule) == 0 {
		return nil, false
	}
	payload := map[string]any{
		"version": 2,
		"rules":   []map[string]any{rule},
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return nil, false
	}
	return append(raw, '\n'), true
}

func sanitizeRuleSetTag(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else if r == '.' || r == ' ' || r == '/' {
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-_")
}

func (a *App) builtinGeoRuleSet(kind, name string) SingBoxRuleSetItem {
	name = sanitizeRuleSetTag(name)
	tag := kind + "-" + name
	rawURL := fmt.Sprintf("https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/%s/%s.srs", kind, name)
	return SingBoxRuleSetItem{
		Tag:            tag,
		Type:           "remote",
		Format:         "binary",
		URL:            a.applyGitHubAcceleratorURL(rawURL),
		DownloadDetour: "Proxies",
		UpdateInterval: "24h",
		SourceProvider: tag,
	}
}

// convertMihomoRulesToSingBox translates a Mihomo YAML rules list plus optional
// rule-providers map into Sing-Box rules, rule_sets, final outbound, and warnings.
func (a *App) convertMihomoRulesToSingBox(mihomoRules []string, ruleProviders map[string]any, knownGroups map[string]bool) ([]SingBoxRuleItem, []SingBoxRuleSetItem, string, []string) {
	ruleSetsMap := map[string]SingBoxRuleSetItem{}
	providerTagMap := map[string]string{}
	warnings := make([]string, 0)
	for name, raw := range ruleProviders {
		if m, ok := raw.(map[string]any); ok {
			rs, converted, warn := a.convertMihomoRuleProviderToSingBox(name, m)
			if converted {
				ruleSetsMap[rs.Tag] = rs
				providerTagMap[name] = rs.Tag
				providerTagMap[strings.ToLower(name)] = rs.Tag
			} else if warn != "" {
				log.Printf("warning: sing-box rule-provider sync: %s", warn)
				warnings = append(warnings, warn)
			}
		}
	}

	rules := make([]SingBoxRuleItem, 0, len(mihomoRules))
	finalOutbound := "Proxies"
	seq := 1
	addRule := func(typ, val, outbound, comment string) {
		rules = append(rules, SingBoxRuleItem{
			ID:       fmt.Sprintf("rule-%d", seq),
			Enabled:  true,
			Type:     typ,
			Value:    val,
			Outbound: outbound,
			Comment:  comment,
		})
		seq++
	}

	for _, line := range mihomoRules {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, ",")
		kind := strings.ToUpper(strings.TrimSpace(parts[0]))
		if kind == "MATCH" && len(parts) >= 2 {
			finalOutbound = mapMihomoTargetToSingBoxOutbound(parts[1], knownGroups)
			continue
		}
		if len(parts) < 3 {
			warn := fmt.Sprintf("Mihomo 规则格式无法识别（%s），已跳过", line)
			log.Printf("warning: sing-box rule sync: %s", warn)
			warnings = append(warnings, warn)
			continue
		}
		val := strings.TrimSpace(parts[1])
		outbound := mapMihomoTargetToSingBoxOutbound(parts[2], knownGroups)
		switch kind {
		case "DOMAIN":
			addRule("domain", val, outbound, "imported from Mihomo")
		case "DOMAIN-SUFFIX":
			addRule("domain_suffix", strings.TrimPrefix(val, "."), outbound, "imported from Mihomo")
		case "DOMAIN-KEYWORD":
			addRule("domain_keyword", val, outbound, "imported from Mihomo")
		case "DOMAIN-REGEX":
			addRule("domain_regex", val, outbound, "imported from Mihomo")
		case "IP-CIDR", "IP-CIDR6":
			addRule("ip_cidr", val, outbound, "imported from Mihomo")
		case "SRC-IP-CIDR":
			addRule("source_ip_cidr", val, outbound, "imported from Mihomo")
		case "DST-PORT":
			addRule("port", val, outbound, "imported from Mihomo")
		case "SRC-PORT":
			addRule("source_port", val, outbound, "imported from Mihomo")
		case "NETWORK":
			addRule("network", strings.ToLower(val), outbound, "imported from Mihomo")
		case "PROCESS-NAME":
			addRule("process_name", val, outbound, "imported from Mihomo")
		case "PROCESS-PATH":
			addRule("process_path", val, outbound, "imported from Mihomo")
		case "GEOSITE":
			rs := a.builtinGeoRuleSet("geosite", val)
			ruleSetsMap[rs.Tag] = rs
			addRule("rule_set", rs.Tag, outbound, "converted from GEOSITE,"+val)
		case "GEOIP":
			if strings.EqualFold(val, "private") {
				continue
			}
			rs := a.builtinGeoRuleSet("geoip", val)
			ruleSetsMap[rs.Tag] = rs
			addRule("rule_set", rs.Tag, outbound, "converted from GEOIP,"+val)
		case "RULE-SET":
			rsTag, ok := providerTagMap[val]
			if !ok {
				rsTag = providerTagMap[strings.ToLower(val)]
			}
			if rsTag != "" {
				addRule("rule_set", rsTag, outbound, "converted from RULE-SET,"+val)
			} else {
				warn := fmt.Sprintf("RULE-SET %q 未找到已转换的 rule_set，规则 %q 已跳过", val, line)
				log.Printf("warning: sing-box rule sync: %s", warn)
				warnings = append(warnings, warn)
			}
		default:
			warn := fmt.Sprintf("不支持的 Mihomo 规则类型 %s（%s），已跳过，请检查是否影响分流", kind, line)
			log.Printf("warning: sing-box rule sync: %s", warn)
			warnings = append(warnings, warn)
		}
	}

	ruleSets := make([]SingBoxRuleSetItem, 0, len(ruleSetsMap))
	for _, rs := range ruleSetsMap {
		ruleSets = append(ruleSets, rs)
	}
	return rules, ruleSets, finalOutbound, warnings
}

// exportSingBoxRulesToMihomo exports managed Sing-Box rules back into Mihomo
// YAML rule strings for bidirectional compatibility.
func exportSingBoxRulesToMihomo(rules []SingBoxRuleItem, finalOutbound string) []string {
	out := make([]string, 0, len(rules)+1)
	for _, item := range rules {
		if !item.Enabled || strings.TrimSpace(item.Value) == "" {
			continue
		}
		target := mapSingBoxOutboundToMihomoTarget(item.Outbound)
		switch strings.ToLower(strings.TrimSpace(item.Type)) {
		case "domain":
			out = append(out, fmt.Sprintf("DOMAIN,%s,%s", item.Value, target))
		case "domain_suffix":
			out = append(out, fmt.Sprintf("DOMAIN-SUFFIX,%s,%s", item.Value, target))
		case "domain_keyword":
			out = append(out, fmt.Sprintf("DOMAIN-KEYWORD,%s,%s", item.Value, target))
		case "domain_regex":
			out = append(out, fmt.Sprintf("DOMAIN-REGEX,%s,%s", item.Value, target))
		case "ip_cidr":
			if strings.Contains(item.Value, ":") {
				out = append(out, fmt.Sprintf("IP-CIDR6,%s,%s,no-resolve", item.Value, target))
			} else {
				out = append(out, fmt.Sprintf("IP-CIDR,%s,%s,no-resolve", item.Value, target))
			}
		case "source_ip_cidr":
			out = append(out, fmt.Sprintf("SRC-IP-CIDR,%s,%s", item.Value, target))
		case "port":
			out = append(out, fmt.Sprintf("DST-PORT,%s,%s", item.Value, target))
		case "source_port":
			out = append(out, fmt.Sprintf("SRC-PORT,%s,%s", item.Value, target))
		case "network":
			out = append(out, fmt.Sprintf("NETWORK,%s,%s", strings.ToUpper(item.Value), target))
		case "process_name":
			out = append(out, fmt.Sprintf("PROCESS-NAME,%s,%s", item.Value, target))
		case "process_path":
			out = append(out, fmt.Sprintf("PROCESS-PATH,%s,%s", item.Value, target))
		case "rule_set":
			val := item.Value
			if strings.HasPrefix(val, "geosite-") {
				out = append(out, fmt.Sprintf("GEOSITE,%s,%s", strings.TrimPrefix(val, "geosite-"), target))
			} else if strings.HasPrefix(val, "geoip-") {
				out = append(out, fmt.Sprintf("GEOIP,%s,%s,no-resolve", strings.TrimPrefix(val, "geoip-"), target))
			} else {
				out = append(out, fmt.Sprintf("RULE-SET,%s,%s", val, target))
			}
		}
	}
	out = append(out, "MATCH,"+mapSingBoxOutboundToMihomoTarget(finalOutbound))
	return out
}

func singBoxRuleItemToRouteRule(item SingBoxRuleItem) (map[string]any, bool) {
	if !item.Enabled {
		return nil, false
	}
	val := strings.TrimSpace(item.Value)
	if val == "" {
		return nil, false
	}
	outbound := firstNonEmpty(strings.TrimSpace(item.Outbound), "Proxies")
	r := map[string]any{"outbound": outbound}
	if strings.EqualFold(outbound, "block") {
		r = map[string]any{"action": "reject"}
	}
	switch strings.ToLower(strings.TrimSpace(item.Type)) {
	case "domain":
		r["domain"] = []string{val}
	case "domain_suffix":
		r["domain_suffix"] = []string{val}
	case "domain_keyword":
		r["domain_keyword"] = []string{val}
	case "domain_regex":
		r["domain_regex"] = []string{val}
	case "ip_cidr":
		r["ip_cidr"] = []string{val}
	case "source_ip_cidr":
		r["source_ip_cidr"] = []string{val}
	case "process_name":
		r["process_name"] = []string{val}
	case "process_path":
		r["process_path"] = []string{val}
	case "network":
		netVal := strings.ToLower(val)
		if netVal != "tcp" && netVal != "udp" {
			return nil, false
		}
		r["network"] = []string{netVal}
	case "rule_set":
		r["rule_set"] = []string{val}
	case "port":
		if strings.Contains(val, "-") || strings.Contains(val, ":") {
			r["port_range"] = []string{strings.ReplaceAll(val, "-", ":")}
		} else {
			p, err := strconv.Atoi(val)
			if err != nil || p <= 0 {
				return nil, false
			}
			r["port"] = []int{p}
		}
	case "source_port":
		if strings.Contains(val, "-") || strings.Contains(val, ":") {
			r["source_port_range"] = []string{strings.ReplaceAll(val, "-", ":")}
		} else {
			p, err := strconv.Atoi(val)
			if err != nil || p <= 0 {
				return nil, false
			}
			r["source_port"] = []int{p}
		}
	default:
		return nil, false
	}
	return r, true
}

func filterSingBoxNodeTags(nodeTags []string, filterPattern, excludePattern string) []string {
	if len(nodeTags) == 0 {
		return nil
	}
	var incRe, excRe *regexp.Regexp
	if p := strings.TrimSpace(filterPattern); p != "" {
		if re, err := regexp.Compile(p); err == nil {
			incRe = re
		} else if re2, err2 := regexp.Compile("(?i)" + p); err2 == nil {
			incRe = re2
		}
	}
	if p := strings.TrimSpace(excludePattern); p != "" {
		if re, err := regexp.Compile(p); err == nil {
			excRe = re
		} else if re2, err2 := regexp.Compile("(?i)" + p); err2 == nil {
			excRe = re2
		}
	}
	out := make([]string, 0, len(nodeTags))
	for _, tag := range nodeTags {
		if incRe != nil && !incRe.MatchString(tag) {
			continue
		}
		if excRe != nil && excRe.MatchString(tag) {
			continue
		}
		out = append(out, tag)
	}
	return out
}

// buildSingBoxOutbounds materializes Sing-Box outbounds from nodeOutbounds and
// optional imported Mihomo proxy-groups, guaranteeing non-empty members, no
// dangling tag references, and presence of Proxies/Final/Direct/direct.
func buildSingBoxOutbounds(nodeOutbounds []map[string]any, nodeTags []string, groups []SingBoxProxyGroup) ([]map[string]any, map[string]bool) {
	defined := map[string]bool{"direct": true}
	for _, tag := range nodeTags {
		defined[tag] = true
	}

	if len(groups) == 0 {
		outbounds := make([]map[string]any, 0, len(nodeOutbounds)+6)
		if len(nodeTags) > 0 {
			proxiesMembers := append([]string{"Auto", "Manual"}, nodeTags...)
			proxiesMembers = append(proxiesMembers, "direct")
			manualMembers := append([]string{}, nodeTags...)
			manualMembers = append(manualMembers, "direct")
			outbounds = append(outbounds,
				map[string]any{
					"type":      "selector",
					"tag":       "Proxies",
					"outbounds": proxiesMembers,
					"default":   "Auto",
				},
				map[string]any{
					"type":                        "urltest",
					"tag":                         "Auto",
					"outbounds":                   nodeTags,
					"url":                         "https://www.gstatic.com/generate_204",
					"interval":                    "3m",
					"tolerance":                   50,
					"idle_timeout":                "30m",
					"interrupt_exist_connections": false,
				},
				map[string]any{
					"type":      "selector",
					"tag":       "Manual",
					"outbounds": manualMembers,
					"default":   nodeTags[0],
				},
			)
			defined["Auto"] = true
		} else {
			outbounds = append(outbounds,
				map[string]any{
					"type":      "selector",
					"tag":       "Proxies",
					"outbounds": []string{"direct"},
					"default":   "direct",
				},
				map[string]any{
					"type":      "selector",
					"tag":       "Manual",
					"outbounds": []string{"direct"},
					"default":   "direct",
				},
			)
		}
		outbounds = append(outbounds,
			map[string]any{
				"type":      "selector",
				"tag":       "Final",
				"outbounds": []string{"Proxies", "Direct"},
				"default":   "Proxies",
			},
			map[string]any{
				"type":      "selector",
				"tag":       "Direct",
				"outbounds": []string{"direct"},
				"default":   "direct",
			},
			map[string]any{
				"type": "direct",
				"tag":  "direct",
			},
		)
		for _, t := range []string{"Proxies", "Manual", "Final", "Direct"} {
			defined[t] = true
		}
		outbounds = append(outbounds, nodeOutbounds...)
		return outbounds, defined
	}

	// Register all group tags up front so cross-group references validate cleanly
	// and node outbounds colliding with group tags are renamed instead of causing
	// Sing-Box "duplicate outbound tag" fatal errors.
	groupTags := map[string]bool{"direct": true, "block": true, "dns-out": true, "Proxies": true, "Final": true, "Direct": true}
	for _, g := range groups {
		if t := strings.TrimSpace(g.Tag); t != "" {
			groupTags[t] = true
		}
	}
	safeNodeOutbounds := make([]map[string]any, 0, len(nodeOutbounds))
	safeNodeTags := make([]string, 0, len(nodeOutbounds))
	usedNodeTags := map[string]bool{}
	for idx, ob := range nodeOutbounds {
		if len(ob) == 0 {
			continue
		}
		tag := strings.TrimSpace(fmtAny(ob["tag"]))
		if tag == "" {
			tag = fmt.Sprintf("node-%d", idx+1)
		}
		if groupTags[tag] || usedNodeTags[tag] {
			cloned := make(map[string]any, len(ob))
			for k, v := range ob {
				cloned[k] = v
			}
			base := tag
			candidate := base + "-node"
			for n := 2; groupTags[candidate] || usedNodeTags[candidate]; n++ {
				candidate = fmt.Sprintf("%s-node-%d", base, n)
			}
			tag = candidate
			cloned["tag"] = tag
			ob = cloned
		}
		usedNodeTags[tag] = true
		defined[tag] = true
		safeNodeTags = append(safeNodeTags, tag)
		safeNodeOutbounds = append(safeNodeOutbounds, ob)
	}
	nodeOutbounds = safeNodeOutbounds
	nodeTags = safeNodeTags

	knownTags := map[string]bool{"direct": true, "Proxies": true, "Final": true, "Direct": true}
	for _, tag := range nodeTags {
		knownTags[tag] = true
	}
	for _, g := range groups {
		if t := strings.TrimSpace(g.Tag); t != "" {
			knownTags[t] = true
		}
	}

	outbounds := make([]map[string]any, 0, len(groups)+len(nodeOutbounds)+4)
	emitted := map[string]bool{}
	for _, g := range groups {
		tag := strings.TrimSpace(g.Tag)
		if tag == "" || tag == "direct" || emitted[tag] {
			continue
		}
		emitted[tag] = true
		defined[tag] = true

		members := make([]string, 0, len(g.Outbounds)+len(nodeTags))
		seenMember := map[string]bool{}
		addMember := func(m string) {
			m = strings.TrimSpace(m)
			if m == "" || m == tag || seenMember[m] || !knownTags[m] {
				return
			}
			seenMember[m] = true
			members = append(members, m)
		}
		for _, m := range g.Outbounds {
			addMember(m)
		}
		if g.IncludeAllNodes || strings.TrimSpace(g.Filter) != "" || strings.TrimSpace(g.ExcludeFilter) != "" {
			for _, nt := range filterSingBoxNodeTags(nodeTags, g.Filter, g.ExcludeFilter) {
				addMember(nt)
			}
		}

		if g.Type == "urltest" && len(members) > 0 {
			tol := g.Tolerance
			if tol <= 0 {
				tol = 50
			}
			outbounds = append(outbounds, map[string]any{
				"type":                        "urltest",
				"tag":                         tag,
				"outbounds":                   members,
				"url":                         firstNonEmpty(strings.TrimSpace(g.URL), "https://www.gstatic.com/generate_204"),
				"interval":                    firstNonEmpty(strings.TrimSpace(g.Interval), "3m"),
				"tolerance":                   tol,
				"idle_timeout":                "30m",
				"interrupt_exist_connections": false,
			})
			continue
		}

		if len(members) == 0 {
			members = []string{"direct"}
		}
		def := members[0]
		if g.Default != "" && seenMember[g.Default] {
			def = g.Default
		}
		outbounds = append(outbounds, map[string]any{
			"type":      "selector",
			"tag":       tag,
			"outbounds": members,
			"default":   def,
		})
	}

	if !emitted["Proxies"] {
		members := append([]string{}, nodeTags...)
		members = append(members, "direct")
		outbounds = append(outbounds, map[string]any{
			"type":      "selector",
			"tag":       "Proxies",
			"outbounds": members,
			"default":   members[0],
		})
		defined["Proxies"] = true
	}
	if !emitted["Direct"] {
		outbounds = append(outbounds, map[string]any{
			"type":      "selector",
			"tag":       "Direct",
			"outbounds": []string{"direct"},
			"default":   "direct",
		})
		defined["Direct"] = true
	}
	if !emitted["Final"] {
		outbounds = append(outbounds, map[string]any{
			"type":      "selector",
			"tag":       "Final",
			"outbounds": []string{"Proxies", "Direct"},
			"default":   "Proxies",
		})
		defined["Final"] = true
	}
	outbounds = append(outbounds, map[string]any{
		"type": "direct",
		"tag":  "direct",
	})
	outbounds = append(outbounds, nodeOutbounds...)
	return outbounds, defined
}
