import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { I18nProvider } from "../../lib/i18n";
import type { IdentityConfig } from "../../lib/types";
import { ObservabilityPanel, describeEvent } from "./ObservabilityPanel";

const identity: IdentityConfig = { apiBase: "/api", apiToken: "t", mobileJwt: "", tenantKey: "tenant", userId: "user", deviceId: "device", model: "" };
let host: HTMLDivElement;
let root: Root;
const at = "2027-01-01T04:00:00Z";
const events = [
  { id: 1, name: "api.request.started", status: "started", occurred_at: at }, { id: 2, name: "api.request.finished", status: "ok", occurred_at: at },
  { id: 3, name: "api.request.finished", status: "error", occurred_at: at }, { id: 4, name: "model.request.finished", status: "ok", occurred_at: at },
  { id: 5, name: "custom.thing", status: "odd" },
];

beforeEach(async () => {
  vi.stubGlobal("localStorage", { getItem: (k: string) => k === "niuma-webui.language.v1" ? "zh" : null, setItem: () => {}, removeItem: () => {} });
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  vi.stubGlobal("fetch", vi.fn<typeof fetch>(async (input) => {
    const url = String(input);
    const body = url.includes("telemetry") ? { data: events } : url.includes("usage") ? { data: [{ usage_date: "2027-01-01", model: "a", request_count: 3, total_tokens: 1200 }, { usage_date: "2026-12-31", model: "b", request_count: 2, total_tokens: 800 }] } : { ok: true };
    return new Response(JSON.stringify(body), { headers: { "Content-Type": "application/json" } });
  }));
  host = document.createElement("div");
  root = createRoot(host);
  await act(async () => root.render(<I18nProvider><ObservabilityPanel identity={identity} /></I18nProvider>));
  await act(async () => { await new Promise((resolve) => setTimeout(resolve, 5)); });
});
afterEach(async () => { await act(async () => root.unmount()); vi.unstubAllGlobals(); });

it("sums usage and hides its own successful reads until asked", async () => {
  expect(host.textContent).toContain("服务正常");
  expect([...host.querySelectorAll(".settings-stats dd")].map((node) => node.textContent)).toEqual(["5", "2,000"]);
  expect(host.querySelector(".settings-stats")?.textContent).toContain("最近 2 天");
  const rows = () => [...host.querySelectorAll(".observability-list li")].map((row) => `${row.querySelector("strong")?.textContent}/${row.querySelector(".settings-state")?.textContent}`);
  expect(rows()).toEqual(["接口请求/失败", "模型调用/成功", "custom.thing/odd"]);
  expect(host.textContent).not.toContain("T04:00:00Z");
  await act(async () => { host.querySelector<HTMLInputElement>('input[role="switch"]')!.click(); });
  expect(rows()).toHaveLength(5);
});

it("names known events and leaves the rest alone", () => {
  expect(describeEvent("tool.execution.finished", false)).toBe("Tool run");
  expect(describeEvent("permission.decision", true)).toBe("权限判断");
  expect(describeEvent("some.new.event", true)).toBe("some.new.event");
});
