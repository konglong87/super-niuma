import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";

// jsdom cannot lay out CSS, so lock the switch contract in the stylesheets instead.
const read = (path: string) => readFileSync(new URL(path, import.meta.url), "utf8");

describe("capsule switch style", () => {
  const primitives = read("./primitives.css");
  const settings = read("../settings/settingsCenter.css");
  const selector = String.raw`\.webui2-page input\[type="checkbox"\]\[role="switch"\]`;

  it("draws every role=switch checkbox as a capsule with a sliding knob in the theme accent", () => {
    expect(primitives).toMatch(new RegExp(`${selector}\\s*\\{[^}]*appearance:\\s*none[^}]*border-radius:\\s*999px`));
    expect(primitives).toMatch(new RegExp(`${selector}::before\\s*\\{[^}]*border-radius:\\s*50%`));
    expect(primitives).toMatch(new RegExp(`${selector}:checked\\s*\\{[^}]*background:\\s*var\\(--webui2-accent\\)`));
    expect(primitives).toMatch(new RegExp(`${selector}:checked::before\\s*\\{[^}]*translateX`));
  });

  it("outranks the settings page's square checkbox rules", () => {
    // (0,3,1) beats `.webui2-settings-center input[type="checkbox"]` (0,2,1) and
    // `.webui2-settings-center .visual-settings-toggle input` (0,2,1) regardless of load order.
    expect(settings).toMatch(/\.webui2-settings-center input\[type="checkbox"\]\s*\{/);
    expect(settings).toMatch(/\.webui2-settings-center \.visual-settings-toggle input\s*\{/);
  });
});

// A bare-element rule that weighs as much as a class wins or loses by load order; that once painted
// white buttons over the usage chart and squeezed the JSON editor to two lines.
describe("settings control defaults", () => {
  it.each(["../settings/settingsCenter.css", "../settings/globalSettings.css"])("%s keeps bare button and field rules below any class", (path) => {
    const heavy = read(path).split("\n").filter((line) => /^\.(webui2-settings-center|global-settings-panel) (button|input|select|textarea)(:hover[^{]*)?[,\s{]/.test(line));
    expect(heavy).toEqual([]);
  });
});
