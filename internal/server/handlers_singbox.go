package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const singboxActiveConfigRelPath = "configs/singbox/config.json"

func (a *App) registerSingBoxRoutes(mux *http.ServeMux) {
	for _, prefix := range []string{"/api/v1/singbox", "/api/v1/sing-box"} {
		mux.HandleFunc("GET "+prefix+"/status", a.handleSingBoxStatus)
		mux.HandleFunc("POST "+prefix+"/start", a.handleSingBoxStart)
		mux.HandleFunc("POST "+prefix+"/stop", a.handleSingBoxStop)
		mux.HandleFunc("POST "+prefix+"/restart", a.handleSingBoxRestart)
		mux.HandleFunc("POST "+prefix+"/install", a.handleSingBoxInstall)
		mux.HandleFunc("GET "+prefix+"/versions", a.handleSingBoxVersions)
		mux.HandleFunc("POST "+prefix+"/version", a.handleSingBoxInstall)
		mux.HandleFunc("GET "+prefix+"/configs", a.handleSingBoxConfigs)
		mux.HandleFunc("GET "+prefix+"/config", a.handleSingBoxConfig)
		mux.HandleFunc("PUT "+prefix+"/config", a.handleSingBoxConfigPut)
		mux.HandleFunc("POST "+prefix+"/config", a.handleSingBoxConfigSwitch)
		mux.HandleFunc("PUT "+prefix+"/config/{path...}", a.handleSingBoxConfigPut)
		mux.HandleFunc("POST "+prefix+"/config/{id}/rollback", a.handleSingBoxConfigRollback)
		mux.HandleFunc("GET "+prefix+"/config-mode", a.handleSingBoxConfigModeGet)
		mux.HandleFunc("POST "+prefix+"/config-mode", a.handleSingBoxConfigModeSet)
		mux.HandleFunc("GET "+prefix+"/nodes", a.handleSingBoxNodesGet)
		mux.HandleFunc("PUT "+prefix+"/nodes", a.handleSingBoxNodesPut)
		mux.HandleFunc("POST "+prefix+"/subscriptions/{id}/refresh", a.handleSingBoxSubscriptionRefresh)
		mux.HandleFunc("GET "+prefix+"/rules", a.handleSingBoxRulesGet)
		mux.HandleFunc("PUT "+prefix+"/rules", a.handleSingBoxRulesPut)
		mux.HandleFunc("POST "+prefix+"/rules/export-mihomo", a.handleSingBoxRulesExportMihomo)
		mux.HandleFunc("POST "+prefix+"/sync-from-mihomo", a.handleSingBoxSyncFromMihomo)
		mux.HandleFunc("POST "+prefix+"/validate", a.handleSingBoxValidate)
		mux.HandleFunc("GET "+prefix+"/logs", a.handleSingBoxLogs)
		mux.HandleFunc("GET "+prefix+"/connections", a.handleSingBoxConnections)
		mux.HandleFunc("DELETE "+prefix+"/connections", a.handleSingBoxConnectionsClose)
		mux.HandleFunc("DELETE "+prefix+"/connections/{id}", a.handleSingBoxConnectionClose)
		mux.HandleFunc("GET "+prefix+"/traffic", a.handleSingBoxTraffic)
		mux.HandleFunc("GET "+prefix+"/proxies", a.handleSingBoxProxies)
		mux.HandleFunc("PUT "+prefix+"/proxies/{name}", a.handleSingBoxProxySwitch)
	}
}

