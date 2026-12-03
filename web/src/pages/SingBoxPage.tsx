import { useCallback, useEffect, useMemo, useState } from "react";
import Link from "next/link";
import {
  ArrowDown,
  ArrowRightLeft,
  ArrowUp,
  Box,
  Check,
  CheckCircle2,
  Copy,
  Dices,
  Download,
  ExternalLink,
  Eye,
  EyeOff,
  FileCode,
  Gauge,
  KeyRound,
  Lock,
  Network,
  Play,
  Plus,
  Radio,
  RefreshCw,
  RotateCcw,
  Save,
  ScrollText,
  Search,
  Shield,
  Square,
  Trash2,
  Wrench,
} from "lucide-react";
import { AppShell } from "@/components/AppShell";
import { api, apiData, formatBytes, formatPercent } from "@/lib/api";
import {
  isSelectorGroup,
  latestProxyDelay,
  listSingBoxProxyGroups,
  normalizeSingBoxProxiesMap,
  resolveActiveProxyChain,
  type SingBoxProxyItem,
} from "@/lib/singbox-proxies";
import { useApiPath } from "@/lib/use-api";
import { openZashboard } from "@/lib/zashboard";

type SingBoxTab = "overview" | "nodes" | "rules" | "config" | "logs";

interface SingBoxSubItem {
  id: string;
  name: string;
  url: string;
  updated_at?: string;
  node_count?: number;
  last_error?: string;
}

interface SingBoxNodeSummary {
  tag: string;
  type: string;
  server: string;
  server_port: number;
}

interface SingBoxNodeTestResult {
  delay: number;
  alive: boolean;
  method: "url_test" | "tcp_ping";
  error?: string;
}

interface SingBoxRuleItem {
  id: string;
  enabled: boolean;
  type: string;
  value: string;
  outbound: string;
  comment?: string;
}

interface SingBoxRuleSetItem {
  tag: string;
  type: string;
  format: string;
  url?: string;
  path?: string;
  source_provider?: string;
}

const RULE_TYPES = [
  { value: "domain", label: "DOMAIN (精确域名)" },
  { value: "domain_suffix", label: "DOMAIN-SUFFIX (域名后缀)" },
  { value: "domain_keyword", label: "DOMAIN-KEYWORD (关键词)" },
  { value: "domain_regex", label: "DOMAIN-REGEX (正则)" },
  { value: "ip_cidr", label: "IP-CIDR (目标 IP 段)" },
  { value: "source_ip_cidr", label: "SRC-IP-CIDR (源 IP 段)" },
  { value: "port", label: "DST-PORT (目标端口)" },
  { value: "source_port", label: "SRC-PORT (源端口)" },
  { value: "network", label: "NETWORK (tcp/udp)" },
  { value: "process_name", label: "PROCESS-NAME (进程名)" },
  { value: "process_path", label: "PROCESS-PATH (进程路径)" },
  { value: "rule_set", label: "RULE-SET (规则集)" },
];

const OUTBOUND_OPTIONS = ["Proxies", "direct", "block", "Final"];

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

