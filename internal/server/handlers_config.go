package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

func (a *App) handleConfigTree(w http.ResponseWriter, r *http.Request) {
	root := r.URL.Query().Get("path")
	if root == "" {
		root = "configs"
	}
	// Configuration trees contain generated rule and provider directories that
	// can be deeper than the old four-level UI limit. Symlinked directories are
	// treated as files by fileTree, so a generous finite depth remains safe.
	nodes, err := a.fileTree(root, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "path_error", err.Error())
		return
	}
	absolutePath, _ := a.safePath(root)
	writeJSON(w, http.StatusOK, map[string]any{
		"success":       true,
		"root":          root,
		"absolute_path": absolutePath,
		"tree":          nodes,
		"data":          nodes,
	})
}

func (a *App) handleConfigFile(w http.ResponseWriter, r *http.Request) {
	rel := normalizeConfigRel(r.URL.Query().Get("path"))
	content, err := a.readTextFile(rel)
	if err != nil {
		writeError(w, http.StatusBadRequest, "read_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "path": rel, "content": content})
}

func (a *App) handleConfigFilePut(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path     string `json:"path"`
		FilePath string `json:"file_path"`
		Content  string `json:"content"`
		Comment  string `json:"comment"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if req.Path == "" {
		req.Path = req.FilePath
	}
	req.Path = normalizeConfigRel(req.Path)
	if rejectMihomoRuntimeConfigMutation(w, req.Path) {
		return
	}
	if req.Path == singboxActiveConfigRelPath {
		if err := a.validateSingBoxConfigContent(r.Context(), req.Content); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_config", err.Error())
			return
		}
		a.configApplyMu.Lock()
		defer a.configApplyMu.Unlock()
	}
	historyID, err := a.saveConfigFileWithHistory(req.Path, req.Content, req.Comment, currentUsername(r))
	if err != nil {
		writeError(w, http.StatusBadRequest, "write_failed", err.Error())
		return
	}
	if req.Path == singboxActiveConfigRelPath {
		a.setSingBoxConfigMode("custom")
	}
	result := configWriteResult(req.Path, historyID)
	result["success"] = true
	writeJSON(w, http.StatusOK, result)
}

func (a *App) handleConfigFileCreate(w http.ResponseWriter, r *http.Request) {
	a.handleConfigFilePut(w, r)
}

func (a *App) handleConfigFileDelete(w http.ResponseWriter, r *http.Request) {
	rel := normalizeConfigRel(r.URL.Query().Get("path"))
	cleanRel := filepath.ToSlash(filepath.Clean(rel))
	if rel == "" || cleanRel == "." || cleanRel == "/" || cleanRel == "configs" || cleanRel == "logs" || cleanRel == "backups" {
		writeError(w, http.StatusBadRequest, "path_error", "cannot delete root or top-level directory")
		return
	}
	if rejectMihomoRuntimeConfigMutation(w, rel) {
		return
	}
	if a.rejectAppliedMihomoUserConfigRemoval(w, rel) {
		return
	}
	path, err := a.safePath(rel)
	if err != nil {
		writeError(w, http.StatusBadRequest, "path_error", err.Error())
		return
	}
	if filepath.Clean(path) == filepath.Clean(a.DataDir) {
		writeError(w, http.StatusBadRequest, "path_error", "cannot delete data directory")
		return
	}
	historyID := int64(0)
	if old, err := os.ReadFile(path); err == nil {
		historyID = a.createConfigHistory(serviceFromPath(rel), rel, string(old), "auto backup before delete", currentUsername(r))
	}
	if err := os.RemoveAll(path); err != nil {
		writeError(w, http.StatusBadRequest, "delete_failed", err.Error())
		return
	}
	result := configWriteResult(rel, historyID)
	result["success"] = true
	writeJSON(w, http.StatusOK, result)
}

func (a *App) handleConfigDirectory(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	req.Path = normalizeConfigRel(req.Path)
	path, err := a.safePath(req.Path)
	if err != nil {
		writeError(w, http.StatusBadRequest, "path_error", err.Error())
		return
	}
	if err := os.MkdirAll(path, 0755); err != nil {
		writeError(w, http.StatusBadRequest, "mkdir_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (a *App) handleConfigCopy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Source     string `json:"source"`
		Target     string `json:"target"`
		SourcePath string `json:"source_path"`
		TargetPath string `json:"target_path"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if req.Source == "" {
		req.Source = req.SourcePath
	}
	if req.Target == "" {
		req.Target = req.TargetPath
	}
	req.Source = normalizeConfigRel(req.Source)
	req.Target = normalizeConfigRel(req.Target)
	if rejectMihomoRuntimeConfigMutation(w, req.Target) {
		return
	}
	src, err := a.safePath(req.Source)
	if err != nil {
		writeError(w, http.StatusBadRequest, "path_error", err.Error())
		return
	}
	dst, err := a.safePath(req.Target)
	if err != nil {
		writeError(w, http.StatusBadRequest, "path_error", err.Error())
		return
	}
	info, err := os.Stat(src)
	if err != nil {
		writeError(w, http.StatusBadRequest, "copy_failed", err.Error())
		return
	}
	if info.IsDir() {
		writeError(w, http.StatusBadRequest, "copy_failed", "cannot copy a directory")
		return
	}
	historyID := int64(0)
	if old, err := os.ReadFile(dst); err == nil {
		historyID = a.createConfigHistory(serviceFromPath(req.Target), req.Target, string(old), "auto backup before copy overwrite", currentUsername(r))
	}
	if a.isAppliedMihomoUserConfigRel(req.Target) {
		b, err := os.ReadFile(src)
		if err != nil {
			writeError(w, http.StatusBadRequest, "copy_failed", err.Error())
			return
		}
		validation := a.validateMihomoConfigContent(string(b))
		if !validation.Valid {
			writeError(w, http.StatusBadRequest, "copy_failed", validation.Error)
			return
		}
	}
	if err := copyFile(src, dst, info.Mode()); err != nil {
		writeError(w, http.StatusBadRequest, "copy_failed", err.Error())
		return
	}
	if a.isAppliedMihomoUserConfigRel(req.Target) {
		content, err := a.readTextFile(req.Target)
		if err != nil {
			writeError(w, http.StatusBadRequest, "copy_failed", err.Error())
			return
		}
		if err := a.syncMihomoActiveConfigFromAppliedUserConfig(req.Target, content, currentUsername(r)); err != nil {
			writeError(w, http.StatusBadRequest, "copy_failed", err.Error())
			return
		}
	}
	result := configWriteResult(req.Target, historyID)
	result["success"] = true
	writeJSON(w, http.StatusOK, result)
}

func (a *App) handleConfigRename(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Source  string `json:"source"`
		Target  string `json:"target"`
		OldPath string `json:"old_path"`
		NewPath string `json:"new_path"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if req.Source == "" {
		req.Source = req.OldPath
	}
	if req.Target == "" {
		req.Target = req.NewPath
	}
	req.Source = normalizeConfigRel(req.Source)
	req.Target = normalizeConfigRel(req.Target)
	for _, rel := range []string{req.Source, req.Target} {
		cleanRel := filepath.ToSlash(filepath.Clean(rel))
		if rel == "" || cleanRel == "." || cleanRel == "/" || cleanRel == "configs" || cleanRel == "logs" || cleanRel == "backups" {
			writeError(w, http.StatusBadRequest, "path_error", "cannot rename root or top-level directory")
			return
		}
	}
	if rejectMihomoRuntimeConfigMutation(w, req.Source) || rejectMihomoRuntimeConfigMutation(w, req.Target) {
		return
	}
	if a.rejectAppliedMihomoUserConfigRemoval(w, req.Source) {
		return
	}
	src, err := a.safePath(req.Source)
	if err != nil {
		writeError(w, http.StatusBadRequest, "path_error", err.Error())
		return
	}
	dst, err := a.safePath(req.Target)
	if err != nil {
		writeError(w, http.StatusBadRequest, "path_error", err.Error())
		return
	}
	if filepath.Clean(src) == filepath.Clean(a.DataDir) || filepath.Clean(dst) == filepath.Clean(a.DataDir) {
		writeError(w, http.StatusBadRequest, "path_error", "cannot rename data directory")
		return
	}
	if a.isAppliedMihomoUserConfigRel(req.Target) {
		b, err := os.ReadFile(src)
		if err != nil {
			writeError(w, http.StatusBadRequest, "rename_failed", err.Error())
			return
		}
		validation := a.validateMihomoConfigContent(string(b))
		if !validation.Valid {
			writeError(w, http.StatusBadRequest, "rename_failed", validation.Error)
			return
		}
	}
	historyID := int64(0)
	if old, err := os.ReadFile(dst); err == nil {
		historyID = a.createConfigHistory(serviceFromPath(req.Target), req.Target, string(old), "auto backup before rename overwrite", currentUsername(r))
	}
	if err := os.Rename(src, dst); err != nil {
		writeError(w, http.StatusBadRequest, "rename_failed", err.Error())
		return
	}
	if a.isAppliedMihomoUserConfigRel(req.Target) {
		content, err := a.readTextFile(req.Target)
		if err != nil {
			writeError(w, http.StatusBadRequest, "rename_failed", err.Error())
			return
		}
		if err := a.syncMihomoActiveConfigFromAppliedUserConfig(req.Target, content, currentUsername(r)); err != nil {
			writeError(w, http.StatusBadRequest, "rename_failed", err.Error())
			return
		}
	}
	result := configWriteResult(req.Target, historyID)
	result["success"] = true
	result["old_path"] = req.Source
	result["new_path"] = req.Target
	writeJSON(w, http.StatusOK, result)
}

func (a *App) handleConfigValidate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path     string `json:"path"`
		Service  string `json:"service"`
		FilePath string `json:"file_path"`
		Content  string `json:"content"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if req.Path == "" {
		req.Path = req.FilePath
	}
	if req.Path == "" && req.Service != "" {
		req.Path = defaultServiceConfigRel(a.resolveServiceName(req.Service))
	}
	req.Path = normalizeConfigRel(req.Path)
	if req.Content == "" && req.Path != "" {
		req.Content, _ = a.readTextFile(req.Path)
	}
	if strings.HasSuffix(req.Path, ".yaml") || strings.HasSuffix(req.Path, ".yml") {
		var v any
		if err := yaml.Unmarshal([]byte(req.Content), &v); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"success": true, "valid": false, "error": err.Error()})
			return
		}
	}
	if strings.HasSuffix(req.Path, ".json") {
		var v any
		if err := json.Unmarshal([]byte(req.Content), &v); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"success": true, "valid": false, "error": err.Error()})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "valid": true})
}