func (a *App) handleSingBoxStatus(w http.ResponseWriter, r *http.Request) {
	_ = a.singboxConfigProtected()
	data := a.enhancedServiceStatus("singbox")
	nodeStore := a.readSingBoxNodeStore()
	ruleStore := a.readSingBoxRuleStore()
	failedSubs := make([]map[string]any, 0)
	for _, s := range nodeStore.Subscriptions {
		if len(s.Nodes) == 0 || strings.TrimSpace(s.LastError) != "" {
			failedSubs = append(failedSubs, map[string]any{
				"id":         s.ID,
				"name":       s.Name,
				"url":        s.URL,
				"node_count": len(s.Nodes),
				"last_error": s.LastError,
			})
		}
	}
	data["active_core"] = a.activeProxyCore()
	data["is_active"] = a.activeProxyCore() == "singbox"
	data["config_mode"] = a.singboxConfigMode()
	data["node_count"] = len(nodeStore.collectAllNodes())
	data["subscription_count"] = len(nodeStore.Subscriptions)
	data["failed_subscriptions"] = failedSubs
	data["failed_subscription_count"] = len(failedSubs)
	data["proxy_group_count"] = len(ruleStore.ProxyGroups)
	data["rule_count"] = len(ruleStore.Rules)
	data["rule_set_count"] = len(ruleStore.RuleSets)
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    data,
	})
}

func (a *App) handleSingBoxStart(w http.ResponseWriter, r *http.Request) {
	st, err := a.Services.Start(r.Context(), "singbox")
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"success": false,
			"error":   err.Error(),
			"data":    a.enhancedServiceStatus("singbox"),
		})
		return
	}
	if user := currentUser(r); user != nil {
		a.audit(user, "service.start", "service", "singbox", true, "")
	}
	data := a.enhancedServiceStatus("singbox")
	data["pid"] = st.PID
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": data})
}

func (a *App) handleSingBoxStop(w http.ResponseWriter, r *http.Request) {
	if _, err := a.Services.Stop(r.Context(), "singbox"); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"success": false,
			"error":   err.Error(),
			"data":    a.enhancedServiceStatus("singbox"),
		})
		return
	}
	if user := currentUser(r); user != nil {
		a.audit(user, "service.stop", "service", "singbox", true, "")
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": a.enhancedServiceStatus("singbox")})
}

func (a *App) handleSingBoxRestart(w http.ResponseWriter, r *http.Request) {
	if _, err := a.Services.Restart(r.Context(), "singbox"); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"success": false,
			"error":   err.Error(),
			"data":    a.enhancedServiceStatus("singbox"),
		})
		return
	}
	if user := currentUser(r); user != nil {
		a.audit(user, "service.restart", "service", "singbox", true, "")
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": a.enhancedServiceStatus("singbox")})
}

func (a *App) handleSingBoxInstall(w http.ResponseWriter, r *http.Request) {
	a.configApplyMu.Lock()
	defer a.configApplyMu.Unlock()
	wasRunning := a.Services.Status("singbox").Running
	if err := a.installComponent("singbox", func(DownloadEvent) {}); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"success": false,
			"error":   err.Error(),
			"data":    a.enhancedServiceStatus("singbox"),
		})
		return
	}
	if wasRunning {
		_, _ = a.Services.Restart(r.Context(), "singbox")
	}
	if user := currentUser(r); user != nil {
		a.audit(user, "component.install", "component", "singbox", true, "")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    a.enhancedServiceStatus("singbox"),
		"update":  a.componentUpdateState("singbox"),
	})
}

func (a *App) handleSingBoxVersions(w http.ResponseWriter, r *http.Request) {
	state := a.componentUpdateState("singbox")
	versions := []map[string]any{}
	if current := componentStateString(state, "current_version"); current != "" && current != "not-installed" && current != "-" {
		versions = append(versions, map[string]any{
			"version":   current,
			"installed": true,
			"current":   true,
		})
	}
	if latest := componentStateString(state, "latest_version"); latest != "" && latest != "-" {
		versions = append(versions, map[string]any{
			"version":   latest,
			"installed": false,
			"latest":    true,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    versions,
		"state":   state,
	})
}

func (a *App) handleSingBoxConfigs(w http.ResponseWriter, r *http.Request) {
	dir := filepath.Join(a.DataDir, "configs", "singbox")
	entries, err := os.ReadDir(dir)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": []any{}})
		return
	}
	items := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".json") {
			continue
		}
		info, _ := entry.Info()
		var size int64
		var modTime string
		if info != nil {
			size = info.Size()
			modTime = info.ModTime().Format(time.RFC3339)
		}
		items = append(items, map[string]any{
			"name":     entry.Name(),
			"path":     "configs/singbox/" + entry.Name(),
			"active":   entry.Name() == "config.json",
			"size":     size,
			"modified": modTime,
		})
	}
	sort.Slice(items, func(i, j int) bool {
		return fmtAny(items[i]["name"]) < fmtAny(items[j]["name"])
	})
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": items})
}

