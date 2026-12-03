import type { ReactNode } from "react";
import type { DashboardWidgetInstance } from "@/lib/dashboard-settings";
import { useAuth, type ProxyCore } from "@/lib/auth";
import { DashboardCard } from "./DashboardCard";
import { DashboardWidgetErrorBoundary } from "./DashboardWidgetErrorBoundary";
import { useSystemDashboardData } from "./data";
import { getWidgetDefinition, getWidgetDisplay } from "./widgetRegistry";

export function DashboardWidgetFrame({ instance, editing, compact, headerRight, children }: { instance: DashboardWidgetInstance; editing: boolean; compact: boolean; headerRight?: ReactNode; children: ReactNode }) {
  const { proxyCore } = useAuth();
  const { services } = useSystemDashboardData();
  const definition = getWidgetDefinition(instance.type);
  const singboxRunning = services.some((item) => item.key === "singbox" && item.running);
  const mihomoRunning = services.some((item) => item.key === "mihomo" && item.running);
  const effectiveCore: ProxyCore = proxyCore === "singbox" || (singboxRunning && !mihomoRunning) ? "singbox" : "mihomo";
  const display = getWidgetDisplay(definition, effectiveCore);
  return (
    <DashboardCard title={display.label} icon={display.icon} editing={editing} compact={compact} headerRight={headerRight} className={editing ? "ring-1 ring-sky-400/35" : undefined}>
      <DashboardWidgetErrorBoundary title={display.label}>{children}</DashboardWidgetErrorBoundary>
    </DashboardCard>
  );
}
