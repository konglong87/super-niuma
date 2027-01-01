import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "../../lib/i18n";
import type { IdentityConfig, PromptTemplate } from "../../lib/types";
import { PromptManager } from "./PromptManager";

const identity: IdentityConfig = { apiBase: "/api", apiToken: "t", mobileJwt: "", tenantKey: "tenant", userId: "user", deviceId: "device", model: "" };
let host: HTMLDivElement;
let root: Root;
let items: PromptTemplate[];
let calls: Array<[string, string, unknown]>;
let fail: boolean;
let language: string;

const prompt = (id: number, title: string, extra: Partial<PromptTemplate> = {}): PromptTemplate => ({ id, title, content: `content ${id}`, category: "", pinned: false, sort_order: 0, ...extra });
const settle = () => act(async () => { await new Promise((resolve) => setTimeout(resolve, 5)); });
async function render() { await act(async () => root.render(<I18nProvider><PromptManager identity={identity} /></I18nProvider>)); await settle(); }
const button = (label: string, scope: ParentNode = host) => [...scope.querySelectorAll("button")].find((b) => b.textContent === label)!;
async function click(label: string, scope?: ParentNode) { await act(async () => { button(label, scope).click(); }); await settle(); }
async function type(node: HTMLInputElement | HTMLTextAreaElement, value: string) {
  await act(async () => { Object.getOwnPropertyDescriptor(Object.getPrototypeOf(node), "value")!.set!.call(node, value); node.dispatchEvent(new Event("input", { bubbles: true })); });
}
const titles = () => [...host.querySelectorAll("article h4")].map((node) => node.textContent);

beforeEach(() => {
  language = "zh";
  vi.stubGlobal("localStorage", { getItem: (k: string) => k === "niuma-webui.language.v1" ? language : null, setItem: () => {}, removeItem: () => {} });
  vi.stubGlobal("confirm", vi.fn(() => true));
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  items = [prompt(1, "周报", { category: "工作", pinned: true }), prompt(2, "翻译")];
  calls = [];
  fail = false;
  vi.stubGlobal("fetch", vi.fn<typeof fetch>(async (input, init) => {
    const method = init?.method ?? "GET";
    const body = init?.body ? JSON.parse(String(init.body)) as PromptTemplate : undefined;
    if (method !== "GET") {
      calls.push([method, String(input), body]);
      if (fail) return new Response("nope", { status: 500 });
      if (method === "POST") items = [...items, { ...body!, id: 9 }];
      if (method === "PATCH") items = items.map((item) => item.id === body!.id ? body! : item);
      if (method === "DELETE") { items = items.filter((item) => !String(input).endsWith(`/${item.id}`)); return new Response(null, { status: 204 }); }
    }
    return new Response(JSON.stringify(items), { headers: { "Content-Type": "application/json" } });
  }));
  host = document.createElement("div");
  document.body.append(host); // submit buttons only work inside the document
  root = createRoot(host);
});
afterEach(async () => { await act(async () => root.unmount()); host.remove(); vi.unstubAllGlobals(); });

describe("PromptManager", () => {
  it("shows the list first and filters it", async () => {
    await render();
    expect(host.querySelector("form")).toBeNull();
    expect(titles()).toEqual(["周报", "翻译"]);
    await type(host.querySelector<HTMLInputElement>('input[type="search"]')!, "工作");
    expect(titles()).toEqual(["周报"]);
  });

  it("creates, edits, pins and deletes", async () => {
    await render();
    await click("新建提示词");
    const form = () => host.querySelector("form")!;
    await type(form().querySelector("input")!, " 总结 ");
    expect(button("保存", form()).disabled).toBe(true);
    await type(form().querySelector("textarea")!, "三句话");
    await click("保存", form());
    expect(calls[0]).toMatchObject(["POST", expect.any(String), { title: "总结", content: "三句话" }]);
    expect(host.querySelector("form")).toBeNull();
    const card = (title: string) => host.querySelector(`article[aria-label="${title}"]`)!;
    await click("置顶", card("翻译"));
    expect(calls[1]).toMatchObject(["PATCH", expect.any(String), { id: 2, pinned: true }]);
    await click("编辑", card("翻译"));
    expect(form().querySelector("input")!.value).toBe("翻译");
    await click("删除", card("翻译"));
    expect(titles()).toEqual(["周报", "总结"]);
    expect(host.querySelector("form")).toBeNull();
  });

  it("keeps the form and its text when saving fails", async () => {
    fail = true;
    await render();
    await click("编辑");
    await type(host.querySelector("textarea")!, "改过");
    await click("保存", host.querySelector("form")!);
    expect(host.querySelector("[role=alert]")).not.toBeNull();
    expect(host.querySelector("textarea")!.value).toBe("改过");
  });

  it("explains an empty list and is translated", async () => {
    items = [];
    language = "en";
    await render();
    expect(host.textContent).toContain("No saved prompts yet");
    expect(host.textContent).not.toMatch(/[一-鿿]/);
  });
});