func (a *App) resolveSingBoxConfigRelPath(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return singboxActiveConfigRelPath, nil
	}
	name = strings.TrimPrefix(filepath.ToSlash(name), "/")
	name = strings.TrimPrefix(name, "configs/singbox/")
	name = strings.TrimPrefix(name, "singbox/")
	if name == "" || strings.Contains(name, "..") || strings.Contains(name, "/") {
		return "", fmt.Errorf("invalid sing-box config path")
	}
	if !strings.HasSuffix(strings.ToLower(name), ".json") {
		return "", fmt.Errorf("sing-box config must be a .json file")
	}
	return "configs/singbox/" + name, nil
}

func (a *App) handleSingBoxConfig(w http.ResponseWriter, r *http.Request) {
	rel, err := a.resolveSingBoxConfigRelPath(r.URL.Query().Get("name"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_path", err.Error())
		return
	}
	content, err := a.readTextFile(rel)
	if err != nil {
		if os.IsNotExist(err) {
			cfg, _ := a.latestSetupConfig()
			content = a.renderSingBoxJSON(cfg)
		} else {
			writeError(w, http.StatusInternalServerError, "read_failed", err.Error())
			return
		}
	}
	_ = a.singboxConfigProtected()
	writeJSON(w, http.StatusOK, map[string]any{
		"success":     true,
		"path":        rel,
		"content":     content,
		"config_mode": a.singboxConfigMode(),
		"data": map[string]any{
			"path":        rel,
			"content":     content,
			"config_mode": a.singboxConfigMode(),
		},
	})
}

func (a *App) handleSingBoxConfigPut(w http.ResponseWriter, r *http.Request) {
	rel, err := a.resolveSingBoxConfigRelPath(firstNonEmpty(r.PathValue("path"), r.URL.Query().Get("name")))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_path", err.Error())
		return
	}
	var req struct {
		Content       string `json:"content"`
		Comment       string `json:"comment"`
		Restart       bool   `json:"restart"`
		KeepGenerated bool   `json:"keep_generated"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if err := a.validateSingBoxConfigContent(r.Context(), req.Content); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"success": false,
			"error":   "invalid_singbox_config",
			"message": err.Error(),
		})
		return
	}
	author := "system"
	if user := currentUser(r); user != nil {
		author = user.Username
	}
	historyID, err := a.saveConfigFileWithHistory(rel, req.Content, firstNonEmpty(req.Comment, "update sing-box config"), author)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "write_failed", err.Error())
		return
	}
	if rel == singboxActiveConfigRelPath && !req.KeepGenerated {
		a.setSingBoxConfigMode("custom")
	}
	restarted := false
	if (req.Restart || isTruthy(r.URL.Query().Get("restart"))) && a.Services.Status("singbox").Running {
		if _, err := a.Services.Restart(r.Context(), "singbox"); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"success":     false,
				"error":       "saved but restart failed: " + err.Error(),
				"history_id":  historyID,
				"config_mode": a.singboxConfigMode(),
			})
			return
		}
		restarted = true
	}
	if user := currentUser(r); user != nil {
		a.audit(user, "config.update", "config", rel, true, "")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success":     true,
		"path":        rel,
		"history_id":  historyID,
		"restarted":   restarted,
		"config_mode": a.singboxConfigMode(),
	})
}

func (a *App) handleSingBoxConfigSwitch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name    string `json:"name"`
		Config  string `json:"config"`
		Content string `json:"content"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	content := req.Content
	if strings.TrimSpace(content) == "" {
		targetName := firstNonEmpty(req.Name, req.Config)
		rel, err := a.resolveSingBoxConfigRelPath(targetName)
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad_path", err.Error())
			return
		}
		raw, err := a.readTextFile(rel)
		if err != nil {
			writeError(w, http.StatusNotFound, "not_found", err.Error())
			return
		}
		content = raw
	}
	if err := a.validateSingBoxConfigContent(r.Context(), content); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"success": false,
			"error":   "invalid_singbox_config",
			"message": err.Error(),
		})
		return
	}
	author := "system"
	if user := currentUser(r); user != nil {
		author = user.Username
	}
	historyID, err := a.saveConfigFileWithHistory(singboxActiveConfigRelPath, content, "switch sing-box config", author)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "write_failed", err.Error())
		return
	}
	a.setSingBoxConfigMode("custom")
	if a.Services.Status("singbox").Running {
		_, _ = a.Services.Restart(r.Context(), "singbox")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success":     true,
		"config_mode": a.singboxConfigMode(),
		"data": map[string]any{
			"config":      singboxActiveConfigRelPath,
			"history_id":  historyID,
			"status":      a.Services.Status("singbox").Status,
			"config_mode": a.singboxConfigMode(),
		},
	})
}

