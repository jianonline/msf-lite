package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	singboxConfigModeSettingKey    = "singbox.config_mode"
	singboxGeneratedHashSettingKey = "singbox.generated_config_sha256"
	singboxNodesStoreRelPath       = "configs/singbox/nodes.json"
	singboxRulesStoreRelPath       = "configs/singbox/rules.json"
)

type SingBoxSubscription struct {
	ID        string           `json:"id"`
	Name      string           `json:"name"`
	URL       string           `json:"url"`
	UpdatedAt string           `json:"updated_at,omitempty"`
	NodeCount int              `json:"node_count"`
	LastError string           `json:"last_error,omitempty"`
	Nodes     []map[string]any `json:"nodes,omitempty"`
}

type SingBoxNodeStore struct {
	Subscriptions []SingBoxSubscription `json:"subscriptions"`
	ManualLinks   []string              `json:"manual_links"`
	CustomNodes   []map[string]any      `json:"custom_nodes,omitempty"`
	UpdatedAt     string                `json:"updated_at,omitempty"`
}

type SingBoxRuleStore struct {
	ProxyGroups []SingBoxProxyGroup  `json:"proxy_groups,omitempty"`
	Rules       []SingBoxRuleItem    `json:"rules"`
	RuleSets    []SingBoxRuleSetItem `json:"rule_sets"`
	Final       string               `json:"final"`
	UpdatedAt   string               `json:"updated_at,omitempty"`
}

func sha256HexString(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func (a *App) singboxConfigMode() string {
	if a == nil || a.DB == nil {
		return "generated"
	}
	if strings.EqualFold(strings.TrimSpace(a.setting(singboxConfigModeSettingKey, "generated")), "custom") {
		return "custom"
	}
	return "generated"
}

func (a *App) setSingBoxConfigMode(mode string) {
	if a == nil || a.DB == nil {
		return
	}
	if strings.EqualFold(strings.TrimSpace(mode), "custom") {
		a.setSetting(singboxConfigModeSettingKey, "custom")
		return
	}
	a.setSetting(singboxConfigModeSettingKey, "generated")
	a.setSetting(singboxGeneratedHashSettingKey, "")
}

func (a *App) recordSingBoxGeneratedHash(content string) {
	if a == nil || a.DB == nil {
		return
	}
	a.setSetting(singboxGeneratedHashSettingKey, sha256HexString(content))
}

// singboxConfigProtected returns true when configs/singbox/config.json must not
// be overwritten by generated templates—either because singbox.config_mode is
// "custom" or because the file on disk was modified externally (e.g. SSH/vim).
func (a *App) singboxConfigProtected() bool {
	if a == nil {
		return false
	}
	if a.singboxConfigMode() == "custom" {
		return true
	}
	path := filepath.Join(a.DataDir, filepath.FromSlash(singboxActiveConfigRelPath))
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	diskHash := sha256HexString(string(raw))
	storedHash := strings.TrimSpace(a.setting(singboxGeneratedHashSettingKey, ""))
	if storedHash != "" {
		if diskHash != storedHash {
			log.Printf("warning: detected external modification to %s; auto-switched singbox.config_mode to custom", singboxActiveConfigRelPath)
			a.setSingBoxConfigMode("custom")
			return true
		}
		return false
	}
	// Legacy upgrade path (no stored hash yet): compare against what MSF would
	// have rendered from the latest SetupConfig. If different, preserve it.
	if prevCfg, ok := a.latestSetupConfig(); ok {
		prevCfg.defaults()
		expected := a.renderSingBoxJSON(prevCfg)
		if diskHash != sha256HexString(expected) {
			log.Printf("warning: existing %s differs from MSF generated template; auto-switched singbox.config_mode to custom", singboxActiveConfigRelPath)
			a.setSingBoxConfigMode("custom")
			return true
		}
	}
	return false
}

func (a *App) readSingBoxNodeStore() SingBoxNodeStore {
	store := SingBoxNodeStore{
		Subscriptions: []SingBoxSubscription{},
		ManualLinks:   []string{},
		CustomNodes:   []map[string]any{},
	}
	if a == nil {
		return store
	}
	path := filepath.Join(a.DataDir, filepath.FromSlash(singboxNodesStoreRelPath))
	raw, err := os.ReadFile(path)
	if err != nil {
		return store
	}
	_ = json.Unmarshal(raw, &store)
	if store.Subscriptions == nil {
		store.Subscriptions = []SingBoxSubscription{}
	}
	if store.ManualLinks == nil {
		store.ManualLinks = []string{}
	}
	if store.CustomNodes == nil {
		store.CustomNodes = []map[string]any{}
	}
	return store
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func validateSingBoxSubscriptionURL(rawURL string) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return fmt.Errorf("subscription URL is empty")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("invalid subscription URL: %w", err)
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if (scheme != "http" && scheme != "https") || strings.TrimSpace(u.Host) == "" {
		return fmt.Errorf("subscription URL must use http:// or https:// with a valid host")
	}
	return nil
}

func (a *App) writeSingBoxNodeStore(store SingBoxNodeStore) error {
	a.singboxStoreMu.Lock()
	defer a.singboxStoreMu.Unlock()
	store.UpdatedAt = nowString()
	path := filepath.Join(a.DataDir, filepath.FromSlash(singboxNodesStoreRelPath))
	raw, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(raw, '\n'), 0o644)
}

