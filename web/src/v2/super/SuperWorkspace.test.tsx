import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "../../lib/i18n";
import { SuperWorkspace } from "./SuperWorkspace";
import { getSuperClient, superError, type SuperClient, type WorkOrder, type WorkOrderInput } from "./client";
import { fakeTeam } from "./team/teamFixtures.test-support";
import { MOCK_HASH, mockBridge, mockRun, mockSnapshot } from "./platformFixtures.test-support";

const input: WorkOrderInput = { title: "桌面验收", objective: "在桌面登记任务", acceptance_criteria: ["不创建会话", "不调用模型"], workspace: "" };
const order: WorkOrder = { ...input, id: "wo-test", status: "recorded", execution_status: "not_started", verification_status: "not_started", delivery_status: "not_started", created_at: "2026-11-03T00:00:00Z", updated_at: "2026-11-03T00:00:00Z" };
describe("Super Desktop workspace", () => {
  let host: HTMLDivElement;
  let root: Root;
  let client: SuperClient;
  beforeEach(() => {
    (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
    Object.defineProperty(window, "localStorage", { configurable: true, value: { getItem: () => "zh", setItem: vi.fn() } });
    host = document.createElement("div"); document.body.replaceChildren(host); root = createRoot(host);
    client = { list: vi.fn().mockResolvedValue([]), create: vi.fn().mockResolvedValue(order), get: vi.fn().mockResolvedValue(order), cancel: vi.fn().mockResolvedValue({ ...order, status: "cancelled" }) };
  });
  afterEach(() => { act(() => root.unmount()); delete window.go; vi.restoreAllMocks(); delete (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT; });
  async function render(value: SuperClient | null = client, active?: boolean) {
    await act(async () => root.render(<I18nProvider><SuperWorkspace client={value} active={active} /></I18nProvider>));
  }
  const stages = () => [...host.querySelectorAll(".super-step-state")].map((item) => item.textContent);
  const newButton = () => host.querySelector<HTMLButtonElement>(".super-new")!;
  const dialog = () => host.querySelector<HTMLElement>("[role=dialog]");
  async function openDrawer() { await act(async () => newButton().click()); }
  function fill(id: string, value: string) {
    const field = host.querySelector<HTMLInputElement | HTMLTextAreaElement>(`#${id}`)!;
    act(() => { Object.getOwnPropertyDescriptor(field instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype, "value")!.set!.call(field, value); field.dispatchEvent(new Event("input", { bubbles: true })); });
  }
  function fillForm() { if (!dialog()) throw new Error("open the drawer first"); fill("super-title", input.title); fill("super-objective", input.objective); fill("super-criteria", "不创建会话\n不调用模型"); }
  async function submit() { await act(async () => host.querySelector<HTMLButtonElement>('.super-primary')!.click()); }

  it("records, inspects and cancels without HTTP or a browser window", async () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch"); const open = vi.spyOn(window, "open");
    await render(); expect(host.textContent).toContain("还没有工单"); await openDrawer(); fillForm(); await submit();
    expect(dialog()).toBeNull(); expect(document.activeElement).toBe(newButton());
    expect(client.create).toHaveBeenCalledWith(expect.any(String), input);
    expect(host.querySelector(".super-detail")?.textContent).toContain(input.title);
    expect(host.querySelectorAll(".super-step")).toHaveLength(3);
    expect(host.textContent).toContain("尚未执行");
    await act(async () => host.querySelector<HTMLButtonElement>(".super-cancel")!.click());
    expect(client.cancel).toHaveBeenCalledWith(order.id); expect(host.textContent).toContain("已取消");
    expect(host.querySelector<HTMLButtonElement>(".super-cancel")?.disabled).toBe(true);
    expect(fetchSpy).not.toHaveBeenCalled(); expect(open).not.toHaveBeenCalled();
  });
  it("does not invoke intake for whitespace-only fields even when form validation is bypassed", async () => {
    await render(); await openDrawer(); fillForm(); fill("super-title", "   ");
    expect(host.querySelector<HTMLButtonElement>(".super-primary")?.disabled).toBe(true);
    await act(async () => host.querySelector("form")!.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true })));
    expect(client.create).not.toHaveBeenCalled();
  });
  it("reuses an idempotency key across ambiguous failures and double submits", async () => {
    vi.mocked(client.create).mockRejectedValueOnce("secret path /private/user/database");
    await render(); await openDrawer(); fillForm(); await submit();
    expect(dialog()).not.toBeNull(); expect(dialog()!.querySelector("[role=alert]")?.textContent).toContain("暂时不可用");
    expect(host.textContent).toContain("暂时不可用"); expect(host.textContent).not.toContain("/private/user");
    const key = vi.mocked(client.create).mock.calls[0][0]; await submit();
    expect(dialog()).toBeNull();
    await openDrawer(); fillForm(); await submit();
    expect(vi.mocked(client.create).mock.calls.map((call) => call[0])).toEqual([key, key, key]);
    await openDrawer(); fillForm(); fill("super-title", "另一项任务"); await submit(); expect(vi.mocked(client.create).mock.calls[3][0]).not.toBe(key);
  });
  it("prevents overlapping requests and refresh cannot undo cancellation", async () => {
    vi.mocked(client.list).mockResolvedValue([order]); await render();
    let finish!: (order: WorkOrder) => void;
    vi.mocked(client.cancel).mockImplementation(() => new Promise((resolve) => { finish = resolve; }));
    act(() => { host.querySelector<HTMLButtonElement>(".super-cancel")!.click(); host.querySelector<HTMLButtonElement>(".super-cancel")!.click(); });
    expect(client.cancel).toHaveBeenCalledTimes(1);
    expect([...host.querySelectorAll<HTMLButtonElement>("button")].find((item) => item.getAttribute("aria-label") === "刷新工单")?.disabled).toBe(true);
    await act(async () => finish({ ...order, status: "cancelled" })); expect(host.querySelector(".super-detail .super-badge")?.textContent).toBe("已取消");
  });
  it("ignores a stale list response after the bridge changes", async () => {
    let finish!: (orders: WorkOrder[]) => void;
    vi.mocked(client.list).mockImplementation(() => new Promise((resolve) => { finish = resolve; })); await render();
    const next = { ...client, list: vi.fn().mockResolvedValue([{ ...order, id: "new", title: "新桥接工单" }]) };
    await render(next); await act(async () => finish([order]));
    expect(host.querySelector(".super-order-list")?.textContent).toContain("新桥接工单");
    expect(host.querySelector(".super-order-list")?.textContent).not.toContain(input.title);
  });
  it("fails closed when Desktop bridge methods are absent", async () => {
    await render(null); expect(host.textContent).toContain("桥接尚未就绪");
    expect(newButton().disabled).toBe(true); expect(host.querySelector(".super-primary")).toBeNull();
    expect(getSuperClient()).toBeNull();
    window.go = { main: { app: { RestartLocalService: vi.fn(), ListSuperWorkOrders: vi.fn() } } };
    expect(getSuperClient()).toBeNull();
  });
  it("derives order stages from the selected order's most recent run", async () => {
    const delivered = mockRun({ id: "run-new", intake_id: order.id, status: "delivered", created_at_ms: 2, verification: { passed: true, policy_hash: MOCK_HASH, verified_at_ms: 2, artifacts: [], checks: [] } });
    delivered.jobs[0].status = "succeeded";
    const platform = mockBridge(mockSnapshot({ runs: [mockRun({ id: "run-old", intake_id: order.id, status: "failed", created_at_ms: 1 }), delivered] }));
    window.go = { main: { app: { RestartLocalService: vi.fn(), ...platform } } };
    vi.mocked(client.list).mockResolvedValue([order, { ...order, id: "wo-other", title: "其他工单" }]); await render();
    expect(stages()).toEqual(["已完成", "已完成", "已完成"]); expect(host.textContent).toContain("详细进度与证据以下方独立控制台为准");
    await act(async () => [...host.querySelectorAll<HTMLButtonElement>(".super-order-list button")].find((item) => item.textContent?.includes("其他工单"))!.click());
    expect(stages()).toEqual(["未开始", "未开始", "未开始"]);
  });
  it("passes visibility to the control panel so hidden workspaces do not poll", async () => {
    const platform = mockBridge(); window.go = { main: { app: { RestartLocalService: vi.fn(), ...platform } } };
    await render(client, false); expect(platform.GetSuperPlatform).not.toHaveBeenCalled();
    await render(client, true); expect(platform.GetSuperPlatform).toHaveBeenCalledTimes(1);
  });
  it("switches between work orders and the team without losing the work-order page", async () => {
    window.go = { main: { app: fakeTeam() as never } };
    await render();
    const segment = (label: string) => [...host.querySelectorAll<HTMLButtonElement>(".super-segments button")].find((item) => item.textContent === label)!;
    expect(segment("工单").getAttribute("aria-pressed")).toBe("true"); expect(host.querySelector(".super-team")).toBeNull();
    await openDrawer(); fillForm();
    await act(async () => segment("团队").click());
    await act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)); });
    expect(segment("团队").getAttribute("aria-pressed")).toBe("true"); expect(host.querySelector(".super-team")?.textContent).toContain("Alice");
    expect(host.querySelector<HTMLElement>(".super-columns")!.parentElement!.hidden).toBe(true);
    await act(async () => segment("工单").click());
    expect(host.querySelector(".super-team")).toBeNull(); expect(host.querySelector<HTMLElement>(".super-columns")!.parentElement!.hidden).toBe(false);
    expect(host.querySelector<HTMLInputElement>("#super-title")?.value).toBe(input.title);
    await submit(); expect(dialog()).toBeNull(); expect(client.create).toHaveBeenCalledWith(expect.any(String), input);
    expect(host.querySelector(".super-detail")?.textContent).toContain(input.title);
  });
  it("shows the team unavailable notice when the Desktop has no team bridge", async () => {
    await render(); await act(async () => [...host.querySelectorAll<HTMLButtonElement>(".super-segments button")].find((item) => item.textContent === "团队")!.click());
    expect(host.textContent).toContain("团队功能不可用");
  });
  it("opens the new-order drawer as a labelled modal, traps focus, closes on Esc and returns focus", async () => {
    await render(); expect(dialog()).toBeNull();
    newButton().focus(); await openDrawer();
    const drawer = dialog()!;
    expect(drawer.getAttribute("aria-modal")).toBe("true");
    expect(drawer.querySelector(`#${drawer.getAttribute("aria-labelledby")}`)?.textContent).toBe("交给牛马一件事");
    expect(document.activeElement).toBe(host.querySelector("#super-title"));
    const focusable = [...drawer.querySelectorAll<HTMLElement>("input, textarea, button:not(:disabled)")];
    focusable[focusable.length - 1].focus();
    const tab = new KeyboardEvent("keydown", { key: "Tab", bubbles: true, cancelable: true });
    act(() => { document.activeElement!.dispatchEvent(tab); });
    expect(tab.defaultPrevented).toBe(true); expect(document.activeElement).toBe(focusable[0]);
    act(() => { document.activeElement!.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true })); });
    expect(dialog()).toBeNull(); expect(document.activeElement).toBe(newButton());
    await openDrawer(); await act(async () => host.querySelector<HTMLElement>(".super-drawer-backdrop")!.click());
    expect(dialog()).toBeNull();
  });
  it("keeps the draft when the drawer is closed without saving and clears it after a successful save", async () => {
    await render(); await openDrawer(); fillForm();
    await act(async () => host.querySelector<HTMLButtonElement>(".super-drawer-footer .ui-btn:not(.super-primary)")!.click());
    expect(dialog()).toBeNull(); await openDrawer();
    expect(host.querySelector<HTMLInputElement>("#super-title")?.value).toBe(input.title);
    await submit(); expect(dialog()).toBeNull(); await openDrawer();
    expect(host.querySelector<HTMLInputElement>("#super-title")?.value).toBe("");
  });
  it("offers a create entry in the empty list and renders a three-node stepper with text states", async () => {
    await render();
    const entry = host.querySelector<HTMLButtonElement>(".super-master .ui-empty button")!; expect(entry.textContent).toBe("新建工单");
    await act(async () => entry.click()); expect(dialog()).not.toBeNull();
    await act(async () => host.querySelector<HTMLButtonElement>(".super-drawer-header button")!.click());
    expect(host.querySelector(".super-detail .ui-empty")).not.toBeNull();
    vi.mocked(client.list).mockResolvedValue([order]); await render(null); await render();
    const steps = [...host.querySelectorAll<HTMLElement>(".super-step")];
    expect(steps.map((step) => step.dataset.state)).toEqual(["notStarted", "notStarted", "notStarted"]);
    expect(steps.map((step) => step.querySelector(".super-step-name")?.textContent)).toEqual(["执行", "验收", "交付"]);
    expect(host.querySelector(".super-stepper")?.getAttribute("aria-label")).toBe("阶段进度");
  });
  it("classifies only known safe failures", () => {
    expect(superError("invalid work-order input")).toBe("invalid");
    expect(superError(new Error("idempotency key conflicts with an existing intake"))).toBe("conflict");
    expect(superError("work order not found")).toBe("notFound");
    expect(superError({ secret: "value" })).toBe("unavailable");
  });
});
