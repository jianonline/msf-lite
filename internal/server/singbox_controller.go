package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// singboxConfigMap reads configs/singbox/config.json as a generic map. The
// active configuration is the source of truth for the clash_api block, mirroring
// how mihomo reads its external-controller + secret from config.yaml.
func (a *App) singboxConfigMap() map[string]any {
	cfg := map[string]any{}
	if a == nil {
		return cfg
	}
	path := filepath.Join(a.DataDir, filepath.FromSlash(singboxActiveConfigRelPath))
	raw, err := os.ReadFile(path)
	if err != nil {
		return cfg
	}
	_ = json.Unmarshal(raw, &cfg)
	return cfg
}

// singboxClashAPI returns the experimental.clash_api block, if present.
func (a *App) singboxClashAPI() map[string]any {
	cfg := a.singboxConfigMap()
	experimental, _ := cfg["experimental"].(map[string]any)
	if experimental == nil {
		return nil
	}
	clash, _ := experimental["clash_api"].(map[string]any)
	return clash
}

// singboxControllerBase derives the external-controller base URL from the
// sing-box experimental.clash_api block (defaults to 127.0.0.1:9090).
func (a *App) singboxControllerBase() string {
	clash := a.singboxClashAPI()
	controller := "127.0.0.1:9090"
	if clash != nil {
		controller = firstNonEmpty(stringMapValue(clash, "external_controller"), controller)
	}
	controller = strings.TrimSpace(controller)
	if strings.HasPrefix(controller, ":") {
		controller = "127.0.0.1" + controller
	}
	if strings.HasPrefix(controller, "0.0.0.0:") {
		controller = "127.0.0.1:" + strings.TrimPrefix(controller, "0.0.0.0:")
	}
	if strings.HasPrefix(controller, "[::]:") {
		controller = "127.0.0.1:" + strings.TrimPrefix(controller, "[::]:")
	}
	if !strings.Contains(controller, "://") {
		controller = "http://" + controller
	}
	base := strings.TrimRight(controller, "/")
	if _, err := url.ParseRequestURI(base); err != nil {
		return "http://127.0.0.1:9090"
	}
	return base
}

func (a *App) singboxControllerURL(path string) string {
	if path == "" {
		return a.singboxControllerBase()
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return a.singboxControllerBase() + path
}

func (a *App) singboxExternalController() string {
	clash := a.singboxClashAPI()
	if clash != nil {
		if ctrl := strings.TrimSpace(stringMapValue(clash, "external_controller")); ctrl != "" {
			return ctrl
		}
	}
	return "0.0.0.0:9090"
}

func (a *App) singboxControllerPort() string {
	if u, err := url.Parse(a.singboxControllerBase()); err == nil {
		if port := strings.TrimSpace(u.Port()); port != "" {
			return port
		}
	}
	return "9090"
}

func (a *App) singboxSecret() string {
	clash := a.singboxClashAPI()
	if clash == nil {
		return ""
	}
	return strings.TrimSpace(stringMapValue(clash, "secret"))
}

// singboxEffectiveSecret returns the active Sing-Box clash_api secret. When
// config.json contains an experimental.clash_api block, its secret field
// (including omission / empty string) is the source of truth; only fall back
// to the shared MSF controller secret setting before config.json exists.
func (a *App) singboxEffectiveSecret() string {
	if clash := a.singboxClashAPI(); clash != nil {
		return strings.TrimSpace(stringMapValue(clash, "secret"))
	}
	return strings.TrimSpace(a.mihomoControllerSecret())
}

type singboxControllerHTTPError struct {
	StatusCode int
	Message    string
}

func (e *singboxControllerHTTPError) Error() string {
	message := strings.TrimSpace(e.Message)
	if message == "" {
		return fmt.Sprintf("sing-box controller http %d", e.StatusCode)
	}
	return fmt.Sprintf("sing-box controller http %d: %s", e.StatusCode, message)
}

func (a *App) singboxControllerJSON(method, path string, body []byte) (any, bool, error) {
	return a.singboxControllerJSONWithTimeout(method, path, body, 1500*time.Millisecond)
}

func (a *App) singboxControllerJSONWithTimeout(method, path string, body []byte, timeout time.Duration) (any, bool, error) {
	return a.singboxControllerJSONContext(context.Background(), method, path, body, timeout)
}

func (a *App) singboxControllerJSONContext(ctx context.Context, method, path string, body []byte, timeout time.Duration) (any, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, method, a.singboxControllerURL(path), bytes.NewReader(body))
	if err != nil {
		return nil, false, err
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	if secret := a.singboxSecret(); secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	resp, err := localControllerHTTPClient.Do(req)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()
	responseBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if readErr != nil {
		return nil, false, readErr
	}
	if resp.StatusCode >= 300 {
		return nil, false, &singboxControllerHTTPError{StatusCode: resp.StatusCode, Message: mihomoControllerErrorMessage(responseBody)}
	}
	if len(responseBody) == 0 {
		return map[string]any{"ok": true}, true, nil
	}
	var raw any
	if err := json.Unmarshal(responseBody, &raw); err != nil {
		return map[string]any{"ok": true}, true, nil
	}
	return raw, true, nil
}

func (a *App) singboxControllerMap(path string) (map[string]any, bool) {
	raw, ok, _ := a.singboxControllerJSON(http.MethodGet, path, nil)
	if !ok {
		return nil, false
	}
	switch v := raw.(type) {
	case map[string]any:
		return v, true
	default:
		return map[string]any{"data": v}, true
	}
}

// singboxControllerFirstLineMap reads a single JSON object line from a
// streaming NDJSON Clash API endpoint (such as /traffic) and closes the
// response immediately instead of blocking until timeout on io.ReadAll.
func (a *App) singboxControllerFirstLineMap(path string, timeout time.Duration) (map[string]any, bool) {
	reqCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, a.singboxControllerURL(path), nil)
	if err != nil {
		return nil, false
	}
	if secret := a.singboxSecret(); secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	resp, err := localControllerHTTPClient.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, false
	}
	reader := bufio.NewReader(io.LimitReader(resp.Body, 64<<10))
	line, readErr := reader.ReadBytes('\n')
	if readErr != nil && len(bytes.TrimSpace(line)) == 0 {
		return nil, false
	}
	var out map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(line), &out); err != nil || out == nil {
		return nil, false
	}
	return out, true
}
