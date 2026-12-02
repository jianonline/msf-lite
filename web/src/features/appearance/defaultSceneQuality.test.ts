import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";

const settings = readFileSync(new URL("../../app/settings/SettingsClient.tsx", import.meta.url), "utf8");
const shell = readFileSync(new URL("../../components/AppShell.tsx", import.meta.url), "utf8");
const login = readFileSync(new URL("../../app/login/page.tsx", import.meta.url), "utf8");
const scene = readFileSync(new URL("../../components/liquid-glass/SceneBackdrop.tsx", import.meta.url), "utf8");
const sceneStyles = readFileSync(new URL("../../styles/liquid-glass-scenes.css", import.meta.url), "utf8");
const skin = readFileSync(new URL("../../lib/skin.ts", import.meta.url), "utf8");

describe("appearance static backdrop contract", () => {
  it("uses static CSS backdrop without WebGL GradientWaves or scene/quality controls", () => {
    expect(scene).not.toContain("GradientWaves");
    expect(scene).toContain('className="gary-scene__legacy-gradient"');
    expect(scene).toContain('className="gary-scene__legacy-silk"');
    expect(settings).not.toContain('title="场景背景"');
    expect(settings).not.toContain('title="视觉质量"');
    expect(skin).toContain('DEFAULT_SKIN: SkinId = "classic"');
  });

  it("mounts the static SceneBackdrop on both the app shell and login", () => {
    expect(shell).not.toContain("<SceneBackdrop />");
    expect(readFileSync(new URL("../../App.tsx", import.meta.url), "utf8")).toContain("<SceneBackdrop />");
    expect(login).toContain("<SceneBackdrop />");
    expect(sceneStyles).toContain(".gary-scene__legacy-gradient::before");
    expect(sceneStyles).toContain(".gary-scene__legacy-silk");
  });
});

