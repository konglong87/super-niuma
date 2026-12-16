import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "../../../lib/i18n";
import { getTeamBridge, TEAM_ERROR_MESSAGES, teamError } from "./teamClient";
import { TEAM_COPY } from "./teamCopy";
import { avatarHue, validateBot, validatePrompt } from "./teamFormat";
import { TeamPanel } from "./TeamPanel";
import { fakeTeam, type Fake } from "./teamFixtures.test-support";
import { TEAM_LIMITS } from "./teamTypes";

describe("TeamPanel (fake bridge)", () => {
  let host: HTMLDivElement;
  let root: Root;
  let fake: Fake;
  beforeEach(() => {
    (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
    Object.defineProperty(window, "localStorage", { configurable: true, value: { getItem: () => "zh", setItem: vi.fn() } });
    host = document.createElement("div"); document.body.replaceChildren(host); root = createRoot(host);
    fake = fakeTeam();
    window.go = { main: { app: fake as never } };
  });
  afterEach(() => { act(() => root.unmount()); delete window.go; vi.useRealTimers(); vi.restoreAllMocks(); delete (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT; });

  const settle = () => act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)); });
  async function render(active = true) {
    await act(async () => root.render(<I18nProvider><TeamPanel active={active} /></I18nProvider>));
    await settle();
  }
  const section = (id: string) => host.querySelector<HTMLElement>(`[aria-labelledby="${id}"]`)!;
  const inbox = () => host.querySelector<HTMLElement>(".super-team-inbox")!;
  const tab = (name: string) => [...host.querySelectorAll<HTMLButtonElement>('[role="tab"]')].find((item) => item.textContent?.startsWith(name))!;
  const pressKey = (element: HTMLElement, key: string) => act(() => { element.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true })); });
  // Bot actions live in a "…" menu; open the card's menu, then pick the item.
  async function menuAction(handleName: string, action: string) {
    await click(host.querySelector<HTMLButtonElement>(`button[aria-label="${handleName} 的更多操作"]`)!);
    await click([...host.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')].find((item) => item.textContent === action));
  }
  const button = (scope: ParentNode, text: string) => [...scope.querySelectorAll<HTMLButtonElement>("button")].find((item) => item.textContent?.trim() === text);
  async function click(element: HTMLElement | undefined) { expect(element).toBeTruthy(); await act(async () => element!.click()); await settle(); }
  function fill(id: string, value: string) {
    const field = host.querySelector<HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement>(`#${id}`)!;
    const proto = field instanceof HTMLSelectElement ? HTMLSelectElement.prototype : field instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    act(() => { Object.getOwnPropertyDescriptor(proto, "value")!.set!.call(field, value); field.dispatchEvent(new Event(field instanceof HTMLSelectElement ? "change" : "input", { bubbles: true })); });
  }

  it("shows an unavailable notice when the bridge or its snapshot method is missing", async () => {
    delete window.go; expect(getTeamBridge()).toBeNull();
    await render(); expect(host.textContent).toContain("团队功能不可用"); expect(host.querySelector(".super-team-roster")).toBeNull();
    act(() => root.unmount()); root = createRoot(host);
    window.go = { main: { App: { RestartLocalService: vi.fn() } as never } };
    await render(); expect(host.textContent).toContain("团队功能不可用");
  });

  it("reads the capitalised App binding too", async () => {
    window.go = { main: { App: fake as never } };
    await render(); expect(host.textContent).toContain("Alice");
  });

  it("renders the roster with text and colour status, and the current task on hover", async () => {
    await render();
    const roster = section("super-team-roster");
    expect(roster.textContent).toContain("Alice"); expect(roster.textContent).toContain("@alice");
    expect(roster.textContent).toContain("工作中"); expect(roster.textContent).toContain("空闲");
    expect(roster.textContent).toContain("审查");
    const avatars = [...roster.querySelectorAll(".super-team-avatar")]; expect(avatars.map((item) => item.textContent)).toEqual(["A", "B"]);
    expect(avatars[0].getAttribute("style")).toContain(`--hue: ${avatarHue("alice")}`);
    expect(roster.querySelector(".super-team-status-working")?.getAttribute("title")).toBe("修复登录");
    expect(roster.querySelector(".super-team-status-idle .super-team-dot")).not.toBeNull();
  });

  it("keeps avatar colours stable per handle", () => {
    expect(avatarHue("alice")).toBe(avatarHue("alice")); expect(avatarHue("alice")).not.toBe(avatarHue("bob"));
    expect(avatarHue("alice")).toBeGreaterThanOrEqual(0); expect(avatarHue("alice")).toBeLessThan(360);
  });

  it("creates, edits and toggles a bot with versions", async () => {
    await render();
    const roster = section("super-team-roster");
    await click(button(roster, "新建 Bot"));
    fill("team-bot-handle", "Bad Handle"); fill("team-bot-name", "Cara"); fill("team-bot-responsibility", "测试"); fill("team-bot-profile", "qa");
    await click(button(roster, "保存")); expect(host.textContent).toContain("Handle 格式无效"); expect(fake.CreateSuperBot).not.toHaveBeenCalled();
    fill("team-bot-handle", "cara");
    await click(button(roster, "保存"));
    expect(fake.CreateSuperBot).toHaveBeenCalledWith({ handle: "cara", display_name: "Cara", responsibility: "测试", profile_id: "qa", role: "worker" });
    await menuAction("Alice", "停用"); expect(fake.SetSuperBotEnabled).toHaveBeenCalledWith("alice", 2, false);
    await menuAction("Alice", "编辑");
    expect(host.querySelector<HTMLInputElement>("#team-bot-handle")?.readOnly).toBe(true);
    fill("team-bot-name", "Alice 2"); await click(button(roster, "保存"));
    expect(fake.UpdateSuperBot).toHaveBeenCalledWith("alice", 2, expect.objectContaining({ display_name: "Alice 2" }));
  });

  it("shows the pending section right under the overview and lists candidates, blocked and waiting items", async () => {
    await render();
    const order = [...host.querySelectorAll("ul.super-team-overview, .super-team-inbox, .super-team-roster-section, .super-team-tabs-card")].map((node) => ["super-team-overview", "super-team-inbox", "super-team-roster-section", "super-team-tabs-card"].find((name) => node.classList.contains(name)));
    expect(order).toEqual(["super-team-overview", "super-team-inbox", "super-team-roster-section", "super-team-tabs-card"]);
    expect(inbox().textContent).toContain("偏好使用 Go 标准库"); expect(inbox().textContent).toContain("迁移数据库");
    expect(inbox().textContent).toContain("请整理这批资料");
    expect(host.querySelector('[data-testid="team-inbox-count"]')?.textContent).toBe("3");
  });

  it("approves a memory candidate with its version and refreshes at once", async () => {
    await render();
    const before = fake.GetSuperTeam.mock.calls.length;
    await click(button(inbox(), "批准"));
    expect(fake.ApproveSuperMemory).toHaveBeenCalledWith("mem-1", 3);
    expect(fake.GetSuperTeam.mock.calls.length).toBeGreaterThan(before);
  });

  it("asks twice before rejecting a memory", async () => {
    await render();
    await click(button(inbox(), "拒绝记忆")); expect(fake.RejectSuperMemory).not.toHaveBeenCalled();
    await click(button(inbox(), "返回")); expect(fake.RejectSuperMemory).not.toHaveBeenCalled();
    await click(button(inbox(), "拒绝记忆")); await click(button(inbox(), "确认拒绝"));
    expect(fake.RejectSuperMemory).toHaveBeenCalledWith("mem-1", 3);
  });

  it("unblocks a task and asks twice before cancelling it", async () => {
    await render();
    await click(button(inbox(), "解除阻塞")); expect(fake.UnblockSuperTask).toHaveBeenCalledWith("t-blk", 4);
    await click(button(inbox(), "取消任务")); expect(fake.CancelSuperTask).not.toHaveBeenCalled();
    await click(button(inbox(), "确认取消")); expect(fake.CancelSuperTask).toHaveBeenCalledWith("t-blk", 4);
  });

  it("resubmits a waiting task to a chosen bot and retires the waiting one", async () => {
    await render();
    await click(button(inbox(), "重新提交"));
    expect(fake.SubmitSuperTask).toHaveBeenCalledWith(expect.any(String), "请整理这批资料", "alice", "");
    expect(fake.CancelSuperTask).toHaveBeenCalledWith("t-wait", 2);
  });

  it("reports a conflict, refreshes, and shows nothing from the raw error", async () => {
    fake.ApproveSuperMemory.mockRejectedValueOnce(new Error("Super state revision conflict"));
    await render();
    const before = fake.GetSuperTeam.mock.calls.length;
    await click(button(inbox(), "批准"));
    expect(host.querySelector('[role="status"]')?.textContent).toContain("已被修改，已刷新");
    expect(fake.GetSuperTeam.mock.calls.length).toBeGreaterThan(before);
    fake.RejectSuperMemory.mockRejectedValueOnce("secret path /private/db");
    await click(button(inbox(), "拒绝记忆")); await click(button(inbox(), "确认拒绝"));
    expect(host.querySelector('[role="alert"]')?.textContent).toContain("团队功能暂时不可用"); expect(host.textContent).not.toContain("/private/db");
  });

  it("maps errors by fixed text only", () => {
    expect(teamError("Super state revision conflict")).toBe("conflict"); expect(teamError(new Error("Super capacity exhausted"))).toBe("capacity");
    expect(teamError("invalid Super control request")).toBe("invalid"); expect(teamError("anything else")).toBe("unavailable");
    expect(teamError({ secret: 1 })).toBe("unavailable"); expect(teamError("toString")).toBe("unavailable");
  });

  // The left side is the exact text of desktop-v2/super_team.go and the platform errors it passes through.
  it.each([
    ["Super team item not found", "unknown"], ["Super team revision conflict", "conflict"], ["Super team capacity exhausted", "capacity"],
    ["invalid Super team request", "invalid"], ["Super team unavailable", "unavailable"], ["Super team has no eligible bot", "no_eligible_bot"],
    ["Super authority denied", "unavailable"], ["Super workspace occupied", "unavailable"],
    ["context canceled", "unavailable"], ["context deadline exceeded", "unavailable"],
  ])("maps the Go text %s to %s", (text, expected) => {
    expect(teamError(text)).toBe(expected); expect(teamError(new Error(text))).toBe(expected);
  });

  it("has a zh and en message for every error kind", () => {
    for (const kind of new Set(Object.values(TEAM_ERROR_MESSAGES))) {
      expect(TEAM_COPY.zh.errors[kind]).toBeTruthy(); expect(TEAM_COPY.en.errors[kind]).toBeTruthy();
    }
    expect(TEAM_COPY.zh.errors.no_eligible_bot).toBe("没有可分派的 Bot");
  });

  it("tells the person when a task has no bot to take it", async () => {
    fake.UnblockSuperTask.mockRejectedValueOnce(new Error("Super team has no eligible bot"));
    await render();
    await click(button(inbox(), "解除阻塞"));
    expect(host.querySelector('[role="alert"]')?.textContent).toContain("没有可分派的 Bot");
  });

  it("does not resubmit a request whose text was cut", async () => {
    fake.state.cutWaiting = true;
    await render();
    const resubmit = button(inbox(), "重新提交")!;
    expect(resubmit.disabled).toBe(true);
    expect(inbox().textContent).toContain("原文过长，已被截断");
    await click(resubmit);
    expect(fake.SubmitSuperTask).not.toHaveBeenCalled(); expect(fake.CancelSuperTask).not.toHaveBeenCalled();
  });

  it("expands task details and keeps the event timeline folded until asked", async () => {
    await render();
    const tasks = section("super-team-tab-tasks");
    expect(tasks.textContent).toContain("修复登录"); expect(fake.GetSuperTask).toHaveBeenCalledTimes(1); // only the waiting task text
    await click(tasks.querySelector<HTMLButtonElement>(".super-team-task-head")!);
    expect(fake.GetSuperTask).toHaveBeenCalledWith("t-run");
    expect(tasks.textContent).toContain("规则命中"); expect(tasks.textContent).toContain("关键词命中");
    expect(tasks.textContent).toContain("out/report.md"); expect(tasks.textContent).toContain("v2"); expect(tasks.textContent).toContain("2.0 KiB");
    expect(tasks.textContent).toContain("@alice → @bob");
    const toggle = button(tasks, "展开事件时间线 (2)")!; expect(toggle.getAttribute("aria-expanded")).toBe("false");
    expect(tasks.querySelector(".super-team-timeline")).toBeNull(); expect(tasks.textContent).not.toContain("事件原因甲");
    await click(toggle); expect(tasks.textContent).toContain("事件原因甲"); expect(button(tasks, "收起事件时间线 (2)")?.getAttribute("aria-expanded")).toBe("true");
  });

  it("filters tasks by state through the bridge", async () => {
    await render();
    const select = section("super-team-tab-tasks").querySelector("select")!;
    act(() => { Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, "value")!.set!.call(select, "blocked"); select.dispatchEvent(new Event("change", { bubbles: true })); });
    await settle();
    expect(fake.ListSuperTasks).toHaveBeenCalledWith(["blocked"], TEAM_LIMITS.tasks);
  });

  it("validates routines: five cron fields and a bound bot", async () => {
    await render();
    await click(tab("技能与例程"));
    const prompts = section("super-team-tab-prompts");
    expect(prompts.textContent).toContain("daily"); expect(prompts.textContent).toContain("0 9 * * *"); expect(prompts.textContent).toContain("已停用");
    await click(button(prompts, "新建"));
    fill("team-prompt-name", "nightly"); fill("team-prompt-kind", "routine"); fill("team-prompt-body", "夜间巡检"); fill("team-prompt-schedule", "* * *");
    await click(button(prompts, "保存")); expect(prompts.textContent).toContain("例程必须绑定 Bot"); expect(fake.CreateSuperPrompt).not.toHaveBeenCalled();
    fill("team-prompt-bot", "alice"); await click(button(prompts, "保存")); expect(prompts.textContent).toContain("cron 必须是 5 段"); expect(fake.CreateSuperPrompt).not.toHaveBeenCalled();
    fill("team-prompt-schedule", "30  2 * *   1-5"); await click(button(prompts, "保存"));
    expect(fake.CreateSuperPrompt).toHaveBeenCalledWith({ name: "nightly", bot_handle: "alice", kind: "routine", body: "夜间巡检", schedule: "30 2 * * 1-5" });
  });

  it("creates a skill without a bot or schedule and toggles prompts with their version", async () => {
    await render();
    await click(tab("技能与例程"));
    const prompts = section("super-team-tab-prompts");
    await click(button(prompts, "新建")); fill("team-prompt-name", "brief"); fill("team-prompt-body", "先写摘要"); await click(button(prompts, "保存"));
    expect(fake.CreateSuperPrompt).toHaveBeenCalledWith({ name: "brief", bot_handle: "", kind: "skill", body: "先写摘要", schedule: "" });
    await click(button(prompts, "启用")); expect(fake.SetSuperPromptEnabled).toHaveBeenCalledWith("p-s", 2, true);
  });

  it("validates forms as pure functions", () => {
    const bot = { handle: "ab", display_name: "A", responsibility: "x", profile_id: "p", role: "worker" as const };
    expect(validateBot(bot, true)).toBeNull(); expect(validateBot({ ...bot, handle: "A" }, true)).toBe("handle"); expect(validateBot({ ...bot, handle: "A" }, false)).toBeNull();
    expect(validateBot({ ...bot, responsibility: "字".repeat(400) }, true)).toBe("responsibility");
    const routine = { name: "ok", bot_handle: "ab", kind: "routine" as const, body: "b", schedule: "* * * * *" };
    expect(validatePrompt(routine, true)).toBeNull(); expect(validatePrompt({ ...routine, schedule: "* * * *" }, true)).toBe("schedule");
    expect(validatePrompt({ ...routine, bot_handle: "" }, true)).toBe("bot"); expect(validatePrompt({ ...routine, kind: "skill", schedule: "", bot_handle: "" }, true)).toBeNull();
  });

  it("pages and filters the audit timeline", async () => {
    await render();
    await click(tab("审计"));
    const audit = section("super-team-tab-audit");
    expect(audit.textContent).toContain("任务开始执行"); expect(audit.textContent).not.toContain("交接给 bob");
    await click(button(audit, "加载更多"));
    expect(fake.GetSuperAudit).toHaveBeenCalledWith("cursor-1", TEAM_LIMITS.auditPage);
    expect(audit.textContent).toContain("交接给 bob"); expect(button(audit, "加载更多")).toBeUndefined();
    const select = audit.querySelector("select")!;
    act(() => { Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, "value")!.set!.call(select, "memory"); select.dispatchEvent(new Event("change", { bubbles: true })); });
    expect(audit.textContent).toContain("提议记忆"); expect(audit.textContent).not.toContain("任务开始执行");
  });

  it("shows overview counts from the snapshot: bots by activity and pending items", async () => {
    await render();
    const stats = Object.fromEntries([...host.querySelectorAll<HTMLElement>(".super-team-stat")].map((item) => [item.dataset.tone, item.querySelector("strong")?.textContent]));
    expect(stats).toEqual({ all: "2", working: "1", waiting: "0", blocked: "0", idle: "1", pending: "3" });
    expect(host.querySelector('ul[aria-label="团队概览"]')).not.toBeNull();
  });

  it("filters the roster by a status chip and clears the filter on a second click", async () => {
    await render();
    const cards = () => host.querySelectorAll(".super-team-bot-card").length;
    const chip = (tone: string) => host.querySelector<HTMLButtonElement>(`.super-team-stat[data-tone="${tone}"] button`)!;
    expect(cards()).toBe(2);
    await click(chip("working"));
    expect(chip("working").getAttribute("aria-pressed")).toBe("true");
    expect(cards()).toBe(1);
    await click(chip("blocked"));
    expect(cards()).toBe(0);
    await click(chip("blocked"));
    expect(chip("all").getAttribute("aria-pressed")).toBe("true");
    expect(cards()).toBe(2);
  });

  it("does not count disabled bots in the overview", async () => {
    fake.state.bots = [{ ...fake.state.bots[0], enabled: false }, fake.state.bots[1]];
    await render();
    const working = host.querySelector<HTMLElement>('.super-team-stat[data-tone="working"] strong')!;
    expect(working.textContent).toBe("0");
    const card = host.querySelector<HTMLElement>('.super-team-bot-card[data-enabled="false"]')!;
    expect(card.textContent).toContain("已停用");
    await menuAction("Alice", "启用"); expect(fake.SetSuperBotEnabled).toHaveBeenCalledWith("alice", 2, true);
  });

  it("shows a skeleton while loading and an empty state for an empty inbox", async () => {
    let release!: () => void;
    fake.GetSuperTeam.mockImplementationOnce(() => new Promise((resolve) => { release = () => resolve({ ready: true, bots: [], counts: {}, inbox: { memory_candidates: 0, blocked: 0, clarify: 0 } }); }));
    fake.state.tasks = []; fake.state.memories = [];
    await act(async () => root.render(<I18nProvider><TeamPanel /></I18nProvider>));
    expect(host.querySelector('[role="status"][aria-label="正在加载团队…"] .ui-skeleton')).not.toBeNull();
    await act(async () => release()); await settle();
    expect(host.querySelector(".super-team-skeleton")).toBeNull();
    expect(inbox().querySelector(".ui-empty")?.textContent).toContain("没有需要你处理的事项");
    expect(host.querySelector('[data-testid="team-inbox-count"]')?.textContent).toBe("0");
    expect(section("super-team-roster").querySelector(".ui-empty")?.textContent).toContain("还没有 Bot");
  });

  it("switches secondary tabs by click and with the arrow keys", async () => {
    await render();
    const tablist = host.querySelector<HTMLElement>('[role="tablist"]')!;
    const tabs = [...tablist.querySelectorAll<HTMLButtonElement>('[role="tab"]')];
    expect(tabs.map((item) => item.getAttribute("aria-selected"))).toEqual(["true", "false", "false"]);
    expect(tabs.map((item) => item.tabIndex)).toEqual([0, -1, -1]);
    const panels = () => [...host.querySelectorAll<HTMLElement>('[role="tabpanel"]')];
    expect(panels().map((item) => item.hidden)).toEqual([false, true, true]);
    expect(panels()[0].getAttribute("aria-labelledby")).toBe(tabs[0].id); expect(tabs[0].getAttribute("aria-controls")).toBe(panels()[0].id);
    tabs[0].focus(); pressKey(tabs[0], "ArrowRight");
    expect(tabs[1].getAttribute("aria-selected")).toBe("true"); expect(document.activeElement).toBe(tabs[1]); expect(panels().map((item) => item.hidden)).toEqual([true, false, true]);
    pressKey(tabs[1], "ArrowRight"); expect(tabs[2].getAttribute("aria-selected")).toBe("true");
    pressKey(tabs[2], "ArrowRight"); expect(tabs[0].getAttribute("aria-selected")).toBe("true");
    pressKey(tabs[0], "ArrowLeft"); expect(tabs[2].getAttribute("aria-selected")).toBe("true");
    pressKey(tabs[2], "Home"); expect(tabs[0].getAttribute("aria-selected")).toBe("true");
    await click(tabs[2]); expect(panels().map((item) => item.hidden)).toEqual([true, true, false]);
  });

  it("keeps an open prompt form when switching tabs", async () => {
    await render();
    await click(tab("技能与例程")); await click(button(section("super-team-tab-prompts"), "新建"));
    fill("team-prompt-name", "keepme");
    await click(tab("任务")); await click(tab("技能与例程"));
    expect(host.querySelector<HTMLInputElement>("#team-prompt-name")?.value).toBe("keepme");
  });

  it("opens the bot menu from the keyboard, moves with arrows and closes with Esc", async () => {
    await render();
    const trigger = host.querySelector<HTMLButtonElement>('button[aria-label="Alice 的更多操作"]')!;
    expect(trigger.getAttribute("aria-haspopup")).toBe("menu"); expect(trigger.getAttribute("aria-expanded")).toBe("false"); expect(host.querySelector('[role="menu"]')).toBeNull();
    trigger.focus(); pressKey(trigger, "ArrowDown");
    expect(trigger.getAttribute("aria-expanded")).toBe("true");
    const items = [...host.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')];
    expect(items.map((item) => item.textContent)).toEqual(["编辑", "停用"]); expect(document.activeElement).toBe(items[0]);
    pressKey(items[0], "ArrowDown"); expect(document.activeElement).toBe(items[1]);
    pressKey(items[1], "ArrowDown"); expect(document.activeElement).toBe(items[0]);
    pressKey(items[0], "ArrowUp"); expect(document.activeElement).toBe(items[1]);
    pressKey(items[1], "Escape");
    expect(host.querySelector('[role="menu"]')).toBeNull(); expect(trigger.getAttribute("aria-expanded")).toBe("false"); expect(document.activeElement).toBe(trigger);
    expect(fake.SetSuperBotEnabled).not.toHaveBeenCalled();
  });

  it("closes the bot menu on an outside click and after choosing an item", async () => {
    await render();
    await click(host.querySelector<HTMLButtonElement>('button[aria-label="Alice 的更多操作"]')!);
    expect(host.querySelector('[role="menu"]')).not.toBeNull();
    act(() => { document.body.dispatchEvent(new MouseEvent("mousedown", { bubbles: true })); });
    expect(host.querySelector('[role="menu"]')).toBeNull();
    await menuAction("Bob", "编辑"); expect(host.querySelector('[role="menu"]')).toBeNull();
    expect(host.querySelector<HTMLInputElement>("#team-bot-handle")?.value).toBe("bob");
  });

  it("polls while visible and stops when hidden, then resumes at once", async () => {
    vi.useFakeTimers();
    const advance = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
    await act(async () => root.render(<I18nProvider><TeamPanel active /></I18nProvider>)); await advance(0);
    const first = fake.GetSuperTeam.mock.calls.length; expect(first).toBe(1);
    await advance(TEAM_LIMITS.pollMS); expect(fake.GetSuperTeam.mock.calls.length).toBe(2);
    await act(async () => root.render(<I18nProvider><TeamPanel active={false} /></I18nProvider>)); await advance(0);
    const hidden = fake.GetSuperTeam.mock.calls.length;
    await advance(TEAM_LIMITS.pollMS * 6); expect(fake.GetSuperTeam.mock.calls.length).toBe(hidden);
    await act(async () => root.render(<I18nProvider><TeamPanel active /></I18nProvider>)); await advance(0);
    expect(fake.GetSuperTeam.mock.calls.length).toBe(hidden + 1);
  });

  it("shows a retry notice when the snapshot cannot be read", async () => {
    fake.GetSuperTeam.mockRejectedValue(new Error("/private/x/secret.db locked"));
    await render(); expect(host.textContent).toContain("团队数据读取失败"); expect(host.textContent).not.toContain("secret.db");
  });
});
