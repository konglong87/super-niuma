import { ArrowRight, ChevronLeft, ChevronRight } from "lucide-react";
import { useI18n } from "../../lib/i18n";

/** "1 A → 2 B → 3 C", with buttons to move an entry. Used wherever the next one answers when one fails. */
export function OrderStrip({ label, items, disabled = false, fixedFirst = false, onMove }: {
  label: string; items: Array<{ id: string; name: string; note?: string }>; disabled?: boolean; fixedFirst?: boolean; onMove?: (from: number, to: number) => void;
}) {
  const zh = useI18n().language === "zh";
  const first = fixedFirst ? 1 : 0;
  return <ol className="settings-order" aria-label={label}>{items.map(({ id, name, note }, at) => <li key={id}>
    {at > 0 && <ArrowRight className="settings-order-arrow" size={14} aria-hidden="true" />}
    <span className="settings-order-chip"><span className="settings-order-step">{at + 1}</span><strong>{name}</strong>{note ? <small>{note}</small> : null}
      {onMove && at >= first && items.length > first + 1 && <>
        <button type="button" aria-label={`${zh ? "往前移" : "Move earlier"} ${name}`} title={zh ? "往前移" : "Move earlier"} disabled={disabled || at === first} onClick={() => onMove(at, at - 1)}><ChevronLeft size={14} /></button>
        <button type="button" aria-label={`${zh ? "往后移" : "Move later"} ${name}`} title={zh ? "往后移" : "Move later"} disabled={disabled || at === items.length - 1} onClick={() => onMove(at, at + 1)}><ChevronRight size={14} /></button></>}
    </span></li>)}</ol>;
}

export function moved<T>(items: readonly T[], from: number, to: number): T[] {
  const next = [...items];
  next.splice(to, 0, ...next.splice(from, 1));
  return next;
}