export function SingBoxPage({ tab }: { tab: SingBoxTab }) {
  const status = useApiPath<any>("/api/v1/singbox/status", [], 4000);
  const updateInfo = useApiPath<any>("/api/v1/component-updates/singbox", [], 15000);
  const data = apiData<any>(status.data, {});
  const updateData = apiData<any>(updateInfo.data, {});
  const overviewQuery = useApiPath<any>("/api/v1/singbox/overview", [], 3000, tab === "overview" && Boolean(data.running || data.status === "running"));
  const overviewData = apiData<any>(overviewQuery.data, {});

  const [busy, setBusy] = useState("");
  const [notice, setNotice] = useState<{ kind: "ok" | "err"; text: string } | null>(null);
  const [syncWarnings, setSyncWarnings] = useState<string[]>([]);

  // Config tab state
  const [configText, setConfigText] = useState("");
  const [configMode, setConfigMode] = useState<"generated" | "custom">("generated");
  const [configLoaded, setConfigLoaded] = useState(false);
  const [configSaving, setConfigSaving] = useState(false);

  // Nodes & subscriptions tab state
  const [subscriptions, setSubscriptions] = useState<SingBoxSubItem[]>([]);
  const [manualLinksText, setManualLinksText] = useState("");
  const [parsedNodes, setParsedNodes] = useState<SingBoxNodeSummary[]>([]);
  const [nodesLoaded, setNodesLoaded] = useState(false);
  const [testMode, setTestMode] = useState<"auto" | "url" | "tcp">("auto");
  const [testUrl, setTestUrl] = useState("https://www.gstatic.com/generate_204");
  const [nodeTestResults, setNodeTestResults] = useState<Record<string, SingBoxNodeTestResult>>({});
  const [testingTag, setTestingTag] = useState("");

  // Rules & rule_sets tab state
  const [proxyGroupTags, setProxyGroupTags] = useState<string[]>([]);
  const [rules, setRules] = useState<SingBoxRuleItem[]>([]);
  const [ruleSets, setRuleSets] = useState<SingBoxRuleSetItem[]>([]);
  const [finalOutbound, setFinalOutbound] = useState("Proxies");
  const [rulesLoaded, setRulesLoaded] = useState(false);
  const [exportedMihomoYAML, setExportedMihomoYAML] = useState("");
  const outboundOptions = Array.from(new Set([...OUTBOUND_OPTIONS, ...proxyGroupTags]));

  // Logs tab state
  const [logs, setLogs] = useState<string[]>([]);

  // Overview: Zashboard & controller secret state
  const [secretVisible, setSecretVisible] = useState(false);
  const [secretCopied, setSecretCopied] = useState(false);
  const [editingSecret, setEditingSecret] = useState(false);
  const [customSecretInput, setCustomSecretInput] = useState("");
  const [secretDirty, setSecretDirty] = useState(false);
  const [savingSecret, setSavingSecret] = useState(false);

  // Overview: Active proxy node & manual switcher state
  const [proxiesMap, setProxiesMap] = useState<Record<string, SingBoxProxyItem>>({});
  const [proxiesLoaded, setProxiesLoaded] = useState(false);
  const [proxiesLoading, setProxiesLoading] = useState(false);
  const [selectedGroup, setSelectedGroup] = useState("");
  const [switchingTarget, setSwitchingTarget] = useState("");
  const [groupDelays, setGroupDelays] = useState<Record<string, number>>({});
  const [testingGroup, setTestingGroup] = useState("");
  const [nodeSearch, setNodeSearch] = useState("");

  const running = Boolean(data.running || data.status === "running");
  const installed = Boolean(data.installed);
  const activeConfigMode = (data.config_mode || configMode) === "custom" ? "custom" : "generated";
  const ports: Array<{ port: number; name: string; listening: boolean }> = Array.isArray(data.health_ports)
    ? data.health_ports
    : [];
  const zashboardUrl = String(data.zashboard_url || "/ui/");
  const zashboardInstalled = data.zashboard_installed !== false;
  const controllerPort = String(data.controller_port || "9090");
  const externalController = String(data.external_controller || `0.0.0.0:${controllerPort}`);
  const canManageSecret = Boolean(data.can_manage_secret);
  const controllerSecret = typeof data.controller_secret === "string" ? data.controller_secret : "";
  const controllerHostDisplay =
    typeof window !== "undefined" && window.location?.hostname
      ? `${window.location.hostname}:${controllerPort}`
      : `127.0.0.1:${controllerPort}`;

  useEffect(() => {
    if (!secretDirty) {
      setCustomSecretInput(controllerSecret);
    }
  }, [controllerSecret, secretDirty]);

  const proxyGroups = useMemo(() => listSingBoxProxyGroups(proxiesMap), [proxiesMap]);
  const activeChain = useMemo(() => resolveActiveProxyChain(proxiesMap), [proxiesMap]);
  const currentGroupItem = useMemo(() => {
    if (selectedGroup && proxiesMap[selectedGroup]) return proxiesMap[selectedGroup];
    return proxyGroups[0] || null;
  }, [selectedGroup, proxiesMap, proxyGroups]);

  const loadProxies = useCallback(async (silent = false) => {
    if (!silent) setProxiesLoading(true);
    try {
      const res = await api<any>("/api/v1/singbox/proxies");
      const payload = apiData<any>(res, {});
      const normalized = normalizeSingBoxProxiesMap(payload);
      setProxiesMap(normalized);
      setSelectedGroup((prev) => {
        if (prev && normalized[prev] && Array.isArray(normalized[prev].all) && normalized[prev].all!.length > 0) {
          return prev;
        }
        const groups = listSingBoxProxyGroups(normalized);
        return groups[0]?.name || "";
      });
    } catch {
      if (!silent) setProxiesMap({});
    } finally {
      setProxiesLoaded(true);
      if (!silent) setProxiesLoading(false);
    }
  }, []);

  const copyControllerSecret = async () => {
    if (!controllerSecret) {
      setNotice({ kind: "ok", text: "当前未设置密码（免密连接），Zashboard 密码框留空即可" });
      return;
    }
    try {
      if (navigator.clipboard && typeof navigator.clipboard.writeText === "function") {
        await navigator.clipboard.writeText(controllerSecret);
      } else {
        const ta = document.createElement("textarea");
        ta.value = controllerSecret;
        ta.setAttribute("readonly", "");
        ta.style.position = "fixed";
        ta.style.opacity = "0";
        document.body.appendChild(ta);
        ta.select();
        document.execCommand("copy");
        document.body.removeChild(ta);
      }
      setSecretCopied(true);
      window.setTimeout(() => setSecretCopied(false), 1800);
    } catch {
      setNotice({ kind: "err", text: "复制失败，请点击眼睛图标显示密码后手动复制" });
    }
  };

  const generateRandomSecret = () => {
    const bytes = new Uint8Array(12);
    if (typeof window !== "undefined" && window.crypto?.getRandomValues) {
      window.crypto.getRandomValues(bytes);
    } else {
      for (let i = 0; i < bytes.length; i++) bytes[i] = Math.floor(Math.random() * 256);
    }
    const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
    setCustomSecretInput(hex);
    setSecretDirty(true);
    setSecretVisible(true);
  };

  const saveControllerSecret = async () => {
    setSavingSecret(true);
    setNotice(null);
    try {
      const res = await api<any>("/api/v1/singbox/controller-secret", {
        method: "PUT",
        body: JSON.stringify({ secret: customSecretInput.trim(), restart: running }),
      });
      if (res?.success === false) throw new Error(res.error || "保存控制器密码失败");
      setSecretDirty(false);
      setEditingSecret(false);
      const saved = String(res?.data?.controller_secret ?? customSecretInput.trim());
      setNotice({
        kind: "ok",
        text: saved
          ? `已更新 Sing-Box 控制器密码${res?.data?.restarted ? "并重启服务生效" : "（下次启动生效）"}`
          : `已清空 Sing-Box 控制器密码（免密模式）${res?.data?.restarted ? "并重启服务生效" : ""}`,
      });
      await status.reload();
      if (tab === "overview") {
        window.setTimeout(() => void loadProxies(true), 600);
      }
    } catch (err) {
      setNotice({ kind: "err", text: err instanceof Error ? err.message : "保存控制器密码失败" });
    } finally {
      setSavingSecret(false);
    }
  };

  const switchProxyNode = async (groupName: string, targetName: string) => {
    if (!groupName || !targetName) return;
    setSwitchingTarget(`${groupName}::${targetName}`);
    setNotice(null);
    try {
      const res = await api<any>(`/api/v1/singbox/proxies/${encodeURIComponent(groupName)}`, {
        method: "PUT",
        body: JSON.stringify({ name: targetName }),
      });
      if (res?.success === false) throw new Error(res.error || "切换节点失败");
      setProxiesMap((prev) => {
        const grp = prev[groupName];
        if (!grp) return prev;
        return { ...prev, [groupName]: { ...grp, now: targetName } };
      });
      setNotice({ kind: "ok", text: `已将「${groupName}」切换为「${targetName}」` });
      void loadProxies(true);
    } catch (err) {
      setNotice({ kind: "err", text: err instanceof Error ? err.message : "切换节点失败" });
    } finally {
      setSwitchingTarget("");
    }
  };

  const testGroupDelay = async (groupName: string) => {
    if (!groupName) return;
    setTestingGroup(groupName);
    setNotice(null);
    try {
      const res = await api<any>(`/api/v1/singbox/group/${encodeURIComponent(groupName)}/delay?timeout=5000`);
      const delaysObj = res?.data?.delays;
      const merged: Record<string, number> = {};
      if (delaysObj && typeof delaysObj === "object") {
        for (const [k, v] of Object.entries(delaysObj)) {
          const ms = Number(v);
          if (Number.isFinite(ms) && ms > 0) merged[k] = Math.round(ms);
        }
      }
      // Fallback to URL Test / TCP Ping batch probe for nodes with no URL-test response (e.g. AnyTLS).
      const candidates = (proxiesMap[groupName]?.all || []).filter((tag) => {
        if (merged[tag]) return false;
        const entry = proxiesMap[tag];
        const t = String(entry?.type || "").toLowerCase();
        return t !== "selector" && t !== "urltest" && t !== "direct" && t !== "block" && t !== "reject";
      });
      if (candidates.length > 0 && Object.keys(merged).length === 0) {
        const batchRes = await api<any>("/api/v1/singbox/nodes/test", {
          method: "POST",
          body: JSON.stringify({ tags: candidates, mode: "auto", timeout: 5000 }),
        });
        const items: any[] = Array.isArray(batchRes?.data?.results) ? batchRes.data.results : [];
        for (const item of items) {
          const tag = String(item?.tag || item?.name || "");
          const ms = Number(item?.delay || 0);
          if (tag && item?.alive && Number.isFinite(ms) && ms > 0) {
            merged[tag] = Math.round(ms);
          }
        }
      }
      if (Object.keys(merged).length > 0) {
        setGroupDelays((prev) => ({ ...prev, ...merged }));
        setNotice({ kind: "ok", text: `「${groupName}」测速完成，${Object.keys(merged).length} 个节点可用` });
      } else {
        setNotice({ kind: "err", text: `「${groupName}」测速未获取到有效延迟，请确认 Sing-Box 运行正常` });
      }
      void loadProxies(true);
    } catch (err) {
      setNotice({ kind: "err", text: err instanceof Error ? err.message : "测速失败" });
    } finally {
      setTestingGroup("");
    }
  };

  const loadConfig = useCallback(async () => {
    setConfigLoaded(false);
    try {
      const res = await api<any>("/api/v1/singbox/config");
      setConfigText(String(res?.content ?? res?.data?.content ?? ""));
      setConfigMode((res?.config_mode ?? res?.data?.config_mode) === "custom" ? "custom" : "generated");
    } catch (err) {
      setNotice({ kind: "err", text: err instanceof Error ? err.message : "加载配置失败" });
    } finally {
      setConfigLoaded(true);
    }
  }, []);

  const loadNodes = useCallback(async () => {
    setNodesLoaded(false);
    try {
      const res = await api<any>("/api/v1/singbox/nodes");
      const payload = apiData<any>(res, {});
      setSubscriptions(Array.isArray(payload.subscriptions) ? payload.subscriptions : []);
      setManualLinksText(Array.isArray(payload.manual_links) ? payload.manual_links.join("\n") : "");
      setParsedNodes(Array.isArray(payload.nodes) ? payload.nodes : []);
      if (payload.config_mode === "custom" || payload.config_mode === "generated") {
        setConfigMode(payload.config_mode);
      }
    } catch (err) {
      setNotice({ kind: "err", text: err instanceof Error ? err.message : "加载订阅与节点失败" });
    } finally {
      setNodesLoaded(true);
    }
  }, []);

  const loadRules = useCallback(async () => {
    setRulesLoaded(false);
    try {
      const res = await api<any>("/api/v1/singbox/rules");
      const payload = apiData<any>(res, {});
      const groups = Array.isArray(payload.proxy_groups) ? payload.proxy_groups : [];
      setProxyGroupTags(groups.map((g: any) => String(g?.tag || "")).filter(Boolean));
      setRules(Array.isArray(payload.rules) ? payload.rules : []);
      setRuleSets(Array.isArray(payload.rule_sets) ? payload.rule_sets : []);
      setFinalOutbound(String(payload.final || "Proxies"));
      if (payload.config_mode === "custom" || payload.config_mode === "generated") {
        setConfigMode(payload.config_mode);
      }
    } catch (err) {
      setNotice({ kind: "err", text: err instanceof Error ? err.message : "加载规则失败" });
    } finally {
      setRulesLoaded(true);
    }
  }, []);

  useEffect(() => {
    if (tab === "overview") void loadProxies(false);
    if (tab === "config") void loadConfig();
    if (tab === "nodes") void loadNodes();
    if (tab === "rules") void loadRules();
  }, [tab, loadProxies, loadConfig, loadNodes, loadRules]);

  useEffect(() => {
    if (tab !== "overview" || !running) return;
    const timer = window.setInterval(() => {
      if (document.visibilityState !== "visible") return;
      void loadProxies(true);
    }, 6000);
    const onVisibility = () => {
      if (document.visibilityState === "visible") void loadProxies(true);
    };
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [tab, running, loadProxies]);

  useEffect(() => {
    if (tab !== "logs") return;
    let cancelled = false;
    const loadLogs = () => {
      if (document.visibilityState !== "visible") return;
      api<any>("/api/v1/singbox/logs?lines=200")
        .then((res) => {
          if (cancelled) return;
          setLogs(Array.isArray(res?.lines) ? res.lines : []);
        })
        .catch(() => {});
    };
    loadLogs();
    const timer = window.setInterval(loadLogs, 4000);
    document.addEventListener("visibilitychange", loadLogs);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", loadLogs);
    };
  }, [tab]);

  const runAction = async (action: "start" | "stop" | "restart") => {
    setBusy(action);
    setNotice(null);
    try {
      const res = await api<any>(`/api/v1/singbox/${action}`, { method: "POST" });
      if (res?.success === false) throw new Error(res.error || "操作失败");
      setNotice({
        kind: "ok",
        text: action === "start" ? "Sing-Box 已启动" : action === "stop" ? "Sing-Box 已停止" : "Sing-Box 已重启",
      });
      await status.reload();
      if (tab === "overview") {
        window.setTimeout(() => void loadProxies(true), 600);
      }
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
      if (res?.success === false) throw new Error(res.error || "安装或更新失败");
      setNotice({ kind: "ok", text: "Sing-Box 已安装/更新完成" });
      await Promise.all([status.reload(), updateInfo.reload()]);
    } catch (err) {
      setNotice({ kind: "err", text: err instanceof Error ? err.message : "安装或更新失败" });
    } finally {
      setBusy("");
    }
  };

  const syncFromMihomo = async (fetchSubscriptions = false) => {
    setBusy("sync");
    setNotice(null);
    try {
      const res = await api<any>("/api/v1/singbox/sync-from-mihomo", {
        method: "POST",
        body: JSON.stringify({ fetch_subscriptions: fetchSubscriptions, restart: running }),
      });
      if (res?.success === false) throw new Error(res.error || "从 Mihomo 同步失败");
      const r = apiData<any>(res, {});
      const warnings: string[] = Array.isArray(r.warnings) ? r.warnings.map(String) : [];
      setSyncWarnings(warnings);
      setNotice({
        kind: warnings.length > 0 && (r.imported_nodes ?? 0) === 0 ? "err" : "ok",
        text: `已从 Mihomo 同步：${r.imported_nodes ?? 0} 个可用节点、新增 ${r.imported_rules ?? 0} 条规则、新增 ${r.imported_rule_sets ?? 0} 个规则集${warnings.length > 0 ? `（含 ${warnings.length} 条告警，请查看下方详情）` : ""}`,
      });
      await status.reload();
      if (tab === "nodes") await loadNodes();
      if (tab === "rules") await loadRules();
      if (tab === "config") await loadConfig();
    } catch (err) {
      setNotice({ kind: "err", text: err instanceof Error ? err.message : "从 Mihomo 同步失败" });
    } finally {
      setBusy("");
    }
  };

  const switchConfigMode = async (mode: "generated" | "custom") => {
    setBusy("mode");
    setNotice(null);
    try {
      const res = await api<any>("/api/v1/singbox/config-mode", {
        method: "POST",
        body: JSON.stringify({ mode, restart: running }),
      });
      if (res?.success === false) throw new Error(res.error || "切换配置模式失败");
      setConfigMode(mode);
      setNotice({
        kind: "ok",
        text:
          mode === "custom"
            ? "已切换为自定义保护模式，修改系统设置不会覆盖 config.json"
            : "已切回托管生成模式，并按独立节点与规则重新生成 config.json",
      });
      await status.reload();
      if (tab === "config") await loadConfig();
    } catch (err) {
      setNotice({ kind: "err", text: err instanceof Error ? err.message : "切换配置模式失败" });
    } finally {
      setBusy("");
    }
  };

  const saveNodes = async (restart: boolean) => {
    setBusy("save-nodes");
    setNotice(null);
    try {
      const manualLinks = manualLinksText
        .split(/\r?\n/)
        .map((line) => line.trim())
        .filter(Boolean);
      const res = await api<any>("/api/v1/singbox/nodes", {
        method: "PUT",
        body: JSON.stringify({
          subscriptions: subscriptions.map((s) => ({ id: s.id, name: s.name, url: s.url })),
          manual_links: manualLinks,
          apply: true,
          restart,
        }),
      });
      if (res?.success === false) throw new Error(res.error || "保存节点失败");
      setNotice({ kind: "ok", text: `已保存，当前共 ${res?.data?.node_count ?? 0} 个可用节点` });
      await Promise.all([loadNodes(), status.reload()]);
    } catch (err) {
      setNotice({ kind: "err", text: err instanceof Error ? err.message : "保存节点失败" });
    } finally {
      setBusy("");
    }
  };

  const refreshSubscription = async (id: string) => {
    setBusy(`refresh-${id}`);
    setNotice(null);
    try {
      const res = await api<any>(`/api/v1/singbox/subscriptions/${encodeURIComponent(id)}/refresh?restart=${running ? "1" : "0"}`, {
        method: "POST",
      });
      if (res?.success === false) throw new Error(res.error || "刷新订阅失败");
      setNotice({ kind: "ok", text: `订阅刷新完成，共 ${res?.data?.node_count ?? 0} 个节点` });
      await Promise.all([loadNodes(), status.reload()]);
    } catch (err) {
      setNotice({ kind: "err", text: err instanceof Error ? err.message : "刷新订阅失败" });
    } finally {
      setBusy("");
    }
  };

  const testSingleNode = async (tag: string) => {
    setTestingTag(tag);
    try {
      const qs = new URLSearchParams({
        mode: testMode,
        url: testUrl.trim() || "https://www.gstatic.com/generate_204",
        timeout: "5000",
      });
      const res = await api<any>(`/api/v1/singbox/proxies/${encodeURIComponent(tag)}/delay?${qs.toString()}`);
      const item = apiData<any>(res, {});
      setNodeTestResults((prev) => ({
        ...prev,
        [tag]: {
          delay: Number(item.delay || 0),
          alive: Boolean(item.alive ?? res?.success),
          method: item.method === "tcp_ping" ? "tcp_ping" : "url_test",
          error: item.error || (res?.success === false ? res?.error : undefined),
        },
      }));
    } catch (err) {
      setNodeTestResults((prev) => ({
        ...prev,
        [tag]: {
          delay: 0,
          alive: false,
          method: testMode === "tcp" ? "tcp_ping" : "url_test",
          error: err instanceof Error ? err.message : "测速失败",
        },
      }));
    } finally {
      setTestingTag("");
    }
  };

  const testAllNodes = async () => {
    if (parsedNodes.length === 0) return;
    setBusy("test-nodes");
    setNotice(null);
    try {
      const res = await api<any>("/api/v1/singbox/nodes/test", {
        method: "POST",
        body: JSON.stringify({
          mode: testMode,
          url: testUrl.trim() || "https://www.gstatic.com/generate_204",
          timeout: 5000,
        }),
      });
      const payload = apiData<any>(res, {});
      const list = Array.isArray(payload.results) ? payload.results : [];
      const next: Record<string, SingBoxNodeTestResult> = {};
      for (const item of list) {
        const tag = String(item?.tag || item?.name || "");
        if (!tag) continue;
        next[tag] = {
          delay: Number(item.delay || 0),
          alive: Boolean(item.alive),
          method: item.method === "tcp_ping" ? "tcp_ping" : "url_test",
          error: item.error ? String(item.error) : undefined,
        };
      }
      setNodeTestResults(next);
      const summary = payload.summary || {};
      const modeLabel = testMode === "tcp" ? "TCP Ping" : testMode === "url" ? "真连接 URL Test" : "自动（真连接优先 / TCP 回退）";
      setNotice({
        kind: "ok",
        text: `${modeLabel} 测速完成：可用 ${summary.alive ?? 0} / ${summary.total ?? list.length} 个节点`,
      });
    } catch (err) {
      setNotice({ kind: "err", text: err instanceof Error ? err.message : "批量测速失败" });
    } finally {
      setBusy("");
    }
  };

  const saveRules = async (restart: boolean) => {
    setBusy("save-rules");
    setNotice(null);
    try {
      const res = await api<any>("/api/v1/singbox/rules", {
        method: "PUT",
        body: JSON.stringify({
          rules,
          rule_sets: ruleSets,
          final: finalOutbound,
          restart,
        }),
      });
      if (res?.success === false) throw new Error(res.error || "保存规则失败");
      setNotice({ kind: "ok", text: `规则已保存（${rules.length} 条规则，${ruleSets.length} 个规则集）` });
      await Promise.all([loadRules(), status.reload()]);
    } catch (err) {
      setNotice({ kind: "err", text: err instanceof Error ? err.message : "保存规则失败" });
    } finally {
      setBusy("");
    }
  };

  const exportMihomoRules = async () => {
    setBusy("export");
    setNotice(null);
    try {
      const res = await api<any>("/api/v1/singbox/rules/export-mihomo", { method: "POST" });
      setExportedMihomoYAML(String(res?.data?.yaml || ""));
      setNotice({ kind: "ok", text: "已生成兼容 Mihomo 的 YAML 规则列表" });
    } catch (err) {
      setNotice({ kind: "err", text: err instanceof Error ? err.message : "导出失败" });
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
      if (!res?.valid) throw new Error(res?.error || "配置校验失败");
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
      if (res?.success === false) throw new Error(res.message || res.error || "保存配置失败");
      setConfigMode("custom");
      setNotice({
        kind: "ok",
        text: restart && res?.restarted
          ? "配置已保存（已自动启用自定义保护模式）并重启 Sing-Box"
          : "配置已保存（已自动启用自定义保护模式，设置页修改不会覆盖）",
      });
      await status.reload();
    } catch (err) {
      setNotice({ kind: "err", text: err instanceof Error ? err.message : "保存配置失败" });
    } finally {
      setConfigSaving(false);
    }
  };

  const moveRule = (index: number, delta: number) => {
    const nextIdx = index + delta;
    if (nextIdx < 0 || nextIdx >= rules.length) return;
    const copy = [...rules];
    const [item] = copy.splice(index, 1);
    copy.splice(nextIdx, 0, item);
    setRules(copy);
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
              <p className="text-sm text-muted-foreground">独立节点存储、规则互转、配置保护与服务管理</p>
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            {(
              [
                { key: "overview", label: "概览", href: "/singbox/overview" },
                { key: "nodes", label: "订阅与节点", href: "/singbox/nodes" },
                { key: "rules", label: "规则管理", href: "/singbox/rules" },
                { key: "connections", label: "连接管理", href: "/singbox/connections" },
                { key: "config", label: "配置管理", href: "/singbox/config" },
                { key: "logs", label: "日志查看", href: "/singbox/logs" },
              ] as const
            ).map((item) => (
              <Link
                key={item.key}
                href={item.href}
                className={
                  "rounded-lg border px-3 py-1.5 text-sm font-medium transition " +
                  (tab === item.key ? "border-primary bg-primary/10 text-primary" : "border-border hover:bg-accent")
                }
              >
                {item.label}
              </Link>
            ))}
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

        {activeConfigMode !== "custom" && Number(data.node_count ?? 0) === 0 && (
          <div className="rounded-lg border border-amber-500/40 bg-amber-500/10 px-4 py-3 text-sm text-amber-800 dark:text-amber-200">
            <strong>注意：</strong>当前 Sing-Box 独立节点池为空（0 个可用节点），托管生成的{" "}
            <code className="font-mono">Proxies</code> 策略组将仅包含 <code className="font-mono">direct</code>
            （全部直连）。切换核心前请先点击「从 Mihomo 同步」或在「节点与订阅」页添加节点。
          </div>
        )}

        {Array.isArray(data.failed_subscriptions) && data.failed_subscriptions.length > 0 && (
          <div className="rounded-lg border border-destructive/50 bg-destructive/10 px-4 py-3 text-sm text-destructive">
            <div className="font-semibold">
              订阅异常告警：{data.failed_subscriptions.length} 个订阅当前为 0 节点或拉取失败
            </div>
            <ul className="mt-1.5 list-disc space-y-1 pl-5 text-xs">
              {data.failed_subscriptions.map((sub: any, idx: number) => (
                <li key={sub?.id || idx} className="break-all">
                  <span className="font-medium">{String(sub?.name || sub?.id || "未命名订阅")}</span>
                  ：{Number(sub?.node_count ?? 0)} 个节点
                  {sub?.last_error ? `（${String(sub.last_error)}）` : "（未能从订阅或本地缓存解析出节点）"}
                </li>
              ))}
            </ul>
          </div>
        )}

        {syncWarnings.length > 0 && (
          <div className="rounded-lg border border-amber-500/40 bg-amber-500/10 px-4 py-3 text-sm text-amber-800 dark:text-amber-200">
            <div className="flex items-center justify-between gap-2 font-medium">
              <span>同步转换告警（{syncWarnings.length} 条）</span>
              <button
                type="button"
                onClick={() => setSyncWarnings([])}
                className="text-xs underline opacity-80 hover:opacity-100"
              >
                收起
              </button>
            </div>
            <ul className="mt-2 list-disc space-y-1 pl-5 text-xs">
              {syncWarnings.map((w, idx) => (
                <li key={idx} className="break-all">
                  {w}
                </li>
              ))}
            </ul>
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
                <span
                  className={
                    "inline-flex items-center gap-1 rounded-full border px-2.5 py-0.5 text-xs font-medium " +
                    (activeConfigMode === "custom"
                      ? "border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300"
                      : "border-primary/30 bg-primary/10 text-primary")
                  }
                >
                  <Lock className="h-3 w-3" />
                  {activeConfigMode === "custom" ? "自定义保护模式" : "托管生成模式"}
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

              <div className="flex flex-wrap gap-4 text-xs text-muted-foreground">
                <span>节点：{data.node_count ?? 0}</span>
                <span>订阅：{data.subscription_count ?? 0}</span>
                <span>规则：{data.rule_count ?? 0}</span>
                <span>规则集：{data.rule_set_count ?? 0}</span>
                <span className="font-mono">配置：{String(data.config_path || "configs/singbox/config.json")}</span>
              </div>
            </div>

            <div className="flex flex-wrap gap-2">
              <a
                href={zashboardUrl}
                target="_blank"
                rel="noreferrer"
                onClick={(event) => {
                  event.preventDefault();
                  void openZashboard(zashboardUrl);
                }}
                className="inline-flex h-9 items-center gap-1.5 rounded-lg border border-sky-500/40 bg-sky-500/10 px-3 text-sm font-medium text-sky-700 transition hover:bg-sky-500/20 dark:text-sky-300"
                title={`一键进入 Zashboard（自动填充当前主机与 :${controllerPort} 密码）`}
              >
                <ExternalLink className="h-4 w-4" />
                一键进入 Zashboard
              </a>
              <button
                type="button"
                disabled={!!busy}
                onClick={() => void syncFromMihomo(true)}
                className="inline-flex h-9 items-center gap-1.5 rounded-lg border border-primary/40 bg-primary/10 px-3 text-sm font-medium text-primary transition hover:bg-primary/20 disabled:opacity-50"
              >
                <ArrowRightLeft className="h-4 w-4" />
                {busy === "sync" ? "同步中..." : "从 Mihomo 同步"}
              </button>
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

        {tab === "overview" && (
          <div className="space-y-4">
            <section className="grid grid-cols-2 gap-3 lg:grid-cols-4">
              <div className="rounded-xl border bg-card px-4 py-3">
                <div className="text-xs text-muted-foreground">实时下载速率</div>
                <div className="mt-1 font-mono text-lg font-semibold text-emerald-600 dark:text-emerald-400">
                  {running ? `${formatBytes(Number(overviewData.download_speed ?? overviewData.downloadSpeed ?? 0))}/s` : "-"}
                </div>
              </div>
              <div className="rounded-xl border bg-card px-4 py-3">
                <div className="text-xs text-muted-foreground">实时上传速率</div>
                <div className="mt-1 font-mono text-lg font-semibold text-sky-600 dark:text-sky-400">
                  {running ? `${formatBytes(Number(overviewData.upload_speed ?? overviewData.uploadSpeed ?? 0))}/s` : "-"}
                </div>
              </div>
              <div className="rounded-xl border bg-card px-4 py-3">
                <div className="text-xs text-muted-foreground">活跃连接数</div>
                <div className="mt-1 font-mono text-lg font-semibold">
                  {running ? Number(overviewData.active_connections ?? overviewData.activeConnections ?? 0) : 0}
                </div>
              </div>
              <div className="rounded-xl border bg-card px-4 py-3">
                <div className="text-xs text-muted-foreground">累计流量（下 / 上）</div>
                <div className="mt-1 font-mono text-sm font-semibold">
                  {running
                    ? `${formatBytes(Number(overviewData.downloadTotal ?? 0))} / ${formatBytes(Number(overviewData.uploadTotal ?? 0))}`
                    : "-"}
                </div>
              </div>
            </section>

            <section className="rounded-xl border bg-card p-5 space-y-4">
              <div className="flex flex-wrap items-start justify-between gap-3">
                <div className="space-y-1">
                  <div className="flex items-center gap-2 font-semibold">
                    <KeyRound className="h-5 w-5 text-primary" />
                    Zashboard 快捷入口与控制端口（:{controllerPort}）
                  </div>
                  <p className="text-xs text-muted-foreground">
                    点击「一键进入 Zashboard」将自动填入当前主机与控制密码；如需用外部 Zashboard / Clash 客户端手动连接，可直接复制或自定义密码。
                  </p>
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  <a
                    href={zashboardUrl}
                    target="_blank"
                    rel="noreferrer"
                    onClick={(event) => {
                      event.preventDefault();
                      void openZashboard(zashboardUrl);
                    }}
                    className="inline-flex h-9 items-center gap-1.5 rounded-lg bg-primary px-3.5 text-sm font-medium text-primary-foreground transition hover:bg-primary/90"
                  >
                    <ExternalLink className="h-4 w-4" />
                    一键进入 Zashboard
                  </a>
                  {!zashboardInstalled && (
                    <Link
                      href="/settings"
                      className="inline-flex h-9 items-center gap-1.5 rounded-lg border border-amber-500/40 bg-amber-500/10 px-3 text-xs font-medium text-amber-700 hover:bg-amber-500/20 dark:text-amber-300"
                    >
                      去组件更新安装内置 Zashboard
                    </Link>
                  )}
                </div>
              </div>

              <div className="grid gap-3 rounded-lg border bg-muted/20 p-3.5 lg:grid-cols-[1fr_auto] lg:items-center">
                <div className="grid gap-2 text-xs sm:grid-cols-2">
                  <div className="space-y-0.5">
                    <div className="text-muted-foreground">控制器地址（外部面板填写）</div>
                    <div className="font-mono text-sm font-medium">
                      http://{controllerHostDisplay}
                      <span className="ml-2 text-xs text-muted-foreground">（监听 {externalController}）</span>
                    </div>
                  </div>
                  <div className="space-y-0.5">
                    <div className="text-muted-foreground">控制器密码（Secret）</div>
                    {canManageSecret ? (
                      <div className="flex flex-wrap items-center gap-2">
                        <code className="rounded bg-background px-2 py-1 font-mono text-xs border">
                          {controllerSecret
                            ? secretVisible
                              ? controllerSecret
                              : "•".repeat(Math.min(Math.max(controllerSecret.length, 10), 24))
                            : "未设置（免密）"}
                        </code>
                        {controllerSecret && (
                          <button
                            type="button"
                            onClick={() => setSecretVisible((v) => !v)}
                            className="inline-flex h-7 items-center gap-1 rounded-md border border-input bg-background px-2 text-xs hover:bg-accent"
                            title={secretVisible ? "隐藏密码" : "显示密码"}
                          >
                            {secretVisible ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
                            {secretVisible ? "隐藏" : "显示"}
                          </button>
                        )}
                      </div>
                    ) : (
                      <div className="text-xs text-muted-foreground">仅管理员可查看与修改控制密码</div>
                    )}
                  </div>
                </div>

                {canManageSecret && (
                  <div className="flex flex-wrap items-center gap-2">
                    <button
                      type="button"
                      onClick={() => void copyControllerSecret()}
                      className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-input bg-background px-3 text-xs font-medium hover:bg-accent"
                    >
                      {secretCopied ? <Check className="h-3.5 w-3.5 text-green-600" /> : <Copy className="h-3.5 w-3.5" />}
                      {secretCopied ? "已复制密码" : "复制密码"}
                    </button>
                    <button
                      type="button"
                      onClick={() => {
                        setEditingSecret((open) => {
                          if (!open) {
                            setCustomSecretInput(controllerSecret);
                            setSecretDirty(false);
                          }
                          return !open;
                        });
                      }}
                      className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-primary/40 bg-primary/10 px-3 text-xs font-medium text-primary hover:bg-primary/20"
                    >
                      <KeyRound className="h-3.5 w-3.5" />
                      {editingSecret ? "收起修改" : "自定义密码"}
                    </button>
                  </div>
                )}
              </div>

              {canManageSecret && editingSecret && (
                <div className="flex flex-wrap items-center gap-2 rounded-lg border border-dashed bg-muted/10 p-3">
                  <input
                    type={secretVisible ? "text" : "password"}
                    value={customSecretInput}
                    onChange={(e) => {
                      setCustomSecretInput(e.target.value);
                      setSecretDirty(true);
                    }}
                    placeholder="输入自定义密码（留空表示取消密码验证）"
                    className="h-9 min-w-[240px] flex-1 rounded-lg border border-input bg-background px-3 font-mono text-xs"
                  />
                  <button
                    type="button"
                    onClick={generateRandomSecret}
                    className="inline-flex h-9 items-center gap-1.5 rounded-lg border border-input bg-background px-3 text-xs font-medium hover:bg-accent"
                  >
                    <Dices className="h-3.5 w-3.5" />
                    随机生成
                  </button>
                  <button
                    type="button"
                    disabled={savingSecret}
                    onClick={() => void saveControllerSecret()}
                    className="inline-flex h-9 items-center gap-1.5 rounded-lg bg-primary px-3.5 text-xs font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50"
                  >
                    <Save className="h-3.5 w-3.5" />
                    {savingSecret ? "保存中..." : running ? "保存并重启生效" : "保存密码"}
                  </button>
                  <button
                    type="button"
                    onClick={() => {
                      setEditingSecret(false);
                      setSecretDirty(false);
                      setCustomSecretInput(controllerSecret);
                    }}
                    className="inline-flex h-9 items-center rounded-lg border border-input bg-background px-3 text-xs font-medium hover:bg-accent"
                  >
                    取消
                  </button>
                </div>
              )}
            </section>

            <section className="rounded-xl border bg-card p-5 space-y-4">
              <div className="flex flex-wrap items-start justify-between gap-3">
                <div className="space-y-1">
                  <div className="flex items-center gap-2 font-semibold">
                    <Radio className="h-5 w-5 text-primary" />
                    当前代理节点与手动选择
                  </div>
                  <p className="text-xs text-muted-foreground">
                    实时读取 Sing-Box 控制器策略组状态；点击「手动选择」类型策略组内的节点即可立即切换。
                  </p>
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  {currentGroupItem && (
                    <button
                      type="button"
                      disabled={!running || !!testingGroup}
                      onClick={() => void testGroupDelay(currentGroupItem.name)}
                      className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-input bg-background px-3 text-xs font-medium hover:bg-accent disabled:opacity-50"
                    >
                      <Gauge className={"h-3.5 w-3.5 " + (testingGroup === currentGroupItem.name ? "animate-pulse" : "")} />
                      {testingGroup === currentGroupItem.name ? "测速中..." : `测速「${currentGroupItem.name}」`}
                    </button>
                  )}
                  <button
                    type="button"
                    disabled={proxiesLoading}
                    onClick={() => void loadProxies(false)}
                    className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-input bg-background px-3 text-xs font-medium hover:bg-accent disabled:opacity-50"
                  >
                    <RefreshCw className={"h-3.5 w-3.5 " + (proxiesLoading ? "animate-spin" : "")} />
                    刷新节点
                  </button>
                </div>
              </div>

              {!running ? (
                <div className="rounded-lg border border-dashed p-5 text-center text-xs text-muted-foreground">
                  Sing-Box 当前未运行，启动服务后即可在此查看当前连接节点并手动切换。
                </div>
              ) : !proxiesLoaded ? (
                <div className="rounded-lg border border-dashed p-5 text-center text-xs text-muted-foreground">
                  正在读取 Sing-Box 代理策略组...
                </div>
              ) : proxyGroups.length === 0 ? (
                <div className="rounded-lg border border-dashed p-5 text-center text-xs text-muted-foreground">
                  暂未从控制器读取到策略组。请确认 Sing-Box 已启用 <code className="font-mono">clash_api</code>（:{controllerPort}）且配置中包含代理节点。
                </div>
              ) : (
                <div className="space-y-4">
                  {activeChain && (
                    <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-primary/25 bg-primary/5 px-4 py-3">
                      <div className="space-y-1">
                        <div className="text-xs text-muted-foreground">当前实际出口节点</div>
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="h-2.5 w-2.5 rounded-full bg-green-500" />
                          <span className="text-base font-semibold">{activeChain.leafName}</span>
                          {activeChain.leafType && (
                            <span className="rounded bg-primary/10 px-1.5 py-0.5 font-mono text-[11px] text-primary">
                              {activeChain.leafType}
                            </span>
                          )}
                          {(groupDelays[activeChain.leafName] || activeChain.leafDelay) > 0 && (
                            <span
                              className={
                                "rounded px-1.5 py-0.5 font-mono text-[11px] font-medium " +
                                ((groupDelays[activeChain.leafName] || activeChain.leafDelay) < 200
                                  ? "bg-green-500/15 text-green-700 dark:text-green-300"
                                  : (groupDelays[activeChain.leafName] || activeChain.leafDelay) < 500
                                    ? "bg-amber-500/15 text-amber-700 dark:text-amber-300"
                                    : "bg-destructive/15 text-destructive")
                              }
                            >
                              {groupDelays[activeChain.leafName] || activeChain.leafDelay} ms
                            </span>
                          )}
                        </div>
                      </div>
                      <div className="text-xs text-muted-foreground">
                        路由链路：
                        <span className="ml-1 font-mono text-foreground">{activeChain.chain.join(" → ")}</span>
                      </div>
                    </div>
                  )}

                  <div className="flex flex-wrap items-center gap-2">
                    {proxyGroups.map((group) => {
                      const active = currentGroupItem?.name === group.name;
                      const selectable = isSelectorGroup(group);
                      return (
                        <button
                          key={group.name}
                          type="button"
                          onClick={() => {
                            setSelectedGroup(group.name);
                            setNodeSearch("");
                          }}
                          className={
                            "inline-flex items-center gap-2 rounded-lg border px-3 py-1.5 text-xs font-medium transition " +
                            (active
                              ? "border-primary bg-primary/10 text-primary"
                              : "border-border bg-background text-foreground hover:bg-accent")
                          }
                        >
                          <span>{group.name}</span>
                          <span className="rounded bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">
                            {selectable ? "手动" : group.type || "自动"}
                          </span>
                          {group.now && (
                            <span className="max-w-[140px] truncate text-[11px] text-muted-foreground">
                              {group.now}
                            </span>
                          )}
                        </button>
                      );
                    })}
                  </div>

                  {currentGroupItem && (
                    <div className="space-y-3">
                      <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-muted-foreground">
                        <div className="flex flex-wrap items-center gap-2">
                          <span>
                            策略组 <strong className="text-foreground">{currentGroupItem.name}</strong>
                            （{isSelectorGroup(currentGroupItem) ? "支持手动切换" : `${currentGroupItem.type || "自动"} 策略组，由内核自动选择`}）
                          </span>
                          {currentGroupItem.now && (
                            <span>
                              当前选中：<strong className="text-foreground">{currentGroupItem.now}</strong>
                            </span>
                          )}
                        </div>
                        {(currentGroupItem.all?.length || 0) > 8 && (
                          <div className="relative">
                            <Search className="pointer-events-none absolute left-2.5 top-2 h-3.5 w-3.5 text-muted-foreground" />
                            <input
                              type="text"
                              value={nodeSearch}
                              onChange={(e) => setNodeSearch(e.target.value)}
                              placeholder="筛选节点..."
                              className="h-7 w-44 rounded-md border border-input bg-background pl-8 pr-2 text-xs text-foreground"
                            />
                          </div>
                        )}
                      </div>

                      {!isSelectorGroup(currentGroupItem) && (
                        <div className="rounded-lg border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs text-amber-800 dark:text-amber-200">
                          当前查看的是自动测速组（{currentGroupItem.type}），Sing-Box 会自动挑选延迟最低的节点。如需固定某个节点，请切换到上方的手动策略组（如 <code className="font-mono">Proxies</code>）直接选择目标节点。
                        </div>
                      )}

                      <div className="grid gap-2 sm:grid-cols-2 lg:grid-cols-3">
                        {(currentGroupItem.all || [])
                          .filter((name) => !nodeSearch.trim() || name.toLowerCase().includes(nodeSearch.trim().toLowerCase()))
                          .map((candidateName) => {
                            const entry = proxiesMap[candidateName];
                            const isSelected = currentGroupItem.now === candidateName;
                            const selectable = isSelectorGroup(currentGroupItem);
                            const isSwitching = switchingTarget === `${currentGroupItem.name}::${candidateName}`;
                            const delayMs = groupDelays[candidateName] || latestProxyDelay(entry);
                            const subSelected = entry?.now ? ` → ${entry.now}` : "";
                            return (
                              <button
                                key={candidateName}
                                type="button"
                                disabled={!selectable || !!switchingTarget}
                                onClick={() => {
                                  if (selectable && !isSelected) {
                                    void switchProxyNode(currentGroupItem.name, candidateName);
                                  }
                                }}
                                className={
                                  "flex flex-col items-start gap-1.5 rounded-lg border px-3 py-2.5 text-left transition " +
                                  (isSelected
                                    ? "border-primary bg-primary/10 ring-1 ring-primary/30"
                                    : selectable
                                      ? "border-border bg-muted/20 hover:border-primary/40 hover:bg-accent/50"
                                      : "border-border bg-muted/10 opacity-85 cursor-default")
                                }
                              >
                                <div className="flex w-full items-center justify-between gap-2">
                                  <span className="truncate text-xs font-medium text-foreground" title={candidateName}>
                                    {candidateName}
                                  </span>
                                  {isSwitching ? (
                                    <RefreshCw className="h-3.5 w-3.5 shrink-0 animate-spin text-primary" />
                                  ) : isSelected ? (
                                    <CheckCircle2 className="h-3.5 w-3.5 shrink-0 text-primary" />
                                  ) : null}
                                </div>
                                <div className="flex w-full items-center justify-between gap-2 text-[11px] text-muted-foreground">
                                  <span className="truncate font-mono">
                                    {entry?.type || "Outbound"}
                                    {subSelected}
                                  </span>
                                  {delayMs > 0 ? (
                                    <span
                                      className={
                                        "shrink-0 font-mono font-medium " +
                                        (delayMs < 200
                                          ? "text-green-600 dark:text-green-400"
                                          : delayMs < 500
                                            ? "text-amber-600 dark:text-amber-400"
                                            : "text-destructive")
                                      }
                                    >
                                      {delayMs} ms
                                    </span>
                                  ) : (
                                    <span className="shrink-0 opacity-60">-</span>
                                  )}
                                </div>
                              </button>
                            );
                          })}
                      </div>
                    </div>
                  )}
                </div>
              )}
            </section>
          </div>
        )}

        {tab === "nodes" && (
          <div className="space-y-4">
            <section className="rounded-xl border bg-card p-5 space-y-4">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2 font-semibold">
                  <Network className="h-5 w-5 text-primary" />
                  HTTP 订阅（支持 Clash YAML / Base64 / Sing-Box JSON）
                </div>
                <div className="flex flex-wrap gap-2">
                  <button
                    type="button"
                    onClick={() =>
                      setSubscriptions((prev) => [
                        ...prev,
                        { id: `sub-${Date.now()}`, name: `订阅 ${prev.length + 1}`, url: "" },
                      ])
                    }
                    className="inline-flex h-8 items-center gap-1 rounded-lg border border-input bg-background px-3 text-xs font-medium hover:bg-accent"
                  >
                    <Plus className="h-3.5 w-3.5" />
                    添加订阅
                  </button>
                  <button
                    type="button"
                    disabled={!!busy || subscriptions.length === 0}
                    onClick={() => void refreshSubscription("all")}
                    className="inline-flex h-8 items-center gap-1 rounded-lg border border-input bg-background px-3 text-xs font-medium hover:bg-accent disabled:opacity-50"
                  >
                    <RefreshCw className={"h-3.5 w-3.5 " + (busy === "refresh-all" ? "animate-spin" : "")} />
                    刷新全部订阅
                  </button>
                </div>
              </div>

              {subscriptions.length === 0 ? (
                <div className="rounded-lg border border-dashed p-4 text-center text-xs text-muted-foreground">
                  暂无订阅。可点击“添加订阅”或顶部“从 Mihomo 同步”导入已有订阅与节点。
                </div>
              ) : (
                <div className="space-y-2">
                  {subscriptions.map((sub, idx) => (
                    <div key={sub.id || idx} className="grid gap-2 rounded-lg border p-3 sm:grid-cols-[160px_1fr_auto]">
                      <input
                        value={sub.name}
                        onChange={(e) =>
                          setSubscriptions((list) =>
                            list.map((item, i) => (i === idx ? { ...item, name: e.target.value } : item))
                          )
                        }
                        placeholder="订阅名称"
                        className="h-9 rounded-md border bg-background px-2.5 text-xs"
                      />
                      <div className="space-y-1">
                        <input
                          value={sub.url}
                          onChange={(e) =>
                            setSubscriptions((list) =>
                              list.map((item, i) => (i === idx ? { ...item, url: e.target.value } : item))
                            )
                          }
                          placeholder="https://example.com/subscription"
                          className="h-9 w-full rounded-md border bg-background px-2.5 font-mono text-xs"
                        />
                        <div className="flex flex-wrap gap-3 text-[11px] text-muted-foreground">
                          <span>已解析节点：{sub.node_count ?? 0}</span>
                          {sub.updated_at && <span>更新于：{sub.updated_at}</span>}
                          {sub.last_error && <span className="text-destructive">{sub.last_error}</span>}
                        </div>
                      </div>
                      <div className="flex items-start gap-1">
                        <button
                          type="button"
                          disabled={!!busy || !sub.url}
                          onClick={() => void refreshSubscription(sub.id)}
                          className="inline-flex h-9 items-center rounded-md border px-2.5 text-xs hover:bg-accent disabled:opacity-50"
                          title="拉取更新"
                        >
                          <RefreshCw className={"h-3.5 w-3.5 " + (busy === `refresh-${sub.id}` ? "animate-spin" : "")} />
                        </button>
                        <button
                          type="button"
                          onClick={() => setSubscriptions((list) => list.filter((_, i) => i !== idx))}
                          className="inline-flex h-9 items-center rounded-md border px-2.5 text-xs text-destructive hover:bg-destructive/10"
                          title="删除"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    </div>
                  ))}
                </div>
              )}

              <div className="space-y-2 border-t pt-4">
                <label className="text-sm font-medium">手工节点分享链接（每行一条，支持协议：VLESS / VMess / Shadowsocks / Trojan / Hysteria2 / TUIC / AnyTLS）</label>
                <textarea
                  value={manualLinksText}
                  onChange={(e) => setManualLinksText(e.target.value)}
                  disabled={!nodesLoaded}
                  rows={5}
                  spellCheck={false}
                  placeholder="每行粘贴一条节点分享链接"
                  className="w-full rounded-lg border bg-muted/30 p-3 font-mono text-xs focus:outline-none focus:ring-2 focus:ring-primary/40"
                />
              </div>

              <div className="flex flex-wrap justify-end gap-2">
                <button
                  type="button"
                  disabled={!!busy}
                  onClick={() => void saveNodes(false)}
                  className="inline-flex h-9 items-center gap-1.5 rounded-lg border border-input bg-background px-3 text-xs font-medium hover:bg-accent disabled:opacity-50"
                >
                  <Save className="h-3.5 w-3.5" />
                  保存节点库
                </button>
                <button
                  type="button"
                  disabled={!!busy}
                  onClick={() => void saveNodes(true)}
                  className="inline-flex h-9 items-center gap-1.5 rounded-lg bg-primary px-3 text-xs font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50"
                >
                  <Save className="h-3.5 w-3.5" />
                  保存并应用重启
                </button>
              </div>
            </section>

            <section className="rounded-xl border bg-card p-5 space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div>
                  <div className="text-sm font-semibold">已生效节点列表（{parsedNodes.length}）</div>
                  <p className="mt-0.5 text-[11px] text-muted-foreground">
                    使用真连接测速（URL Test）与 TCP Ping，不依赖 ICMP Ping，兼容 AnyTLS / Hysteria2 / TUIC / VLESS 等协议。
                  </p>
                </div>
                {parsedNodes.length > 0 && (
                  <div className="flex flex-wrap items-center gap-2">
                    <select
                      aria-label="测速方式"
                      value={testMode}
                      onChange={(e) => setTestMode(e.target.value as "auto" | "url" | "tcp")}
                      className="h-8 rounded-md border bg-background px-2 text-xs"
                    >
                      <option value="auto">自动（真连接优先 / TCP 回退）</option>
                      <option value="url">真连接测速 (URL Test)</option>
                      <option value="tcp">TCP Ping（握手测速）</option>
                    </select>
                    {testMode !== "tcp" && (
                      <input
                        aria-label="测速 URL"
                        value={testUrl}
                        onChange={(e) => setTestUrl(e.target.value)}
                        placeholder="https://www.gstatic.com/generate_204"
                        className="h-8 w-56 rounded-md border bg-background px-2 font-mono text-[11px]"
                      />
                    )}
                    <button
                      type="button"
                      disabled={!!busy}
                      onClick={() => void testAllNodes()}
                      className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-primary/40 bg-primary/10 px-3 text-xs font-medium text-primary hover:bg-primary/20 disabled:opacity-50"
                    >
                      <Gauge className={"h-3.5 w-3.5 " + (busy === "test-nodes" ? "animate-pulse" : "")} />
                      {busy === "test-nodes" ? "测速中..." : "全部测速"}
                    </button>
                  </div>
                )}
              </div>
              {parsedNodes.length === 0 ? (
                <div className="text-xs text-muted-foreground">暂无已解析节点。保存订阅后点击“刷新全部订阅”，或粘贴手工分享链接。</div>
              ) : (
                <div className="grid gap-2 sm:grid-cols-2 lg:grid-cols-3">
                  {parsedNodes.map((n) => {
                    const tr = nodeTestResults[n.tag];
                    const delayTone = !tr
                      ? "text-muted-foreground"
                      : !tr.alive || tr.delay <= 0
                        ? "text-destructive"
                        : tr.delay < 200
                          ? "text-emerald-600 dark:text-emerald-400"
                          : tr.delay < 600
                            ? "text-amber-600 dark:text-amber-400"
                            : "text-rose-600 dark:text-rose-400";
                    return (
                      <div key={n.tag} className="rounded-lg border bg-muted/20 p-3 text-xs">
                        <div className="flex items-center justify-between gap-2">
                          <span className="truncate font-semibold" title={n.tag}>{n.tag}</span>
                          <span className="shrink-0 rounded bg-primary/10 px-1.5 py-0.5 font-mono text-[10px] uppercase text-primary">{n.type}</span>
                        </div>
                        <div className="mt-1 flex items-center justify-between gap-2">
                          <span className="truncate font-mono text-[11px] text-muted-foreground">
                            {n.server}:{n.server_port}
                          </span>
                          <button
                            type="button"
                            disabled={!!busy || testingTag === n.tag}
                            onClick={() => void testSingleNode(n.tag)}
                            title={tr?.error || "点击测速"}
                            className={`inline-flex shrink-0 items-center gap-1 rounded border px-1.5 py-0.5 font-mono text-[10px] hover:bg-accent disabled:opacity-50 ${delayTone}`}
                          >
                            {testingTag === n.tag
                              ? "测速中..."
                              : tr
                                ? tr.alive && tr.delay > 0
                                  ? `${tr.delay}ms · ${tr.method === "tcp_ping" ? "TCP" : "URL"}`
                                  : `超时 · ${tr.method === "tcp_ping" ? "TCP" : "URL"}`
                                : "测速"}
                          </button>
                        </div>
                      </div>
                    );
                  })}
                </div>
              )}
            </section>
          </div>
        )}

        {tab === "rules" && (
          <div className="space-y-4">
            <section className="rounded-xl border bg-card p-5 space-y-4">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2 font-semibold">
                  <Shield className="h-5 w-5 text-primary" />
                  路由规则编辑器（支持与 Mihomo 互转）
                </div>
                <div className="flex flex-wrap gap-2">
                  <button
                    type="button"
                    onClick={() =>
                      setRules((prev) => [
                        ...prev,
                        {
                          id: `rule-${Date.now()}`,
                          enabled: true,
                          type: "domain_suffix",
                          value: "",
                          outbound: "Proxies",
                        },
                      ])
                    }
                    className="inline-flex h-8 items-center gap-1 rounded-lg border border-input bg-background px-3 text-xs font-medium hover:bg-accent"
                  >
                    <Plus className="h-3.5 w-3.5" />
                    新增规则
                  </button>
                  <button
                    type="button"
                    disabled={!!busy}
                    onClick={() => void exportMihomoRules()}
                    className="inline-flex h-8 items-center gap-1 rounded-lg border border-input bg-background px-3 text-xs font-medium hover:bg-accent disabled:opacity-50"
                  >
                    <ArrowRightLeft className="h-3.5 w-3.5" />
                    导出为 Mihomo YAML
                  </button>
                </div>
              </div>

              <div className="flex flex-wrap items-center gap-3 rounded-lg border bg-muted/20 p-3 text-xs">
                <span className="font-medium">默认兜底出站（route.final）：</span>
                <select
                  value={finalOutbound}
                  onChange={(e) => setFinalOutbound(e.target.value)}
                  className="h-8 rounded-md border bg-background px-2 text-xs"
                >
                  {outboundOptions.map((opt) => (
                    <option key={opt} value={opt}>{opt}</option>
                  ))}
                </select>
                {proxyGroupTags.length > 0 && (
                  <span className="text-muted-foreground">已同步策略组：{proxyGroupTags.length} 个</span>
                )}
              </div>

              {!rulesLoaded ? (
                <div className="text-xs text-muted-foreground">正在加载规则...</div>
              ) : rules.length === 0 ? (
                <div className="rounded-lg border border-dashed p-4 text-center text-xs text-muted-foreground">
                  暂无自定义规则。可点击“新增规则”或顶部“从 Mihomo 同步”自动转换 Mihomo 规则与规则集。
                </div>
              ) : (
                <div className="space-y-2">
                  {rules.map((rule, idx) => (
                    <div key={rule.id || idx} className="grid items-center gap-2 rounded-lg border p-2.5 sm:grid-cols-[auto_170px_1fr_130px_auto]">
                      <input
                        type="checkbox"
                        checked={rule.enabled}
                        onChange={(e) =>
                          setRules((list) =>
                            list.map((r, i) => (i === idx ? { ...r, enabled: e.target.checked } : r))
                          )
                        }
                        className="h-4 w-4 accent-primary"
                      />
                      <select
                        value={rule.type}
                        onChange={(e) =>
                          setRules((list) =>
                            list.map((r, i) => (i === idx ? { ...r, type: e.target.value } : r))
                          )
                        }
                        className="h-8 rounded-md border bg-background px-2 text-xs"
                      >
                        {RULE_TYPES.map((t) => (
                          <option key={t.value} value={t.value}>{t.label}</option>
                        ))}
                      </select>
                      <input
                        value={rule.value}
                        onChange={(e) =>
                          setRules((list) =>
                            list.map((r, i) => (i === idx ? { ...r, value: e.target.value } : r))
                          )
                        }
                        placeholder="域名 / IP CIDR / 规则集 tag"
                        className="h-8 rounded-md border bg-background px-2.5 font-mono text-xs"
                      />
                      <select
                        value={rule.outbound}
                        onChange={(e) =>
                          setRules((list) =>
                            list.map((r, i) => (i === idx ? { ...r, outbound: e.target.value } : r))
                          )
                        }
                        className="h-8 rounded-md border bg-background px-2 text-xs"
                      >
                        {outboundOptions.map((opt) => (
                          <option key={opt} value={opt}>{opt}</option>
                        ))}
                      </select>
                      <div className="flex items-center gap-1">
                        <button
                          type="button"
                          onClick={() => moveRule(idx, -1)}
                          className="inline-flex h-8 w-8 items-center justify-center rounded-md border hover:bg-accent"
                          title="上移"
                        >
                          <ArrowUp className="h-3.5 w-3.5" />
                        </button>
                        <button
                          type="button"
                          onClick={() => moveRule(idx, 1)}
                          className="inline-flex h-8 w-8 items-center justify-center rounded-md border hover:bg-accent"
                          title="下移"
                        >
                          <ArrowDown className="h-3.5 w-3.5" />
                        </button>
                        <button
                          type="button"
                          onClick={() => setRules((list) => list.filter((_, i) => i !== idx))}
                          className="inline-flex h-8 w-8 items-center justify-center rounded-md border text-destructive hover:bg-destructive/10"
                          title="删除"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    </div>
                  ))}
                </div>
              )}

              <div className="flex flex-wrap justify-end gap-2">
                <button
                  type="button"
                  disabled={!!busy}
                  onClick={() => void saveRules(false)}
                  className="inline-flex h-9 items-center gap-1.5 rounded-lg border border-input bg-background px-3 text-xs font-medium hover:bg-accent disabled:opacity-50"
                >
                  <Save className="h-3.5 w-3.5" />
                  保存规则
                </button>
                <button
                  type="button"
                  disabled={!!busy}
                  onClick={() => void saveRules(true)}
                  className="inline-flex h-9 items-center gap-1.5 rounded-lg bg-primary px-3 text-xs font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50"
                >
                  <Save className="h-3.5 w-3.5" />
                  保存并应用重启
                </button>
              </div>
            </section>

            {exportedMihomoYAML && (
              <section className="rounded-xl border bg-card p-5 space-y-2">
                <div className="flex items-center justify-between">
                  <span className="text-sm font-semibold">导出的 Mihomo YAML 规则</span>
                  <button
                    type="button"
                    onClick={() => setExportedMihomoYAML("")}
                    className="text-xs text-muted-foreground hover:text-foreground"
                  >
                    关闭
                  </button>
                </div>
                <pre className="max-h-60 overflow-auto rounded-lg border bg-muted/30 p-3 font-mono text-xs">{exportedMihomoYAML}</pre>
              </section>
            )}

            <section className="rounded-xl border bg-card p-5 space-y-3">
              <div className="text-sm font-semibold">规则集（route.rule_set，共 {ruleSets.length} 个）</div>
              <p className="text-xs text-muted-foreground">
                从 Mihomo 同步时会自动将 MetaCubeX `.mrs` 规则集映射为 `.srs`，并将本地 `.yaml`/`.txt` 规则集转换为 Sing-Box `source` JSON。
              </p>
              {ruleSets.length === 0 ? (
                <div className="text-xs text-muted-foreground">暂无规则集。</div>
              ) : (
                <div className="space-y-2">
                  {ruleSets.map((rs) => (
                    <div key={rs.tag} className="flex flex-wrap items-center justify-between gap-2 rounded-lg border bg-muted/20 px-3 py-2 text-xs">
                      <div className="flex items-center gap-2">
                        <span className="font-mono font-semibold">{rs.tag}</span>
                        <span className="rounded bg-primary/10 px-1.5 py-0.5 text-[10px] text-primary">{rs.type} / {rs.format}</span>
                      </div>
                      <span className="truncate font-mono text-[11px] text-muted-foreground">{rs.url || rs.path}</span>
                    </div>
                  ))}
                </div>
              )}
            </section>
          </div>
        )}

        {tab === "config" && (
          <section className="rounded-xl border bg-card p-5 space-y-4">
            <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border bg-muted/20 p-3 text-xs">
              <div className="space-y-1">
                <div className="font-semibold">
                  当前配置模式：{activeConfigMode === "custom" ? "自定义保护模式 (custom)" : "托管生成模式 (generated)"}
                </div>
                <div className="text-muted-foreground">
                  {activeConfigMode === "custom"
                    ? "已保护：在系统设置中修改端口、IPv6、DNS 等选项不会覆盖你手工编辑的 config.json。"
                    : "托管模式：由独立节点库、规则库与系统网络设置自动生成；手动保存下方 JSON 将自动切入自定义保护模式。"}
                </div>
              </div>
              {activeConfigMode === "custom" ? (
                <button
                  type="button"
                  disabled={!!busy}
                  onClick={() => void switchConfigMode("generated")}
                  className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-primary/40 bg-primary/10 px-3 text-xs font-medium text-primary hover:bg-primary/20 disabled:opacity-50"
                >
                  <RotateCcw className="h-3.5 w-3.5" />
                  切回托管生成模式
                </button>
              ) : (
                <button
                  type="button"
                  disabled={!!busy}
                  onClick={() => void switchConfigMode("custom")}
                  className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-input bg-background px-3 text-xs font-medium hover:bg-accent disabled:opacity-50"
                >
                  <Lock className="h-3.5 w-3.5" />
                  锁定为自定义模式
                </button>
              )}
            </div>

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
