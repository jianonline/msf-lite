package server

import (
	"embed"
	"encoding/json"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

//go:embed web
var frontendFS embed.FS

func (a *App) registerStatic(mux *http.ServeMux) {
	mux.HandleFunc("GET /ui", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, a.zashboardSetupURL(r), http.StatusFound)
	})
	mux.HandleFunc("GET /ui/{path...}", a.handleMihomoUIAsset)

	sub, err := fs.Sub(frontendFS, "web/dist")
	if err == nil {
		_, err = fs.Stat(sub, "index.html")
	}
	if err != nil {
		sub, err = fs.Sub(frontendFS, "web")
		if err != nil {
			mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
				writeError(w, http.StatusNotFound, "not_found", "frontend is not built")
			})
			return
		}
	}
	fileServer := http.FileServer(http.FS(sub))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeError(w, http.StatusNotFound, "not_found", "API endpoint not found")
			return
		}
		if r.URL.Path != "/" {
			rel := strings.TrimPrefix(r.URL.Path, "/")
			if rel == "index.html" {
				serveFrontendIndex(w, sub)
				return
			}
			if _, err := fs.Stat(sub, rel); err == nil {
				setStaticCacheHeaders(w, rel)
				fileServer.ServeHTTP(w, r)
				return
			}
		}
		serveFrontendIndex(w, sub)
	})
}

// setStaticCacheHeaders tiers browser caching for immutable build output.
// Vite emits content-hashed bundles under assets/ (AppShell-BlBPXiEM.js): the
// filename changes whenever the content does, so they can be cached forever.
// Fixed-name files (favicons, manifest, textures) only get a short TTL.
// index.html itself always stays no-store (see serveFrontendIndex) so new
// builds are picked up immediately.
func setStaticCacheHeaders(w http.ResponseWriter, rel string) {
	if strings.HasPrefix(rel, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=3600")
}

func serveFrontendIndex(w http.ResponseWriter, fsys fs.FS) {
	body, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "frontend index.html not found")
		return
	}
	html := string(body)
	if !strings.Contains(html, "msf-spa-recovery") {
		if strings.Contains(html, "</head>") {
			html = strings.Replace(html, "</head>", frontendSPARecoveryScript+"</head>", 1)
		} else {
			html = frontendSPARecoveryScript + html
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(html))
}

func (a *App) handleMihomoUIAsset(w http.ResponseWriter, r *http.Request) {
	uiDir := filepath.Join(a.DataDir, "configs/mihomo/ui")
	rel := strings.TrimPrefix(r.PathValue("path"), "/")
	if rel == "" {
		rel = "index.html"
	}
	path := filepath.Join(uiDir, filepath.Clean(rel))
	base, _ := filepath.Abs(uiDir)
	abs, _ := filepath.Abs(path)
	if abs != base && !strings.HasPrefix(abs, base+string(filepath.Separator)) {
		writeError(w, http.StatusBadRequest, "path_error", "invalid ui asset path")
		return
	}
	if realBase, err := filepath.EvalSymlinks(base); err == nil {
		if realAbs, err := filepath.EvalSymlinks(abs); err == nil {
			if realAbs != realBase && !strings.HasPrefix(realAbs, realBase+string(filepath.Separator)) {
				writeError(w, http.StatusBadRequest, "path_error", "invalid ui asset path")
				return
			}
		}
	}
	if rel == "registerSW.js" {
		serveJavaScript(w, zashboardRegisterSWCleanupScript)
		return
	}
	if rel == "sw.js" {
		serveJavaScript(w, zashboardNoopServiceWorkerScript)
		return
	}
	if _, err := os.Stat(abs); err == nil {
		if rel == "index.html" {
			a.serveZashboardIndex(w, r, abs)
			return
		}
		// zashboard builds also hash their assets/ filenames; its index.html
		// stays no-store (it embeds the controller secret dynamically).
		setStaticCacheHeaders(w, rel)
		http.ServeFile(w, r, abs)
		return
	}
	if rel != "index.html" {
		writeError(w, http.StatusNotFound, "not_found", "ui asset not found")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(mihomoFallbackDashboardHTML))
}

func stripLegacyZashboardDiskScript(html string) string {
	const startMarker = `<script id="msf-zashboard-disk-backend">`
	const endMarker = `</script>`
	for {
		start := strings.Index(html, startMarker)
		if start < 0 {
			return html
		}
		end := strings.Index(html[start:], endMarker)
		if end < 0 {
			return html
		}
		html = html[:start] + html[start+end+len(endMarker):]
	}
}

