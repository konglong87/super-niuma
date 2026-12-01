import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";
import { alice, auditPage1, bob, detailRunning, detailWaiting, memory, routine, skill, taskRunning } from "./teamFixtures.test-support";
import {
  AUDIT_KINDS, TASK_STATES, type ArtifactView, type AssignmentView, type AuditItem, type AuditPage, type BotCurrent, type BotInput, type BotView,
  type HandoffView, type MemoryInput, type MemoryView, type PromptInput, type PromptView, type TaskDetail, type TaskEventView, type TaskSubmission,
  type TaskView, type TeamInbox, type TeamSnapshot,
} from "./teamTypes";

// desktop-v2/super_team_fixture_test.go writes this file from the real platform and
// fails when it is stale, so it holds exactly the JSON names the Go views have.
const sample = JSON.parse(readFileSync(resolve(process.cwd(), "src/v2/super/team/__fixtures__/team-dto.json"), "utf8"));

// `satisfies Record<keyof T, true>` makes each list match the TS type in both
// directions: a field missing from the type or from the list fails the typecheck.
const keysOf = (table: Record<string, true>) => Object.keys(table).sort();
const KEYS = {
  snapshot: { ready: true, bots: true, counts: true, inbox: true } satisfies Record<keyof TeamSnapshot, true>,
  inbox: { memory_candidates: true, blocked: true, clarify: true } satisfies Record<keyof TeamInbox, true>,
  bot: { handle: true, display_name: true, responsibility: true, profile_id: true, role: true, enabled: true, version: true, created_at: true, updated_at: true, current: true, activity: true } satisfies Record<keyof BotView, true>,
  current: { task_id: true, title: true, state: true } satisfies Record<keyof BotCurrent, true>,
  botInput: { handle: true, display_name: true, responsibility: true, profile_id: true, role: true } satisfies Record<keyof BotInput, true>,
  task: { id: true, title: true, state: true, version: true, attempt: true, failures: true, review_cycles: true, assignee: true, created_at: true, updated_at: true } satisfies Record<keyof TaskView, true>,
  detail: { task: true, text: true, text_truncated: true, assignments: true, events: true, artifacts: true, handoffs_out: true, handoff_in: true, clarify: true } satisfies Record<keyof TaskDetail, true>,
  assignment: { task_id: true, attempt: true, assignee: true, candidates: true, excluded: true, basis: true, model: true, reason: true, decided_at: true } satisfies Record<keyof AssignmentView, true>,
  event: { task_id: true, seq: true, from: true, to: true, attempt: true, actor: true, reason: true, at: true } satisfies Record<keyof TaskEventView, true>,
  artifact: { id: true, version: true, ref: true, path: true, sha256: true, attempt: true, producer: true, bytes: true, created_at: true } satisfies Record<keyof ArtifactView, true>,
  handoff: { id: true, parent_task: true, child_task: true, seq: true, from: true, to: true, text: true, refs: true, state: true, reason: true, depth: true, created_at: true } satisfies Record<keyof HandoffView, true>,
  submission: { task: true, clarify: true, used_llm: true } satisfies Record<keyof TaskSubmission, true>,
  prompt: { id: true, name: true, kind: true, bot_handle: true, body: true, schedule: true, enabled: true, version: true, last_slot: true, created_at: true, updated_at: true } satisfies Record<keyof PromptView, true>,
  promptInput: { name: true, kind: true, bot_handle: true, body: true, schedule: true } satisfies Record<keyof PromptInput, true>,
  memory: { id: true, layer: true, key: true, text: true, state: true, source: true, version: true, created_at: true, updated_at: true } satisfies Record<keyof MemoryView, true>,
  memoryInput: { layer: true, key: true, text: true, active: true } satisfies Record<keyof MemoryInput, true>,
  audit: { at: true, kind: true, task_id: true, actor: true, summary: true, detail: true } satisfies Record<keyof AuditItem, true>,
  auditPage: { items: true, next: true } satisfies Record<keyof AuditPage, true>,
};

const shape = (value: unknown) => Object.keys(value as object).sort();
const all = <T>(items: T[]): T[] => { expect(items.length).toBeGreaterThan(0); return items; };

