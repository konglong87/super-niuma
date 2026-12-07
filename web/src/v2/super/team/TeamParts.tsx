import { useState, type CSSProperties, type JSX } from "react";
import type { TeamBridge } from "./teamClient";
import type { TeamCopy } from "./teamCopy";
import { avatarHue, avatarLetter } from "./teamFormat";
import type { BotActivity, BotView, TaskState } from "./teamTypes";
import type { useSuperTeam } from "./useSuperTeam";

export type TeamModel = ReturnType<typeof useSuperTeam>;
export type SectionProps = { bridge: TeamBridge; model: TeamModel; copy: TeamCopy; language: "zh" | "en" };

export function Avatar({ handle }: { handle: string }): JSX.Element {
  return <span className="super-team-avatar" aria-hidden="true" style={{ "--hue": avatarHue(handle) } as CSSProperties}>{avatarLetter(handle)}</span>;
}

// Colour and text always appear together, so the state never relies on colour alone.
export function StatusDot({ activity, bot, copy }: { activity: BotActivity; bot?: BotView; copy: TeamCopy }): JSX.Element {
  const known = activity in copy.activity ? activity : "idle";
  return <span className={`ui-status ui-status-${known} super-team-status-${known}`} title={bot?.current?.title}>
    <span className="ui-status-dot super-team-dot" aria-hidden="true" />{copy.activity[known]}
  </span>;
}

type ConfirmProps = { label: string; confirmLabel: string; backLabel: string; disabled?: boolean; danger?: boolean; onConfirm: () => void };
// Two-step button: the first click only asks, the second click acts.
export function ConfirmButton({ label, confirmLabel, backLabel, disabled, danger, onConfirm }: ConfirmProps): JSX.Element {
  const [asking, setAsking] = useState(false);
  if (!asking) return <button type="button" className={danger ? "ui-btn ui-btn-sm ui-btn-danger" : "ui-btn ui-btn-sm"} disabled={disabled} onClick={() => setAsking(true)}>{label}</button>;
  return <fieldset className="super-team-confirm" aria-label={confirmLabel}>
    <button type="button" className="ui-btn ui-btn-sm ui-btn-danger" disabled={disabled} onClick={() => { setAsking(false); onConfirm(); }}>{confirmLabel}</button>
    <button className="ui-btn ui-btn-sm" type="button" onClick={() => setAsking(false)}>{backLabel}</button>
  </fieldset>;
}

// Pending items for the overview and the inbox badge: the snapshot's own counts win, loaded lists are the fallback.
export function pendingTotal(model: TeamModel): number {
  const inbox = model.data.snapshot?.inbox;
  return inbox ? inbox.memory_candidates + inbox.blocked + inbox.clarify : model.data.memories.length + model.data.pendingTasks.length;
}

const STATE_TONE: Partial<Record<TaskState, string>> = {
  running: "ui-badge-success", in_review: "ui-badge-success", routed: "ui-badge-accent", needs_review: "ui-badge-warning", waiting: "ui-badge-warning", blocked: "ui-badge-danger",
};
// Task state as a badge; the colour only repeats what the text already says.
export function StateBadge({ state, copy }: { state: TaskState; copy: TeamCopy }): JSX.Element {
  return <span className={`ui-badge ${STATE_TONE[state] ?? ""}`}>{copy.states[state] ?? state}</span>;
}

export function EmptyState({ icon, text }: { icon: JSX.Element; text: string }): JSX.Element {
  return <div className="ui-empty super-team-empty"><span className="ui-empty-icon" aria-hidden="true">{icon}</span><p className="ui-empty-text">{text}</p></div>;
}

export function ErrorLine({ model, copy }: Pick<SectionProps, "model" | "copy">): JSX.Element | null {
  const error = model.error;
  if (!error) return null;
  // A conflict is an expected race, so it is a status, not an alert.
  return error === "conflict" || error === "unknown"
    ? <p className="super-team-notice" role="status">{copy.errors[error]}</p>
    : <p className="super-error" role="alert">{copy.errors[error]}</p>;
}