func (a *App) readSingBoxRuleStore() SingBoxRuleStore {
	store := SingBoxRuleStore{
		Rules:    []SingBoxRuleItem{},
		RuleSets: []SingBoxRuleSetItem{},
		Final:    "Proxies",
	}
	if a == nil {
		return store
	}
	path := filepath.Join(a.DataDir, filepath.FromSlash(singboxRulesStoreRelPath))
	raw, err := os.ReadFile(path)
	if err != nil {
		return store
	}
	_ = json.Unmarshal(raw, &store)
	if store.Rules == nil {
		store.Rules = []SingBoxRuleItem{}
	}
	if store.RuleSets == nil {
		store.RuleSets = []SingBoxRuleSetItem{}
	}
	if strings.TrimSpace(store.Final) == "" {
		store.Final = "Proxies"
	}
	return store
}

func (a *App) writeSingBoxRuleStore(store SingBoxRuleStore) error {
	a.singboxStoreMu.Lock()
	defer a.singboxStoreMu.Unlock()
	store.UpdatedAt = nowString()
	if strings.TrimSpace(store.Final) == "" {
		store.Final = "Proxies"
	}
	path := filepath.Join(a.DataDir, filepath.FromSlash(singboxRulesStoreRelPath))
	raw, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(raw, '\n'), 0o644)
}

// sanitizeSingBoxOutboundValue recursively strips legacy "<nil>" string values
// (and empty utls objects without a valid fingerprint) so configs synced by
// earlier versions auto-heal without requiring manual deletion of nodes.json.
func sanitizeSingBoxOutboundValue(v any) (any, bool) {
	switch x := v.(type) {
	case nil:
		return nil, false
	case string:
		if strings.TrimSpace(x) == "<nil>" {
			return nil, false
		}
		return x, true
	case []string:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if s := strings.TrimSpace(item); s != "" && s != "<nil>" {
				out = append(out, item)
			}
		}
		if len(out) == 0 {
			return nil, false
		}
		return out, true
	case []any:
		out := make([]any, 0, len(x))
		for _, item := range x {
			if cleaned, ok := sanitizeSingBoxOutboundValue(item); ok {
				out = append(out, cleaned)
			}
		}
		if len(out) == 0 {
			return nil, false
		}
		return out, true
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			cleaned, ok := sanitizeSingBoxOutboundValue(val)
			if !ok {
				continue
			}
			if k == "utls" {
				if um, isMap := cleaned.(map[string]any); isMap {
					fp := strings.TrimSpace(fmtAny(um["fingerprint"]))
					if fp == "" {
						continue
					}
				}
			}
			out[k] = cleaned
		}
		if len(out) == 0 {
			return nil, false
		}
		return out, true
	default:
		return v, true
	}
}

