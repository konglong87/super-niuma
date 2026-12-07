import { useRef, useState, type JSX, type KeyboardEvent } from "react";
import type { SectionProps } from "./TeamParts";
import { TeamAudit } from "./TeamAudit";
import { TeamPrompts } from "./TeamPrompts";
import { TeamTasks } from "./TeamTasks";

const TABS = ["tasks", "prompts", "audit"] as const;
type Tab = (typeof TABS)[number];

// Tasks, prompts and audit share one card. All panels stay mounted (hidden) so open forms and filters survive a tab switch.
export function TeamSubTabs(props: SectionProps): JSX.Element {
  const { copy, model } = props;
  const [tab, setTab] = useState<Tab>("tasks");
  const buttons = useRef<Partial<Record<Tab, HTMLButtonElement | null>>>({});
  const titles: Record<Tab, string> = { tasks: copy.tasks.title, prompts: copy.prompts.title, audit: copy.audit.title };
  const counts: Partial<Record<Tab, number>> = { tasks: model.data.tasks.length, prompts: model.data.prompts.length };
  function onKeyDown(event: KeyboardEvent) {
    const index = TABS.indexOf(tab);
    const next = event.key === "ArrowRight" ? (index + 1) % TABS.length : event.key === "ArrowLeft" ? (index - 1 + TABS.length) % TABS.length : event.key === "Home" ? 0 : event.key === "End" ? TABS.length - 1 : -1;
    if (next < 0) return;
    event.preventDefault(); setTab(TABS[next]); buttons.current[TABS[next]]?.focus();
  }
  return <section className="ui-card super-team-section super-team-tabs-card">
    <div className="ui-tabs super-team-tabs" role="tablist" aria-label={copy.tabsLabel} onKeyDown={onKeyDown}>
      {TABS.map((id) => <button key={id} ref={(node) => { buttons.current[id] = node; }} type="button" role="tab" id={`super-team-tab-${id}`} aria-controls={`super-team-panel-${id}`}
        aria-selected={tab === id} tabIndex={tab === id ? 0 : -1} onClick={() => setTab(id)}>
        {titles[id]}{counts[id] !== undefined ? <small className="super-team-tab-count">{counts[id]}</small> : null}
      </button>)}
    </div>
    {TABS.map((id) => <div key={id} role="tabpanel" id={`super-team-panel-${id}`} aria-labelledby={`super-team-tab-${id}`} hidden={tab !== id} tabIndex={0} className="super-team-panel">
      {id === "tasks" ? <TeamTasks {...props} /> : id === "prompts" ? <TeamPrompts {...props} /> : <TeamAudit {...props} />}
    </div>)}
  </section>;
}
