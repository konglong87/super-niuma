import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "../../lib/i18n";
import { GatewayUsagePanel, niceMax, type UsageRange, type UsageView } from "./GatewayUsagePanel";

let host: HTMLDivElement;
let root: Root;
let ranges: UsageRange[];

const hour = (h: number) => new Date(2026, 11, 16, h).toISOString();
const usage: UsageView = {
  range: "today", step: "hour",
  summary: {
    requests: 4, rerouted: 1, failed: 1, input_tokens: 30000, output_tokens: 1500, average_ms: 700,
    agents: [{ agent: "claude-cli/2.1.348", requests: 3, failed: 0 }, { agent: "codex", requests: 1, failed: 1 }],
    routes: [{ route: "openrouter", answered: 3, failed: 0, input_tokens: 22500, output_tokens: 1000 }, { route: "glm-5.1", answered: 0, failed: 1, input_tokens: 7500, output_tokens: 500 }],
  },
  buckets: Array.from({ length: 24 }, (_, h) => ({ start: hour(h), requests: h === 9 ? 3 : h === 10 ? 1 : 0, failed: h === 10 ? 1 : 0, input_tokens: h === 9 ? 30000 : 0, output_tokens: h === 9 ? 1500 : 0 })),
  quotas: [{ route: "openrouter", provider: "OpenRouter", free_tier: true, usage: 0.25, free_daily_limit: 50, free_used: 9, used_today: 3 }],
};

function installBridge() {
  (window as unknown as { go: unknown }).go = { main: { App: {
    RestartLocalService: vi.fn(),
    GetGatewayUsage: vi.fn(async (range: UsageRange) => { ranges.push(range); return { ...usage, range }; }),
  } } };
}
async function render() {
  await act(async () => root.render(<I18nProvider><GatewayUsagePanel /></I18nProvider>));
  await act(async () => { await Promise.resolve(); await Promise.resolve(); });
}
const click = async (el: Element) => { await act(async () => { (el as HTMLElement).click(); }); await act(async () => { await Promise.resolve(); await Promise.resolve(); }); };
const segment = (label: string, text: string) => [...host.querySelectorAll(`fieldset[aria-label="${label}"] button`)].find((b) => b.textContent === text)!;

beforeEach(() => {
  const storage = new Map<string, string>([["niuma-webui.language.v1", "zh"]]);
  vi.stubGlobal("localStorage", { getItem: (k: string) => storage.get(k) ?? null, setItem: (k: string, v: string) => storage.set(k, v), removeItem: (k: string) => storage.delete(k) });
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  ranges = [];
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  delete (window as unknown as { go?: unknown }).go;
  vi.unstubAllGlobals();
});

describe("GatewayUsagePanel", () => {
  it("explains that usage lives in the desktop app", async () => {
    await render();
    expect(host.textContent).toContain("网关运行在桌面端里");
  });

  it("shows the provider allowance, totals and shares", async () => {
    installBridge();
    await render();
    expect(ranges).toEqual(["today"]);
    const quota = host.querySelector('[data-route="openrouter"]')!;
    expect(quota.textContent).toContain("免费层");
    expect(quota.textContent).toContain("今天已用的免费请求9 / 50");
    expect(quota.textContent).toContain("其中经网关 3");
    expect(quota.textContent).toContain("$0.2500");
    expect(quota.querySelector("meter")?.getAttribute("value")).toBe("9");
    expect(host.querySelector(".gateway-stats")?.textContent).toContain("输入 Token30.0K");
    expect(host.querySelector('section[aria-label="按路由"]')?.textContent).toContain("75%");
    expect(host.textContent).toContain("只统计经过网关的请求");
  });

  it("explains a bar on focus and offers the same numbers as a table", async () => {
    installBridge();
    await render();
    const bars = host.querySelectorAll<HTMLButtonElement>(".gateway-hits button");
    expect(bars).toHaveLength(24);
    expect(bars[9].getAttribute("aria-label")).toContain("09:00");
    await act(async () => { bars[9].focus(); });
    const tip = host.querySelector(".gateway-tooltip")!.textContent!;
    expect(tip).toContain("30.0K");
    expect(tip).toContain("请求 3");
    await click(segment("显示方式", "表格"));
    expect(host.querySelectorAll(".gateway-bucket-table tbody tr")).toHaveLength(24);
    expect(host.querySelector(".gateway-chart")).toBeNull();
    await click(segment("时间范围", "7 天"));
    expect(ranges.at(-1)).toBe("7d");
  });

  it("rounds the axis to a readable maximum", () => {
    expect(niceMax(0)).toBe(10);
    expect(niceMax(31500)).toBe(50000);
    expect(niceMax(180)).toBe(200);
    expect(niceMax(1000)).toBe(1000);
  });
});
