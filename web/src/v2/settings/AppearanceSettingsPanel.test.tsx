import { readFileSync } from "node:fs";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "../../lib/i18n";
import type { SettingsDoc } from "../../lib/types";
import { AppearanceSettingsPanel } from "./AppearanceSettingsPanel";
import type { GlobalSettingsDraft } from "./globalSettingsDraft";
import { readableOn, readVisualSettings, THEME_COLORS, visualSettingsStyle } from "./globalVisualSettings";

let host: HTMLDivElement;
let root: Root;
const setField = vi.fn();
const read = (path: string) => readFileSync(new URL(path, import.meta.url), "utf8");
const show = (appearance: SettingsDoc, theme: "light" | "dark") => act(async () => root.render(<I18nProvider><AppearanceSettingsPanel theme={theme}
  draft={{ doc: { appearance }, raw: "", setField, busy: false, dirty: false } as unknown as GlobalSettingsDraft}
  desktopBackground={{ available: false, background: { mode: "external", data_url: "", name: "" } } as unknown as Parameters<typeof AppearanceSettingsPanel>[0]["desktopBackground"]} /></I18nProvider>));
const warning = () => host.querySelector('.visual-settings-color [role="status"]')?.textContent ?? "";

beforeEach(() => {
  vi.stubGlobal("localStorage", { getItem: () => "zh", setItem: () => {}, removeItem: () => {} });
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  setField.mockClear();
  host = document.createElement("div");
  root = createRoot(host);
});
afterEach(async () => { await act(async () => root.unmount()); vi.unstubAllGlobals(); });

describe("custom background readability", () => {
  it("follows the theme until a color is chosen", async () => {
    const style = (doc: SettingsDoc) => (visualSettingsStyle(readVisualSettings(doc)) as Record<string, unknown>)["--webui2-visual-background-color"];
    expect(style({ appearance: { enabled: true } })).toBe("var(--webui2-bg)");
    expect(style({ appearance: { enabled: true, backgroundColor: "#123456" } })).toBe("#123456");
    await show({ enabled: true }, "dark");
    expect((host.querySelector('input[type="color"]') as HTMLInputElement).value).toBe(THEME_COLORS.dark.background);
    expect(warning()).toBe("");
  });

  it("warns about a color that hides the text and goes back to the theme", async () => {
    await show({ enabled: true, backgroundColor: "#f7f8fa" }, "dark");
    expect(warning()).toContain("太亮");
    await act(async () => { (host.querySelector(".visual-settings-color button") as HTMLButtonElement).click(); });
    expect(setField).toHaveBeenCalledWith(["appearance", "backgroundColor"], "");
    await show({ enabled: true, backgroundColor: "#f7f8fa" }, "light");
    expect(warning()).toBe("");
    await show({ enabled: true, backgroundColor: "#111111" }, "light");
    expect(warning()).toContain("太深");
  });

  it("counts the overlay, which takes the theme's color", () => {
    expect(readableOn("#f7f8fa", "dark", 0)).toBe(false);
    expect(readableOn("#f7f8fa", "dark", 1)).toBe(true);
    const css = read("../styles.css");
    expect(css).toMatch(/data-appearance-enabled="true"\]::before \{ background: var\(--webui2-surface\);[^}]*opacity: var\(--webui2-visual-overlay-opacity\)[^}]*z-index: -1/); // behind the text
    const block = (start: string) => css.slice(css.indexOf(start), css.indexOf("}", css.indexOf(start)));
    for (const [theme, start] of [["light", ".webui2-page {"], ["dark", '.webui2-page[data-theme="dark"],']] as const) {
      const { background, surface, mutedText } = THEME_COLORS[theme];
      expect(block(start)).toContain(`--webui2-bg: ${background};`);
      expect(block(start)).toContain(`--webui2-surface: ${surface};`);
      expect(block(start)).toContain(`--webui2-text-muted: ${mutedText};`);
    }
  });
});
