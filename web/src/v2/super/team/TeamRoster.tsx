import { Users } from "lucide-react";
import { useState, type FormEvent, type JSX } from "react";
import { invoke } from "./teamClient";
import { validateBot, type BotFormError } from "./teamFormat";
import type { BotActivity, BotInput, BotRole, BotView } from "./teamTypes";
import { BotMenu } from "./TeamBotMenu";
import { Avatar, EmptyState, StatusDot, type SectionProps } from "./TeamParts";

const BLANK: BotInput = { handle: "", display_name: "", responsibility: "", profile_id: "", role: "worker" };
type Editing = { creating: true } | { creating: false; bot: BotView } | null;

export function TeamRoster({ bridge, model, copy, filter = "all" }: SectionProps & { filter?: BotActivity | "all" }): JSX.Element {
  const allBots = model.data.snapshot?.bots ?? [];
  // A status filter shows the enabled bots in that state; disabled bots only appear under "all".
  const bots = filter === "all" ? allBots : allBots.filter((bot) => bot.enabled && (bot.activity in copy.activity ? bot.activity : "idle") === filter);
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
  return <section className="super-team-section super-team-roster-section" aria-labelledby="super-team-roster">
    <div className="super-team-heading"><h3 id="super-team-roster">{copy.roster.title} <small>{bots.length}</small></h3>
      <button className="ui-btn ui-btn-primary ui-btn-sm" type="button" disabled={model.busy || editing !== null} onClick={() => open({ creating: true })}>{copy.roster.create}</button></div>
    {editing ? <form className="ui-card super-team-form" onSubmit={(event) => void submit(event)} aria-label={editing.creating ? copy.roster.create : copy.roster.edit}>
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
        <button className="ui-btn ui-btn-primary" type="submit" disabled={model.busy}>{model.busy ? copy.roster.saving : copy.roster.save}</button>
        <button className="ui-btn ui-btn-sm" type="button" onClick={() => setEditing(null)}>{copy.roster.close}</button>
      </div>
    </form> : null}
    {allBots.length === 0 ? <EmptyState icon={<Users size={22} />} text={copy.roster.empty} /> : null}
    <ul className="super-team-grid super-team-roster">{bots.map((bot) => <li key={bot.handle} className="ui-card super-team-bot-card" data-enabled={bot.enabled}>
      <div className="super-team-bot-top">
        <Avatar handle={bot.handle} />
        <div className="super-team-bot-id"><strong>{bot.display_name}</strong><small>@{bot.handle}</small></div>
        <BotMenu label={copy.roster.more.replace("{name}", bot.display_name)} actions={[
          { label: copy.roster.edit, disabled: model.busy || editing !== null, onSelect: () => open({ creating: false, bot }) },
          { label: bot.enabled ? copy.roster.disable : copy.roster.enable, disabled: model.busy, onSelect: () => void model.act(() => invoke(bridge, "SetSuperBotEnabled", bot.handle, bot.version, !bot.enabled)) },
        ]} />
      </div>
      <div className="super-team-meta">
        <span className="ui-badge">{copy.roster[bot.role === "reviewer" ? "reviewer" : "worker"]}</span>
        {bot.enabled ? null : <span className="ui-badge">{copy.roster.disabled}</span>}
        <StatusDot activity={bot.activity} bot={bot} copy={copy} />
      </div>
      <p className="super-team-current">{bot.current ? <><small>{copy.roster.current}</small><span title={bot.current.title}>{bot.current.title}</span></> : <small>{copy.roster.noCurrent}</small>}</p>
    </li>)}</ul>
  </section>;
}
