import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "../../lib/i18n";
import type { IdentityConfig, SettingsDoc } from "../../lib/types";
import { SettingsSaveBar } from "./SettingsSaveBar";
import { useGlobalSettingsDraft, type GlobalSettingsDraft } from "./globalSettingsDraft";
import { useAutoSave } from "./useAutoSave";

const identity: IdentityConfig = { apiBase: "/api", apiToken: "t", mobileJwt: "", tenantKey: "tenant", userId: "user", deviceId: "device", model: "" };
const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
let host: HTMLDivElement;
let root: Root;
let draft: GlobalSettingsDraft;
let auto: GlobalSettingsDraft;
let stored: SettingsDoc;
let puts: SettingsDoc[];
let putStatus: number;
let holdPut: Promise<void> | null;

function Harness() {
  draft = useGlobalSettingsDraft(identity, true);
  const saver = useAutoSave(draft, 20);
  auto = saver.auto;
  return <I18nProvider><SettingsSaveBar draft={draft} pending={saver.pending} /></I18nProvider>;
}
const settle = (ms = 60) => act(async () => { await new Promise((resolve) => setTimeout(resolve, ms)); });

beforeEach(async () => {
  const storage = new Map<string, string>([["niuma-webui.language.v1", "zh"]]);
  vi.stubGlobal("localStorage", { getItem: (k: string) => storage.get(k) ?? null, setItem: (k: string, v: string) => storage.set(k, v), removeItem: (k: string) => storage.delete(k) });
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  stored = { model: "m", size: 1 };
  puts = [];
  putStatus = 200;
  holdPut = null;
  vi.stubGlobal("fetch", vi.fn<typeof fetch>(async (input, init) => {
    if (String(input).endsWith("/validate")) return json({ valid: true, issues: [] });
    if (init?.method === "PUT") {
      const body = JSON.parse(String(init.body)) as SettingsDoc;
      puts.push(body);
      if (holdPut) await holdPut;
      if (putStatus !== 200) return json({ error: "settings_conflict" }, putStatus);
      stored = body;
      return json({ saved: true });
    }
    return json({ path: "/s.json", exists: true, doc: stored, masked: [], revision: `r${JSON.stringify(stored).length}` });
  }));
  host = document.createElement("div");
  root = createRoot(host);
  await act(async () => root.render(<Harness />));
  await settle();
});
afterEach(async () => { await act(async () => root.unmount()); vi.unstubAllGlobals(); });

describe("useAutoSave", () => {
  it("saves once after a run of changes", async () => {
    for (const value of [2, 3, 4]) await act(async () => { auto.setField(["size"], value); });
    await settle();
    expect(puts).toEqual([{ model: "m", size: 4 }]);
    expect(host.textContent).toContain("已保存");
  });

  it("joins unfinished edits from another page instead of saving them", async () => {
    await act(async () => { draft.setField(["model"], "half"); });
    await act(async () => { auto.setField(["size"], 2); });
    await settle();
    expect(puts).toEqual([]);
    expect(host.textContent).toContain("有未保存的修改");
    await act(async () => { (host.querySelector("button.primary") as HTMLButtonElement).click(); });
    await settle();
    expect(puts).toEqual([{ model: "half", size: 2 }]);
  });

  it("does not save another page's later edit after a change was undone", async () => {
    await act(async () => { auto.setField(["size"], 2); });
    await act(async () => { auto.setField(["size"], 1); });
    await settle();
    await act(async () => { draft.setField(["model"], "half"); });
    await settle();
    expect(puts).toEqual([]);
  });

  it("keeps a change made while the previous one is being saved", async () => {
    let release = () => {};
    holdPut = new Promise((resolve) => { release = resolve; });
    await act(async () => { auto.setField(["size"], 2); });
    await settle();
    expect(puts).toHaveLength(1);
    await act(async () => { auto.setField(["size"], 3); });
    holdPut = null;
    release();
    await settle(); // the finished save renders
    await settle(); // and the kept change saves after its pause
    expect(puts.map((doc) => doc.size)).toEqual([2, 3]);
  });

  it("stops after a conflict and keeps the change", async () => {
    putStatus = 409;
    await act(async () => { auto.setField(["size"], 2); });
    await settle(150);
    expect(puts).toHaveLength(1);
    expect(draft.doc?.size).toBe(2);
    expect(host.querySelector("[role=alert]")?.textContent).toContain("重新载入");
  });
});

describe("SettingsSaveBar saved message", () => {
  const bar = (saved: boolean) => act(async () => root.render(<I18nProvider><SettingsSaveBar key="bar" draft={{ ...draft, saved }} /></I18nProvider>));

  it("leaves a few seconds after the save", async () => {
    await bar(false);
    vi.useFakeTimers();
    try {
      await bar(true);
      expect(host.textContent).toContain("已保存");
      await act(async () => { vi.advanceTimersByTime(4000); });
      expect(host.textContent).not.toContain("已保存");
    } finally { vi.useRealTimers(); }
  });

  it("does not show on a visited page that is hidden during the save", async () => {
    await bar(false);
    host.hidden = true;
    await bar(true);
    host.hidden = false;
    expect(host.textContent).not.toContain("已保存");
  });

  it("does not show on a page opened after the save", async () => {
    await bar(true);
    expect(host.textContent).not.toContain("已保存");
  });
});
