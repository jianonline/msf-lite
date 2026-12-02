import { useEffect, useState } from "react";
import Link from "next/link";
import {
  Box,
  CheckCircle2,
  Download,
  FileCode,
  Play,
  RefreshCw,
  Save,
  ScrollText,
  Square,
  Wrench,
} from "lucide-react";
import { AppShell } from "@/components/AppShell";
import { api, apiData, formatBytes, formatPercent } from "@/lib/api";
import { useApiPath } from "@/lib/use-api";

function displayUptime(value: unknown) {
  if (typeof value === "string" && value) return value;
  const seconds = Number(value || 0);
  if (!Number.isFinite(seconds) || seconds <= 0) return "-";
  const hours = Math.floor(seconds / 3600);
  const minutes = Math.floor((seconds % 3600) / 60);
  if (hours >= 24) return `${Math.floor(hours / 24)} 天 ${hours % 24} 小时`;
  if (hours > 0) return `${hours} 小时 ${minutes} 分钟`;
  return `${minutes} 分钟`;
}

export function SingBoxPage({ tab }: { tab: "overview" | "config" | "logs" }) {
  const status = useApiPath<any>("/api/v1/singbox/status", [], 4000);
  const updateInfo = useApiPath<any>("/api/v1/component-updates/singbox", [], 15000);
  const data = apiData<any>(status.data, {});
  const updateData = apiData<any>(updateInfo.data, {});

  const [busy, setBusy] = useState("");
  const [notice, setNotice] = useState<{ kind: "ok" | "err"; text: string } | null>(null);
  const [configText, setConfigText] = useState("");
  const [configLoaded, setConfigLoaded] = useState(false);
  const [configSaving, setConfigSaving] = useState(false);
  const [logs, setLogs] = useState<string[]>([]);

  const running = Boolean(data.running || data.status === "running");
  const installed = Boolean(data.installed);
  const ports: Array<{ port: number; name: string; listening: boolean }> = Array.isArray(data.health_ports)
    ? data.health_ports
    : [];

  useEffect(() => {
    if (tab !== "config") return;
    let cancelled = false;
    setConfigLoaded(false);
    api<any>("/api/v1/singbox/config")
      .then((res) => {
        if (cancelled) return;
        setConfigText(String(res?.content ?? res?.data?.content ?? ""));
        setConfigLoaded(true);
      })
      .catch((err) => {
        if (cancelled) return;
        setNotice({ kind: "err", text: err instanceof Error ? err.message : "加载配置失败" });
        setConfigLoaded(true);
      });
    return () => {
      cancelled = true;
    };
  }, [tab]);

  useEffect(() => {
    if (tab !== "logs") return;
    let cancelled = false;
    const loadLogs = () => {
      api<any>("/api/v1/singbox/logs?lines=200")
        .then((res) => {
          if (cancelled) return;
          setLogs(Array.isArray(res?.lines) ? res.lines : []);
        })
        .catch(() => {});
    };
    loadLogs();
    const timer = window.setInterval(loadLogs, 4000);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [tab]);

  const runAction = async (action: "start" | "stop" | "restart") => {
    setBusy(action);
    setNotice(null);
    try {
      const res = await api<any>(`/api/v1/singbox/${action}`, { method: "POST" });
      if (res?.success === false) {
        throw new Error(res.error || "操作失败");
      }
      setNotice({
        kind: "ok",
        text: action === "start" ? "Sing-Box 已启动" : action === "stop" ? "Sing-Box 已停止" : "Sing-Box 已重启",
      });
      await status.reload();
    } catch (err) {
      setNotice({ kind: "err", text: err instanceof Error ? err.message : "操作失败" });
    } finally {
      setBusy("");
    }
  };

  const runInstallOrUpdate = async () => {
    setBusy("install");
    setNotice(null);
    try {
      const res = await api<any>("/api/v1/component-updates/singbox/update", { method: "POST" });
      if (res?.success === false) {
        throw new Error(res.error || "安装或更新失败");
      }
      setNotice({ kind: "ok", text: "Sing-Box 已安装/更新完成" });
      await Promise.all([status.reload(), updateInfo.reload()]);
    } catch (err) {
      setNotice({ kind: "err", text: err instanceof Error ? err.message : "安装或更新失败" });
    } finally {
      setBusy("");
    }
  };

  const validateConfig = async (content?: string) => {
    setBusy("validate");
    setNotice(null);
    try {
      const res = await api<any>("/api/v1/singbox/validate", {
        method: "POST",
        body: JSON.stringify(content !== undefined ? { content } : {}),
      });
      if (!res?.valid) {
        throw new Error(res?.error || "配置校验失败");
      }
      setNotice({ kind: "ok", text: "Sing-Box 配置校验通过" });
    } catch (err) {
      setNotice({ kind: "err", text: err instanceof Error ? err.message : "配置校验失败" });
    } finally {
      setBusy("");
    }
  };

  const formatConfig = () => {
    try {
      const parsed = JSON.parse(configText);
      setConfigText(JSON.stringify(parsed, null, 2) + "\n");
      setNotice({ kind: "ok", text: "JSON 已格式化" });
    } catch (err) {
      setNotice({ kind: "err", text: `JSON 语法错误: ${err instanceof Error ? err.message : String(err)}` });
    }
  };

  const saveConfig = async (restart: boolean) => {
    setConfigSaving(true);
    setNotice(null);
    try {
      const res = await api<any>("/api/v1/singbox/config", {
        method: "PUT",
        body: JSON.stringify({ content: configText, restart }),
      });
      if (res?.success === false) {
        throw new Error(res.message || res.error || "保存配置失败");
      }
      setNotice({
        kind: "ok",
        text: restart && res?.restarted ? "配置已保存并重启 Sing-Box" : "配置已保存",
      });
      await status.reload();
    } catch (err) {
      setNotice({ kind: "err", text: err instanceof Error ? err.message : "保存配置失败" });
    } finally {
      setConfigSaving(false);
    }
  };

  return (
    <AppShell>
      <div className="space-y-5 animate-fade-in pb-6">
        <div className="flex flex-wrap items-center justify-between gap-4">
          <div className="flex items-center gap-3">
            <div className="rounded-xl bg-primary/10 p-2.5 text-primary">
              <Box className="h-6 w-6" />
            </div>
            <div>
              <h1 className="text-2xl font-bold">Sing-Box</h1>
              <p className="text-sm text-muted-foreground">通用代理核心运行状态、配置与日志管理</p>
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <Link
              href="/singbox/overview"
              className={
                "rounded-lg border px-3 py-1.5 text-sm font-medium transition " +
                (tab === "overview" ? "border-primary bg-primary/10 text-primary" : "border-border hover:bg-accent")
              }
            >
              概览
            </Link>
            <Link
              href="/singbox/config"
              className={
                "rounded-lg border px-3 py-1.5 text-sm font-medium transition " +
                (tab === "config" ? "border-primary bg-primary/10 text-primary" : "border-border hover:bg-accent")
              }
            >
              配置管理
            </Link>
            <Link
              href="/singbox/logs"
              className={
                "rounded-lg border px-3 py-1.5 text-sm font-medium transition " +
                (tab === "logs" ? "border-primary bg-primary/10 text-primary" : "border-border hover:bg-accent")
              }
            >
              日志查看
            </Link>
          </div>
        </div>

        {notice && (
          <div
            className={
              "rounded-xl border px-4 py-3 text-sm " +
              (notice.kind === "ok"
                ? "border-green-500/30 bg-green-500/10 text-green-700 dark:text-green-300"
                : "border-destructive/40 bg-destructive/10 text-destructive")
            }
          >
            {notice.text}
          </div>
        )}

        <section className="rounded-xl border bg-card p-5">
          <div className="flex flex-wrap items-start justify-between gap-4">
            <div className="space-y-3">
              <div className="flex flex-wrap items-center gap-2">
                <span
                  className={
                    "inline-flex items-center gap-1.5 rounded-full px-3 py-1 text-xs font-semibold text-white " +
                    (running ? "bg-green-600 dark:bg-green-500" : installed ? "bg-zinc-500" : "bg-amber-600")
                  }
                >
                  {running ? "运行中" : installed ? "已停止" : "未安装"}
                </span>
                {updateData?.has_update && installed && (
                  <span className="inline-flex items-center rounded-full bg-primary/10 px-2.5 py-0.5 text-xs font-medium text-primary">
                    发现新版本 {updateData.latest_version}
                  </span>
                )}
              </div>

              <div className="grid grid-cols-2 gap-x-8 gap-y-2 text-sm sm:grid-cols-4">
                <div>
                  <span className="text-muted-foreground">版本：</span>
                  <span className="font-medium">{String(data.version || updateData.current_version || "-")}</span>
                </div>
                <div>
                  <span className="text-muted-foreground">PID：</span>
                  <span className="font-medium">{String(data.pid || "-")}</span>
                </div>
                <div>
                  <span className="text-muted-foreground">CPU / 内存：</span>
                  <span className="font-medium">
                    {formatPercent(data.cpu ?? data.cpu_percent)} / {formatBytes(data.memory_bytes ?? data.memory)}
                  </span>
                </div>
                <div>
                  <span className="text-muted-foreground">运行时间：</span>
                  <span className="font-medium">{displayUptime(data.uptime ?? data.uptime_seconds)}</span>
                </div>
              </div>

              <div className="font-mono text-xs text-muted-foreground">
                配置路径：{String(data.config_path || "configs/singbox/config.json")}
              </div>
            </div>

            <div className="flex flex-wrap gap-2">
              {!installed || updateData?.has_update ? (
                <button
                  type="button"
                  disabled={!!busy}
                  onClick={() => void runInstallOrUpdate()}
                  className="inline-flex h-9 items-center gap-1.5 rounded-lg bg-primary px-3 text-sm font-medium text-primary-foreground transition hover:bg-primary/90 disabled:opacity-50"
                >
                  <Download className="h-4 w-4" />
                  {busy === "install" ? "处理中..." : installed ? "更新核心" : "安装 Sing-Box"}
                </button>
              ) : null}
              <button
                type="button"
                disabled={!!busy}
                onClick={() => void validateConfig()}
                className="inline-flex h-9 items-center gap-1.5 rounded-lg border border-input bg-background px-3 text-sm font-medium transition hover:bg-accent disabled:opacity-50"
              >
                <CheckCircle2 className="h-4 w-4" />
                校验配置
              </button>
              <button
                type="button"
                disabled={!!busy || !installed}
                onClick={() => void runAction("restart")}
                className="inline-flex h-9 items-center gap-1.5 rounded-lg border border-input bg-background px-3 text-sm font-medium transition hover:bg-accent disabled:opacity-50"
              >
                <RefreshCw className={"h-4 w-4 " + (busy === "restart" ? "animate-spin" : "")} />
                重启
              </button>
              <button
                type="button"
                disabled={!!busy || !installed}
                onClick={() => void runAction(running ? "stop" : "start")}
                className={
                  "inline-flex h-9 items-center gap-1.5 rounded-lg px-3 text-sm font-medium text-white transition disabled:opacity-50 " +
                  (running ? "bg-destructive hover:bg-destructive/90" : "bg-green-600 hover:bg-green-700")
                }
              >
                {running ? <Square className="h-4 w-4" /> : <Play className="h-4 w-4" />}
                {running ? "停止" : "启动"}
              </button>
            </div>
          </div>

          {ports.length > 0 && (
            <div className="mt-4 flex flex-wrap gap-2 border-t pt-4">
              {ports.map((item) => (
                <span
                  key={`${item.name}-${item.port}`}
                  className={
                    "inline-flex items-center gap-1.5 rounded-md border px-2.5 py-1 text-xs font-mono " +
                    (item.listening
                      ? "border-green-500/30 bg-green-500/10 text-green-700 dark:text-green-300"
                      : "border-border bg-muted/40 text-muted-foreground")
                  }
                >
                  <span className={"h-1.5 w-1.5 rounded-full " + (item.listening ? "bg-green-500" : "bg-zinc-400")} />
                  {item.name} :{item.port}
                </span>
              ))}
            </div>
          )}
        </section>

        {tab === "config" && (
          <section className="rounded-xl border bg-card p-5 space-y-4">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div className="flex items-center gap-2 font-semibold">
                <FileCode className="h-5 w-5 text-primary" />
                configs/singbox/config.json
              </div>
              <div className="flex flex-wrap gap-2">
                <button
                  type="button"
                  onClick={formatConfig}
                  className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-input bg-background px-3 text-xs font-medium hover:bg-accent"
                >
                  <Wrench className="h-3.5 w-3.5" />
                  格式化 JSON
                </button>
                <button
                  type="button"
                  disabled={!!busy}
                  onClick={() => void validateConfig(configText)}
                  className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-input bg-background px-3 text-xs font-medium hover:bg-accent disabled:opacity-50"
                >
                  <CheckCircle2 className="h-3.5 w-3.5" />
                  校验当前内容
                </button>
                <button
                  type="button"
                  disabled={configSaving}
                  onClick={() => void saveConfig(false)}
                  className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-input bg-background px-3 text-xs font-medium hover:bg-accent disabled:opacity-50"
                >
                  <Save className="h-3.5 w-3.5" />
                  保存
                </button>
                <button
                  type="button"
                  disabled={configSaving}
                  onClick={() => void saveConfig(true)}
                  className="inline-flex h-8 items-center gap-1.5 rounded-lg bg-primary px-3 text-xs font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50"
                >
                  <Save className="h-3.5 w-3.5" />
                  {configSaving ? "保存中..." : "保存并重启"}
                </button>
              </div>
            </div>
            <textarea
              value={configText}
              onChange={(e) => setConfigText(e.target.value)}
              disabled={!configLoaded}
              spellCheck={false}
              rows={24}
              className="w-full rounded-lg border bg-muted/30 p-4 font-mono text-xs leading-relaxed text-foreground focus:outline-none focus:ring-2 focus:ring-primary/40"
              placeholder="正在加载 Sing-Box 配置..."
            />
          </section>
        )}

        {tab === "logs" && (
          <section className="rounded-xl border bg-card p-5">
            <div className="mb-4 flex items-center gap-2 font-semibold">
              <ScrollText className="h-5 w-5 text-primary" />
              日志查看
            </div>
            <pre className="max-h-[480px] overflow-auto rounded-lg border bg-muted/40 p-4 font-mono text-xs text-foreground">
              {logs.length > 0 ? logs.join("\n") : "暂无 Sing-Box 日志"}
            </pre>
          </section>
        )}
      </div>
    </AppShell>
  );
}
