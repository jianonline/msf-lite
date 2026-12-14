package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const singboxActiveConfigRelPath = "configs/singbox/config.json"

func (a *App) registerSingBoxRoutes(mux *http.ServeMux) {
	for _, prefix := range []string{"/api/v1/singbox", "/api/v1/sing-box"} {
		mux.HandleFunc("GET "+prefix+"/status", a.handleSingBoxStatus)
		mux.HandleFunc("GET "+prefix+"/overview", a.handleSingBoxOverview)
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
		mux.HandleFunc("POST "+prefix+"/nodes/test", a.handleSingBoxNodesTest)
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
		mux.HandleFunc("GET "+prefix+"/proxies/{name}/delay", a.handleSingBoxProxyDelay)
		mux.HandleFunc("GET "+prefix+"/group/{name}/delay", a.handleSingBoxGroupDelay)
		mux.HandleFunc("PUT "+prefix+"/controller-secret", a.handleSingBoxControllerSecretPut)
		mux.HandleFunc("GET "+prefix+"/controller/{path...}", a.handleSingBoxControllerProxy)
		mux.HandleFunc("POST "+prefix+"/controller/{path...}", a.handleSingBoxControllerProxy)
		mux.HandleFunc("PUT "+prefix+"/controller/{path...}", a.handleSingBoxControllerProxy)
		mux.HandleFunc("PATCH "+prefix+"/controller/{path...}", a.handleSingBoxControllerProxy)
		mux.HandleFunc("DELETE "+prefix+"/controller/{path...}", a.handleSingBoxControllerProxy)
	}
}

func (a *App) canManageControllerSecret(r *http.Request) bool {
	if !a.requireAdmin(r) {
		return false
	}
	if identity := currentIdentity(r); identity != nil && identity.AuthType == "api_token" {
		return normalizeTokenScope(identity.TokenScope) == "admin"
	}
	return true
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
	zashboardInstalled := false
	if _, err := os.Stat(filepath.Join(a.DataDir, "configs", "mihomo", "ui", "index.html")); err == nil {
		zashboardInstalled = true
	}
	canManageSecret := a.canManageControllerSecret(r)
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
	data["zashboard_url"] = "/ui/"
	data["zashboard_installed"] = zashboardInstalled
	data["external_controller"] = a.singboxExternalController()
	data["controller_port"] = a.singboxControllerPort()
	data["can_manage_secret"] = canManageSecret
	if canManageSecret {
		data["controller_secret"] = a.singboxEffectiveSecret()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    data,
	})
}

