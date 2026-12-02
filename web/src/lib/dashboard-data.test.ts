import { describe, expect, it } from "vitest";
import { getMobileNavItems, getNavItems } from "./dashboard-data";
import { normalizeProxyCore } from "./auth";

describe("proxy core navigation switching", () => {
  it("normalizes proxy core values", () => {
    expect(normalizeProxyCore("singbox")).toBe("singbox");
    expect(normalizeProxyCore("sing-box")).toBe("singbox");
    expect(normalizeProxyCore("Sing-Box")).toBe("singbox");
    expect(normalizeProxyCore("mihomo")).toBe("mihomo");
    expect(normalizeProxyCore("")).toBe("mihomo");
  });

  it("switches sidebar and mobile nav between Mihomo and Sing-Box", () => {
    const mihomoNav = getNavItems("mihomo");
    expect(mihomoNav.some((item) => item.href === "/mihomo" && item.label === "Mihomo")).toBe(true);
    expect(mihomoNav.some((item) => item.href === "/singbox")).toBe(false);

    const singboxNav = getNavItems("singbox");
    const sb = singboxNav.find((item) => item.href === "/singbox");
    expect(sb?.label).toBe("Sing-Box");
    expect(sb?.children?.map((c) => c.href)).toEqual([
      "/singbox/overview",
      "/singbox/nodes",
      "/singbox/rules",
      "/singbox/connections",
      "/singbox/config",
      "/singbox/logs",
    ]);
    expect(singboxNav.some((item) => item.href === "/mihomo")).toBe(false);

    const mobileSb = getMobileNavItems("singbox");
    expect(mobileSb.some((item) => item.href === "/singbox" && item.label === "Sing-Box")).toBe(true);
    expect(mobileSb.some((item) => item.href === "/mihomo")).toBe(false);
  });
});
