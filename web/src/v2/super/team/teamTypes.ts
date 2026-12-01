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
  enabled: boolean; version: number; created_at: string; updated_at: string; current: BotCurrent | null; activity: BotActivity;
};
export type BotInput = { handle: string; display_name: string; responsibility: string; profile_id: string; role: BotRole };

export type TeamInbox = { memory_candidates: number; blocked: number; clarify: number };
export type TeamSnapshot = {
  ready: boolean;
  bots: BotView[];
  counts: Record<string, number>;
  inbox: TeamInbox;
};

// Strings the bridge leaves empty (assignee, model, reason, from ...) arrive as "", never as null or missing.
export type TaskView = {
  id: string; title: string; state: TaskState; version: number; attempt: number; failures: number; review_cycles: number;
  assignee: string; created_at: string; updated_at: string;
};
export type AssignmentView = {
  task_id: string; attempt: number; assignee: string; candidates: string[]; excluded: string[];
  basis: AssignmentBasis; model: string; reason: string; decided_at: string;
};
export type TaskEventView = { task_id: string; seq: number; from: TaskState | ""; to: TaskState; attempt: number; actor: string; reason: string; at: string };
export type ArtifactView = {
  id: string; version: number; ref: string; path: string; sha256: string; attempt: number; producer: string; bytes: number; created_at: string;
};
export type HandoffView = {
  id: string; parent_task: string; child_task: string; seq: number; from: string; to: string; text: string; refs: string[];
  state: "accepted" | "rejected"; reason: string; depth: number; created_at: string;
};
// text is cut to 2 KiB; when text_truncated is true it must not be submitted again as the whole request.
export type TaskDetail = {
  task: TaskView;
  text: string;
  text_truncated: boolean;
  assignments: AssignmentView[];
  events: TaskEventView[];
  artifacts: ArtifactView[];
  handoffs_out: HandoffView[];
  handoff_in: HandoffView | null;
  clarify: boolean;
};
export type TaskSubmission = { task: TaskView; clarify: boolean; used_llm: boolean };

export type PromptView = {
  id: string; name: string; kind: PromptKind; bot_handle: string; body: string; schedule: string; enabled: boolean; version: number;
  last_slot: string; created_at: string; updated_at: string;
};
export type PromptInput = { name: string; kind: PromptKind; bot_handle: string; body: string; schedule: string };

export type MemoryView = {
  id: string; layer: MemoryLayer; key: string; text: string; state: MemoryState;
  source: string; version: number; created_at: string; updated_at: string;
};
export type MemoryInput = { layer: MemoryLayer; key: string; text: string; active: boolean };

export type AuditItem = { at: string; kind: AuditKind; task_id: string; actor: string; summary: string; detail: string };
export type AuditPage = { items: AuditItem[]; next: string };

export const TASK_STATES: readonly TaskState[] = ["recorded", "waiting", "routed", "running", "needs_review", "in_review", "done", "blocked", "cancelled"];
export const AUDIT_KINDS: readonly AuditKind[] = ["task_event", "assignment", "handoff", "memory"];
export const TEAM_LIMITS = { pollMS: 5000, tasks: 100, auditPage: 50, waitingDetails: 10 } as const;
export const HANDLE_PATTERN = /^[a-z][a-z0-9-]{1,31}$/;
