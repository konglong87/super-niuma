import type { JSX } from "react";
import { pendingTotal, type SectionProps } from "./TeamParts";
import type { BotActivity } from "./teamTypes";

const ACTIVITIES: readonly BotActivity[] = ["working", "waiting", "blocked", "idle"];

// Numbers come from the snapshot already in memory; disabled bots are not counted as team capacity.
export function TeamOverview({ model, copy }: Pick<SectionProps, "model" | "copy">): JSX.Element {
  const bots = (model.data.snapshot?.bots ?? []).filter((bot) => bot.enabled);
  const count = (activity: BotActivity) => bots.filter((bot) => (bot.activity in copy.activity ? bot.activity : "idle") === activity).length;
  const pending = pendingTotal(model);
  return <ul className="super-team-overview" aria-label={copy.overview}>
    {ACTIVITIES.map((activity) => <li key={activity} className="super-team-stat" data-tone={activity}>
      <span className={`ui-status ui-status-${activity}`}><span className="ui-status-dot" aria-hidden="true" />{copy.activity[activity]}</span>
      <strong>{count(activity)}</strong>
    </li>)}
    <li className="super-team-stat" data-tone="pending" data-attention={pending > 0}>
      <span className="ui-status super-team-status-pending"><span className="ui-status-dot" aria-hidden="true" />{copy.inbox.title}</span>
      <strong>{pending}</strong>
    </li>
  </ul>;
}
