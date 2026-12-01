// DTOs of the Desktop team bridge. Every field is snake_case and every time is RFC3339.
// Text fields are already truncated by the bridge; the UI never sees large objects.

export type BotRole = "worker" | "reviewer";
export type BotActivity = "idle" | "working" | "waiting" | "blocked";
export type TaskState = "recorded" | "waiting" | "routed" | "running" | "needs_review" | "in_review" | "done" | "blocked" | "cancelled";
export type AssignmentBasis = "explicit" | "rule" | "llm" | "fallback";
export type PromptKind = "skill" | "routine";
export type MemoryLayer = "global" | "bot" | "chat" | "user";
export type MemoryState = "candidate" | "active" | "rejected" | "archived";
export type AuditKind = "task_event" | "assignment" | "handoff" | "memory";

export type BotCurrent = { task_id: string; title: string; state: TaskState };
export type BotView = {
  handle: string; display_name: string; responsibility: string; profile_id: string; role: BotRole;
  enabled: boolean; version: number; current: BotCurrent | null; activity: BotActivity;
};
export type BotInput = { handle: string; display_name: string; responsibility: string; profile_id: string; role: BotRole };

export type TeamSnapshot = {
  ready: boolean;
  bots: BotView[];
  counts: Record<string, number>;
  inbox: { memory_candidates: number; blocked: number; clarify: number };
};

export type TaskView = {
  id: string; title: string; state: TaskState; version: number; attempt: number;
  assignee?: string; created_at: string; updated_at: string;
};
export type AssignmentView = {
  attempt: number; assignee: string; candidates: string[]; excluded: string[];
  basis: AssignmentBasis; model?: string; reason?: string; decided_at: string;
};
export type TaskEventView = { seq: number; from?: TaskState; to: TaskState; attempt: number; actor: string; reason?: string; at: string };
export type ArtifactView = { id: string; path: string; version: number; bytes: number };
export type HandoffView = { id: string; parent_task: string; child_task: string; from: string; to: string; state: "accepted" | "rejected"; reason?: string; text?: string };
export type TaskDetail = {
  task: TaskView;
  text: string;
  assignments: AssignmentView[];
  events: TaskEventView[];
  artifacts: ArtifactView[];
  handoffs_out: HandoffView[];
  handoff_in: HandoffView[];
  clarify: { candidates?: string[]; reason?: string } | null;
};
export type SubmitResult = { task: TaskView; clarify: boolean; used_llm: boolean };

export type PromptView = {
  id: string; name: string; bot_handle?: string; kind: PromptKind; body: string;
  schedule?: string; enabled: boolean; version: number; last_slot?: string;
};
export type PromptInput = { name: string; bot_handle: string; kind: PromptKind; body: string; schedule: string };

export type MemoryView = {
  id: string; layer: MemoryLayer; key: string; text: string; state: MemoryState;
  source?: string; version: number; created_at: string; updated_at: string;
};

export type AuditItem = { at: string; kind: AuditKind; task_id?: string; actor?: string; summary: string; detail?: string };
export type AuditPage = { items: AuditItem[]; next: string };

export const TASK_STATES: readonly TaskState[] = ["recorded", "waiting", "routed", "running", "needs_review", "in_review", "done", "blocked", "cancelled"];
export const AUDIT_KINDS: readonly AuditKind[] = ["task_event", "assignment", "handoff", "memory"];
export const TEAM_LIMITS = { pollMS: 5000, tasks: 100, auditPage: 50, waitingDetails: 10 } as const;
export const HANDLE_PATTERN = /^[a-z][a-z0-9-]{1,31}$/;