// collectAllNodes flattens subscriptions, manual links, and custom nodes into
// deduplicated Sing-Box outbound objects with unique tags.
func (s SingBoxNodeStore) collectAllNodes() []map[string]any {
	reserved := map[string]bool{
		"direct": true, "block": true, "dns-out": true,
		"Proxies": true, "Auto": true, "Manual": true, "Direct": true, "Final": true,
	}
	used := map[string]int{}
	out := make([]map[string]any, 0)
	add := func(node map[string]any) {
		if len(node) == 0 {
			return
		}
		cleanedAny, ok := sanitizeSingBoxOutboundValue(node)
		if !ok {
			return
		}
		clone, ok := cleanedAny.(map[string]any)
		if !ok || len(clone) == 0 {
			return
		}
		tag := strings.TrimSpace(fmtAny(clone["tag"]))
		if tag == "" {
			tag = fmt.Sprintf("node-%d", len(out)+1)
		}
		base := tag
		for reserved[tag] || used[tag] > 0 {
			used[base]++
			tag = fmt.Sprintf("%s-%d", base, used[base])
		}
		used[tag] = 1
		clone["tag"] = tag
		out = append(out, clone)
	}

	for _, sub := range s.Subscriptions {
		for _, node := range sub.Nodes {
			add(node)
		}
	}
	if len(s.ManualLinks) > 0 {
		for _, p := range parseMihomoManualProxyLinks(strings.Join(s.ManualLinks, "\n")) {
			if ob, ok := mihomoProxyToSingBoxOutbound(p); ok {
				add(ob)
			}
		}
	}
	for _, node := range s.CustomNodes {
		add(node)
	}
	return out
}

