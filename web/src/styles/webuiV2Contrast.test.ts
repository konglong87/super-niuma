import { readFileSync } from "node:fs";
import { resolve } from "node:path";

// WCAG contrast guard for the WebUI v2 colour tokens, in both themes.
// Text pairs need 4.5:1, graphics (focus ring, brand icons/bars) 3:1, and borders must stay visible.
const css = readFileSync(resolve(process.cwd(), "src/v2/styles.css"), "utf8");

function tokens(block: string): Record<string, string> {
  return Object.fromEntries([...block.matchAll(/(--webui2-[a-z0-9-]+):\s*(#[0-9a-fA-F]{6})\s*;/g)].map((m) => [m[1], m[2]]));
}

const rootStart = css.indexOf(".webui2-page {");
const light = tokens(css.slice(rootStart, css.indexOf("}", rootStart)));
const darkBlock = css.match(/\.webui2-page\[data-theme="dark"\],[\s\S]*?\n}\n/)?.[0] ?? "";
const themes = { light, dark: { ...light, ...tokens(darkBlock) } } as const;

function luminance(hex: string): number {
  const [r, g, b] = [1, 3, 5].map((i) => {
    const v = Number.parseInt(hex.slice(i, i + 2), 16) / 255;
    return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

function contrast(a: string, b: string): number {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
  return (hi + 0.05) / (lo + 0.05);
}

const TEXT_MIN = 4.5;
const GRAPHIC_MIN = 3;
const BORDER_MIN = 1.2;

const textPairs: Array<[string, string]> = [
  ["text", "bg"], ["text", "surface"], ["text", "surface-muted"], ["text", "surface-raised"],
  ["text", "accent-surface"], ["text", "brand-surface"],
  ["text-muted", "bg"], ["text-muted", "surface"], ["text-muted", "surface-muted"], ["text-muted", "surface-raised"],
  ["accent", "bg"], ["accent", "surface"], ["accent", "surface-raised"], ["accent", "accent-surface"],
  ["accent-text", "accent"],
  ["success", "surface"], ["success", "success-surface"],
  ["danger", "surface"], ["danger", "danger-surface"],
  ["warning", "surface"], ["warning", "warning-surface"],
  ["brand-text", "bg"], ["brand-text", "surface"], ["brand-text", "brand-surface"],
  ["code-text", "code-surface"]
];

describe.each(Object.entries(themes))("WebUI v2 %s theme contrast", (_name, theme) => {
  const value = (token: string): string => {
    const hex = theme[`--webui2-${token}`];
    expect(hex, `--webui2-${token} must be a #rrggbb token`).toBeDefined();
    return hex;
  };

  it.each(textPairs)("text %s on %s is at least 4.5:1", (fg, bg) => {
    expect(contrast(value(fg), value(bg))).toBeGreaterThanOrEqual(TEXT_MIN);
  });

  it.each([["accent", "bg"], ["accent", "surface"], ["brand", "surface"], ["brand", "bg"], ["brand", "brand-surface"]])(
    "graphic %s on %s is at least 3:1",
    (fg, bg) => {
      expect(contrast(value(fg), value(bg))).toBeGreaterThanOrEqual(GRAPHIC_MIN);
    }
  );

  it.each([["border", "surface"], ["border", "bg"], ["border-subtle", "surface"]])(
    "border %s stays visible on %s",
    (fg, bg) => {
      expect(contrast(value(fg), value(bg))).toBeGreaterThanOrEqual(BORDER_MIN);
    }
  );
});