func (a *App) handleConfigDownload(w http.ResponseWriter, r *http.Request) {
	rel := normalizeConfigRel(r.URL.Query().Get("path"))
	path, err := a.safePath(rel)
	if err != nil {
		writeError(w, http.StatusBadRequest, "path_error", err.Error())
		return
	}
	serveLocalFile(w, r, path)
}

const maxConfigUploadSize = 64 << 20

func (a *App) handleConfigUpload(w http.ResponseWriter, r *http.Request) {
	rel := normalizeConfigRel(r.URL.Query().Get("path"))
	r.Body = http.MaxBytesReader(w, r.Body, maxConfigUploadSize+(1<<20))
	if strings.Contains(r.Header.Get("Content-Type"), "multipart/form-data") {
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			writeError(w, http.StatusBadRequest, "bad_upload", err.Error())
			return
		}
		defer func() {
			if r.MultipartForm != nil {
				_ = r.MultipartForm.RemoveAll()
			}
		}()
		if rel == "" {
			rel = normalizeConfigRel(r.FormValue("path"))
		}
		file, header, err := r.FormFile("file")
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad_upload", err.Error())
			return
		}
		defer file.Close()
		if rel == "" {
			rel = filepath.ToSlash(filepath.Join("configs", header.Filename))
		}
		rel = normalizeConfigRel(rel)
		if rejectMihomoRuntimeConfigMutation(w, rel) {
			return
		}
		path, err := a.safePath(rel)
		if err != nil {
			writeError(w, http.StatusBadRequest, "path_error", err.Error())
			return
		}
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			writeError(w, http.StatusInternalServerError, "mkdir_failed", err.Error())
			return
		}
		b, err := io.ReadAll(io.LimitReader(file, maxConfigUploadSize+1))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "upload_failed", err.Error())
			return
		}
		if len(b) > maxConfigUploadSize {
			writeError(w, http.StatusBadRequest, "too_large", "uploaded config file is too large")
			return
		}
		historyID, err := a.saveConfigFileWithHistory(rel, string(b), "auto backup before upload", currentUsername(r))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "upload_failed", err.Error())
			return
		}
		result := configWriteResult(rel, historyID)
		result["success"] = true
		result["path"] = rel
		writeJSON(w, http.StatusOK, result)
		return
	}
	if rel == "" {
		rel = "configs/uploaded-" + strconv.FormatInt(time.Now().Unix(), 10)
	}
	rel = normalizeConfigRel(rel)
	if rejectMihomoRuntimeConfigMutation(w, rel) {
		return
	}
	path, err := a.safePath(rel)
	if err != nil {
		writeError(w, http.StatusBadRequest, "path_error", err.Error())
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		writeError(w, http.StatusInternalServerError, "mkdir_failed", err.Error())
		return
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, maxConfigUploadSize+1))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "upload_failed", err.Error())
		return
	}
	if len(b) > maxConfigUploadSize {
		writeError(w, http.StatusBadRequest, "too_large", "uploaded config file is too large")
		return
	}
	historyID, err := a.saveConfigFileWithHistory(rel, string(b), "auto backup before upload", currentUsername(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "upload_failed", err.Error())
		return
	}
	result := configWriteResult(rel, historyID)
	result["success"] = true
	result["path"] = rel
	writeJSON(w, http.StatusOK, result)
}