func (a *App) fetchSingBoxSubscription(ctx context.Context, rawURL string) ([]map[string]any, error) {
	rawURL = strings.TrimSpace(rawURL)
	if err := validateSingBoxSubscriptionURL(rawURL); err != nil {
		return nil, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "sing-box/1.11.0 clash-verge/v1.7.7")
	client := a.downloadHTTPClient()
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("subscription fetch failed: %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	nodes := parseSingBoxSubscriptionContent(string(body))
	if len(nodes) == 0 {
		return nil, fmt.Errorf("no supported proxy nodes found in subscription")
	}
	return nodes, nil
}

type SingBoxSyncReport struct {
	ImportedSubscriptions int      `json:"imported_subscriptions"`
	ImportedNodes         int      `json:"imported_nodes"`
	ImportedRules         int      `json:"imported_rules"`
	ImportedRuleSets      int      `json:"imported_rule_sets"`
	Warnings              []string `json:"warnings,omitempty"`
}

// syncSingBoxFromMihomo imports nodes/subscriptions and converts rules/rule-providers
// from the active Mihomo config and setup snapshot into Sing-Box's independent stores.
// Existing user-defined Sing-Box rules and rule_sets are preserved and merged rather
// than overwritten.
func (a *App) syncSingBoxFromMihomo(ctx context.Context, fetchRemoteSubs bool) (SingBoxSyncReport, error) {
	var report SingBoxSyncReport
	nodeStore := a.readSingBoxNodeStore()
	ruleStore := a.readSingBoxRuleStore()

	existingSubByURL := map[string]int{}
	for i, s := range nodeStore.Subscriptions {
		existingSubByURL[strings.TrimSpace(s.URL)] = i
	}
	existingLinks := map[string]bool{}
	for _, l := range nodeStore.ManualLinks {
		existingLinks[strings.TrimSpace(l)] = true
	}

	// 1. Read Mihomo setup subscriptions & manual proxies
	if cfg, ok := a.latestSetupConfig(); ok {
		for name, rawURL := range parseSubscriptionProviders(cfg.SubscriptionURLs) {
			u := strings.TrimSpace(rawURL)
			if u == "" {
				continue
			}
			if _, exists := existingSubByURL[u]; !exists {
				nodeStore.Subscriptions = append(nodeStore.Subscriptions, SingBoxSubscription{
					ID:   sanitizeRuleSetTag(firstNonEmpty(name, fmt.Sprintf("sub-%d", len(nodeStore.Subscriptions)+1))),
					Name: firstNonEmpty(name, "订阅"),
					URL:  u,
				})
				existingSubByURL[u] = len(nodeStore.Subscriptions) - 1
				report.ImportedSubscriptions++
			}
		}
		for _, line := range strings.Split(cfg.MihomoProxies, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") || !strings.Contains(line, "://") {
				continue
			}
			if !existingLinks[line] {
				nodeStore.ManualLinks = append(nodeStore.ManualLinks, line)
				existingLinks[line] = true
			}
		}
	}

	// 2. Read active Mihomo config.yaml for inline proxies, proxy-providers, rules, and rule-providers
	mihomoPath := filepath.Join(a.DataDir, mihomoActiveConfigRelPath)
	if raw, err := os.ReadFile(mihomoPath); err == nil && len(raw) > 0 {
		var mihomoDoc map[string]any
		if err := yaml.Unmarshal(raw, &mihomoDoc); err == nil {
			// Inline proxies
			if list, ok := mihomoDoc["proxies"].([]any); ok {
				existingCustom := map[string]bool{}
				for _, n := range nodeStore.CustomNodes {
					existingCustom[strings.TrimSpace(fmtAny(n["tag"]))] = true
				}
				for _, item := range list {
					if m, ok := item.(map[string]any); ok {
						if ob, converted := mihomoProxyToSingBoxOutbound(m); converted {
							tag := strings.TrimSpace(fmtAny(ob["tag"]))
							if !existingCustom[tag] {
								nodeStore.CustomNodes = append(nodeStore.CustomNodes, ob)
								existingCustom[tag] = true
							}
						}
					}
				}
			}

			// Proxy providers (load cached YAML files directly so offline / switch works immediately)
			if providers, ok := mihomoDoc["proxy-providers"].(map[string]any); ok {
				for name, rawProv := range providers {
					pm, ok := rawProv.(map[string]any)
					if !ok {
						continue
					}
					u := strings.TrimSpace(fmtAny(pm["url"]))
					pPath := strings.TrimSpace(fmtAny(pm["path"]))
					var cachedNodes []map[string]any
					if pPath != "" {
						rel, ok := mihomoProviderDataRel(pPath)
						if !ok {
							warn := fmt.Sprintf("Mihomo 代理缓存 %s (%s) 路径不合法，已跳过", name, pPath)
							log.Printf("warning: sing-box sync: %s", warn)
							report.Warnings = append(report.Warnings, warn)
						} else if full, pathErr := a.safePath(rel); pathErr != nil {
							warn := fmt.Sprintf("Mihomo 代理缓存 %s (%s) 路径越界，已跳过", name, pPath)
							log.Printf("warning: sing-box sync: %s", warn)
							report.Warnings = append(report.Warnings, warn)
						} else if b, readErr := os.ReadFile(full); readErr == nil {
							cachedNodes = parseSingBoxSubscriptionContent(string(b))
							if len(cachedNodes) == 0 && len(strings.TrimSpace(string(b))) > 0 {
								warn := fmt.Sprintf("Mihomo 代理缓存 %s (%s) 未解析出支持的代理节点，请检查文件格式", name, pPath)
								log.Printf("warning: sing-box sync: %s", warn)
								report.Warnings = append(report.Warnings, warn)
							}
						} else if u == "" {
							warn := fmt.Sprintf("Mihomo 本地代理缓存 %s (%s) 读取失败: %v", name, pPath, readErr)
							log.Printf("warning: sing-box sync: %s", warn)
							report.Warnings = append(report.Warnings, warn)
						}
					}
					if u != "" {
						idx, exists := existingSubByURL[u]
						if !exists {
							sub := SingBoxSubscription{
								ID:        sanitizeRuleSetTag(name),
								Name:      name,
								URL:       u,
								Nodes:     cachedNodes,
								NodeCount: len(cachedNodes),
							}
							if len(cachedNodes) > 0 {
								sub.UpdatedAt = nowString()
							}
							nodeStore.Subscriptions = append(nodeStore.Subscriptions, sub)
							existingSubByURL[u] = len(nodeStore.Subscriptions) - 1
							report.ImportedSubscriptions++
						} else if len(cachedNodes) > 0 {
							nodeStore.Subscriptions[idx].Nodes = cachedNodes
							nodeStore.Subscriptions[idx].NodeCount = len(cachedNodes)
							nodeStore.Subscriptions[idx].LastError = ""
							nodeStore.Subscriptions[idx].UpdatedAt = nowString()
						}
					} else if len(cachedNodes) > 0 {
						existingCustom := map[string]bool{}
						for _, n := range nodeStore.CustomNodes {
							existingCustom[strings.TrimSpace(fmtAny(n["tag"]))] = true
						}
						for _, ob := range cachedNodes {
							tag := strings.TrimSpace(fmtAny(ob["tag"]))
							if !existingCustom[tag] {
								nodeStore.CustomNodes = append(nodeStore.CustomNodes, ob)
								existingCustom[tag] = true
							}
						}
					}
				}
			}

			// Proxy groups (import Mihomo proxy-groups so per-app & regional groups are preserved)
			knownGroups := map[string]bool{}
			for _, g := range ruleStore.ProxyGroups {
				if g.Tag != "" {
					knownGroups[g.Tag] = true
				}
			}
			hadProxyGroups := len(ruleStore.ProxyGroups) > 0
			if rawGroups, ok := mihomoDoc["proxy-groups"].([]any); ok && len(rawGroups) > 0 {
				convertedGroups := convertMihomoProxyGroupsToSingBox(rawGroups)
				for _, g := range convertedGroups {
					if !knownGroups[g.Tag] {
						ruleStore.ProxyGroups = append(ruleStore.ProxyGroups, g)
						knownGroups[g.Tag] = true
					}
				}
			}

			// Rules & rule-providers (merge with existing user rules instead of overwriting)
			mihomoRules := stringSliceAny(mihomoDoc["rules"])
			ruleProviders, _ := mihomoDoc["rule-providers"].(map[string]any)
			if len(mihomoRules) > 0 || len(ruleProviders) > 0 {
				convertedRules, convertedRuleSets, finalOut, ruleWarnings := a.convertMihomoRulesToSingBox(mihomoRules, ruleProviders, knownGroups)
				report.Warnings = append(report.Warnings, ruleWarnings...)

				// If upgrading from an older rules.json that had no proxy_groups
				// (so Mihomo-imported rules were flattened to "Proxies"), upgrade
				// those imported rules to their real group outbound while keeping
				// any user-defined custom rules intact.
				if !hadProxyGroups && len(ruleStore.ProxyGroups) > 0 && len(ruleStore.Rules) > 0 {
					byTypeVal := make(map[string]string, len(convertedRules))
					for _, cr := range convertedRules {
						k := strings.ToLower(strings.TrimSpace(cr.Type)) + "|" + strings.TrimSpace(cr.Value)
						byTypeVal[k] = cr.Outbound
					}
					for i := range ruleStore.Rules {
						r := &ruleStore.Rules[i]
						if strings.HasPrefix(r.Comment, "imported from Mihomo") || strings.HasPrefix(r.Comment, "converted from ") {
							k := strings.ToLower(strings.TrimSpace(r.Type)) + "|" + strings.TrimSpace(r.Value)
							if target, ok := byTypeVal[k]; ok && target != "" {
								r.Outbound = target
							}
						}
					}
				}

				hadExistingRules := len(ruleStore.Rules) > 0
				existingRuleKeys := make(map[string]bool, len(ruleStore.Rules))
				existingRuleIDs := make(map[string]bool, len(ruleStore.Rules))
				for _, r := range ruleStore.Rules {
					key := strings.ToLower(strings.TrimSpace(r.Type)) + "|" + strings.TrimSpace(r.Value) + "|" + strings.TrimSpace(r.Outbound)
					existingRuleKeys[key] = true
					existingRuleIDs[r.ID] = true
				}
				addedRules := 0
				nextSeq := len(ruleStore.Rules) + 1
				for _, r := range convertedRules {
					key := strings.ToLower(strings.TrimSpace(r.Type)) + "|" + strings.TrimSpace(r.Value) + "|" + strings.TrimSpace(r.Outbound)
					if existingRuleKeys[key] {
						continue
					}
					for existingRuleIDs[r.ID] || strings.TrimSpace(r.ID) == "" {
						r.ID = fmt.Sprintf("mihomo-rule-%d", nextSeq)
						nextSeq++
					}
					existingRuleKeys[key] = true
					existingRuleIDs[r.ID] = true
					ruleStore.Rules = append(ruleStore.Rules, r)
					addedRules++
				}

				existingRuleSetByTag := make(map[string]int, len(ruleStore.RuleSets))
				for i, rs := range ruleStore.RuleSets {
					if rs.Type == "remote" && rs.URL != "" {
						ruleStore.RuleSets[i].URL = a.applyGitHubAcceleratorURL(normalizeMetaCubeXSRSBranch(rs.URL))
					}
					existingRuleSetByTag[rs.Tag] = i
				}
				addedRuleSets := 0
				for _, rs := range convertedRuleSets {
					if idx, exists := existingRuleSetByTag[rs.Tag]; !exists {
						ruleStore.RuleSets = append(ruleStore.RuleSets, rs)
						existingRuleSetByTag[rs.Tag] = len(ruleStore.RuleSets) - 1
						addedRuleSets++
					} else if rs.Type == "remote" {
						// Always refresh remote URL (heals dirty @meta .srs URLs or upgrades broken local entries)
						ruleStore.RuleSets[idx] = rs
					}
				}
				sort.Slice(ruleStore.RuleSets, func(i, j int) bool {
					return ruleStore.RuleSets[i].Tag < ruleStore.RuleSets[j].Tag
				})
				if !hadExistingRules || strings.TrimSpace(ruleStore.Final) == "" {
					ruleStore.Final = finalOut
				}
				report.ImportedRules = addedRules
				report.ImportedRuleSets = addedRuleSets
			}
		}
	}

	// Optionally fetch remote subscriptions that still have 0 cached nodes
	if fetchRemoteSubs {
		for i := range nodeStore.Subscriptions {
			if len(nodeStore.Subscriptions[i].Nodes) > 0 || strings.TrimSpace(nodeStore.Subscriptions[i].URL) == "" {
				continue
			}
			nodes, err := a.fetchSingBoxSubscription(ctx, nodeStore.Subscriptions[i].URL)
			if err != nil {
				nodeStore.Subscriptions[i].LastError = err.Error()
				report.Warnings = append(report.Warnings, fmt.Sprintf("拉取订阅 %s 失败: %v", nodeStore.Subscriptions[i].Name, err))
				continue
			}
			nodeStore.Subscriptions[i].Nodes = nodes
			nodeStore.Subscriptions[i].NodeCount = len(nodes)
			nodeStore.Subscriptions[i].LastError = ""
			nodeStore.Subscriptions[i].UpdatedAt = nowString()
		}
	}

	report.ImportedNodes = len(nodeStore.collectAllNodes())
	if report.ImportedNodes == 0 {
		warn := "当前未同步到任何可用代理节点，Sing-Box 的 Proxies 策略组将仅包含 direct（全部直连），请检查订阅链接或手动添加节点"
		log.Printf("warning: sing-box sync: %s", warn)
		report.Warnings = append(report.Warnings, warn)
	}
	if err := a.writeSingBoxNodeStore(nodeStore); err != nil {
		return report, err
	}
	if err := a.writeSingBoxRuleStore(ruleStore); err != nil {
		return report, err
	}
	return report, nil
}

