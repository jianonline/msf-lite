"use client";

import { useEffect, useMemo, useState, type ReactNode } from "react";
import { useAuth } from "@/lib/auth";
import { createProxyApi } from "@/features/mihomo-proxies/proxyApi";
import { readProxySettings } from "@/features/mihomo-proxies/settings";
import { useProxyRuntime } from "@/features/mihomo-proxies/useProxyRuntime";
import type { ProxyPageSettings } from "@/features/mihomo-proxies/types";
import { DashboardProxyRuntimeContext } from "./useDashboardProxyRuntime";

export function DashboardProxyRuntimeProvider({ children, autoRefreshMs = 30_000 }: { children: ReactNode; autoRefreshMs?: number }) {
  const { proxyCore } = useAuth();
  const [settings, setSettings] = useState<ProxyPageSettings>(() => readProxySettings());
  useEffect(() => {
    const sync = () => setSettings(readProxySettings());
    window.addEventListener("storage", sync);
    return () => window.removeEventListener("storage", sync);
  }, []);
  const coreApi = useMemo(() => createProxyApi(undefined, { proxyCore }), [proxyCore]);
  const runtime = useProxyRuntime({
    api: coreApi,
    enabled: true,
    autoRefreshMs,
    pageFallback: { url: settings.delayTestUrl, timeoutMs: settings.delayTimeoutMs },
    settings: { autoDisconnectOnSwitch: settings.autoDisconnectOnSwitch },
  });
  return <DashboardProxyRuntimeContext.Provider value={runtime}>{children}</DashboardProxyRuntimeContext.Provider>;
}
