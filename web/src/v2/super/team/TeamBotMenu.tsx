import { MoreHorizontal } from "lucide-react";
import { useEffect, useId, useRef, useState, type JSX, type KeyboardEvent } from "react";

export type MenuAction = { label: string; disabled?: boolean; onSelect: () => void };

// A "…" button that opens a small menu: Esc closes, arrows move, a click outside closes.
export function BotMenu({ label, actions }: { label: string; actions: MenuAction[] }): JSX.Element {
  const [open, setOpen] = useState(false);
  const wrap = useRef<HTMLSpanElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const menuId = useId();
  const items = () => [...(wrap.current?.querySelectorAll<HTMLButtonElement>('[role="menuitem"]:not(:disabled)') ?? [])];
  const close = (restoreFocus: boolean) => { setOpen(false); if (restoreFocus) trigger.current?.focus(); };

  useEffect(() => {
    if (!open) return;
    items()[0]?.focus();
    const outside = (event: MouseEvent) => { if (!wrap.current?.contains(event.target as Node)) setOpen(false); };
    document.addEventListener("mousedown", outside);
    return () => document.removeEventListener("mousedown", outside);
  }, [open]);

  function onMenuKey(event: KeyboardEvent) {
    const list = items(); const index = list.indexOf(document.activeElement as HTMLButtonElement);
    if (event.key === "Escape") { event.preventDefault(); close(true); return; }
    if (event.key === "Tab") { setOpen(false); return; }
    const next = event.key === "ArrowDown" ? (index + 1) % list.length : event.key === "ArrowUp" ? (index - 1 + list.length) % list.length : event.key === "Home" ? 0 : event.key === "End" ? list.length - 1 : -1;
    if (next >= 0 && list.length) { event.preventDefault(); list[next].focus(); }
  }

  return <span className="super-team-menu-wrap" ref={wrap}>
    <button ref={trigger} type="button" className="ui-btn ui-btn-ghost ui-btn-icon ui-btn-sm" aria-label={label} aria-haspopup="menu" aria-expanded={open} aria-controls={open ? menuId : undefined}
      onClick={() => setOpen((value) => !value)}
      onKeyDown={(event) => { if (event.key === "ArrowDown" && !open) { event.preventDefault(); setOpen(true); } }}>
      <MoreHorizontal aria-hidden="true" size={16} />
    </button>
    {open ? <div className="super-team-menu" id={menuId} role="menu" aria-label={label} onKeyDown={onMenuKey}>
      {actions.map((action) => <button key={action.label} type="button" role="menuitem" tabIndex={-1} disabled={action.disabled}
        onClick={() => { close(true); action.onSelect(); }}>{action.label}</button>)}
    </div> : null}
  </span>;
}