// syncSingBoxFromMihomoIfEmpty ensures switching to Sing-Box never lands on an
// empty shell when the user already has Mihomo nodes or rules configured.
func (a *App) syncSingBoxFromMihomoIfEmpty(ctx context.Context) {
	nodeStore := a.readSingBoxNodeStore()
	ruleStore := a.readSingBoxRuleStore()
	if len(nodeStore.collectAllNodes()) > 0 && len(ruleStore.Rules) > 0 {
		return
	}
	_, _ = a.syncSingBoxFromMihomo(ctx, false)
}

type MihomoSyncFromSingBoxReport struct {
	ImportedSubscriptions int `json:"imported_subscriptions"`
	ImportedManualLinks   int `json:"imported_manual_links"`
	TotalSubscriptions    int `json:"total_subscriptions"`
	TotalManualLinks      int `json:"total_manual_links"`
}

// syncMihomoFromSingBox merges Sing-Box subscriptions and manual share links
// into cfg (preserving existing Mihomo entries and deduplicating by URL/line).
func (a *App) syncMihomoFromSingBox(cfg *SetupConfig) (MihomoSyncFromSingBoxReport, error) {
	var report MihomoSyncFromSingBoxReport
	if a == nil || cfg == nil {
		return report, nil
	}
	nodeStore := a.readSingBoxNodeStore()

	// 1. Merge subscriptions
	existingProviders := parseSubscriptionProviders(cfg.SubscriptionURLs)
	existingURLs := make(map[string]bool, len(existingProviders))
	usedNames := make(map[string]bool, len(existingProviders))
	for name, rawURL := range existingProviders {
		usedNames[strings.TrimSpace(name)] = true
		if u := strings.TrimSpace(rawURL); u != "" {
			existingURLs[u] = true
		}
	}
	subRows := make([]string, 0, len(existingProviders)+len(nodeStore.Subscriptions))
	for _, line := range strings.Split(cfg.SubscriptionURLs, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			subRows = append(subRows, trimmed)
		}
	}
	for _, sub := range nodeStore.Subscriptions {
		u := strings.TrimSpace(sub.URL)
		if u == "" || existingURLs[u] {
			continue
		}
		baseName := strings.TrimSpace(firstNonEmpty(sub.Name, sub.ID, fmt.Sprintf("sub_%d", len(subRows)+1)))
		baseName = strings.NewReplacer("|", "_", "\r", "", "\n", "").Replace(baseName)
		if baseName == "" {
			baseName = fmt.Sprintf("sub_%d", len(subRows)+1)
		}
		name := baseName
		for seq := 2; usedNames[name]; seq++ {
			name = fmt.Sprintf("%s_%d", baseName, seq)
		}
		row, err := formatSubscriptionURLRow(name, u)
		if err != nil || row == "" {
			continue
		}
		subRows = append(subRows, row)
		existingURLs[u] = true
		usedNames[name] = true
		report.ImportedSubscriptions++
	}
	cfg.SubscriptionURLs = strings.Join(subRows, "\n")
	report.TotalSubscriptions = len(subRows)

	// 2. Merge manual share links
	existingManual := map[string]bool{}
	manualLines := make([]string, 0, len(nodeStore.ManualLinks))
	for _, line := range strings.Split(cfg.MihomoProxies, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			manualLines = append(manualLines, trimmed)
			existingManual[trimmed] = true
		}
	}
	for _, link := range nodeStore.ManualLinks {
		trimmed := strings.TrimSpace(link)
		if trimmed == "" || existingManual[trimmed] {
			continue
		}
		manualLines = append(manualLines, trimmed)
		existingManual[trimmed] = true
		report.ImportedManualLinks++
	}
	cfg.MihomoProxies = strings.Join(manualLines, "\n")
	report.TotalManualLinks = len(manualLines)

	return report, nil
}

