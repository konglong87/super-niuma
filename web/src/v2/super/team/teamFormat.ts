import { HANDLE_PATTERN, type BotInput, type PromptInput } from "./teamTypes";

const bytes = (value: string) => new TextEncoder().encode(value).length;

// Stable colour per handle: the same handle always maps to the same hue.
export function avatarHue(handle: string): number {
  let hash = 0;
  for (const char of handle) hash = (hash * 31 + (char.codePointAt(0) ?? 0)) >>> 0;
  return hash % 360;
}
export const avatarLetter = (handle: string): string => (handle.trim().charAt(0) || "?").toUpperCase();

export function formatTime(value: string | undefined, language: "zh" | "en"): string {
  const time = value ? Date.parse(value) : Number.NaN;
  return Number.isFinite(time) ? new Date(time).toLocaleString(language === "zh" ? "zh-CN" : "en-US") : "—";
}
export function formatBytes(value: number): string {
  if (!Number.isFinite(value) || value < 0) return "—";
  if (value < 1024) return `${value} B`;
  return value < 1048576 ? `${(value / 1024).toFixed(1)} KiB` : `${(value / 1048576).toFixed(1)} MiB`;
}

export const cronFieldCount = (value: string): number => value.trim().split(/\s+/).filter(Boolean).length;

export type BotFormError = "handle" | "name" | "responsibility" | "profile";
export function validateBot(input: BotInput, creating: boolean): BotFormError | null {
  if (creating && !HANDLE_PATTERN.test(input.handle)) return "handle";
  if (!input.display_name.trim()) return "name";
  const responsibility = input.responsibility.trim();
  if (!responsibility || bytes(responsibility) > 1000) return "responsibility";
  if (!input.profile_id.trim()) return "profile";
  return null;
}

export type PromptFormError = "name" | "body" | "bot" | "schedule";
export function validatePrompt(input: PromptInput, creating: boolean): PromptFormError | null {
  if (creating && !HANDLE_PATTERN.test(input.name)) return "name";
  const body = input.body.trim();
  if (!body || bytes(body) > 8192) return "body";
  if (input.kind === "routine") {
    if (!input.bot_handle) return "bot";
    if (cronFieldCount(input.schedule) !== 5) return "schedule";
  }
  return null;
}
