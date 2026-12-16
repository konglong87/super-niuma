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
