import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "../../lib/i18n";
import type { GatewayView } from "./GatewayPanel";
import { GatewayTrafficPanel, attemptReason, type TrafficRange, type TrafficView } from "./GatewayTrafficPanel";

let host: HTMLDivElement;
let root: Root;
let ranges: TrafficRange[];
let running: boolean;

const traffic: TrafficView = {
  range: "today",
  summary: {
    requests: 2, rerouted: 1, failed: 1, input_tokens: 12500, output_tokens: 300, average_ms: 900,
    agents: [{ agent: "claude-cli/2.1.348", requests: 1, failed: 0 }, { agent: "codex", requests: 1, failed: 1 }],
    routes: [{ route: "openrouter", answered: 1, failed: 0, input_tokens: 12500, output_tokens: 300 }, { route: "primary", answered: 0, failed: 2, input_tokens: 0, output_tokens: 0 }],
  },
  decisions: [
    { at: "2026-12-16T08:00:02Z", path: "/v1/messages", model: "never-stuck", agent: "claude-cli/2.1.348", route: "openrouter", status: 200, ms: 1500, input_tokens: 12500, output_tokens: 300, rerouted: true,
      attempts: [{ route: "primary", status: 429, reason: "upstream 429, trying the next route", ms: 40 }, { route: "openrouter", reason: "answered", ms: 1400 }] },
    { at: "2026-12-16T08:00:01Z", path: "/v1/chat/completions", model: "never-stuck", agent: "codex", status: 502, ms: 300,
      attempts: [{ route: "primary", reason: "skipped: cooling down for 58s", ms: 0 }] },
  ],
};

function installBridge() {
  (window as unknown as { go: unknown }).go = { main: { App: {
    RestartLocalService: vi.fn(),
    GetGatewayTraffic: vi.fn(async (range: TrafficRange) => { ranges.push(range); return { ...traffic, range }; }),
    GetGateway: vi.fn(async () => ({ status: { running, address: "127.0.0.1:15721" } }) as unknown as GatewayView),
  } } };
}
async function render(onOpenGateway?: () => void) {
  await act(async () => root.render(<I18nProvider><GatewayTrafficPanel onOpenGateway={onOpenGateway} /></I18nProvider>));
  await act(async () => { await Promise.resolve(); await Promise.resolve(); });
}
const click = async (el: Element) => { await act(async () => { (el as HTMLElement).click(); }); await act(async () => { await Promise.resolve(); await Promise.resolve(); }); };
const pressed = (label: string, text: string) => [...host.querySelectorAll(`fieldset[aria-label="${label}"] button`)].find((b) => b.textContent === text)!;
const rows = () => [...host.querySelectorAll("tr.gateway-traffic-row")];

beforeEach(() => {
  const storage = new Map<string, string>([["niuma-webui.language.v1", "zh"]]);
  vi.stubGlobal("localStorage", { getItem: (k: string) => storage.get(k) ?? null, setItem: (k: string, v: string) => storage.set(k, v), removeItem: (k: string) => storage.delete(k) });
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  ranges = [];
  running = true;
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  delete (window as unknown as { go?: unknown }).go;
  vi.unstubAllGlobals();
});

describe("GatewayTrafficPanel", () => {
  it("explains that traffic lives in the desktop app", async () => {
    await render();
    expect(host.textContent).toContain("网关运行在桌面端里");
  });

  it("shows the flow, the totals and every request", async () => {
    installBridge();
    await render();
    expect(ranges).toEqual(["today"]);
    const flow = host.querySelector(".gateway-flow")!.textContent!;
    expect(flow).toContain("claude-cli/2.1.348");
    expect(flow).toContain("牛马网关");
    expect(flow).toContain("openrouter1 次应答");
    expect(flow).toContain("2 次失败或跳过");
    const stats = host.querySelector(".gateway-stats")!.textContent!;
    expect(stats).toContain("请求2");
    expect(stats).toContain("改道1");
    expect(stats).toContain("输入 Token12.5K");
    expect(rows()).toHaveLength(2);
    expect(rows()[0].textContent).toContain("12.5K / 300");
  });

  it("filters rerouted requests and explains each attempt", async () => {
    installBridge();
    await render();
    await click(pressed("筛选", "改道"));
    expect(rows()).toHaveLength(1);
    await click(rows()[0]);
    const attempts = host.querySelector(".gateway-attempt-list")!.textContent!;
    expect(attempts).toContain("上游返回 429，换下一个");
    expect(attempts).toContain("openrouter · 已应答");
    await click(pressed("筛选", "失败"));
    expect(rows()).toHaveLength(1);
    expect(rows()[0].textContent).toContain("502");
  });

  it("switches ranges and points to the gateway when it is off", async () => {
    running = false;
    installBridge();
    const openGateway = vi.fn();
    await render(openGateway);
    expect(host.textContent).toContain("网关没有在运行");
    await click([...host.querySelectorAll("button")].find((b) => b.textContent === "去开启网关")!);
    expect(openGateway).toHaveBeenCalledOnce();
    await click(pressed("时间范围", "7 天"));
    expect(ranges.at(-1)).toBe("7d");
  });

  it("puts every recorded reason into plain words", () => {
    const t = (s: string) => s;
    expect(attemptReason(t, "skipped: cooling down for 58s")).toBe("冷却中，跳过（58s）");
    expect(attemptReason(t, "skipped: speaks openai-responses")).toBe("接口协议不同，跳过");
    expect(attemptReason(t, "no answer within 30s")).toBe("30 秒内没有响应，换下一个");
    expect(attemptReason(t, "network: dial tcp: refused")).toBe("网络错误：dial tcp: refused");
    expect(attemptReason(t, "something new")).toBe("something new");
  });
});
