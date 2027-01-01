import { useCallback, useEffect, useState } from "react";
import { Pencil, Plus, RefreshCw, Search } from "lucide-react";
import { listMemories, saveMemory } from "../../lib/api";
import { useI18n } from "../../lib/i18n";
import type { IdentityConfig, MemoryRecord } from "../../lib/types";
import { messageOf, useActive } from "./P2ManagementPanel";

const DEFAULT_KEY = "desktop.preference";

export function MemoryManager({ identity }: { identity: IdentityConfig }) {
  const zh = useI18n().language === "zh";
  const active = useActive();
  const [items, setItems] = useState<MemoryRecord[] | null>(null);
  const [form, setForm] = useState<{ key: string; content: string; category: string; editing: boolean } | null>(null);
  const [query, setQuery] = useState("");
  const [busy, setBusy] = useState(false);
  const [saved, setSaved] = useState(false);
  const [error, setError] = useState("");

  const refresh = useCallback(async () => {
    setBusy(true);
    setError("");
    try {
      const records = await listMemories(identity);
      if (active.current) setItems(records);
    } catch (reason) {
      if (active.current) { setError(messageOf(reason)); setItems((previous) => previous ?? []); }
    } finally {
      if (active.current) setBusy(false);
    }
  }, [identity, active]);
  useEffect(() => { void refresh(); }, [refresh]);

  const keyOf = (item: MemoryRecord): string => String(item.memory_key ?? "");
  const taken = new Set((items ?? []).map(keyOf));
  const replaces = Boolean(form && !form.editing && taken.has(form.key.trim()));

  async function save(): Promise<void> {
    if (busy || !form?.key.trim() || !form.content.trim()) return;
    setBusy(true);
    setSaved(false);
    setError("");
    try {
      await saveMemory(identity, { memory_key: form.key.trim(), content: form.content.trim(), category: form.category, source: "desktop" });
      if (!active.current) return;
      setForm(null);
      setSaved(true);
      await refresh();
    } catch (reason) {
      if (active.current) setError(messageOf(reason));
    } finally {
      if (active.current) setBusy(false);
    }
  }
  function open(item?: MemoryRecord): void {
    setSaved(false);
    setForm(item ? { key: keyOf(item), content: String(item.content ?? ""), category: String(item.category || "preference"), editing: true } : { key: taken.has(DEFAULT_KEY) ? "" : DEFAULT_KEY, content: "", category: "preference", editing: false });
  }

  const words = query.trim().toLowerCase();
  const shown = (items ?? []).filter((item) => `${keyOf(item)} ${item.content ?? ""}`.toLowerCase().includes(words));
  return <section className="p2-management-panel" aria-label={zh ? "记忆" : "Memory"}>
    <div className="settings-toolbar">
      {items?.length ? <label className="settings-search"><Search size={14} aria-hidden="true" /><input type="search" value={query} aria-label={zh ? "搜索记忆" : "Search memories"} placeholder={zh ? "搜索记忆" : "Search memories"} onChange={(event) => setQuery(event.target.value)} /></label> : null}
      <div className="settings-actions">
        <button className="settings-icon-button" type="button" onClick={() => void refresh()} disabled={busy} aria-label={zh ? "刷新" : "Refresh"} title={zh ? "刷新" : "Refresh"}><RefreshCw size={15} /></button>
        <button type="button" className="settings-new" disabled={Boolean(form)} onClick={() => open()}><Plus size={15} />{zh ? "添加记忆" : "Add a memory"}</button>
      </div>
    </div>
    {error ? <p className="settings-error" role="alert">{error}</p> : null}
    {saved && !error ? <p className="p2-management-status" role="status">{zh ? "已保存。" : "Saved."}</p> : null}
    {form ? <form className="settings-editor" aria-label={zh ? "编辑记忆" : "Edit memory"} onSubmit={(event) => { event.preventDefault(); void save(); }}>
      <label>{zh ? "名称" : "Name"}<input disabled={busy || form.editing} value={form.key} placeholder={DEFAULT_KEY} onChange={(event) => setForm({ ...form, key: event.target.value })} /></label>
      {replaces ? <p className="settings-result is-bad" role="status">{zh ? "已有同名记忆，保存会覆盖它。" : "A memory with this name exists; saving replaces it."}</p> : null}
      <label className="full">{zh ? "要记住的内容" : "What to remember"}<textarea disabled={busy} rows={4} value={form.content} onChange={(event) => setForm({ ...form, content: event.target.value })} /></label>
      <div className="settings-actions full"><button type="button" disabled={busy} onClick={() => setForm(null)}>{zh ? "取消" : "Cancel"}</button><button className="primary" type="submit" disabled={busy || !form.key.trim() || !form.content.trim()}>{zh ? "保存" : "Save"}</button></div>
    </form> : null}
    {items === null ? <p role="status">{zh ? "正在读取…" : "Loading…"}</p>
      : items.length === 0 ? (form || error ? null : <div className="settings-empty"><strong>{zh ? "还没有记忆" : "Nothing remembered yet"}</strong><p>{zh ? "写下希望牛马一直记住的事，例如「回答用中文，先说结论」。" : "Write down what Niuma should always keep in mind, such as \"answer with the conclusion first\"."}</p></div>)
        : shown.length === 0 ? <div className="settings-empty"><strong>{zh ? "没有匹配的记忆" : "No matching memories"}</strong></div>
          : <div className="settings-grid">{shown.map((item) => <article className="settings-card" key={keyOf(item)} aria-label={keyOf(item)}>
            <header><h4 title={keyOf(item)}>{keyOf(item)}</h4></header>
            <p className="settings-clamp">{item.content}</p>
            <div className="settings-actions"><button type="button" disabled={busy} onClick={() => open(item)}><Pencil size={13} />{zh ? "编辑" : "Edit"}</button></div>
          </article>)}</div>}
  </section>;
}
