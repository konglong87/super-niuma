import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";

// jsdom cannot lay out CSS, so lock the layout contract in the stylesheets instead:
// the floating "Control surface" launcher is fixed at the top right, and the Super team page
// must start below it so the header's refresh button is never covered.
const read = (path: string) => readFileSync(new URL(path, import.meta.url), "utf8");

describe("computer launcher clearance on the Super team page", () => {
  const styles = read("../styles.css");
  const workspace = read("./superWorkspace.css");

  it("exposes the launcher geometry as shared tokens and uses them", () => {
    expect(styles).toMatch(/--webui2-computer-launcher-top:\s*76px/);
    expect(styles).toMatch(/--webui2-computer-launcher-height:\s*38px/);
    expect(styles).toMatch(/\.webui2-computer-launcher\s*\{[^}]*top:\s*var\(--webui2-computer-launcher-top\)/);
    expect(styles).toMatch(/\.webui2-computer-launcher\s*\{[^}]*min-height:\s*var\(--webui2-computer-launcher-height\)/);
  });

  it("pushes the team page below the launcher", () => {
    expect(workspace).toMatch(/\.super-workspace > \.super-team\s*\{[^}]*margin-top:[^;}]*--webui2-computer-launcher-height/);
  });
});