func (a *App) handleSingBoxConfigRollback(w http.ResponseWriter, r *http.Request) {
	idStr := r.PathValue("id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid history id")
		return
	}
	var filePath, content string
	if err := a.DB.QueryRow(`select file_path, content from config_histories where id=?`, id).Scan(&filePath, &content); err != nil {
		writeError(w, http.StatusNotFound, "not_found", "history entry not found")
		return
	}
	rel, err := a.resolveSingBoxConfigRelPath(filePath)
	if err != nil {
		rel = singboxActiveConfigRelPath
	}
	author := "system"
	if user := currentUser(r); user != nil {
		author = user.Username
	}
	newID, err := a.saveConfigFileWithHistory(rel, content, fmt.Sprintf("rollback sing-box config to #%d", id), author)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "write_failed", err.Error())
		return
	}
	if rel == singboxActiveConfigRelPath {
		a.setSingBoxConfigMode("custom")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success":     true,
		"config_mode": a.singboxConfigMode(),
		"data": map[string]any{
			"id":          id,
			"history_id":  newID,
			"path":        rel,
			"config_mode": a.singboxConfigMode(),
		},
	})
}

func (a *App) handleSingBoxValidate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Content string `json:"content"`
	}
	_ = decodeJSON(r, &req)
	content := req.Content
	if strings.TrimSpace(content) == "" {
		raw, err := a.readTextFile(singboxActiveConfigRelPath)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"success": false,
				"valid":   false,
				"error":   err.Error(),
			})
			return
		}
		content = raw
	}
	if err := a.validateSingBoxConfigContent(r.Context(), content); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"success": true,
			"valid":   false,
			"error":   err.Error(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"valid":   true,
	})
}

func (a *App) handleSingBoxLogs(w http.ResponseWriter, r *http.Request) {
	lines := 200
	if n, err := strconv.Atoi(r.URL.Query().Get("lines")); err == nil && n > 0 && n <= 2000 {
		lines = n
	}
	rows := a.serviceLogLines("singbox", lines)
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"service": "singbox",
		"lines":   rows,
		"data":    rows,
	})
}

