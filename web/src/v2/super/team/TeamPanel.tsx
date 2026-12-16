import "../../ui/primitives.css";
import { RefreshCw } from "lucide-react";
import { useRef, useState, type JSX } from "react";
import { useI18n } from "../../../lib/i18n";
import { getTeamBridge } from "./teamClient";
import { TEAM_COPY } from "./teamCopy";
import { ErrorLine } from "./TeamParts";
import { TeamInbox } from "./TeamInbox";
import { TeamOverview, type RosterFilter } from "./TeamOverview";
import { TeamRoster } from "./TeamRoster";
import { TeamSubTabs } from "./TeamSubTabs";
import { useSuperTeam } from "./useSuperTeam";
import "./team.css";

export function TeamPanel({ active = true }: { active?: boolean }): JSX.Element {
  const { language: activeLanguage } = useI18n();
  const language: "zh" | "en" = activeLanguage === "zh" ? "zh" : "en";
  const copy = TEAM_COPY[language];
  // The bridge is resolved once per mount; the page is rebuilt when it changes.
  const bridge = getTeamBridge();
  const model = useSuperTeam(bridge, active);
  const [filter, setFilter] = useState<RosterFilter>("all");
  const inboxRef = useRef<HTMLDivElement>(null);
  const showPending = () => { inboxRef.current?.scrollIntoView({ behavior: "smooth", block: "start" }); inboxRef.current?.querySelector<HTMLElement>("h3")?.focus(); };
  if (!bridge) return <section className="super-team" aria-labelledby="super-team-heading">
    <h2 id="super-team-heading">{copy.title}</h2><p className="super-team-muted" role="status">{copy.unavailable}</p></section>;
  const props = { bridge, model, copy, language };
  const snapshot = model.data.snapshot;
  return <section className="super-team" aria-labelledby="super-team-heading" aria-busy={model.busy}>
    <header className="super-team-header"><div><h2 id="super-team-heading">{copy.title}</h2><p>{copy.intro}</p></div>
      <button className="ui-btn" type="button" onClick={model.refresh} disabled={model.busy}><RefreshCw aria-hidden="true" size={15} />{copy.refresh}</button></header>
    {model.loading && !snapshot ? <div className="super-team-skeleton" role="status" aria-label={copy.loading}>
      <div className="super-team-overview"><span className="ui-skeleton super-team-skeleton-stat" /><span className="ui-skeleton super-team-skeleton-stat" /><span className="ui-skeleton super-team-skeleton-stat" /><span className="ui-skeleton super-team-skeleton-stat" /></div>
      <span className="ui-skeleton ui-skeleton-block" /><div className="super-team-grid"><span className="ui-skeleton ui-skeleton-block" /><span className="ui-skeleton ui-skeleton-block" /><span className="ui-skeleton ui-skeleton-block" /></div>
    </div> : null}
    {model.pollError ? <p className="super-error" role="alert">{copy.pollError}</p> : null}
    <ErrorLine model={model} copy={copy} />
    {snapshot && !snapshot.ready ? <p className="super-team-muted" role="status">{copy.notReady}</p> : null}
    {snapshot ? <>
      <TeamOverview model={model} copy={copy} filter={filter} onFilter={setFilter} onShowPending={showPending} />
      <div ref={inboxRef}><TeamInbox {...props} /></div>
      <TeamRoster {...props} filter={filter} />
      <TeamSubTabs {...props} />
    </> : null}
  </section>;
}
