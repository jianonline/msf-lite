import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";

const page = readFileSync(new URL("../../app/mihomo/proxies/page.tsx", import.meta.url), "utf8");
const styles = readFileSync(new URL("../../app/mihomo/proxies/mihomo-proxies.css", import.meta.url), "utf8");
const scene = readFileSync(new URL("../../components/liquid-glass/SceneBackdrop.tsx", import.meta.url), "utf8");
const sceneStyles = readFileSync(new URL("../../styles/liquid-glass-scenes.css", import.meta.url), "utf8");
const groupList = readFileSync(new URL("../../components/mihomo/proxies/ProxyGroupList.tsx", import.meta.url), "utf8");

describe("Mihomo proxy scene performance profile", () => {
  it("reduces the repeated-card blur only for the double-column layout", () => {
    expect(groupList).toContain('data-proxy-columns={isSplit ? "double" : "single"}');
    expect(styles).toContain('[data-proxy-columns="double"]');
    expect(styles).toContain("--gary-local-blur: 12px");
    expect(styles).toContain('[data-gary-quality="full"]');
    expect(styles).toContain('[data-proxy-columns="single"]');
    expect(styles).toContain("--gary-local-blur: 22px");
    expect(styles).toContain('[data-proxy-card-material="classic-glass"]::after');
    expect(styles).toContain("content: none");
    expect(styles).toContain("--gary-local-shadow: none");
    expect(styles).toContain("box-shadow: none");
  });

  it("keeps static CSS backdrop without WebGL wave rendering", () => {
    expect(page).toContain('const PROXY_SCENE_PROFILE = "proxy-dense"');
    expect(scene).not.toContain("GradientWaves");
    expect(scene).toContain('className="gary-scene__legacy-gradient"');
    expect(sceneStyles).not.toContain('data-gary-quality="reduced"');
    expect(sceneStyles).not.toContain("garyScrolling");
  });
});
