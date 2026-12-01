// UI-only fake bridge. No Desktop app, model or database is involved.
import { vi } from "vitest";
import type { AuditItem, BotInput, BotView, MemoryView, PromptInput, PromptView, TaskDetail, TaskView, TeamSnapshot } from "./teamTypes";

const T0 = "2026-12-01T01:00:00.000Z";
const T1 = "2026-12-01T02:00:00.000Z";
export const alice: BotView = {
  handle: "alice", display_name: "Alice", responsibility: "写代码", profile_id: "coder", role: "worker", enabled: true, version: 2, created_at: T0, updated_at: T1,
  current: { task_id: "t-run", title: "修复登录", state: "running" }, activity: "working",
};
export const bob: BotView = {
  handle: "bob", display_name: "Bob", responsibility: "审查", profile_id: "review", role: "reviewer", enabled: true, version: 1, created_at: T0, updated_at: T0,
  current: null, activity: "idle",
};
// Like the bridge, an unset assignee is "" and never missing.
const task = (id: string, title: string, state: TaskView["state"], version = 1): TaskView => ({
  id, title, state, version, attempt: 1, failures: 0, review_cycles: 0, assignee: state === "waiting" ? "" : "alice", created_at: T0, updated_at: T1,
});
export const taskRunning = task("t-run", "修复登录", "running");
export const taskBlocked = task("t-blk", "迁移数据库", "blocked", 4);
export const taskWaiting = task("t-wait", "整理资料", "waiting", 2);
export const memory: MemoryView = {
  id: "mem-1", layer: "bot", key: "alice", text: "偏好使用 Go 标准库", state: "candidate", source: "bot", version: 3, created_at: T0, updated_at: T0,
};
export const routine: PromptView = {
  id: "p-r", name: "daily", bot_handle: "alice", kind: "routine", body: "每日巡检", schedule: "0 9 * * *", enabled: true, version: 1, last_slot: "", created_at: T0, updated_at: T0,
};
export const skill: PromptView = {
  id: "p-s", name: "summary", kind: "skill", bot_handle: "", body: "先总结", schedule: "", enabled: false, version: 2, last_slot: "", created_at: T0, updated_at: T0,
};
export const detailRunning: TaskDetail = {
  task: taskRunning, text: "请修复登录问题", text_truncated: false,
  assignments: [{ task_id: "t-run", attempt: 1, assignee: "alice", candidates: ["alice"], excluded: [], basis: "rule", model: "", reason: "关键词命中", decided_at: T0 }],
  events: [
    { task_id: "t-run", seq: 1, from: "", to: "recorded", attempt: 0, actor: "local", reason: "", at: T0 },
    { task_id: "t-run", seq: 2, from: "recorded", to: "routed", attempt: 1, actor: "local", reason: "事件原因甲", at: "2026-12-01T01:01:00.000Z" },
  ],
  artifacts: [{ id: "art-1", version: 2, ref: "art-1@2", path: "out/report.md", sha256: "0".repeat(64), attempt: 1, producer: "alice", bytes: 2048, created_at: T1 }],
  handoffs_out: [{ id: "h1", parent_task: "t-run", child_task: "t-child", seq: 1, from: "alice", to: "bob", text: "", refs: [], state: "accepted", reason: "", depth: 1, created_at: T1 }],
  handoff_in: null, clarify: false,
};
export const detailWaiting: TaskDetail = { ...detailRunning, task: taskWaiting, text: "请整理这批资料", assignments: [], events: [], artifacts: [], handoffs_out: [], clarify: true };
export const detailWaitingCut: TaskDetail = { ...detailWaiting, text: "请整理这批资料（前半部分", text_truncated: true };
export const auditPage1: AuditItem[] = [
  { at: "2026-12-01T03:00:00.000Z", kind: "task_event", task_id: "t-run", actor: "alice", summary: "任务开始执行", detail: "" },
  { at: "2026-12-01T02:00:00.000Z", kind: "memory", task_id: "", actor: "alice", summary: "提议记忆", detail: "" },
];
export const auditPage2: AuditItem[] = [{ at: "2026-12-01T01:00:00.000Z", kind: "handoff", task_id: "t-run", actor: "", summary: "交接给 bob", detail: "" }];

export type Fake = ReturnType<typeof fakeTeam>;
export function fakeTeam() {
  const state = { bots: [alice, bob], tasks: [taskRunning, taskBlocked, taskWaiting], memories: [memory], prompts: [routine, skill], cutWaiting: false };
  const snapshot = (): TeamSnapshot => ({ ready: true, bots: state.bots, counts: { running: 1, blocked: 1, waiting: 1 },
    inbox: { memory_candidates: state.memories.length, blocked: state.tasks.filter((item) => item.state === "blocked").length, clarify: state.tasks.filter((item) => item.state === "waiting").length } });
  return {
    state,
    GetSuperTeam: vi.fn(async () => snapshot()),
    CreateSuperBot: vi.fn(async (input: BotInput) => ({ ...alice, ...input, version: 1 })),
    UpdateSuperBot: vi.fn(async (_handle: string, _version: number, input: BotInput) => ({ ...alice, ...input })),
    SetSuperBotEnabled: vi.fn(async (_handle: string, _version: number, enabled: boolean) => ({ ...alice, enabled })),
    ListSuperTasks: vi.fn(async (states: string[]) => state.tasks.filter((item) => states.length === 0 || states.includes(item.state))),
    GetSuperTask: vi.fn(async (id: string) => (id === "t-wait" ? (state.cutWaiting ? detailWaitingCut : detailWaiting) : detailRunning)),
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
