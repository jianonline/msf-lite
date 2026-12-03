export interface SingBoxProxyHistoryItem {
  delay?: number;
  time?: string;
}

export interface SingBoxProxyItem {
  name: string;
  type: string;
  now?: string;
  all?: string[];
  history?: SingBoxProxyHistoryItem[];
}

export interface ResolvedProxyChain {
  primaryGroup: string;
  chain: string[];
  leafName: string;
  leafType: string;
  leafDelay: number;
}

const PREFERRED_PRIMARY_GROUPS = ["Proxies", "PROXY", "Proxy", "Final", "Select", "节点选择", "GLOBAL"];

export function isGroupProxy(item: SingBoxProxyItem | undefined | null): boolean {
  return Boolean(item && Array.isArray(item.all) && item.all.length > 0);
}

export function isSelectorGroup(item: SingBoxProxyItem | undefined | null): boolean {
  if (!isGroupProxy(item)) return false;
  const t = String(item?.type || "").toLowerCase();
  return t === "selector" || t === "select";
}

export function latestProxyDelay(item: SingBoxProxyItem | undefined | null): number {
  if (!item || !Array.isArray(item.history) || item.history.length === 0) return 0;
  for (let i = item.history.length - 1; i >= 0; i--) {
    const delay = Number(item.history[i]?.delay || 0);
    if (Number.isFinite(delay) && delay > 0) return Math.round(delay);
  }
  return 0;
}

export function normalizeSingBoxProxiesMap(raw: unknown): Record<string, SingBoxProxyItem> {
  const obj = raw && typeof raw === "object" ? (raw as Record<string, any>) : {};
  const source = obj.proxies && typeof obj.proxies === "object" ? (obj.proxies as Record<string, any>) : obj;
  const out: Record<string, SingBoxProxyItem> = {};
  for (const [key, val] of Object.entries(source)) {
    if (!val || typeof val !== "object") continue;
    const entry = val as Record<string, any>;
    const name = String(entry.name || key).trim();
    if (!name) continue;
    out[name] = {
      name,
      type: String(entry.type || "").trim(),
      now: typeof entry.now === "string" ? entry.now : undefined,
      all: Array.isArray(entry.all) ? entry.all.map(String) : undefined,
      history: Array.isArray(entry.history) ? entry.history : undefined,
    };
  }
  return out;
}

export function listSingBoxProxyGroups(proxies: Record<string, SingBoxProxyItem>): SingBoxProxyItem[] {
  const groups = Object.values(proxies).filter(isGroupProxy);
  const rank = (group: SingBoxProxyItem): number => {
    const idx = PREFERRED_PRIMARY_GROUPS.indexOf(group.name);
    if (idx !== -1) {
      // Keep GLOBAL at the end when other user-facing groups exist.
      return group.name === "GLOBAL" ? 900 : idx;
    }
    return isSelectorGroup(group) ? 100 : 200;
  };
  return groups.sort((a, b) => {
    const diff = rank(a) - rank(b);
    if (diff !== 0) return diff;
    return a.name.localeCompare(b.name);
  });
}

export function resolveActiveProxyChain(
  proxies: Record<string, SingBoxProxyItem>,
  preferredGroup?: string,
): ResolvedProxyChain | null {
  const groups = listSingBoxProxyGroups(proxies);
  if (groups.length === 0) return null;

  let start: SingBoxProxyItem | undefined;
  if (preferredGroup && isGroupProxy(proxies[preferredGroup])) {
    start = proxies[preferredGroup];
  }
  if (!start) {
    start = groups.find((g) => isSelectorGroup(g) && g.name !== "GLOBAL") || groups[0];
  }
  if (!start) return null;

  const chain: string[] = [start.name];
  const visited = new Set<string>([start.name]);
  let current: SingBoxProxyItem | undefined = start;

  while (current && current.now) {
    const nextName = current.now.trim();
    if (!nextName || visited.has(nextName)) break;
    visited.add(nextName);
    chain.push(nextName);
    const nextItem: SingBoxProxyItem | undefined = proxies[nextName];
    if (!nextItem) {
      return {
        primaryGroup: start.name,
        chain,
        leafName: nextName,
        leafType: "",
        leafDelay: 0,
      };
    }
    current = nextItem;
  }

  const leafName = chain[chain.length - 1] || start.name;
  const leafEntry = proxies[leafName];
  return {
    primaryGroup: start.name,
    chain,
    leafName,
    leafType: leafEntry?.type || "",
    leafDelay: latestProxyDelay(leafEntry),
  };
}
