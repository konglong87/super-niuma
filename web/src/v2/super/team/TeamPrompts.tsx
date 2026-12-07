import { useState, type FormEvent, type JSX } from "react";
import { invoke } from "./teamClient";
import { formatTime, validatePrompt, type PromptFormError } from "./teamFormat";
import type { PromptInput, PromptKind, PromptView } from "./teamTypes";
import type { SectionProps } from "./TeamParts";

const BLANK: PromptInput = { name: "", bot_handle: "", kind: "skill", body: "", schedule: "" };
type Editing = { creating: true } | { creating: false; prompt: PromptView } | null;

export function TeamPrompts({ bridge, model, copy, language }: SectionProps): JSX.Element {
  const p = copy.prompts;
  const prompts = model.data.prompts;
  const bots = model.data.snapshot?.bots ?? [];
  const [editing, setEditing] = useState<Editing>(null);
  const [input, setInput] = useState<PromptInput>(BLANK);
  const [formError, setFormError] = useState<PromptFormError | null>(null);
  const open = (next: Editing) => {
    setEditing(next); setFormError(null);
    setInput(next && !next.creating ? { name: next.prompt.name, bot_handle: next.prompt.bot_handle ?? "", kind: next.prompt.kind, body: next.prompt.body, schedule: next.prompt.schedule ?? "" } : BLANK);
  };
  const set = <K extends keyof PromptInput>(key: K, value: PromptInput[K]) => setInput((previous) => ({ ...previous, [key]: value }));
  async function submit(event: FormEvent) {
    event.preventDefault();
    if (!editing) return;
    const problem = validatePrompt(input, editing.creating);
    setFormError(problem);
    if (problem) return;
    const clean: PromptInput = { ...input, body: input.body.trim(), schedule: input.kind === "routine" ? input.schedule.trim().split(/\s+/).join(" ") : "" };
    const target = editing.creating ? null : editing.prompt;
    const ok = await model.act(() => target ? invoke(bridge, "UpdateSuperPrompt", target.id, target.version, clean) : invoke(bridge, "CreateSuperPrompt", clean));
    if (ok) setEditing(null);
  }
  return <section className="ui-card super-card super-team-section" aria-labelledby="super-team-prompts">
    <div className="super-team-heading"><h3 id="super-team-prompts">{p.title} <small>{prompts.length}</small></h3>
      <button className="ui-btn ui-btn-sm" type="button" disabled={model.busy || editing !== null} onClick={() => open({ creating: true })}>{p.create}</button></div>
    {prompts.length === 0 ? <p className="super-empty">{p.empty}</p> : null}
    <ul className="super-team-list">{prompts.map((prompt) => <li className="super-team-item" key={prompt.id} data-enabled={prompt.enabled}>
      <div>
        <strong>{prompt.name}</strong> <span className="ui-badge super-badge">{p[prompt.kind === "routine" ? "routine" : "skill"]}</span>
        {prompt.enabled ? null : <span className="ui-badge super-badge">{p.disabled}</span>}
        <div className="super-team-meta">
          {prompt.bot_handle ? <small>@{prompt.bot_handle}</small> : null}
          {prompt.schedule ? <code>{prompt.schedule}</code> : null}
          {prompt.last_slot ? <small>{p.lastSlot}: {formatTime(prompt.last_slot, language)}</small> : null}
        </div>
      </div>
      <div className="super-team-row-actions">
        <button className="ui-btn ui-btn-sm" type="button" disabled={model.busy || editing !== null} onClick={() => open({ creating: false, prompt })}>{p.edit}</button>
        <button className="ui-btn ui-btn-sm" type="button" disabled={model.busy} onClick={() => void model.act(() => invoke(bridge, "SetSuperPromptEnabled", prompt.id, prompt.version, !prompt.enabled))}>{prompt.enabled ? p.disable : p.enable}</button>
      </div>
    </li>)}</ul>
    {editing ? <form className="super-team-form" onSubmit={(event) => void submit(event)} aria-label={editing.creating ? p.create : p.edit}>
      <div className="super-field"><label htmlFor="team-prompt-name">{p.name}</label>
        <input className="ui-input" id="team-prompt-name" value={input.name} readOnly={!editing.creating} maxLength={32} onChange={(event) => set("name", event.target.value)} /></div>
      <div className="super-field"><label htmlFor="team-prompt-kind">{p.kind}</label>
        <select className="ui-select" id="team-prompt-kind" value={input.kind} disabled={!editing.creating} onChange={(event) => set("kind", event.target.value as PromptKind)}>
          <option value="skill">{p.skill}</option><option value="routine">{p.routine}</option></select></div>
      <div className="super-field"><label htmlFor="team-prompt-bot">{p.bot}</label>
        <select className="ui-select" id="team-prompt-bot" value={input.bot_handle} onChange={(event) => set("bot_handle", event.target.value)}>
          <option value="">{p.noBot}</option>{bots.map((bot) => <option key={bot.handle} value={bot.handle}>{bot.display_name} (@{bot.handle})</option>)}</select></div>
      {input.kind === "routine" ? <div className="super-field"><label htmlFor="team-prompt-schedule">{p.schedule}</label>
        <input className="ui-input" id="team-prompt-schedule" value={input.schedule} onChange={(event) => set("schedule", event.target.value)} aria-describedby="team-prompt-schedule-hint" />
        <small id="team-prompt-schedule-hint">{p.scheduleHint}</small></div> : null}
      <div className="super-field super-field-wide"><label htmlFor="team-prompt-body">{p.body}</label>
        <textarea className="ui-textarea" id="team-prompt-body" rows={4} value={input.body} onChange={(event) => set("body", event.target.value)} /></div>
      {formError ? <p className="super-error" role="alert">{p.errors[formError]}</p> : null}
      <div className="super-team-row-actions">
        <button className="ui-btn ui-btn-primary super-primary" type="submit" disabled={model.busy}>{model.busy ? p.saving : p.save}</button>
        <button className="ui-btn ui-btn-sm" type="button" onClick={() => setEditing(null)}>{p.close}</button>
      </div>
    </form> : null}
  </section>;
}