func (a *App) serveZashboardIndex(w http.ResponseWriter, r *http.Request, path string) {
	body, err := os.ReadFile(path)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	html := stripLegacyZashboardDiskScript(string(body))
	if !strings.Contains(html, "msf-zashboard-auto-backend") {
		script := a.zashboardAutoBackendScript(r)
		if strings.Contains(html, "</head>") {
			html = strings.Replace(html, "</head>", script+"</head>", 1)
		} else {
			html = script + html
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(html))
}

func (a *App) activeControllerSecret() string {
	if a.activeProxyCore() == "singbox" {
		return a.singboxEffectiveSecret()
	}
	return a.mihomoSecret()
}

func (a *App) activeControllerPort() string {
	base := a.mihomoControllerBase()
	if a.activeProxyCore() == "singbox" {
		base = a.singboxControllerBase()
	}
	if u, err := url.Parse(base); err == nil {
		if port := strings.TrimSpace(u.Port()); port != "" {
			return port
		}
	}
	return "9090"
}

func (a *App) zashboardSetupURL(r *http.Request) string {
	return "/ui/#/setup?" + a.zashboardSetupQuery(r)
}

func (a *App) zashboardSetupQuery(r *http.Request) string {
	host := requestHostName(r)
	port := a.activeControllerPort()
	q := "hostname=" + urlQueryEscape(host) + "&port=" + urlQueryEscape(port) + "&disableUpgradeCore=1"
	if a.canExposeZashboardSecret(r) {
		if secret := a.activeControllerSecret(); secret != "" {
			q += "&secret=" + urlQueryEscape(secret)
		}
	}
	return q
}

func isLoopbackRemotePeer(r *http.Request) bool {
	if r == nil {
		return false
	}
	host := strings.TrimSpace(r.RemoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	addr, err := netip.ParseAddr(strings.Trim(host, "[]"))
	return err == nil && addr.Unmap().IsLoopback()
}

func requestHostName(r *http.Request) string {
	host := r.Host
	if isLoopbackRemotePeer(r) {
		if forwarded := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); forwarded != "" {
			if idx := strings.Index(forwarded, ","); idx >= 0 {
				forwarded = strings.TrimSpace(forwarded[:idx])
			}
			if forwarded != "" {
				host = forwarded
			}
		}
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if host == "" {
		return "127.0.0.1"
	}
	return host
}

func serveJavaScript(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(body))
}

func jsStringLiteral(value string) string {
	b, err := json.Marshal(value)
	if err != nil {
		return `""`
	}
	// Escape HTML-sensitive characters so inline <script> injection cannot break out.
	s := strings.ReplaceAll(string(b), "<", `\u003c`)
	s = strings.ReplaceAll(s, ">", `\u003e`)
	s = strings.ReplaceAll(s, "&", `\u0026`)
	return s
}

func (a *App) zashboardAutoBackendScript(r *http.Request) string {
	authorized := a.canExposeZashboardSecret(r)
	secret := ""
	hasSecret := "0"
	if authorized {
		hasSecret = "1"
		secret = a.activeControllerSecret()
	}
	out := strings.ReplaceAll(zashboardAutoBackendScriptTemplate, "__MSF_HOST_JSON__", jsStringLiteral(requestHostName(r)))
	out = strings.ReplaceAll(out, "__MSF_PORT_JSON__", jsStringLiteral(a.activeControllerPort()))
	out = strings.ReplaceAll(out, "__MSF_SECRET_JSON__", jsStringLiteral(secret))
	out = strings.ReplaceAll(out, "__MSF_HAS_SECRET__", hasSecret)
	return out
}

func urlQueryEscape(value string) string {
	return url.QueryEscape(value)
}

const zashboardAutoBackendScriptTemplate = `<script id="msf-zashboard-auto-backend">
;(function () {
  try {
    if (!window.localStorage) return
    var listKey = "setup/api-list"
    var activeKey = "setup/active-uuid"
    var presetHost = __MSF_HOST_JSON__
    var presetPort = __MSF_PORT_JSON__ || "9090"
    var presetSecret = __MSF_SECRET_JSON__
    var hasPresetSecret = "__MSF_HAS_SECRET__" === "1"
    var host = presetHost || window.location.hostname || "127.0.0.1"
    var loopback = function (value) {
      return value === "127.0.0.1" || value === "localhost" || value === "::1" || value === "0.0.0.0"
    }
    var raw = localStorage.getItem(listKey)
    var list = []
    if (raw) {
      try {
        var parsed = JSON.parse(raw)
        if (Array.isArray(parsed)) list = parsed
      } catch (_) {
        list = []
      }
    }
    var active = localStorage.getItem(activeKey) || ""
    var activeItem = list.find(function (item) { return item && item.uuid === active })
    var isCurrentHost = function (item) {
      return item && item.protocol === "http" && item.host === host && String(item.port) === presetPort && !item.secondaryPath
    }
    if (activeItem && isCurrentHost(activeItem)) {
      if (hasPresetSecret && (activeItem.password || "") !== presetSecret) {
        activeItem.password = presetSecret
        localStorage.setItem(listKey, JSON.stringify(list))
      }
      return
    }
    if (activeItem && (!loopback(activeItem.host) || loopback(host))) return

    var matching = list.find(isCurrentHost)
    if (matching) {
      if (hasPresetSecret && (matching.password || "") !== presetSecret) {
        matching.password = presetSecret
        localStorage.setItem(listKey, JSON.stringify(list))
      }
      localStorage.setItem(activeKey, matching.uuid)
      return
    }

    var id = activeItem && activeItem.uuid ? activeItem.uuid : "msf-" + host.replace(/[^a-zA-Z0-9]/g, "-") + "-" + presetPort
    var entry = {
      protocol: "http",
      secondaryPath: "",
      host: host,
      port: presetPort,
      password: hasPresetSecret ? presetSecret : (activeItem && activeItem.password ? activeItem.password : ""),
      label: "msf",
      disableUpgradeCore: true,
      disableTunMode: false,
      uuid: id
    }
    if (activeItem) {
      Object.assign(activeItem, entry)
    } else {
      list.unshift(entry)
    }
    localStorage.setItem(listKey, JSON.stringify(list))
    localStorage.setItem(activeKey, id)
  } catch (err) {
    console.warn("msf zashboard backend preset failed", err)
  }
})()
</script>
`

const frontendSPARecoveryScript = `<script id="msf-spa-recovery">
;(function () {
  var reloadKey = "msf-spa-reload-at"
  function reloadOnce() {
    try {
      var last = Number(sessionStorage.getItem(reloadKey) || "0")
      if (Date.now() - last < 15000) return
      sessionStorage.setItem(reloadKey, String(Date.now()))
    } catch (_) {}
    var reload = function () { window.location.reload() }
    try {
      if ("caches" in window) {
        caches.keys().then(function (keys) {
          return Promise.all(keys.map(function (key) { return caches.delete(key) }))
        }).finally(reload)
        return
      }
    } catch (_) {}
    reload()
  }
  window.addEventListener("vite:preloadError", function (event) {
    event.preventDefault()
    reloadOnce()
  })
  window.addEventListener("unhandledrejection", function (event) {
    var reason = event && event.reason
    var message = String((reason && (reason.message || reason.stack)) || reason || "")
    if (message.indexOf("Failed to fetch dynamically imported module") !== -1 ||
        message.indexOf("Importing a module script failed") !== -1 ||
        message.indexOf("error loading dynamically imported module") !== -1) {
      reloadOnce()
    }
  })
})()
</script>
`

const zashboardRegisterSWCleanupScript = `;(function () {
  if (!("serviceWorker" in navigator)) return
  navigator.serviceWorker.getRegistrations().then(function (registrations) {
    registrations.forEach(function (registration) {
      if (registration.scope && registration.scope.indexOf("/ui/") !== -1) registration.unregister()
    })
  }).catch(function () {})
})()
`

const zashboardNoopServiceWorkerScript = `self.addEventListener("install", function (event) {
  self.skipWaiting()
})
self.addEventListener("activate", function (event) {
  event.waitUntil((async function () {
    if (self.caches) {
      var keys = await caches.keys()
      await Promise.all(keys.map(function (key) { return caches.delete(key) }))
    }
    if (self.registration && self.registration.unregister) await self.registration.unregister()
    if (self.clients && self.clients.claim) await self.clients.claim()
    if (self.clients && self.clients.matchAll) {
      var clients = await self.clients.matchAll({ type: "window" })
      clients.forEach(function (client) {
        if (client.url && client.url.indexOf("/ui/") !== -1 && client.navigate) client.navigate(client.url)
      })
    }
  })())
})
`

const mihomoFallbackDashboardHTML = `<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width,initial-scale=1">
  <title>zashboard 未安装</title>
  <style>
    :root{color-scheme:light dark;font-family:Inter,-apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;background:#f6f7fb;color:#111827}
    body{margin:0;min-height:100vh;display:grid;place-items:center;background:#f6f7fb}
    .panel{width:min(560px,calc(100vw - 40px));background:rgba(255,255,255,.92);border:1px solid rgba(148,163,184,.35);border-radius:8px;padding:24px;box-shadow:0 18px 45px rgba(15,23,42,.10)}
    h1{font-size:22px;margin:0 0 10px}
    p{margin:0 0 14px;color:#64748b;line-height:1.6}
    code{background:#eef2f7;border-radius:6px;padding:2px 6px}
    a{color:#0284c7;text-decoration:none}
    @media(prefers-color-scheme:dark){:root{background:#020617;color:#e5e7eb}body{background:#020617}.panel{background:rgba(15,23,42,.92);border-color:rgba(148,163,184,.25)}p{color:#94a3b8}code{background:#111827}}
  </style>
</head>
<body>
  <main class="panel">
    <h1>zashboard 还没有安装</h1>
    <p>Mihomo 的运行态 Web UI 现在由 <code>Zephyruso/zashboard</code> 接管。当前数据目录没有找到 <code>configs/mihomo/ui/index.html</code>，所以不能显示真实 zashboard。</p>
    <p>请在初始化流程下载 Mihomo 时同时安装 zashboard，或在组件更新页安装 <code>zashboard</code>。安装完成后再次打开 <code>/ui/</code> 会直接加载官方 zashboard 静态页面，并自动连接当前主机的 <code>9090</code> Mihomo 控制端口。</p>
    <p><a href="/settings">返回系统设置</a></p>
  </main>
</body>
</html>`

func serveLocalFile(w http.ResponseWriter, r *http.Request, path string) {
	if _, err := os.Stat(path); err != nil {
		writeError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	http.ServeFile(w, r, filepath.Clean(path))
}
