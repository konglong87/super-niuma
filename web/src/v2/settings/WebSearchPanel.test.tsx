import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { WebSearchService, WebSearchTestResult } from "../../lib/api";
import { I18nProvider } from "../../lib/i18n";
import type { IdentityConfig, SettingsDoc } from "../../lib/types";
import { SETTINGS_SECRET_SENTINEL, useGlobalSettingsDraft, type GlobalSettingsDraft } from "./globalSettingsDraft";
import { WebSearchPanel, effectiveOrder, enableService } from "./WebSearchPanel";

const openExternalURL = vi.fn<(url: string) => Promise<void>>();
vi.mock("../../lib/openExternal", () => ({ openExternalURL: (url: string) => openExternalURL(url) }));

const identity: IdentityConfig = { apiBase: "/api", apiToken: "t", mobileJwt: "", tenantKey: "tenant", userId: "user", deviceId: "device", model: "" };
const service = (slug: string, extra: Partial<WebSearchService> = {}): WebSearchService => ({ slug, name: `名-${slug}`, name_en: `name-${slug}`, description: "说明", description_en: "about", key: "optional", needs_url: false, can_read: true, signup_url: `https://${slug}.example/keys`, ...extra });
const services = [
  service("bing-cn", { name: "必应中国", key: "none", can_read: false, signup_url: undefined }), service("exa"), service("tavily"),
  service("bocha", { key: "required", can_read: false }), service("searxng", { key: "none", needs_url: true, can_read: false, signup_url: undefined }),
];
const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

let host: HTMLDivElement;
let root: Root;
let draft: GlobalSettingsDraft;
let settings: SettingsDoc;
let testResult: WebSearchTestResult;
let calls: Array<{ url: string; method: string; body: unknown }>;

function Harness() {
  draft = useGlobalSettingsDraft(identity, true);
  return <I18nProvider><WebSearchPanel draft={draft} /></I18nProvider>;
}
const settle = () => act(async () => { for (let i = 0; i < 6; i++) await new Promise((r) => setTimeout(r, 0)); });
async function render(language: "zh" | "en" = "zh") {
  window.localStorage.setItem("niuma-webui.language.v1", language);
  await act(async () => root.render(<Harness />));
  await settle();
}
const card = (slug: string) => host.querySelector<HTMLElement>(`[data-slug="${slug}"]`)!;
const button = (scope: ParentNode, label: string) => [...scope.querySelectorAll("button")].find((b) => b.textContent === label || b.getAttribute("aria-label") === label);
async function click(scope: ParentNode, label: string) {
  const target = button(scope, label);
  if (!target) throw new Error(`no button ${label}`);
  await act(async () => { target.click(); });
  await settle();
}
async function type(slug: string, value: string) {
  const input = card(slug).querySelector("input")!;
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, value);
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
}
const saves = () => calls.filter((c) => c.method === "PUT").map((c) => (c.body as { webSearch?: Record<string, unknown> }).webSearch);
const tests = () => calls.filter((c) => c.url.endsWith("/web-search/test")).map((c) => c.body);
const shownOrder = () => [...host.querySelectorAll(".web-search-order .settings-order strong")].map((node) => node.textContent);

beforeEach(() => {
  const storage = new Map<string, string>();
  vi.stubGlobal("localStorage", { getItem: (k: string) => storage.get(k) ?? null, setItem: (k: string, v: string) => storage.set(k, v), removeItem: (k: string) => storage.delete(k) });
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  settings = { model: "m" };
  testResult = { ok: true, latency_ms: 730, count: 10 };
  calls = [];
  openExternalURL.mockReset().mockResolvedValue(undefined);
  vi.stubGlobal("fetch", vi.fn<typeof fetch>(async (input, init) => {
    const url = String(input);
    const method = init?.method ?? "GET";
    const body = init?.body ? JSON.parse(String(init.body)) : undefined;
    calls.push({ url, method, body });
    if (url.endsWith("/web-search/test")) return json(testResult);
    if (url.endsWith("/web-search")) return json({ services, default: "bing-cn" });
    if (url.endsWith("/validate")) return json({ valid: true, issues: [] });
    if (method === "PUT") { settings = body; return json({ saved: true }); }
    return json({ path: "/s.json", exists: true, doc: settings, masked: [], revision: `r${JSON.stringify(settings).length}` });
  }));
});
afterEach(async () => { await act(async () => root.unmount()); host.remove(); vi.unstubAllGlobals(); });

describe("order rules", () => {
  it("keeps the default as the safety net behind newly enabled services", () => {
    expect(enableService(["bing-cn"], "exa", "bing-cn")).toEqual(["exa", "bing-cn"]);
    expect(enableService(["exa", "bing-cn"], "tavily", "bing-cn")).toEqual(["exa", "tavily", "bing-cn"]);
    expect(enableService(["bing-cn", "exa"], "tavily", "bing-cn")).toEqual(["bing-cn", "exa", "tavily"]);
    expect(enableService(["exa"], "exa", "bing-cn")).toEqual(["exa"]);
  });
  it("shows only services that can actually answer", () => {
    expect(effectiveOrder({ order: ["bocha", "exa", "gone", "searxng", "exa"] }, services, "bing-cn")).toEqual(["exa"]);
    expect(effectiveOrder({ order: ["bocha"], providers: { bocha: { apiKey: "k" } } }, services, "bing-cn")).toEqual(["bocha"]);
    expect(effectiveOrder({}, services, "bing-cn")).toEqual(["bing-cn"]);
  });
});