func (a *App) handleHistoryCreate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Service  string `json:"service"`
		Path     string `json:"path"`
		FilePath string `json:"file_path"`
		Content  string `json:"content"`
		Comment  string `json:"comment"`
		IsStable bool   `json:"is_stable"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if req.Path == "" {
		req.Path = req.FilePath
	}
	req.Path = normalizeConfigRel(req.Path)
	if req.Path == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "path required")
		return
	}
	if req.Service == "" {
		req.Service = serviceFromPath(req.Path)
	}
	if req.Content == "" {
		req.Content, _ = a.readTextFile(req.Path)
	}
	user := "system"
	if u := currentUser(r); u != nil {
		user = u.Username
	}
	now := nowString()
	res, err := a.DB.Exec(`insert into config_histories(service,file_path,content,comment,is_stable,created_by,created_at,updated_at) values(?,?,?,?,?,?,?,?)`,
		req.Service, req.Path, req.Content, req.Comment, req.IsStable, user, now, now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	id, _ := res.LastInsertId()
	writeJSON(w, http.StatusCreated, map[string]any{"success": true, "id": id})
}

func (a *App) handleHistory(w http.ResponseWriter, r *http.Request) {
	conds := []string{"deleted_at is null"}
	args := []any{}
	if service := strings.TrimSpace(r.URL.Query().Get("service")); service != "" && service != "all" {
		conds = append(conds, "service=?")
		args = append(args, normalizeServiceName(service))
	}
	if path := strings.TrimSpace(firstNonEmpty(r.URL.Query().Get("path"), r.URL.Query().Get("file_path"))); path != "" {
		conds = append(conds, "file_path like ?")
		args = append(args, "%"+normalizeConfigRel(path)+"%")
	}
	if keyword := strings.TrimSpace(firstNonEmpty(r.URL.Query().Get("keyword"), r.URL.Query().Get("search"), r.URL.Query().Get("q"))); keyword != "" {
		conds = append(conds, "(file_path like ? or comment like ? or created_by like ?)")
		like := "%" + keyword + "%"
		args = append(args, like, like, like)
	}
	if stable := strings.TrimSpace(firstNonEmpty(r.URL.Query().Get("stable"), r.URL.Query().Get("is_stable"))); stable != "" && stable != "all" {
		conds = append(conds, "is_stable=?")
		args = append(args, stable == "1" || strings.EqualFold(stable, "true"))
	}
	where := strings.Join(conds, " and ")
	countQuery := `select count(*) from config_histories where ` + where
	var total int
	_ = a.DB.QueryRow(countQuery, args...).Scan(&total)
	page, pageSize := pageParams(r, 50)
	query := `select id,service,file_path,comment,is_stable,created_by,created_at from config_histories where ` + where + ` order by id desc limit ? offset ?`
	queryArgs := append(args, pageSize, (page-1)*pageSize)
	rows, err := a.DB.Query(query, queryArgs...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id int64
		var service, path, comment, by, created string
		var stable bool
		_ = rows.Scan(&id, &service, &path, &comment, &stable, &by, &created)
		items = append(items, map[string]any{"id": id, "service": service, "file_path": path, "comment": comment, "is_stable": stable, "created_by": by, "created_at": created})
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": items, "items": items, "histories": items, "pagination": pagination(page, pageSize, total), "meta": map[string]any{"pagination": pagination(page, pageSize, total)}})
}

func (a *App) handleHistoryGet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var item = map[string]any{}
	var content, service, path, comment, by, created string
	var stable bool
	err := a.DB.QueryRow(`select service,file_path,content,comment,is_stable,created_by,created_at from config_histories where id=? and deleted_at is null`, id).Scan(&service, &path, &content, &comment, &stable, &by, &created)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "history not found")
		return
	}
	item["id"] = id
	item["service"] = service
	item["file_path"] = path
	item["content"] = content
	item["comment"] = comment
	item["is_stable"] = stable
	item["created_by"] = by
	item["created_at"] = created
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": item})
}

func (a *App) handleHistoryRollback(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var path, content string
	err := a.DB.QueryRow(`select file_path,content from config_histories where id=? and deleted_at is null`, id).Scan(&path, &content)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "history not found")
		return
	}
	path = normalizeConfigRel(path)
	if rejectMihomoRuntimeConfigMutation(w, path) {
		return
	}
	if path == singboxActiveConfigRelPath {
		if err := a.validateSingBoxConfigContent(r.Context(), content); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_config", err.Error())
			return
		}
		a.configApplyMu.Lock()
		defer a.configApplyMu.Unlock()
	}
	historyID, err := a.saveConfigFileWithHistory(path, content, "auto backup before rollback to history "+id, currentUsername(r))
	if err != nil {
		writeError(w, http.StatusBadRequest, "rollback_failed", err.Error())
		return
	}
	if path == singboxActiveConfigRelPath {
		a.setSingBoxConfigMode("custom")
	}
	result := configWriteResult(path, historyID)
	result["success"] = true
	result["rolled_back_to"] = id
	writeJSON(w, http.StatusOK, result)
}

func (a *App) handleHistoryStar(w http.ResponseWriter, r *http.Request) {
	_, err := a.DB.Exec(`update config_histories set is_stable = not is_stable where id=? and deleted_at is null`, r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "star_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (a *App) handleHistoryDelete(w http.ResponseWriter, r *http.Request) {
	_, err := a.DB.Exec(`update config_histories set deleted_at=? where id=?`, time.Now(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "delete_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (a *App) handleHistoryCompare(w http.ResponseWriter, r *http.Request) {
	leftID := firstNonEmpty(r.URL.Query().Get("from"), r.URL.Query().Get("left"), r.URL.Query().Get("id1"))
	rightID := firstNonEmpty(r.URL.Query().Get("to"), r.URL.Query().Get("right"), r.URL.Query().Get("id2"))
	leftContent, leftLabel := a.historyContentForCompare(leftID, r.URL.Query().Get("path"))
	rightContent, rightLabel := a.historyContentForCompare(rightID, r.URL.Query().Get("path"))
	diff := simpleUnifiedDiff(leftLabel, rightLabel, leftContent, rightContent)
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "diff": diff, "data": map[string]any{"diff": diff, "left": leftLabel, "right": rightLabel}})
}

func (a *App) handleConfigBackup(w http.ResponseWriter, r *http.Request) {
	root := filepath.Join(a.DataDir, "configs")
	name := "configs-" + time.Now().Format("20060102-150405") + ".zip"
	rel := filepath.ToSlash(filepath.Join("backups", name))
	path, err := a.safePath(rel)
	if err != nil {
		writeError(w, http.StatusBadRequest, "path_error", err.Error())
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		writeError(w, http.StatusInternalServerError, "mkdir_failed", err.Error())
		return
	}
	size, err := zipDirToFile(root, path)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "backup_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{"name": name, "path": rel, "size": size, "created_at": nowString()}})
}

func (a *App) handleConfigBackups(w http.ResponseWriter, r *http.Request) {
	dir, err := a.safePath("backups")
	if err != nil {
		writeError(w, http.StatusBadRequest, "path_error", err.Error())
		return
	}
	entries, _ := os.ReadDir(dir)
	var rows []map[string]any
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".zip") {
			continue
		}
		info, err := entry.Info()
		if err != nil || info == nil {
			continue
		}
		rows = append(rows, map[string]any{"name": entry.Name(), "path": filepath.ToSlash(filepath.Join("backups", entry.Name())), "size": info.Size(), "created_at": info.ModTime().Format(time.RFC3339)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": rows, "backups": rows})
}

func (a *App) handleConfigBackupDownload(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(firstNonEmpty(r.URL.Query().Get("name"), r.URL.Query().Get("path")))
	if name == "." || name == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "backup name required")
		return
	}
	path, err := a.safePath(filepath.ToSlash(filepath.Join("backups", name)))
	if err != nil {
		writeError(w, http.StatusBadRequest, "path_error", err.Error())
		return
	}
	if cd := mime.FormatMediaType("attachment", map[string]string{"filename": name}); cd != "" {
		w.Header().Set("Content-Disposition", cd)
	} else {
		w.Header().Set("Content-Disposition", "attachment")
	}
	serveLocalFile(w, r, path)
}

func (a *App) handleConfigRestore(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	name := filepath.Base(firstNonEmpty(req.Name, req.Path))
	if name == "." || name == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "backup name required")
		return
	}
	src, err := a.safePath(filepath.ToSlash(filepath.Join("backups", name)))
	if err != nil {
		writeError(w, http.StatusBadRequest, "path_error", err.Error())
		return
	}
	a.configApplyMu.Lock()
	defer a.configApplyMu.Unlock()
	if err := restoreZipToDir(src, filepath.Join(a.DataDir, "configs")); err != nil {
		writeError(w, http.StatusBadRequest, "restore_failed", err.Error())
		return
	}
	if err := a.reconcileAppliedMihomoUserConfig(); err != nil {
		writeError(w, http.StatusBadRequest, "restore_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "restart_required": true, "affected_service": "all", "data": map[string]any{"restored": name, "restart_required": true}})
}

func rejectMihomoRuntimeConfigMutation(w http.ResponseWriter, rel string) bool {
	if !isMihomoActiveConfigRel(rel) {
		return false
	}
	writeError(w, http.StatusBadRequest, "protected_runtime_config", "configs/mihomo/config.yaml is an internal runtime copy; edit or apply a Mihomo user config instead")
	return true
}

func (a *App) rejectAppliedMihomoUserConfigRemoval(w http.ResponseWriter, rel string) bool {
	if !a.isAppliedMihomoUserConfigRel(rel) {
		return false
	}
	writeError(w, http.StatusBadRequest, "protected_applied_user_config", "the applied Mihomo user config cannot be deleted or renamed from generic config management; apply another config or restore the default first")
	return true
}

func zipDirToFile(root, destPath string) (int64, error) {
	tmp, err := os.CreateTemp(filepath.Dir(destPath), ".backup-*.zip.tmp")
	if err != nil {
		return 0, err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	zw := zip.NewWriter(tmp)
	walkErr := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		w, err := zw.Create(filepath.ToSlash(rel))
		if err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(w, f)
		_ = f.Close()
		return copyErr
	})
	if walkErr != nil {
		_ = zw.Close()
		_ = tmp.Close()
		return 0, walkErr
	}
	if err := zw.Close(); err != nil {
		_ = tmp.Close()
		return 0, err
	}
	info, statErr := tmp.Stat()
	if err := tmp.Close(); err != nil {
		return 0, err
	}
	if err := os.Chmod(tmpPath, 0644); err != nil {
		return 0, err
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return 0, err
	}
	cleanup = false
	if statErr != nil {
		return 0, nil
	}
	return info.Size(), nil
}

func streamZipDir(dst io.Writer, root string) error {
	zw := zip.NewWriter(dst)
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		w, err := zw.Create(filepath.ToSlash(rel))
		if err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(w, f)
		_ = f.Close()
		return copyErr
	})
	if err != nil {
		_ = zw.Close()
		return err
	}
	return zw.Close()
}

func zipDir(root string) ([]byte, error) {
	var buf bytes.Buffer
	if err := streamZipDir(&buf, root); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

const (
	maxRestoreZipEntries    = 4096
	maxRestoreZipEntryBytes = 64 << 20  // 64 MiB per file
	maxRestoreZipTotalBytes = 256 << 20 // 256 MiB total extracted
)

func restoreZipToDir(src, dest string) error {
	zr, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer zr.Close()
	if len(zr.File) > maxRestoreZipEntries {
		return fmt.Errorf("backup archive contains too many entries (%d > %d)", len(zr.File), maxRestoreZipEntries)
	}
	cleanDest, err := filepath.Abs(dest)
	if err != nil {
		return err
	}
	var totalWritten int64
	for _, file := range zr.File {
		mode := file.Mode()
		if mode&os.ModeSymlink != 0 {
			continue
		}
		name := filepath.Clean(filepath.ToSlash(file.Name))
		if name == "." || strings.HasPrefix(name, "../") || filepath.IsAbs(name) {
			continue
		}
		target := filepath.Join(cleanDest, filepath.FromSlash(name))
		absTarget, err := filepath.Abs(target)
		if err != nil || (!strings.HasPrefix(absTarget, cleanDest+string(os.PathSeparator)) && absTarget != cleanDest) {
			continue
		}
		if file.FileInfo().IsDir() {
			dirPerm := mode.Perm()
			if dirPerm == 0 {
				dirPerm = 0o755
			}
			if err := os.MkdirAll(absTarget, dirPerm|0o700); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(absTarget), 0o755); err != nil {
			return err
		}
		rc, err := file.Open()
		if err != nil {
			return err
		}
		filePerm := mode.Perm()
		if filePerm == 0 {
			filePerm = 0o644
		}
		out, err := os.OpenFile(absTarget, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, filePerm)
		if err != nil {
			rc.Close()
			return err
		}
		remaining := maxRestoreZipTotalBytes - totalWritten
		entryLimit := int64(maxRestoreZipEntryBytes)
		if remaining < entryLimit {
			entryLimit = remaining
		}
		n, copyErr := io.Copy(out, io.LimitReader(rc, entryLimit+1))
		rc.Close()
		closeErr := out.Close()
		if copyErr != nil {
			_ = os.Remove(absTarget)
			return copyErr
		}
		if n > entryLimit {
			_ = os.Remove(absTarget)
			return fmt.Errorf("backup archive exceeds extraction size limit")
		}
		if closeErr != nil {
			return closeErr
		}
		totalWritten += n
	}
	return nil
}

func (a *App) historyContentForCompare(id, path string) (string, string) {
	if strings.TrimSpace(id) != "" {
		var content, filePath string
		if err := a.DB.QueryRow(`select content,file_path from config_histories where id=? and deleted_at is null`, id).Scan(&content, &filePath); err == nil {
			return content, "history:" + id + ":" + filePath
		}
	}
	path = normalizeConfigRel(path)
	if path == "" {
		return "", "empty"
	}
	content, _ := a.readTextFile(path)
	return content, "current:" + path
}

func simpleUnifiedDiff(leftLabel, rightLabel, left, right string) string {
	leftLines := strings.Split(left, "\n")
	rightLines := strings.Split(right, "\n")
	var out strings.Builder
	out.WriteString("--- " + leftLabel + "\n")
	out.WriteString("+++ " + rightLabel + "\n")
	headerLen := out.Len()
	max := len(leftLines)
	if len(rightLines) > max {
		max = len(rightLines)
	}
	for i := 0; i < max; i++ {
		var l, r string
		if i < len(leftLines) {
			l = leftLines[i]
		}
		if i < len(rightLines) {
			r = rightLines[i]
		}
		if l == r {
			continue
		}
		out.WriteString(fmt.Sprintf("@@ line %d @@\n", i+1))
		if i < len(leftLines) {
			out.WriteString("-" + l + "\n")
		}
		if i < len(rightLines) {
			out.WriteString("+" + r + "\n")
		}
	}
	if out.Len() == headerLen {
		out.WriteString(" no changes\n")
	}
	return out.String()
}

func normalizeConfigRel(rel string) string {
	rel = filepath.ToSlash(strings.TrimSpace(rel))
	rel = strings.TrimPrefix(rel, "/")
	if rel == "" {
		return rel
	}
	if strings.HasPrefix(rel, "configs/") || strings.HasPrefix(rel, "logs/") || strings.HasPrefix(rel, "backups/") {
		return rel
	}
	switch {
	case rel == "mihomo" || rel == "mosdns" || rel == "network" || rel == "singbox" || rel == "sing-box":
		return "configs/" + strings.ReplaceAll(rel, "sing-box", "singbox")
	case strings.HasPrefix(rel, "mihomo/") || strings.HasPrefix(rel, "mosdns/") || strings.HasPrefix(rel, "network/") || strings.HasPrefix(rel, "singbox/") || strings.HasPrefix(rel, "sing-box/"):
		rel = strings.Replace(rel, "sing-box/", "singbox/", 1)
		return "configs/" + rel
	default:
		return rel
	}
}
