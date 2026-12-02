package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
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
		mux.HandleFunc("POST "+prefix+"/validate", a.handleSingBoxValidate)
		mux.HandleFunc("GET "+prefix+"/logs", a.handleSingBoxLogs)
	}
}

func (a *App) handleSingBoxStatus(w http.ResponseWriter, r *http.Request) {
	data := a.enhancedServiceStatus("singbox")
	data["active_core"] = a.activeProxyCore()
	data["is_active"] = a.activeProxyCore() == "singbox"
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
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"path":    rel,
		"content": content,
		"data": map[string]any{
			"path":    rel,
			"content": content,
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
		Content string `json:"content"`
		Comment string `json:"comment"`
		Restart bool   `json:"restart"`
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
	restarted := false
	if (req.Restart || isTruthy(r.URL.Query().Get("restart"))) && a.Services.Status("singbox").Running {
		if _, err := a.Services.Restart(r.Context(), "singbox"); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"success":    false,
				"error":      "saved but restart failed: " + err.Error(),
				"history_id": historyID,
			})
			return
		}
		restarted = true
	}
	if user := currentUser(r); user != nil {
		a.audit(user, "config.update", "config", rel, true, "")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success":    true,
		"path":       rel,
		"history_id": historyID,
		"restarted":  restarted,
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
	if a.Services.Status("singbox").Running {
		_, _ = a.Services.Restart(r.Context(), "singbox")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"config":     singboxActiveConfigRelPath,
			"history_id": historyID,
			"status":     a.Services.Status("singbox").Status,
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
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"id":         id,
			"history_id": newID,
			"path":       rel,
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
	out, runErr := exec.CommandContext(checkCtx, bin, "check", "-c", tmpPath).CombinedOutput()
	if runErr != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = runErr.Error()
		}
		return fmt.Errorf("sing-box check failed: %s", msg)
	}
	return nil
}
