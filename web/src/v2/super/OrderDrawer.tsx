import { X } from "lucide-react";
import { useEffect, useRef, type JSX, type KeyboardEvent, type ReactNode, type RefObject } from "react";

const FOCUSABLE = 'input:not(:disabled), textarea:not(:disabled), select:not(:disabled), button:not(:disabled), [href], [tabindex]:not([tabindex="-1"])';
type Props = { open: boolean; title: string; closeLabel: string; onClose: () => void; fallbackFocus: RefObject<HTMLElement | null>; children: ReactNode };
// Right-hand modal drawer: moves focus in on open, traps Tab, closes on Esc or backdrop click, then returns focus to its opener.
export function OrderDrawer({ open, title, closeLabel, onClose, fallbackFocus, children }: Props): JSX.Element | null {
  const panel = useRef<HTMLDivElement>(null);
  const opener = useRef<HTMLElement | null>(null);
  useEffect(() => {
    if (!open) return;
    opener.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    panel.current?.querySelector<HTMLElement>("input, textarea, select")?.focus();
    return () => {
      // Safari does not focus buttons on click, so an opener of <body> means "use the fallback".
      const target = opener.current && opener.current !== document.body && opener.current.isConnected ? opener.current : fallbackFocus.current;
      target?.focus();
    };
  }, [open, fallbackFocus]);
  if (!open) return null;
  function onKeyDown(event: KeyboardEvent): void {
    if (event.key === "Escape") { event.stopPropagation(); onClose(); return; }
    if (event.key !== "Tab" || !panel.current) return;
    const items = [...panel.current.querySelectorAll<HTMLElement>(FOCUSABLE)];
    if (items.length === 0) return;
    const first = items[0], last = items[items.length - 1];
    if (event.shiftKey && document.activeElement === first) { event.preventDefault(); last.focus(); }
    else if (!event.shiftKey && document.activeElement === last) { event.preventDefault(); first.focus(); }
  }
  return <div className="super-drawer-layer" onKeyDown={onKeyDown}>
    <div className="super-drawer-backdrop" aria-hidden="true" onClick={onClose} />
    <div className="super-drawer" role="dialog" aria-modal="true" aria-labelledby="super-drawer-title" ref={panel}>
      <header className="super-drawer-header">
        <h2 id="super-drawer-title">{title}</h2>
        <button className="ui-btn ui-btn-ghost ui-btn-icon ui-btn-sm" type="button" aria-label={closeLabel} title={closeLabel} onClick={onClose}><X aria-hidden="true" size={16} /></button>
      </header>
      {children}
    </div>
  </div>;
}
