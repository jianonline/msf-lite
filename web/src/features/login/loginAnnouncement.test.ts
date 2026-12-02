import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";

const page = readFileSync(new URL("../../app/login/page.tsx", import.meta.url), "utf8");

describe("login page announcement removal", () => {
  it("does not render the update announcement popup on the login page", () => {
    expect(page).not.toContain('className="msf-login-announcement"');
    expect(page).not.toContain("本次更新");
    expect(page).not.toContain("GradientWaves");
    expect(page).toContain("<SceneBackdrop />");
  });
});

