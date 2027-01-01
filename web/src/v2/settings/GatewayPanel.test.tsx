import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "../../lib/i18n";
import { GatewayPanel, type GatewaySettings, type GatewayView } from "./GatewayPanel";

let host: HTMLDivElement;
let root: Root;
let view: GatewayView;
let saved: GatewaySettings[];

function makeView(settings: Partial<GatewaySettings> = {}): GatewayView {
  const s: GatewaySettings = { enabled: false, key: "nm-gw-secretkey123", ...settings };
  const routes = [
    { name: "primary", model: "glm-5.2", base_url: "https://main.example/v1", protocol: "openai-chat-completions", primary: true },
    { name: "openrouter", model: "x:free", base_url: "https://openrouter.ai/api/v1", protocol: "openai-chat-completions" },
    { name: "resp", model: "r", base_url: "https://resp.example/v1", protocol: "openai-responses" },
  ];
  return {
    settings: s, status: { running: s.enabled, address: "127.0.0.1:15721" }, base_url: "http://127.0.0.1:15721/v1",
    routes,
    groups: [{ id: "never-stuck", name: "永不卡住", members: routes.map((r) => r.name), builtin: true }, ...(s.groups ?? [])],
    free_first: { id: "free-first", name: "免费优先", members: ["openrouter", "primary", "resp"] },
    recent: [{ at: "2026-12-16T08:00:00Z", path: "/v1/chat/completions", model: "never-stuck", agent: "codex/1.2", route: "openrouter", status: 200, ms: 812,
      attempts: [{ route: "primary", status: 429, reason: "upstream 429", ms: 40 }, { route: "openrouter", status: 200, reason: "answered", ms: 700 }] }],
    requests: 1, failures: 0,
  };
}

function installBridge() {
  (window as unknown as { go: unknown }).go = { main: { App: {
    RestartLocalService: vi.fn(),
    GetGateway: vi.fn(async () => view),
    SaveGateway: vi.fn(async (json: string) => { const s = JSON.parse(json) as GatewaySettings; saved.push(s); view = makeView({ ...s, key: view.settings.key }); return view; }),
    ResetGatewayKey: vi.fn(async () => view),
  } } };
}

async function render() {
  window.localStorage.setItem("niuma-webui.language.v1", "zh");
  await act(async () => root.render(<I18nProvider><GatewayPanel /></I18nProvider>));
  await act(async () => { await Promise.resolve(); });
}
const button = (text: string) => [...host.querySelectorAll("button")].find((b) => b.textContent?.includes(text) || b.getAttribute("aria-label") === text)!;
const click = async (el: Element) => { await act(async () => { (el as HTMLElement).click(); }); await act(async () => { await Promise.resolve(); }); };
const lastSaved = () => saved[saved.length - 1];

beforeEach(() => {
  const storage = new Map<string, string>();
  vi.stubGlobal("localStorage", { getItem: (k: string) => storage.get(k) ?? null, setItem: (k: string, v: string) => storage.set(k, v), removeItem: (k: string) => storage.delete(k) });
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  view = makeView();
  saved = [];
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  delete (window as unknown as { go?: unknown }).go;
  vi.unstubAllGlobals();
});

