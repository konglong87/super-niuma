import type { JSX } from "react";
import { pendingTotal, type SectionProps } from "./TeamParts";
import type { BotActivity } from "./teamTypes";

const ACTIVITIES: readonly BotActivity[] = ["working", "waiting", "blocked", "idle"];
export type RosterFilter = BotActivity | "all";

type Props = Pick<SectionProps, "model" | "copy"> & { filter: RosterFilter; onFilter: (filter: RosterFilter) => void; onShowPending: () => void };

// One row of chips: counts come from the snapshot already in memory; disabled bots are not counted as team
// capacity. An activity chip filters the roster below; the pending chip jumps to the pending list.
export function TeamOverview({ model, copy, filter, onFilter, onShowPending }: Props): JSX.Element {
  const bots = (model.data.snapshot?.bots ?? []).filter((bot) => bot.enabled);
  const count = (activity: BotActivity) => bots.filter((bot) => (bot.activity in copy.activity ? bot.activity : "idle") === activity).length;
  const pending = pendingTotal(model);
  const chip = (tone: RosterFilter, label: string, value: number) => <li key={tone} className="super-team-stat" data-tone={tone}>
    <button className="super-team-chip" type="button" aria-pressed={filter === tone} onClick={() => onFilter(filter === tone ? "all" : tone)}>
      {tone === "all" ? null : <span className={`super-team-chip-dot super-team-status-${tone}`} aria-hidden="true" />}{label}<strong>{value}</strong>
    </button>
  </li>;
  return <ul className="super-team-overview" aria-label={copy.overview}>
    {chip("all", copy.filterAll, bots.length)}
    {ACTIVITIES.map((activity) => chip(activity, copy.activity[activity], count(activity)))}
    <li className="super-team-stat super-team-stat-pending" data-tone="pending" data-attention={pending > 0}>
      <button className="super-team-chip" type="button" onClick={onShowPending}>{copy.inbox.title}<strong>{pending}</strong></button>
    </li>
  </ul>;
}
