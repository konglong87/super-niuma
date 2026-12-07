import { ScrollText } from "lucide-react";
import { useState, type JSX } from "react";
import { formatTime } from "./teamFormat";
import { AUDIT_KINDS } from "./teamTypes";
import { EmptyState, type SectionProps } from "./TeamParts";

export function TeamAudit({ model, copy, language }: SectionProps): JSX.Element {
  const a = copy.audit;
  const [kind, setKind] = useState("");
  const seen = new Map<string, number>();
  // Records carry no id; repeated identical rows get an occurrence suffix.
  const items = model.data.audit.filter((item) => !kind || item.kind === kind).map((item) => {
    const base = `${item.at}|${item.kind}|${item.task_id ?? ""}|${item.actor ?? ""}|${item.summary}`;
    const n = (seen.get(base) ?? 0) + 1; seen.set(base, n);
    return { item, key: `${base}#${n}` };
  });
  return <div className="super-team-pane">
    <div className="super-team-toolbar">
      <label className="super-team-filter">{a.filter}
        <select className="ui-select ui-select-sm" value={kind} onChange={(event) => setKind(event.target.value)}>
          <option value="">{a.all}</option>{AUDIT_KINDS.map((item) => <option key={item} value={item}>{a.kinds[item]}</option>)}</select></label></div>
    {items.length === 0 ? <EmptyState icon={<ScrollText size={22} />} text={a.empty} /> : null}
    <ol className="super-team-audit">{items.map(({ item, key }) => <li key={key} data-kind={item.kind}>
      <span className="super-team-audit-node" aria-hidden="true" />
      <div className="super-team-audit-head"><time dateTime={item.at}>{formatTime(item.at, language)}</time>
        <span className="ui-badge">{a.kinds[item.kind] ?? item.kind}</span></div>
      <div className="super-team-audit-body"><strong>{item.summary}</strong>
        {item.detail ? <p className="super-team-text">{item.detail}</p> : null}
        <small>{item.actor ? `${a.actor}: ${item.actor}` : ""}{item.actor && item.task_id ? " · " : ""}{item.task_id ? `${a.task}: ${item.task_id}` : ""}</small></div>
    </li>)}</ol>
    {model.data.auditNext ? <button className="ui-btn ui-btn-sm" type="button" onClick={() => void model.loadMoreAudit()}>{a.more}</button> : null}
  </div>;
}