func (a *App) validateSingBoxConfigContent(ctx context.Context, content string) error {
	if strings.TrimSpace(content) == "" {
		return fmt.Errorf("sing-box config content is empty")
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(content), &parsed); err != nil {
		return fmt.Errorf("invalid JSON syntax: %w", err)
	}
	bin := a.currentSingBoxBinaryPath()
	info, err := os.Stat(bin)
	if err != nil || info.IsDir() {
		return nil
	}
	tmp, err := os.CreateTemp("", "msf-singbox-check-*.json")
	if err != nil {
		return nil
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(checkCtx, bin, "check", "-c", tmpPath)
	cfgDir := filepath.Join(a.DataDir, "configs", "singbox")
	if st, statErr := os.Stat(cfgDir); statErr == nil && st.IsDir() {
		cmd.Dir = cfgDir
	}
	out, runErr := cmd.CombinedOutput()
	if runErr != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = runErr.Error()
		}
		return fmt.Errorf("sing-box check failed: %s", msg)
	}
	return nil
}

func (a *App) handleSingBoxConfigModeGet(w http.ResponseWriter, r *http.Request) {
	nodeStore := a.readSingBoxNodeStore()
	ruleStore := a.readSingBoxRuleStore()
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"mode":               a.singboxConfigMode(),
			"node_count":         len(nodeStore.collectAllNodes()),
			"subscription_count": len(nodeStore.Subscriptions),
			"rule_count":         len(ruleStore.Rules),
			"rule_set_count":     len(ruleStore.RuleSets),
		},
	})
}

func (a *App) handleSingBoxConfigModeSet(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mode    string `json:"mode"`
		Restart bool   `json:"restart"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode != "generated" && mode != "custom" {
		writeError(w, http.StatusBadRequest, "bad_request", "mode must be generated or custom")
		return
	}
	a.setSingBoxConfigMode(mode)
	if mode == "generated" {
		if err := a.applyManagedSingBoxConfig(r.Context(), req.Restart); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"success": false,
				"error":   err.Error(),
				"mode":    a.singboxConfigMode(),
			})
			return
		}
	}
	if user := currentUser(r); user != nil {
		a.audit(user, "singbox.config_mode", "config", singboxActiveConfigRelPath, true, mode)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"mode": a.singboxConfigMode(),
		},
	})
}

func (a *App) handleSingBoxNodesGet(w http.ResponseWriter, r *http.Request) {
	_ = a.singboxConfigProtected()
	store := a.readSingBoxNodeStore()
	nodes := store.collectAllNodes()
	summaries := make([]map[string]any, 0, len(nodes))
	for _, n := range nodes {
		summaries = append(summaries, map[string]any{
			"tag":         fmtAny(n["tag"]),
			"type":        fmtAny(n["type"]),
			"server":      fmtAny(n["server"]),
			"server_port": n["server_port"],
		})
	}
	subs := make([]map[string]any, 0, len(store.Subscriptions))
	for _, s := range store.Subscriptions {
		subs = append(subs, map[string]any{
			"id":         s.ID,
			"name":       s.Name,
			"url":        s.URL,
			"updated_at": s.UpdatedAt,
			"node_count": len(s.Nodes),
			"last_error": s.LastError,
		})
	}
	warning := ""
	if len(summaries) == 0 {
		warning = "当前可用代理节点数为 0，Sing-Box 的 Proxies 策略组将仅包含 direct（全部直连），请从 Mihomo 同步或添加订阅/节点"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"subscriptions": subs,
			"manual_links":  store.ManualLinks,
			"custom_nodes":  store.CustomNodes,
			"nodes":         summaries,
			"node_count":    len(summaries),
			"warning":       warning,
			"config_mode":   a.singboxConfigMode(),
			"updated_at":    store.UpdatedAt,
		},
	})
}

func (a *App) handleSingBoxNodesPut(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Subscriptions []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			URL  string `json:"url"`
		} `json:"subscriptions"`
		ManualLinks []string         `json:"manual_links"`
		CustomNodes []map[string]any `json:"custom_nodes"`
		Apply       bool             `json:"apply"`
		Restart     bool             `json:"restart"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	existing := a.readSingBoxNodeStore()
	byURL := map[string]SingBoxSubscription{}
	for _, s := range existing.Subscriptions {
		byURL[strings.TrimSpace(s.URL)] = s
	}
	nextSubs := make([]SingBoxSubscription, 0, len(req.Subscriptions))
	for i, s := range req.Subscriptions {
		u := strings.TrimSpace(s.URL)
		if u == "" {
			continue
		}
		id := sanitizeRuleSetTag(firstNonEmpty(s.ID, s.Name, fmt.Sprintf("sub-%d", i+1)))
		if id == "" {
			id = fmt.Sprintf("sub-%d", i+1)
		}
		item := SingBoxSubscription{
			ID:   id,
			Name: firstNonEmpty(strings.TrimSpace(s.Name), id),
			URL:  u,
		}
		if prev, ok := byURL[u]; ok {
			item.Nodes = prev.Nodes
			item.NodeCount = len(prev.Nodes)
			item.UpdatedAt = prev.UpdatedAt
			item.LastError = prev.LastError
		}
		nextSubs = append(nextSubs, item)
	}
	links := make([]string, 0, len(req.ManualLinks))
	for _, line := range req.ManualLinks {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			links = append(links, line)
		}
	}
	nextStore := SingBoxNodeStore{
		Subscriptions: nextSubs,
		ManualLinks:   uniqueStrings(links),
		CustomNodes:   existing.CustomNodes,
	}
	if req.CustomNodes != nil {
		nextStore.CustomNodes = req.CustomNodes
	}
	if err := a.writeSingBoxNodeStore(nextStore); err != nil {
		writeError(w, http.StatusInternalServerError, "write_failed", err.Error())
		return
	}
	if req.Apply || a.singboxConfigMode() == "generated" {
		if err := a.applyManagedSingBoxConfig(r.Context(), req.Restart); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"success": false, "error": err.Error()})
			return
		}
	}
	if user := currentUser(r); user != nil {
		a.audit(user, "singbox.nodes.update", "config", singboxNodesStoreRelPath, true, "")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"node_count":         len(nextStore.collectAllNodes()),
			"subscription_count": len(nextStore.Subscriptions),
			"config_mode":        a.singboxConfigMode(),
		},
	})
}

