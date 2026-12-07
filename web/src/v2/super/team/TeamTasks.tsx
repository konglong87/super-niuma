import { useState, type JSX } from "react";
import { formatBytes, formatTime } from "./teamFormat";
import { TASK_STATES, type HandoffView, type TaskDetail } from "./teamTypes";
import type { SectionProps } from "./TeamParts";

function Handoffs({ title, items }: { title: string; items: HandoffView[] }): JSX.Element | null {
  if (!items.length) return null;
  return <><h5>{title}</h5><ul>{items.map((item) => <li key={item.id}>@{item.from} → @{item.to} · {item.state === "accepted" ? "✓" : "✗"}{item.reason ? ` ${item.reason}` : ""}
    {item.text ? <small className="super-team-text-line"> {item.text}</small> : null}</li>)}</ul></>;
}

function Detail({ detail: raw, copy, language }: { detail: TaskDetail; copy: SectionProps["copy"]; language: "zh" | "en" }): JSX.Element {
  // Empty Go slices may arrive as null.
  const detail = { ...raw, assignments: raw.assignments ?? [], events: raw.events ?? [], artifacts: raw.artifacts ?? [], handoffs_out: raw.handoffs_out ?? [], handoff_in: raw.handoff_in ?? null };
  // The timeline stays folded until asked for; long audit trails are noise by default.
  const [showEvents, setShowEvents] = useState(false);
  const t = copy.tasks;
  return <div className="super-team-detail">
    {detail.text ? <><h5>{t.original}</h5><p className="super-team-text">{detail.text}</p></> : null}
    <h5>{t.assignments}</h5>
    {detail.assignments.length === 0 ? <small>{t.noAssignments}</small> : <ul>{detail.assignments.map((item) => <li key={item.attempt}>
      <strong>{t.attempt.replace("{n}", String(item.attempt))}</strong> · @{item.assignee} · {copy.basis[item.basis] ?? item.basis}
      {item.model ? <small> · {t.model}: {item.model}</small> : null}
      {item.reason ? <p className="super-team-text">{t.reason}: {item.reason}</p> : null}
      {item.candidates?.length ? <small>{t.candidates}: {item.candidates.map((handle) => `@${handle}`).join(", ")}</small> : null}
      {item.excluded?.length ? <small> · {t.excluded}: {item.excluded.map((handle) => `@${handle}`).join(", ")}</small> : null}
    </li>)}</ul>}
    <h5>{t.artifacts}</h5>
    {detail.artifacts.length === 0 ? <small>{t.noArtifacts}</small> : <ul>{detail.artifacts.map((item) => <li key={item.id}><code>{item.path}</code> · v{item.version} · {formatBytes(item.bytes)}</li>)}</ul>}
    {detail.handoffs_out.length + (detail.handoff_in ? 1 : 0) === 0 ? <><h5>{t.handoffs}</h5><small>{t.noHandoffs}</small></> : <>
      <Handoffs title={t.handoffOut} items={detail.handoffs_out} /><Handoffs title={t.handoffIn} items={detail.handoff_in ? [detail.handoff_in] : []} /></>}
    <button className="ui-btn ui-btn-sm" type="button" aria-expanded={showEvents} onClick={() => setShowEvents((value) => !value)}>{showEvents ? t.hideTimeline : t.showTimeline} ({detail.events.length})</button>
    {showEvents ? (detail.events.length === 0 ? <p><small>{t.noEvents}</small></p> : <ol className="super-team-timeline" aria-label={t.timeline}>{detail.events.map((event) => <li key={event.seq}>
      <time dateTime={event.at}>{formatTime(event.at, language)}</time>
      <span>{event.from ? `${copy.states[event.from] ?? event.from} → ` : ""}{copy.states[event.to] ?? event.to} · {event.actor}{event.reason ? ` · ${event.reason}` : ""}</span>
    </li>)}</ol>) : null}
  </div>;
}

export function TeamTasks({ model, copy, language }: SectionProps): JSX.Element {
  const t = copy.tasks;
  const { tasks, detail } = model.data;
  return <section className="ui-card super-card super-team-section" aria-labelledby="super-team-tasks">
    <div className="super-team-heading"><h3 id="super-team-tasks">{t.title} <small>{tasks.length}</small></h3>
      <label className="super-team-filter">{t.filter}
        <select className="ui-select ui-select-sm" value={model.taskFilter} onChange={(event) => model.setTaskFilter(event.target.value)}>
          <option value="">{t.all}</option>{TASK_STATES.map((state) => <option key={state} value={state}>{copy.states[state]}</option>)}</select></label></div>
    {tasks.length === 0 ? <p className="super-empty">{t.empty}</p> : null}
    <ul className="super-team-list">{tasks.map((task) => {
      const open = model.selectedID === task.id;
      return <li key={task.id} className="super-team-item super-team-task" data-open={open}>
        <button type="button" className="ui-btn ui-btn-ghost super-team-task-head" aria-expanded={open} onClick={() => model.setSelectedID(open ? "" : task.id)}>
          <strong>{task.title}</strong>
          <span className="ui-badge super-badge">{copy.states[task.state] ?? task.state}</span>
          {task.assignee ? <small>@{task.assignee}</small> : null}
          <small>{formatTime(task.updated_at, language)}</small>
        </button>
        {open ? (detail && detail.task.id === task.id ? <Detail detail={detail} copy={copy} language={language} /> : <p><small>{t.detailLoading}</small></p>) : null}
      </li>;
    })}</ul>
  </section>;
}