describe("team DTOs match the Go bridge", () => {
  it("snapshot, bots and inbox", () => {
    expect(shape(sample.snapshot)).toEqual(keysOf(KEYS.snapshot));
    expect(shape(sample.snapshot.inbox)).toEqual(keysOf(KEYS.inbox));
    for (const item of all<BotView>(sample.snapshot.bots)) expect(shape(item)).toEqual(keysOf(KEYS.bot));
    const current = all<BotView>(sample.snapshot.bots).filter((item) => item.current);
    expect(current.length).toBeGreaterThan(0);
    for (const item of current) expect(shape(item.current)).toEqual(keysOf(KEYS.current));
    expect(all<BotView>(sample.snapshot.bots).some((item) => item.current === null)).toBe(true);
    expect(Object.keys(sample.snapshot.counts).sort()).toEqual([...TASK_STATES].sort());
  });

  it("tasks and task details", () => {
    for (const item of all<TaskView>(sample.tasks)) expect(shape(item)).toEqual(keysOf(KEYS.task));
    for (const key of ["detail", "detail_child", "detail_cut", "detail_clarify"]) {
      const detail: TaskDetail = sample[key];
      expect(shape(detail)).toEqual(keysOf(KEYS.detail)); expect(shape(detail.task)).toEqual(keysOf(KEYS.task));
      for (const item of detail.assignments) expect(shape(item)).toEqual(keysOf(KEYS.assignment));
      for (const item of detail.events) expect(shape(item)).toEqual(keysOf(KEYS.event));
      for (const item of detail.artifacts) expect(shape(item)).toEqual(keysOf(KEYS.artifact));
      for (const item of detail.handoffs_out) expect(shape(item)).toEqual(keysOf(KEYS.handoff));
      expect(Array.isArray(detail.assignments) && Array.isArray(detail.events) && Array.isArray(detail.artifacts) && Array.isArray(detail.handoffs_out)).toBe(true);
    }
    expect(all<AssignmentView>(sample.detail.assignments).length + all<ArtifactView>(sample.detail.artifacts).length + all<TaskEventView>(sample.detail.events).length + all<HandoffView>(sample.detail.handoffs_out).length).toBeGreaterThan(3);
    expect(sample.detail.handoff_in).toBeNull(); expect(shape(sample.detail_child.handoff_in)).toEqual(keysOf(KEYS.handoff));
    expect(sample.detail.text_truncated).toBe(false); expect(sample.detail_cut.text_truncated).toBe(true);
    expect(sample.detail.clarify).toBe(false); expect(sample.detail_clarify.clarify).toBe(true);
    expect(shape(sample.submission)).toEqual(keysOf(KEYS.submission));
    expect(shape(sample.submission.task)).toEqual(keysOf(KEYS.task));
  });

  it("prompts, memories, audit and inputs", () => {
    for (const item of all<PromptView>(sample.prompts)) expect(shape(item)).toEqual(keysOf(KEYS.prompt));
    for (const item of all<MemoryView>(sample.memories)) expect(shape(item)).toEqual(keysOf(KEYS.memory));
    expect(shape(sample.audit)).toEqual(keysOf(KEYS.auditPage));
    for (const item of all<AuditItem>(sample.audit.items)) expect(shape(item)).toEqual(keysOf(KEYS.audit));
    expect(shape(sample.inputs.bot)).toEqual(keysOf(KEYS.botInput));
    expect(shape(sample.inputs.prompt)).toEqual(keysOf(KEYS.promptInput));
    expect(shape(sample.inputs.memory)).toEqual(keysOf(KEYS.memoryInput));
  });

  it("uses the enum values the client knows", () => {
    const tasks: TaskView[] = [...sample.tasks, sample.detail.task, sample.submission.task];
    for (const item of tasks) expect(TASK_STATES).toContain(item.state);
    for (const item of sample.audit.items as AuditItem[]) expect(AUDIT_KINDS).toContain(item.kind);
    for (const item of sample.detail.assignments as AssignmentView[]) expect(["explicit", "rule", "llm", "fallback"]).toContain(item.basis);
    for (const item of sample.snapshot.bots as BotView[]) { expect(["worker", "reviewer"]).toContain(item.role); expect(["idle", "working", "waiting", "blocked"]).toContain(item.activity); }
    for (const item of sample.prompts as PromptView[]) expect(["skill", "routine"]).toContain(item.kind);
    for (const item of sample.memories as MemoryView[]) { expect(["global", "bot", "chat", "user"]).toContain(item.layer); expect(["candidate", "active", "rejected", "archived"]).toContain(item.state); }
    for (const item of sample.detail.handoffs_out as HandoffView[]) expect(["accepted", "rejected"]).toContain(item.state);
  });

  it("keeps the UI fixtures in the same shape as the bridge", () => {
    for (const item of [alice, bob]) expect(shape(item)).toEqual(keysOf(KEYS.bot));
    expect(shape(taskRunning)).toEqual(keysOf(KEYS.task));
    for (const item of [detailRunning, detailWaiting]) {
      expect(shape(item)).toEqual(keysOf(KEYS.detail));
      for (const row of item.assignments) expect(shape(row)).toEqual(keysOf(KEYS.assignment));
      for (const row of item.events) expect(shape(row)).toEqual(keysOf(KEYS.event));
      for (const row of item.artifacts) expect(shape(row)).toEqual(keysOf(KEYS.artifact));
      for (const row of item.handoffs_out) expect(shape(row)).toEqual(keysOf(KEYS.handoff));
    }
    for (const item of [routine, skill]) expect(shape(item)).toEqual(keysOf(KEYS.prompt));
    expect(shape(memory)).toEqual(keysOf(KEYS.memory));
    for (const item of auditPage1) expect(shape(item)).toEqual(keysOf(KEYS.audit));
  });
});
