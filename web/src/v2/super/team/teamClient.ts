import type {
  AuditPage, BotInput, BotView, MemoryState, MemoryView, PromptInput, PromptView, SubmitResult, TaskDetail, TaskView, TeamSnapshot,
} from "./teamTypes";

// Methods bound on the Desktop app by the team bridge. Any of them may be missing
// on an older build, so every member is optional and checked before a call.
export type TeamBridge = Partial<{
  GetSuperTeam(): Promise<TeamSnapshot>;
  CreateSuperBot(input: BotInput): Promise<BotView>;
  UpdateSuperBot(handle: string, version: number, input: BotInput): Promise<BotView>;
  SetSuperBotEnabled(handle: string, version: number, enabled: boolean): Promise<BotView>;
  ListSuperTasks(states: string[], limit: number): Promise<TaskView[]>;
  GetSuperTask(id: string): Promise<TaskDetail>;
  SubmitSuperTask(key: string, text: string, handle: string, skill: string): Promise<SubmitResult>;
  CancelSuperTask(id: string, version: number): Promise<TaskView>;
  UnblockSuperTask(id: string, version: number): Promise<TaskView>;
  ListSuperPrompts(): Promise<PromptView[]>;
  CreateSuperPrompt(input: PromptInput): Promise<PromptView>;
  UpdateSuperPrompt(id: string, version: number, input: PromptInput): Promise<PromptView>;
  SetSuperPromptEnabled(id: string, version: number, enabled: boolean): Promise<PromptView>;
  ListSuperMemories(state: MemoryState | ""): Promise<MemoryView[]>;
  AddSuperMemory(input: { layer: string; key: string; text: string }): Promise<MemoryView>;
  ApproveSuperMemory(id: string, version: number): Promise<MemoryView>;
  RejectSuperMemory(id: string, version: number): Promise<MemoryView>;
  ArchiveSuperMemory(id: string, version: number): Promise<MemoryView>;
  GetSuperAudit(before: string, limit: number): Promise<AuditPage>;
}>;

type AppHolder = { go?: { main?: { app?: TeamBridge; App?: TeamBridge } } };

// The team page needs at least the snapshot; a bridge without it is "unavailable".
export function getTeamBridge(): TeamBridge | null {
  if (typeof window === "undefined") return null;
  const main = (window as unknown as AppHolder).go?.main;
  const app = main?.app ?? main?.App;
  return typeof app?.GetSuperTeam === "function" ? app : null;
}

export type TeamError = "unknown" | "conflict" | "capacity" | "invalid" | "unavailable";

// Fixed-message map. Raw backend errors may carry paths or secrets, so only exact
// matches are classified and every other message becomes "unavailable".
// Existing platform messages come first; the team-specific Go messages are added below.
export const TEAM_ERROR_MESSAGES: Readonly<Record<string, TeamError>> = {
  "invalid Super control request": "invalid",
  "Super state revision conflict": "conflict",
  "Super capacity exhausted": "capacity",
  "Super authority denied": "unavailable",
  "Super workspace occupied": "unavailable",
  // Team-specific entries (unknown / conflict / capacity / invalid / unavailable) go here.
};

export function teamError(error: unknown): TeamError {
  const message = typeof error === "string" ? error : error instanceof Error ? error.message : "";
  return Object.hasOwn(TEAM_ERROR_MESSAGES, message) ? TEAM_ERROR_MESSAGES[message] : "unavailable";
}

export function missing(): Promise<never> {
  return Promise.reject(new Error("team method missing"));
}

type Method<K extends keyof TeamBridge> = NonNullable<TeamBridge[K]>;
// Calls a bridge method, or fails as "unavailable" when this build lacks it.
export function invoke<K extends keyof TeamBridge>(bridge: TeamBridge, name: K, ...args: Parameters<Method<K>>): ReturnType<Method<K>> {
  const method = bridge[name] as ((...values: unknown[]) => ReturnType<Method<K>>) | undefined;
  return typeof method === "function" ? method.apply(bridge, args) : (missing() as ReturnType<Method<K>>);
}