func (a *App) handleSingBoxSubscriptionRefresh(w http.ResponseWriter, r *http.Request) {
	targetID := strings.TrimSpace(r.PathValue("id"))
	store := a.readSingBoxNodeStore()
	updated := 0
	var errs []string
	for i := range store.Subscriptions {
		if targetID != "all" && store.Subscriptions[i].ID != targetID {
			continue
		}
		nodes, err := a.fetchSingBoxSubscription(r.Context(), store.Subscriptions[i].URL)
		if err != nil {
			store.Subscriptions[i].LastError = err.Error()
			errs = append(errs, fmt.Sprintf("%s: %v", store.Subscriptions[i].Name, err))
			continue
		}
		store.Subscriptions[i].Nodes = nodes
		store.Subscriptions[i].NodeCount = len(nodes)
		store.Subscriptions[i].LastError = ""
		store.Subscriptions[i].UpdatedAt = nowString()
		updated++
	}
	if err := a.writeSingBoxNodeStore(store); err != nil {
		writeError(w, http.StatusInternalServerError, "write_failed", err.Error())
		return
	}
	if a.singboxConfigMode() == "generated" {
		_ = a.applyManagedSingBoxConfig(r.Context(), isTruthy(r.URL.Query().Get("restart")))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": len(errs) == 0,
		"error":   strings.Join(errs, "; "),
		"data": map[string]any{
			"updated":    updated,
			"node_count": len(store.collectAllNodes()),
			"errors":     errs,
		},
	})
}

func (a *App) handleSingBoxRulesGet(w http.ResponseWriter, r *http.Request) {
	_ = a.singboxConfigProtected()
	store := a.readSingBoxRuleStore()
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"proxy_groups": store.ProxyGroups,
			"rules":        store.Rules,
			"rule_sets":    store.RuleSets,
			"final":        store.Final,
			"config_mode":  a.singboxConfigMode(),
			"updated_at":   store.UpdatedAt,
		},
	})
}