describe("WebSearchPanel", () => {
  it("starts with Bing China and saves as soon as a service is enabled", async () => {
    await render();
    expect(shownOrder()).toEqual(["必应中国"]);
    expect(button(card("bing-cn"), "停用")).toBeUndefined();
    await click(card("exa"), "启用");
    expect(saves()).toEqual([{ order: ["exa", "bing-cn"] }]);
    expect(shownOrder()).toEqual(["名-exa", "必应中国"]);
    expect(card("exa").textContent).toContain("首选");
    expect(host.textContent).toContain("已保存，从下一次任务开始生效。");
    expect((settings as { model: string }).model).toBe("m");
  });

  it("reorders, promotes and turns services off", async () => {
    settings = { webSearch: { order: ["exa", "tavily", "bing-cn"] } };
    await render();
    await click(host, "往后移 名-exa");
    await click(card("bing-cn"), "设为首选");
    await click(card("exa"), "停用");
    expect(saves().map((s) => s?.order)).toEqual([["tavily", "exa", "bing-cn"], ["bing-cn", "tavily", "exa"], ["bing-cn", "tavily"]]);
  });

  it("tests a required key before saving it, and sends only the web search settings", async () => {
    settings = { model: "m", apiKey: SETTINGS_SECRET_SENTINEL };
    testResult = { ok: false, reason: "key_invalid" };
    await render();
    expect(button(card("bocha"), "启用")).toBeUndefined();
    await type("bocha", "sk-bad");
    await click(card("bocha"), "测试并启用");
    expect(card("bocha").textContent).toContain("Key 无效或没有权限");
    expect(saves()).toEqual([]);
    expect(tests()).toEqual([{ doc: { webSearch: { providers: { bocha: { apiKey: "sk-bad" } } } }, provider: "bocha", action: "search" }]);
    testResult = { ok: true, latency_ms: 300, count: 10 };
    await type("bocha", "sk-good");
    await click(card("bocha"), "测试并启用");
    expect(saves()).toEqual([{ providers: { bocha: { apiKey: "sk-good" } }, order: ["bocha", "bing-cn"] }]);
    expect(card("bocha").textContent).toContain("可用 · 0.3 s · 10 条结果");
    await click(card("bocha"), "移除 Key");
    expect(saves().at(-1)).toEqual({ order: ["bing-cn"] });
  });

  it("connects a self-hosted instance by address", async () => {
    await render();
    await type("searxng", "https://sx.example");
    await click(card("searxng"), "测试并启用");
    expect(saves()).toEqual([{ providers: { searxng: { baseURL: "https://sx.example" } }, order: ["searxng", "bing-cn"] }]);
  });

  it("reports a rate limit without changing anything", async () => {
    testResult = { ok: false, reason: "quota_or_rate_limit" };
    await render();
    await click(card("tavily"), "测试");
    expect(card("tavily").textContent).toContain("额度用完或限流了");
    expect(saves()).toEqual([]);
  });

  it("chooses and tests a page reader, and goes back to this computer", async () => {
    await render();
    const readers = [...host.querySelectorAll<HTMLInputElement>('input[type="radio"]')];
    expect(readers.map((r) => r.value)).toEqual(["", "exa", "tavily"]);
    expect(readers[0].checked).toBe(true);
    await act(async () => { readers[1].click(); });
    await settle();
    await click(host, "测试 正文读取 名-exa");
    expect(tests()).toMatchObject([{ provider: "exa", action: "read" }]);
    await act(async () => { host.querySelector<HTMLInputElement>('input[type="radio"]')!.click(); });
    await settle();
    expect(saves()).toEqual([{ reader: "exa" }, {}]);
  });

  it("does not save edits left unfinished on another page", async () => {
    await render();
    await act(async () => { draft.setField(["model"], "half-typed"); });
    await click(card("exa"), "启用");
    expect(saves()).toEqual([]);
    expect(host.textContent).toContain("有未保存的修改");
    await click(host, "保存更改");
    expect(saves()).toEqual([{ order: ["exa", "bing-cn"] }]);
  });

  it("shows an older custom address until a service is enabled", async () => {
    settings = { webSearch: { endpoint: "https://www.so.com/s" } };
    await render();
    expect(shownOrder()).toEqual(["自定义地址"]);
    await click(card("bing-cn"), "启用");
    expect(saves()).toEqual([{ endpoint: "https://www.so.com/s", order: ["bing-cn"] }]);
  });

  it("opens the key page and is fully translated", async () => {
    await render("en");
    await click(card("bocha"), "Get a key");
    expect(openExternalURL).toHaveBeenCalledWith("https://bocha.example/keys");
    expect(host.textContent!.replace(/名-/g, "")).not.toMatch(/[\u4e00-\u9fff]/);
  });
});