func (a *App) handleSingBoxControllerSecretPut(w http.ResponseWriter, r *http.Request) {
	if !a.canManageControllerSecret(r) {
		writeError(w, http.StatusForbidden, "forbidden", "admin privileges required to update controller secret")
		return
	}
	var req struct {
		Secret  string `json:"secret"`
		Restart *bool  `json:"restart"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	secret := strings.TrimSpace(req.Secret)
	if strings.ContainsAny(secret, "\r\n") {
		writeError(w, http.StatusBadRequest, "bad_request", "controller secret must not contain line breaks")
		return
	}
	if len(secret) > 256 {
		writeError(w, http.StatusBadRequest, "bad_request", "controller secret is too long (max 256 characters)")
		return
	}
	restart := true
	if req.Restart != nil {
		restart = *req.Restart
	}

	a.configApplyMu.Lock()
	defer a.configApplyMu.Unlock()

	a.setSetting(mihomoControllerSecretSettingKey, secret)

	if !a.singboxConfigProtected() {
		if err := a.applyManagedSingBoxConfig(r.Context(), false); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"success": false,
				"error":   err.Error(),
			})
			return
		}
	} else {
		cfg := a.singboxConfigMap()
		experimental, _ := cfg["experimental"].(map[string]any)
		if experimental == nil {
			experimental = map[string]any{}
			cfg["experimental"] = experimental
		}
		clash, _ := experimental["clash_api"].(map[string]any)
		if clash == nil {
			clash = map[string]any{
				"external_controller": "0.0.0.0:9090",
			}
			experimental["clash_api"] = clash
		}
		clash["secret"] = secret
		encoded, err := json.MarshalIndent(cfg, "", "  ")
		if err != nil {
			writeError(w, http.StatusInternalServerError, "encode_failed", err.Error())
			return
		}
		updated := string(encoded) + "\n"
		if err := a.validateSingBoxConfigContent(r.Context(), updated); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"success": false,
				"error":   err.Error(),
			})
			return
		}
		if _, err := a.saveConfigFileWithHistory(singboxActiveConfigRelPath, updated, "update sing-box controller secret", currentUsername(r)); err != nil {
			writeError(w, http.StatusInternalServerError, "save_failed", err.Error())
			return
		}
	}

	restarted := false
	if restart && a.Services != nil && a.Services.Status("singbox").Running {
		if _, err := a.Services.Restart(r.Context(), "singbox"); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"success":           false,
				"error":             "密码已写入配置，但重启 Sing-Box 失败: " + err.Error(),
				"controller_secret": secret,
			})
			return
		}
		restarted = true
	}

	if user := currentUser(r); user != nil {
		detail := "custom"
		if secret == "" {
			detail = "empty"
		}
		a.audit(user, "singbox.controller_secret.update", "config", singboxActiveConfigRelPath, true, detail)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"controller_secret":   secret,
			"external_controller": a.singboxExternalController(),
			"controller_port":     a.singboxControllerPort(),
			"config_mode":         a.singboxConfigMode(),
			"restarted":           restarted,
		},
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
	a.configApplyMu.Lock()
	defer a.configApplyMu.Unlock()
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
	a.configApplyMu.Lock()
	defer a.configApplyMu.Unlock()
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
	var service, filePath, content string
	if err := a.DB.QueryRow(`select service, file_path, content from config_histories where id=?`, id).Scan(&service, &filePath, &content); err != nil {
		writeError(w, http.StatusNotFound, "not_found", "history entry not found")
		return
	}
	cleanPath := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(filePath)), "/")
	if service != "singbox" && !strings.HasPrefix(cleanPath, "configs/singbox/") {
		writeError(w, http.StatusBadRequest, "bad_request", "history entry is not a sing-box config")
		return
	}
	rel, err := a.resolveSingBoxConfigRelPath(filePath)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	a.configApplyMu.Lock()
	defer a.configApplyMu.Unlock()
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
	a.configApplyMu.Lock()
	defer a.configApplyMu.Unlock()
	a.setSingBoxConfigMode(mode)
	if mode == "generated" {
		if err := a.applyManagedSingBoxConfigWithForce(r.Context(), req.Restart, true); err != nil {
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
	a.configApplyMu.Lock()
	defer a.configApplyMu.Unlock()
	existing := a.readSingBoxNodeStore()
	byURL := map[string]SingBoxSubscription{}
	for _, s := range existing.Subscriptions {
		byURL[strings.TrimSpace(s.URL)] = s
	}
	nextSubs := make([]SingBoxSubscription, 0, len(req.Subscriptions))
	usedIDs := map[string]bool{}
	for i, s := range req.Subscriptions {
		u := strings.TrimSpace(s.URL)
		if u == "" {
			continue
		}
		if err := validateSingBoxSubscriptionURL(u); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_subscription_url", fmt.Sprintf("订阅 %q 地址无效: %v", firstNonEmpty(strings.TrimSpace(s.Name), s.ID, u), err))
			return
		}
		id := sanitizeRuleSetTag(firstNonEmpty(s.ID, s.Name, fmt.Sprintf("sub-%d", i+1)))
		if id == "" {
			id = fmt.Sprintf("sub-%d", i+1)
		}
		baseID := id
		for suffix := 2; usedIDs[id]; suffix++ {
			id = fmt.Sprintf("%s-%d", baseID, suffix)
		}
		usedIDs[id] = true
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
	snapshot := a.readSingBoxNodeStore()
	type refreshOutcome struct {
		nodes []map[string]any
		err   error
	}
	outcomes := map[string]refreshOutcome{}
	for _, sub := range snapshot.Subscriptions {
		if targetID != "all" && sub.ID != targetID {
			continue
		}
		nodes, err := a.fetchSingBoxSubscription(r.Context(), sub.URL)
		outcomes[sub.ID] = refreshOutcome{nodes: nodes, err: err}
	}

	a.configApplyMu.Lock()
	defer a.configApplyMu.Unlock()
	store := a.readSingBoxNodeStore()
	updated := 0
	var errs []string
	for i := range store.Subscriptions {
		outcome, matched := outcomes[store.Subscriptions[i].ID]
		if !matched {
			continue
		}
		if outcome.err != nil {
			store.Subscriptions[i].LastError = outcome.err.Error()
			errs = append(errs, fmt.Sprintf("%s: %v", store.Subscriptions[i].Name, outcome.err))
			continue
		}
		store.Subscriptions[i].Nodes = outcome.nodes
		store.Subscriptions[i].NodeCount = len(outcome.nodes)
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
	a.configApplyMu.Lock()
	defer a.configApplyMu.Unlock()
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
	a.configApplyMu.Lock()
	defer a.configApplyMu.Unlock()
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

func (a *App) handleSingBoxOverview(w http.ResponseWriter, r *http.Request) {
	status := a.enhancedServiceStatus("singbox")
	traffic, trafficOK := a.singboxControllerFirstLineMap("/traffic", 1500*time.Millisecond)
	conns, connsOK := a.singboxControllerMap("/connections")
	up := numericMapValue(traffic, "up")
	down := numericMapValue(traffic, "down")
	connList := anySlice(conns["connections"])
	downloadTotal := numericMapValue(conns, "downloadTotal")
	uploadTotal := numericMapValue(conns, "uploadTotal")
	stats := map[string]any{
		"running":            status["running"],
		"available":          trafficOK || connsOK,
		"active_connections": len(connList),
		"activeConnections":  len(connList),
		"download_speed":     down,
		"downloadSpeed":      down,
		"upload_speed":       up,
		"uploadSpeed":        up,
		"downloadTotal":      downloadTotal,
		"uploadTotal":        uploadTotal,
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"service":            status,
			"running":            status["running"],
			"available":          trafficOK || connsOK,
			"active_connections": len(connList),
			"activeConnections":  len(connList),
			"download_speed":     down,
			"downloadSpeed":      down,
			"upload_speed":       up,
			"uploadSpeed":        up,
			"downloadTotal":      downloadTotal,
			"uploadTotal":        uploadTotal,
			"stats":              stats,
		},
	})
}

// tcpPingServer measures TCP handshake RTT to server:port without using ICMP
// echo, so protocols or servers that drop ICMP (such as AnyTLS / relay nodes)
// can still be reliably probed.
func tcpPingServer(ctx context.Context, server string, port int, timeout time.Duration) (int, error) {
	server = strings.TrimSpace(server)
	if server == "" || port <= 0 || port > 65535 {
		return 0, fmt.Errorf("invalid node address %s:%d", server, port)
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	dialer := &net.Dialer{Timeout: timeout}
	start := time.Now()
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(server, strconv.Itoa(port)))
	if err != nil {
		return 0, err
	}
	_ = conn.Close()
	ms := int(time.Since(start).Milliseconds())
	if ms < 1 {
		ms = 1
	}
	return ms, nil
}

type singboxNodeTarget struct {
	Tag    string
	Type   string
	Server string
	Port   int
}

func (a *App) singboxNodeTargetMap() map[string]singboxNodeTarget {
	nodes := a.readSingBoxNodeStore().collectAllNodes()
	out := make(map[string]singboxNodeTarget, len(nodes))
	for _, n := range nodes {
		tag := strings.TrimSpace(fmtAny(n["tag"]))
		if tag == "" {
			continue
		}
		out[tag] = singboxNodeTarget{
			Tag:    tag,
			Type:   strings.TrimSpace(fmtAny(n["type"])),
			Server: strings.TrimSpace(fmtAny(n["server"])),
			Port:   parseProxyPort(fmtAny(n["server_port"]), 0),
		}
	}
	// Also inspect active config.json outbounds in case the user is in custom mode.
	cfg := a.singboxConfigMap()
	if list, ok := cfg["outbounds"].([]any); ok {
		for _, item := range list {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			tag := strings.TrimSpace(fmtAny(m["tag"]))
			server := strings.TrimSpace(fmtAny(m["server"]))
			port := parseProxyPort(fmtAny(m["server_port"]), 0)
			if tag == "" || server == "" || port <= 0 {
				continue
			}
			if _, exists := out[tag]; !exists {
				out[tag] = singboxNodeTarget{
					Tag:    tag,
					Type:   strings.TrimSpace(fmtAny(m["type"])),
					Server: server,
					Port:   port,
				}
			}
		}
	}
	return out
}

func normalizeSingBoxTestMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "tcp", "tcp_ping", "tcping":
		return "tcp"
	case "url", "url_test", "urltest", "http":
		return "url"
	default:
		return "auto"
	}
}

func (a *App) singboxProbeNode(ctx context.Context, name, mode, testURL string, timeoutMS int, targets map[string]singboxNodeTarget) map[string]any {
	mode = normalizeSingBoxTestMode(mode)
	if strings.TrimSpace(testURL) == "" {
		testURL = defaultMihomoProxyTestURL
	}
	if timeoutMS < minMihomoProxyTimeout {
		timeoutMS = defaultMihomoProxyTimeout
	}
	if timeoutMS > maxMihomoProxyTimeout {
		timeoutMS = maxMihomoProxyTimeout
	}
	timeout := time.Duration(timeoutMS) * time.Millisecond
	target := targets[name]

	result := map[string]any{
		"tag":         name,
		"name":        name,
		"type":        target.Type,
		"server":      target.Server,
		"server_port": target.Port,
		"url":         testURL,
		"tested_at":   time.Now().UTC().Format(time.RFC3339Nano),
	}

	runURLTest := func() (int, error) {
		q := url.Values{}
		q.Set("url", testURL)
		q.Set("timeout", strconv.Itoa(timeoutMS))
		path := "/proxies/" + url.PathEscape(name) + "/delay?" + q.Encode()
		raw, ok, err := a.singboxControllerJSONContext(ctx, http.MethodGet, path, nil, timeout+mihomoProxyTimeoutMargin)
		if !ok {
			if err != nil {
				return 0, err
			}
			return 0, fmt.Errorf("sing-box controller unavailable")
		}
		if d, convErr := structuredIntValue(mihomoDelayValue(raw)); convErr == nil && d > 0 {
			return d, nil
		}
		return 0, fmt.Errorf("url test returned no latency")
	}

	if mode == "url" || mode == "auto" {
		if delay, err := runURLTest(); err == nil && delay > 0 {
			result["delay"] = delay
			result["alive"] = true
			result["method"] = "url_test"
			return result
		} else if mode == "url" {
			result["delay"] = 0
			result["alive"] = false
			result["method"] = "url_test"
			result["error"] = err.Error()
			return result
		}
	}

	if ctx.Err() != nil {
		result["delay"] = 0
		result["alive"] = false
		result["method"] = "cancelled"
		result["error"] = ctx.Err().Error()
		return result
	}

	// TCP Ping path (explicit mode=tcp or auto fallback when URL Test / core is unavailable).
	if target.Server != "" && target.Port > 0 {
		delay, err := tcpPingServer(ctx, target.Server, target.Port, timeout)
		if err == nil && delay > 0 {
			result["delay"] = delay
			result["alive"] = true
			result["method"] = "tcp_ping"
			return result
		}
		result["delay"] = 0
		result["alive"] = false
		result["method"] = "tcp_ping"
		if err != nil {
			result["error"] = err.Error()
		}
		return result
	}

	result["delay"] = 0
	result["alive"] = false
	result["method"] = "tcp_ping"
	result["error"] = "node server/port not found for TCP ping"
	return result
}

func (a *App) handleSingBoxProxyDelay(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "proxy name is required")
		return
	}
	q := r.URL.Query()
	mode := normalizeSingBoxTestMode(q.Get("mode"))
	testURL := firstNonEmpty(strings.TrimSpace(q.Get("url")), defaultMihomoProxyTestURL)
	timeoutMS := normalizeMihomoProxyTimeout(q.Get("timeout"))
	targets := a.singboxNodeTargetMap()
	res := a.singboxProbeNode(r.Context(), name, mode, testURL, timeoutMS, targets)
	alive, _ := res["alive"].(bool)
	if !alive {
		writeJSON(w, http.StatusOK, map[string]any{
			"success": false,
			"error":   firstNonEmpty(fmtAny(res["error"]), "delay test failed"),
			"data":    res,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    res,
	})
}

func (a *App) handleSingBoxGroupDelay(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "group name is required")
		return
	}
	q := r.URL.Query()
	testURL := firstNonEmpty(strings.TrimSpace(q.Get("url")), defaultMihomoProxyTestURL)
	timeoutMS := normalizeMihomoProxyTimeout(q.Get("timeout"))
	params := url.Values{}
	params.Set("url", testURL)
	params.Set("timeout", strconv.Itoa(timeoutMS))
	path := "/group/" + url.PathEscape(name) + "/delay?" + params.Encode()
	raw, ok, err := a.singboxControllerJSONContext(r.Context(), http.MethodGet, path, nil, time.Duration(timeoutMS)*time.Millisecond+mihomoProxyTimeoutMargin)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{
			"success": false,
			"error":   errString(err, "sing-box controller unavailable"),
			"data":    map[string]any{"group": name, "delays": map[string]any{}},
		})
		return
	}
	delays := mihomoDelayValues(raw)
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"group":     name,
			"delays":    delays,
			"method":    "url_test",
			"url":       testURL,
			"tested_at": time.Now().UTC().Format(time.RFC3339Nano),
			"raw":       raw,
		},
	})
}

func (a *App) handleSingBoxNodesTest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Tags    []string `json:"tags"`
		Mode    string   `json:"mode"`    // url | tcp | auto
		URL     string   `json:"url"`     // default https://www.gstatic.com/generate_204
		Timeout int      `json:"timeout"` // ms, default 5000
	}
	_ = decodeJSON(r, &req)
	mode := normalizeSingBoxTestMode(req.Mode)
	testURL := firstNonEmpty(strings.TrimSpace(req.URL), defaultMihomoProxyTestURL)
	timeoutMS := req.Timeout
	if timeoutMS <= 0 {
		timeoutMS = defaultMihomoProxyTimeout
	}
	timeoutMS = normalizeMihomoProxyTimeout(strconv.Itoa(timeoutMS))

	targets := a.singboxNodeTargetMap()
	tags := req.Tags
	if len(tags) == 0 {
		nodes := a.readSingBoxNodeStore().collectAllNodes()
		tags = make([]string, 0, len(nodes))
		for _, n := range nodes {
			if tag := strings.TrimSpace(fmtAny(n["tag"])); tag != "" {
				tags = append(tags, tag)
			}
		}
	}

	ctx := r.Context()
	results := make([]map[string]any, len(tags))
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, tag := range tags {
		wg.Add(1)
		go func(idx int, nodeTag string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results[idx] = map[string]any{
					"tag":    nodeTag,
					"name":   nodeTag,
					"delay":  0,
					"alive":  false,
					"method": "cancelled",
					"error":  ctx.Err().Error(),
				}
				return
			}
			results[idx] = a.singboxProbeNode(ctx, nodeTag, mode, testURL, timeoutMS, targets)
		}(i, tag)
	}
	wg.Wait()

	aliveCount := 0
	for _, item := range results {
		if ok, _ := item["alive"].(bool); ok {
			aliveCount++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"results": results,
			"summary": map[string]any{
				"total":  len(results),
				"alive":  aliveCount,
				"failed": len(results) - aliveCount,
				"mode":   mode,
				"url":    testURL,
			},
		},
	})
}

func (a *App) handleSingBoxControllerProxy(w http.ResponseWriter, r *http.Request) {
	target, err := url.Parse(a.singboxControllerBase())
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"success": false, "error": err.Error()})
		return
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	orig := r.URL.Path
	controllerPath := "/" + strings.TrimPrefix(r.PathValue("path"), "/")
	r.URL.Path = controllerPath
	r.URL.RawPath = ""
	proxy.Director = func(req *http.Request) {
		req.URL.Scheme = target.Scheme
		req.URL.Host = target.Host
		req.URL.Path = controllerPath
		req.URL.RawPath = ""
		query := req.URL.Query()
		query.Del("token")
		req.URL.RawQuery = query.Encode()
		req.Host = target.Host
		req.Header.Del("Authorization")
		if secret := a.singboxSecret(); secret != "" {
			req.Header.Set("Authorization", "Bearer "+secret)
		}
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		writeJSON(w, http.StatusBadGateway, map[string]any{"success": false, "error": err.Error()})
	}
	proxy.ServeHTTP(w, r)
	r.URL.Path = orig
}