func (a *App) handleSingBoxRulesPut(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProxyGroups []SingBoxProxyGroup  `json:"proxy_groups"`
		Rules       []SingBoxRuleItem    `json:"rules"`
		RuleSets    []SingBoxRuleSetItem `json:"rule_sets"`
		Final       string               `json:"final"`
		Restart     bool                 `json:"restart"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	existing := a.readSingBoxRuleStore()
	next := SingBoxRuleStore{
		ProxyGroups: req.ProxyGroups,
		Rules:       req.Rules,
		RuleSets:    req.RuleSets,
		Final:       firstNonEmpty(strings.TrimSpace(req.Final), existing.Final, "Proxies"),
	}
	if next.ProxyGroups == nil {
		next.ProxyGroups = existing.ProxyGroups
	}
	if next.Rules == nil {
		next.Rules = []SingBoxRuleItem{}
	}
	if next.RuleSets == nil {
		next.RuleSets = existing.RuleSets
	}
	for i := range next.Rules {
		if strings.TrimSpace(next.Rules[i].ID) == "" {
			next.Rules[i].ID = fmt.Sprintf("rule-%d", i+1)
		}
	}
	if err := a.writeSingBoxRuleStore(next); err != nil {
		writeError(w, http.StatusInternalServerError, "write_failed", err.Error())
		return
	}
	if a.singboxConfigMode() == "generated" {
		if err := a.applyManagedSingBoxConfig(r.Context(), req.Restart); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"success": false, "error": err.Error()})
			return
		}
	}
	if user := currentUser(r); user != nil {
		a.audit(user, "singbox.rules.update", "config", singboxRulesStoreRelPath, true, "")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"rule_count":     len(next.Rules),
			"rule_set_count": len(next.RuleSets),
			"config_mode":    a.singboxConfigMode(),
		},
	})
}

func (a *App) handleSingBoxRulesExportMihomo(w http.ResponseWriter, r *http.Request) {
	store := a.readSingBoxRuleStore()
	exported := exportSingBoxRulesToMihomo(store.Rules, store.Final)
	var b strings.Builder
	b.WriteString("rules:\n")
	for _, line := range exported {
		b.WriteString("  - ")
		b.WriteString(line)
		b.WriteByte('\n')
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"rules": exported,
			"yaml":  b.String(),
		},
	})
}

func (a *App) handleSingBoxSyncFromMihomo(w http.ResponseWriter, r *http.Request) {
	var req struct {
		FetchSubscriptions bool `json:"fetch_subscriptions"`
		Restart            bool `json:"restart"`
	}
	_ = decodeJSON(r, &req)
	report, err := a.syncSingBoxFromMihomo(r.Context(), req.FetchSubscriptions)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"success": false,
			"error":   err.Error(),
		})
		return
	}
	if a.singboxConfigMode() == "generated" {
		if err := a.applyManagedSingBoxConfig(r.Context(), req.Restart); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"success": false,
				"error":   err.Error(),
				"data":    report,
			})
			return
		}
	}
	if user := currentUser(r); user != nil {
		a.audit(user, "singbox.sync_from_mihomo", "config", singboxActiveConfigRelPath, true, "")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success":     true,
		"data":        report,
		"config_mode": a.singboxConfigMode(),
	})
}

// singboxConnectionsPayload mirrors mihomoConnectionsPayload against the
// sing-box clash_api controller. Both cores expose the same /connections shape,
// so the shared normalizeMihomoConnectionList/filterMihomoConnections helpers
// apply unchanged.
func (a *App) singboxConnectionsPayload(r *http.Request) map[string]any {
	raw, available := a.singboxControllerMap("/connections")
	if !available {
		raw = map[string]any{"connections": []any{}, "downloadTotal": 0, "uploadTotal": 0}
	}
	connections := normalizeMihomoConnectionList(anySlice(raw["connections"]))
	filtered := filterMihomoConnections(connections, r)
	page, limit := 1, len(filtered)
	if r != nil {
		page = queryInt(r, "page", 1)
		limit = queryInt(r, "page_size", queryInt(r, "limit", len(filtered)))
	}
	if limit <= 0 {
		limit = 100
	}
	total := len(filtered)
	start := (page - 1) * limit
	if start > total {
		start = total
	}
	end := start + limit
	if end > total {
		end = total
	}
	items := filtered[start:end]
	return map[string]any{
		"available":     available,
		"connections":   items,
		"items":         items,
		"total":         total,
		"active_count":  len(connections),
		"downloadTotal": numericMapValue(raw, "downloadTotal"),
		"uploadTotal":   numericMapValue(raw, "uploadTotal"),
		"pagination": map[string]any{
			"page": page, "limit": limit, "page_size": limit, "total": total, "total_pages": (total + limit - 1) / limit,
		},
	}
}

func (a *App) handleSingBoxConnections(w http.ResponseWriter, r *http.Request) {
	payload := a.singboxConnectionsPayload(r)
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": payload, "connections": payload["connections"], "items": payload["items"], "pagination": payload["pagination"]})
}

func (a *App) handleSingBoxConnectionsClose(w http.ResponseWriter, r *http.Request) {
	if _, ok, err := a.singboxControllerJSON(http.MethodDelete, "/connections", nil); !ok {
		writeJSON(w, http.StatusOK, map[string]any{"success": false, "error": errString(err, "sing-box controller unavailable"), "data": map[string]any{"closed": false}})
		return
	}
	if user := currentUser(r); user != nil {
		a.audit(user, "singbox.connections.close_all", "singbox", "connections", true, "")
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (a *App) handleSingBoxConnectionClose(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	path := "/connections/" + url.PathEscape(id)
	if _, ok, err := a.singboxControllerJSON(http.MethodDelete, path, nil); !ok {
		writeJSON(w, http.StatusOK, map[string]any{"success": false, "error": errString(err, "sing-box controller unavailable"), "data": map[string]any{"closed": false}})
		return
	}
	if user := currentUser(r); user != nil {
		a.audit(user, "singbox.connection.close", "singbox", id, true, "")
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{"closed": true}})
}

func (a *App) handleSingBoxTraffic(w http.ResponseWriter, r *http.Request) {
	raw, ok := a.singboxControllerFirstLineMap("/traffic", 2*time.Second)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{"up": 0, "down": 0, "upload": 0, "download": 0}})
		return
	}
	up := numericMapValue(raw, "up")
	down := numericMapValue(raw, "down")
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{
		"up":       up,
		"down":     down,
		"upload":   up,
		"download": down,
	}})
}

func (a *App) handleSingBoxProxies(w http.ResponseWriter, r *http.Request) {
	raw, ok := a.singboxControllerMap("/proxies")
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{"proxies": map[string]any{}}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": raw})
}

func (a *App) handleSingBoxProxySwitch(w http.ResponseWriter, r *http.Request) {
	group := strings.TrimSpace(r.PathValue("name"))
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &req); err != nil || strings.TrimSpace(req.Name) == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "proxy name is required")
		return
	}
	body, _ := json.Marshal(map[string]string{"name": strings.TrimSpace(req.Name)})
	path := "/proxies/" + url.PathEscape(group)
	if _, ok, err := a.singboxControllerJSON(http.MethodPut, path, body); !ok {
		writeJSON(w, http.StatusOK, map[string]any{"success": false, "error": errString(err, "sing-box controller unavailable")})
		return
	}
	if user := currentUser(r); user != nil {
		a.audit(user, "singbox.proxy.switch", "singbox", group+" -> "+req.Name, true, "")
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{"group": group, "name": req.Name}})
}