// syncProxyCoreOnSwitch synchronizes nodes, subscriptions, and routing config
// from the outgoing proxy engine into the target proxy engine whenever the user
// switches between Mihomo and Sing-Box. It returns true when Mihomo providers
// or manual proxies in cfg were updated and need to be synced into Mihomo's
// effective config.
func (a *App) syncProxyCoreOnSwitch(ctx context.Context, fromCore, toCore string, cfg *SetupConfig) bool {
	if a == nil {
		return false
	}
	from := normalizeProxyCore(fromCore)
	to := normalizeProxyCore(toCore)
	if from == to {
		return false
	}
	if from == "mihomo" && to == "singbox" {
		if a.singboxConfigProtected() {
			a.LogInfo("server/singbox_store.go", "切换至 Sing-Box 时处于自定义保护模式，跳过自动覆盖同步", map[string]any{
				"from": from, "to": to,
			})
			return false
		}
		report, err := a.syncSingBoxFromMihomo(ctx, false)
		if err != nil {
			a.LogError("server/singbox_store.go", "切换至 Sing-Box 时从 Mihomo 同步节点与配置失败", map[string]any{
				"from": from, "to": to, "error": err.Error(),
			})
			return false
		}
		a.LogInfo("server/singbox_store.go", "切换至 Sing-Box 时已自动从 Mihomo 同步节点与配置", map[string]any{
			"from":                   from,
			"to":                     to,
			"imported_subscriptions": report.ImportedSubscriptions,
			"imported_nodes":         report.ImportedNodes,
			"imported_rules":         report.ImportedRules,
			"imported_rule_sets":     report.ImportedRuleSets,
			"warnings":               len(report.Warnings),
		})
		return false
	}
	if from == "singbox" && to == "mihomo" && cfg != nil {
		report, err := a.syncMihomoFromSingBox(cfg)
		if err != nil {
			a.LogError("server/singbox_store.go", "切换至 Mihomo 时从 Sing-Box 同步节点与配置失败", map[string]any{
				"from": from, "to": to, "error": err.Error(),
			})
			return false
		}
		a.LogInfo("server/singbox_store.go", "切换至 Mihomo 时已自动从 Sing-Box 同步节点与配置", map[string]any{
			"from":                   from,
			"to":                     to,
			"imported_subscriptions": report.ImportedSubscriptions,
			"imported_manual_links":  report.ImportedManualLinks,
			"total_subscriptions":    report.TotalSubscriptions,
			"total_manual_links":     report.TotalManualLinks,
		})
		return report.ImportedSubscriptions > 0 || report.ImportedManualLinks > 0
	}
	return false
}

// applyManagedSingBoxConfig regenerates configs/singbox/config.json from the
// current SetupConfig + independent node/rule stores when not protected.
func (a *App) applyManagedSingBoxConfig(ctx context.Context, restart bool) error {
	return a.applyManagedSingBoxConfigWithForce(ctx, restart, false)
}

func (a *App) applyManagedSingBoxConfigWithForce(ctx context.Context, restart, force bool) error {
	if !force && a.singboxConfigProtected() {
		return nil
	}
	cfg, ok := a.latestSetupConfig()
	if !ok {
		cfg = SetupConfig{ProxyCore: "singbox"}
	}
	cfg.defaults()
	content := a.renderSingBoxJSON(cfg)
	path := filepath.Join(a.DataDir, filepath.FromSlash(singboxActiveConfigRelPath))
	if err := writeFileAtomic(path, []byte(content), 0o644); err != nil {
		return err
	}
	a.recordSingBoxGeneratedHash(content)
	if restart && a.Services != nil && a.Services.Status("singbox").Running {
		_, err := a.Services.Restart(ctx, "singbox")
		return err
	}
	return nil
}
