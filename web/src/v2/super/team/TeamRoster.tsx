import { useState, type FormEvent, type JSX } from "react";
import { invoke } from "./teamClient";
import { validateBot, type BotFormError } from "./teamFormat";
import type { BotInput, BotRole, BotView } from "./teamTypes";
import { Avatar, StatusDot, type SectionProps } from "./TeamParts";

const BLANK: BotInput = { handle: "", display_name: "", responsibility: "", profile_id: "", role: "worker" };
type Editing = { creating: true } | { creating: false; bot: BotView } | null;

export function TeamRoster({ bridge, model, copy }: SectionProps): JSX.Element {
  const bots = model.data.snapshot?.bots ?? [];
  const [editing, setEditing] = useState<Editing>(null);
  const [input, setInput] = useState<BotInput>(BLANK);
  const [formError, setFormError] = useState<BotFormError | null>(null);
  const open = (next: Editing) => {
    setEditing(next); setFormError(null);
    setInput(next && !next.creating ? { handle: next.bot.handle, display_name: next.bot.display_name, responsibility: next.bot.responsibility, profile_id: next.bot.profile_id, role: next.bot.role } : BLANK);
  };
  const set = <K extends keyof BotInput>(key: K, value: BotInput[K]) => setInput((previous) => ({ ...previous, [key]: value }));
  async function submit(event: FormEvent) {
    event.preventDefault();
    if (!editing) return;
    const problem = validateBot(input, editing.creating);
    setFormError(problem);
    if (problem) return;
    const clean = { ...input, display_name: input.display_name.trim(), responsibility: input.responsibility.trim(), profile_id: input.profile_id.trim() };
    const bot = editing.creating ? null : editing.bot;
    const ok = await model.act(() => bot ? invoke(bridge, "UpdateSuperBot", bot.handle, bot.version, clean) : invoke(bridge, "CreateSuperBot", clean));
    if (ok) setEditing(null);
  }
  return <section className="ui-card super-card super-team-section" aria-labelledby="super-team-roster">
    <div className="super-team-heading"><h3 id="super-team-roster">{copy.roster.title} <small>{bots.length}</small></h3>
      <button className="ui-btn ui-btn-sm" type="button" disabled={model.busy || editing !== null} onClick={() => open({ creating: true })}>{copy.roster.create}</button></div>
    {bots.length === 0 ? <p className="super-empty">{copy.roster.empty}</p> : null}
    <ul className="super-team-roster">{bots.map((bot) => <li key={bot.handle} data-enabled={bot.enabled}>
      <Avatar handle={bot.handle} />
      <div className="super-team-bot">
        <strong>{bot.display_name}</strong> <small>@{bot.handle}</small>
        <div className="super-team-meta">
          <span className="ui-badge super-badge">{copy.roster[bot.role === "reviewer" ? "reviewer" : "worker"]}</span>
          {bot.enabled ? null : <span className="ui-badge super-badge">{copy.roster.disabled}</span>}
          <StatusDot activity={bot.activity} bot={bot} copy={copy} />
        </div>
        {bot.current ? <small className="super-team-current">{copy.roster.current}：{bot.current.title}</small> : null}
      </div>
      <div className="super-team-row-actions">
        <button className="ui-btn ui-btn-sm" type="button" disabled={model.busy || editing !== null} onClick={() => open({ creating: false, bot })}>{copy.roster.edit}</button>
        <button className="ui-btn ui-btn-sm" type="button" disabled={model.busy} onClick={() => void model.act(() => invoke(bridge, "SetSuperBotEnabled", bot.handle, bot.version, !bot.enabled))}>{bot.enabled ? copy.roster.disable : copy.roster.enable}</button>
      </div>
    </li>)}</ul>
    {editing ? <form className="super-team-form" onSubmit={(event) => void submit(event)} aria-label={editing.creating ? copy.roster.create : copy.roster.edit}>
      <div className="super-field"><label htmlFor="team-bot-handle">{copy.roster.handle}</label>
        <input className="ui-input" id="team-bot-handle" value={input.handle} readOnly={!editing.creating} maxLength={32} onChange={(event) => set("handle", event.target.value)} aria-describedby="team-bot-handle-hint" />
        <small id="team-bot-handle-hint">{copy.roster.handleHint}</small></div>
      <div className="super-field"><label htmlFor="team-bot-name">{copy.roster.displayName}</label>
        <input className="ui-input" id="team-bot-name" value={input.display_name} maxLength={64} onChange={(event) => set("display_name", event.target.value)} /></div>
      <div className="super-field"><label htmlFor="team-bot-role">{copy.roster.role}</label>
        <select className="ui-select" id="team-bot-role" value={input.role} onChange={(event) => set("role", event.target.value as BotRole)}>
          <option value="worker">{copy.roster.worker}</option><option value="reviewer">{copy.roster.reviewer}</option></select></div>
      <div className="super-field"><label htmlFor="team-bot-profile">{copy.roster.profile}</label>
        <input className="ui-input" id="team-bot-profile" value={input.profile_id} maxLength={128} onChange={(event) => set("profile_id", event.target.value)} /></div>
      <div className="super-field super-field-wide"><label htmlFor="team-bot-responsibility">{copy.roster.responsibility}</label>
        <textarea className="ui-textarea" id="team-bot-responsibility" rows={3} value={input.responsibility} onChange={(event) => set("responsibility", event.target.value)} /></div>
      {formError ? <p className="super-error" role="alert">{copy.roster.errors[formError]}</p> : null}
      <div className="super-team-row-actions">
        <button className="ui-btn ui-btn-primary super-primary" type="submit" disabled={model.busy}>{model.busy ? copy.roster.saving : copy.roster.save}</button>
        <button className="ui-btn ui-btn-sm" type="button" onClick={() => setEditing(null)}>{copy.roster.close}</button>
      </div>
    </form> : null}
  </section>;
}
