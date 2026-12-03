import { describe, expect, it } from "vitest";
import {
  isSelectorGroup,
  latestProxyDelay,
  listSingBoxProxyGroups,
  normalizeSingBoxProxiesMap,
  resolveActiveProxyChain,
} from "./singbox-proxies";

describe("singbox-proxies helpers", () => {
  const samplePayload = {
    proxies: {
      GLOBAL: { name: "GLOBAL", type: "Selector", now: "Proxies", all: ["Proxies", "direct"] },
      Proxies: { name: "Proxies", type: "Selector", now: "Auto", all: ["Auto", "HK-01", "JP-02", "direct"] },
      Auto: { name: "Auto", type: "URLTest", now: "HK-01", all: ["HK-01", "JP-02"] },
      "HK-01": { name: "HK-01", type: "AnyTLS", history: [{ delay: 0 }, { delay: 64 }] },
      "JP-02": { name: "JP-02", type: "VLESS", history: [{ delay: 112 }] },
      direct: { name: "direct", type: "Direct" },
    },
  };

  it("normalizes proxies map and sorts selector groups ahead of GLOBAL", () => {
    const map = normalizeSingBoxProxiesMap(samplePayload);
    const groups = listSingBoxProxyGroups(map);
    expect(groups.map((g) => g.name)).toEqual(["Proxies", "Auto", "GLOBAL"]);
    expect(isSelectorGroup(map.Proxies)).toBe(true);
    expect(isSelectorGroup(map.Auto)).toBe(false);
    expect(latestProxyDelay(map["HK-01"])).toBe(64);
  });

  it("resolves nested active proxy chain down to leaf node", () => {
    const map = normalizeSingBoxProxiesMap(samplePayload);
    const resolved = resolveActiveProxyChain(map);
    expect(resolved).toEqual({
      primaryGroup: "Proxies",
      chain: ["Proxies", "Auto", "HK-01"],
      leafName: "HK-01",
      leafType: "AnyTLS",
      leafDelay: 64,
    });
  });

  it("guards against cycles when resolving proxy chains", () => {
    const cyclic = normalizeSingBoxProxiesMap({
      proxies: {
        A: { name: "A", type: "Selector", now: "B", all: ["B"] },
        B: { name: "B", type: "Selector", now: "A", all: ["A"] },
      },
    });
    const resolved = resolveActiveProxyChain(cyclic, "A");
    expect(resolved?.chain).toEqual(["A", "B"]);
    expect(resolved?.leafName).toBe("B");
  });

  it("routes createProxyApi to /api/v1/singbox/* when proxyCore is singbox", async () => {
    const { createProxyApi } = await import("@/features/mihomo-proxies/proxyApi");
    const calls: string[] = [];
    const transport = async <T,>(path: string): Promise<T> => {
      calls.push(path);
      return { success: true, data: { proxies: {}, delays: {} } } as T;
    };
    const sbApi = createProxyApi(transport, { proxyCore: "singbox" });
    await sbApi.getProxies();
    await sbApi.selectProxy("Proxies", "HK-01");
    await sbApi.delayGroup("Auto", { url: "https://www.gstatic.com/generate_204", timeoutMs: 5000, source: "system-default", persisted: false });
    expect(calls[0]).toBe("/api/v1/singbox/proxies");
    expect(calls[1]).toBe("/api/v1/singbox/proxies/Proxies");
    expect(calls[2]).toContain("/api/v1/singbox/group/Auto/delay");
  });
});