describe("GatewayPanel", () => {
  it("explains that the gateway lives in the desktop app", async () => {
    await render();
    expect(host.textContent).toContain("网关运行在桌面端里");
  });

  it("shows the address, a masked key and the built-in group, and saves without the key", async () => {
    installBridge();
    await render();
    expect(host.textContent).toContain("http://127.0.0.1:15721/v1");
    expect(host.textContent).toContain("nm-gw-secr…");
    expect(host.textContent).not.toContain("nm-gw-secretkey123");
    const builtin = host.querySelector('[data-group="never-stuck"]')!;
    expect(builtin.textContent).toContain("自动：跟随主模型和备用链");
    expect(builtin.textContent).toContain("仅 Responses");
    await click(host.querySelector('input[role="switch"]')!);
    expect(lastSaved()).toMatchObject({ enabled: true });
    expect(host.querySelector("pre.gateway-snippet")?.textContent).toContain("OPENAI_BASE_URL=http://127.0.0.1:15721/v1");
    await click(button("Claude Code"));
    const claude = host.querySelector("pre.gateway-snippet")?.textContent ?? "";
    expect(claude).toContain("export ANTHROPIC_BASE_URL=http://127.0.0.1:15721\n");
    expect(claude).toContain("ANTHROPIC_MODEL=never-stuck");
    expect(claude).not.toContain("nm-gw-secretkey123");
    expect(lastSaved().key).toBeUndefined();
  });

  it("adds the free-first template, then reorders and deletes a custom group", async () => {
    installBridge();
    await render();
    await click(button("添加「免费优先」"));
    expect(lastSaved().groups).toEqual([{ id: "free-first", name: "免费优先", members: ["openrouter", "primary", "resp"] }]);
    const group = host.querySelector('[data-group="free-first"]')!;
    await click([...group.querySelectorAll("button")].filter((b) => b.getAttribute("aria-label") === "上移")[1]);
    expect(lastSaved().groups?.[0].members).toEqual(["primary", "openrouter", "resp"]);
    await click([...host.querySelector('[data-group="free-first"]')!.querySelectorAll("button")].find((b) => b.getAttribute("aria-label")?.startsWith("删除"))!);
    expect(lastSaved().groups).toEqual([]);
  });

  it("copies the built-in group into a custom group that can be renamed, reordered and trimmed", async () => {
    installBridge();
    await render();
    expect(host.querySelector('[data-group="never-stuck"] input')).toBeNull();
    await click(button("复制为自定义组"));
    expect(lastSaved().groups).toEqual([{ id: "never-stuck-copy", name: "永不卡住（副本）", members: ["primary", "openrouter", "resp"] }]);

    const nameInput = host.querySelector<HTMLInputElement>('[data-group="never-stuck-copy"] input.gateway-group-name')!;
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(nameInput, "  白天用  ");
      nameInput.dispatchEvent(new Event("input", { bubbles: true }));
      nameInput.dispatchEvent(new FocusEvent("focusout", { bubbles: true }));
    });
    await act(async () => { await Promise.resolve(); });
    expect(lastSaved().groups?.[0].name).toBe("白天用");

    // Drag the third member onto the first.
    const items = () => [...host.querySelectorAll('[data-group="never-stuck-copy"] li')];
    expect(items()[0].getAttribute("draggable")).toBe("true");
    await act(async () => { items()[2].dispatchEvent(new Event("dragstart", { bubbles: true })); });
    await act(async () => { items()[0].dispatchEvent(new Event("dragover", { bubbles: true, cancelable: true })); items()[0].dispatchEvent(new Event("drop", { bubbles: true, cancelable: true })); });
    await act(async () => { await Promise.resolve(); });
    expect(lastSaved().groups?.[0].members).toEqual(["resp", "primary", "openrouter"]);

    // Turning a member off keeps it in place.
    await click(host.querySelector('[data-group="never-stuck-copy"] input[aria-label="启用 primary"]')!);
    expect(lastSaved().groups?.[0]).toMatchObject({ members: ["resp", "primary", "openrouter"], disabled: ["primary"] });
    expect(items()[1].className).toContain("is-off");
    await click(host.querySelector('[data-group="never-stuck-copy"] input[aria-label="启用 primary"]')!);
    expect(lastSaved().groups?.[0].disabled).toEqual([]);
  });

  it("saves the switching rules and lists recent routing decisions", async () => {
    installBridge();
    await render();
    const cooldown = host.querySelector('fieldset[aria-label="失败后冷却"]')!;
    await click([...cooldown.querySelectorAll("button")].find((b) => b.textContent === "30 秒")!);
    expect(lastSaved().cooldown_seconds).toBe(30);
    expect(host.textContent).toContain("最近一次");
    expect(host.textContent).toContain("never-stuck → openrouter · 200");
  });
});
