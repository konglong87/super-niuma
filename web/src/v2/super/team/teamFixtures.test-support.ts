// UI-only fake bridge. No Desktop app, model or database is involved.
import { vi } from "vitest";
import type { AuditItem, BotInput, BotView, PromptInput, MemoryView, PromptView, TaskDetail, TaskView, TeamSnapshot } from "./teamTypes";

export const alice: BotView = {
  handle: "alice", display_name: "Alice", responsibility: "写代码", profile_id: "coder", role: "worker", enabled: true, version: 2,
  current: { task_id: "t-run", title: "修复登录", state: "running" }, activity: "working",
};
export const bob: BotView = {
  handle: "bob", display_name: "Bob", responsibility: "审查", profile_id: "review", role: "reviewer", enabled: true, version: 1, current: null, activity: "idle",
};
const task = (id: string, title: string, state: TaskView["state"], version = 1): TaskView => ({
  id, title, state, version, attempt: 1, assignee: state === "waiting" ? undefined : "alice", created_at: "2026-12-01T01:00:00Z", updated_at: "2026-12-01T02:00:00Z",
});
export const taskRunning = task("t-run", "修复登录", "running");
export const taskBlocked = task("t-blk", "迁移数据库", "blocked", 4);
export const taskWaiting = task("t-wait", "整理资料", "waiting", 2);
export const memory: MemoryView = {
  id: "mem-1", layer: "bot", key: "alice", text: "偏好使用 Go 标准库", state: "candidate", source: "bot", version: 3,
  created_at: "2026-12-01T01:00:00Z", updated_at: "2026-12-01T01:00:00Z",
};
export const routine: PromptView = { id: "p-r", name: "daily", bot_handle: "alice", kind: "routine", body: "每日巡检", schedule: "0 9 * * *", enabled: true, version: 1 };
export const skill: PromptView = { id: "p-s", name: "summary", kind: "skill", body: "先总结", enabled: false, version: 2 };
export const detailRunning: TaskDetail = {
  task: taskRunning, text: "请修复登录问题",
  assignments: [{ attempt: 1, assignee: "alice", candidates: ["alice"], excluded: [], basis: "rule", reason: "关键词命中", decided_at: "2026-12-01T01:00:00Z" }],
  events: [{ seq: 1, to: "recorded", attempt: 0, actor: "system", at: "2026-12-01T01:00:00Z" }, { seq: 2, from: "recorded", to: "routed", attempt: 1, actor: "router", reason: "事件原因甲", at: "2026-12-01T01:01:00Z" }],
  artifacts: [{ id: "art-1", path: "out/report.md", version: 2, bytes: 2048 }],
  handoffs_out: [{ id: "h1", parent_task: "t-run", child_task: "t-child", from: "alice", to: "bob", state: "accepted" }], handoff_in: [], clarify: null,
};
export const detailWaiting: TaskDetail = { ...detailRunning, task: taskWaiting, text: "请整理这批资料", assignments: [], events: [], artifacts: [], handoffs_out: [], clarify: {} };
export const auditPage1: AuditItem[] = [
  { at: "2026-12-01T03:00:00Z", kind: "task_event", task_id: "t-run", actor: "alice", summary: "任务开始执行" },
  { at: "2026-12-01T02:00:00Z", kind: "memory", actor: "alice", summary: "提议记忆" },
];
export const auditPage2: AuditItem[] = [{ at: "2026-12-01T01:00:00Z", kind: "handoff", task_id: "t-run", summary: "交接给 bob" }];

export type Fake = ReturnType<typeof fakeTeam>;
export function fakeTeam() {
  const state = { bots: [alice, bob], tasks: [taskRunning, taskBlocked, taskWaiting], memories: [memory], prompts: [routine, skill] };
  const snapshot = (): TeamSnapshot => ({ ready: true, bots: state.bots, counts: { running: 1, blocked: 1, waiting: 1 },
    inbox: { memory_candidates: state.memories.length, blocked: state.tasks.filter((item) => item.state === "blocked").length, clarify: state.tasks.filter((item) => item.state === "waiting").length } });
  return {
    state,
    GetSuperTeam: vi.fn(async () => snapshot()),
    CreateSuperBot: vi.fn(async (input: BotInput) => ({ ...alice, ...input, version: 1 })),
    UpdateSuperBot: vi.fn(async (_handle: string, _version: number, input: BotInput) => ({ ...alice, ...input })),
    SetSuperBotEnabled: vi.fn(async (_handle: string, _version: number, enabled: boolean) => ({ ...alice, enabled })),
    ListSuperTasks: vi.fn(async (states: string[]) => state.tasks.filter((item) => states.length === 0 || states.includes(item.state))),
    GetSuperTask: vi.fn(async (id: string) => (id === "t-wait" ? detailWaiting : detailRunning)),
    SubmitSuperTask: vi.fn(async () => ({ task: task("t-new", "整理资料", "routed"), clarify: false, used_llm: false })),
    CancelSuperTask: vi.fn(async (id: string) => ({ ...task(id, "x", "cancelled"), version: 9 })),
    UnblockSuperTask: vi.fn(async (id: string) => task(id, "x", "routed")),
    ListSuperPrompts: vi.fn(async () => state.prompts),
    CreateSuperPrompt: vi.fn(async (input: PromptInput) => ({ ...routine, ...input, id: "p-new" })),
    UpdateSuperPrompt: vi.fn(async (_id: string, _version: number, input: PromptInput) => ({ ...routine, ...input })),
    SetSuperPromptEnabled: vi.fn(async (_id: string, _version: number, enabled: boolean) => ({ ...routine, enabled })),
    ListSuperMemories: vi.fn(async () => state.memories),
    AddSuperMemory: vi.fn(async () => memory),
    ApproveSuperMemory: vi.fn(async () => ({ ...memory, state: "active" as const })),
    RejectSuperMemory: vi.fn(async () => ({ ...memory, state: "rejected" as const })),
    ArchiveSuperMemory: vi.fn(async () => ({ ...memory, state: "archived" as const })),
    GetSuperAudit: vi.fn(async (before: string) => (before ? { items: auditPage2, next: "" } : { items: auditPage1, next: "cursor-1" })),
  };
}
