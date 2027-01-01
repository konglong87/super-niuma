import { useCallback, useEffect, useState } from "react";
import { Pencil, Pin, PinOff, Plus, Search, Trash2 } from "lucide-react";
import { deletePromptTemplate, listPromptTemplates, savePromptTemplate } from "../../lib/api";
import { useI18n } from "../../lib/i18n";
import type { IdentityConfig, PromptTemplate } from "../../lib/types";

const BLANK: PromptTemplate = { id: 0, title: "", content: "", category: "", pinned: false, sort_order: 0 };

export function PromptManager({ identity }: { identity: IdentityConfig }) {
  const zh = useI18n().language === "zh";
  const [items, setItems] = useState<PromptTemplate[] | null>(null);
  const [edit, setEdit] = useState<PromptTemplate | null>(null);
  const [query, setQuery] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const identityKey = JSON.stringify([identity.apiBase, identity.tenantKey, identity.userId]);

  // biome-ignore lint/correctness/useExhaustiveDependencies: identity content is tracked through identityKey.
  const load = useCallback(async () => {
    try { setItems(await listPromptTemplates(identity)); } catch (reason) { setItems((previous) => previous ?? []); setError(reason instanceof Error ? reason.message : String(reason)); }
  }, [identityKey]);
  useEffect(() => { void load(); }, [load]);

  async function run(action: () => Promise<unknown>): Promise<boolean> {
    setBusy(true);
    setError("");
    try { await action(); await load(); return true; } catch (reason) { setError(reason instanceof Error ? reason.message : String(reason)); return false; } finally { setBusy(false); }
  }
  async function save(): Promise<void> {
    if (edit && await run(() => savePromptTemplate(identity, { ...edit, title: edit.title.trim(), category: edit.category.trim() }))) setEdit(null);
  }
  function remove(item: PromptTemplate): void {
    if (!window.confirm(zh ? `删除「${item.title}」？` : `Delete "${item.title}"?`)) return;
    void run(() => deletePromptTemplate(identity, item.id)).then((ok) => { if (ok && edit?.id === item.id) setEdit(null); });
  }

  const words = query.trim().toLowerCase();
  const shown = (items ?? []).filter((item) => `${item.title} ${item.category} ${item.content}`.toLowerCase().includes(words));
  const set = (patch: Partial<PromptTemplate>): void => setEdit((previous) => previous && { ...previous, ...patch });

  return <section className="settings-library" aria-label={zh ? "常用提示词" : "Common prompts"}>
    <div className="settings-toolbar">
      {items?.length ? <label className="settings-search"><Search size={14} aria-hidden="true" /><input type="search" value={query} aria-label={zh ? "搜索提示词" : "Search prompts"} placeholder={zh ? "搜索提示词" : "Search prompts"} onChange={(event) => setQuery(event.target.value)} /></label> : null}
      <span className="settings-lead">{zh ? "在输入框里选用，选完还能再改。" : "Pick one in the message box; you can still edit it there."}</span>
      <button type="button" className="settings-new" disabled={busy || edit?.id === 0} onClick={() => setEdit(BLANK)}><Plus size={15} />{zh ? "新建提示词" : "New prompt"}</button>
    </div>
    {error ? <p className="settings-error" role="alert">{error}</p> : null}
    {edit ? <form className="settings-editor" aria-label={edit.id ? (zh ? "编辑提示词" : "Edit prompt") : (zh ? "新建提示词" : "New prompt")} onSubmit={(event) => { event.preventDefault(); void save(); }}>
      <label>{zh ? "标题" : "Title"}<input value={edit.title} onChange={(event) => set({ title: event.target.value })} /></label>
      <label>{zh ? "分类（可不填）" : "Category (optional)"}<input value={edit.category} onChange={(event) => set({ category: event.target.value })} /></label>
      <label className="full">{zh ? "提示词内容" : "Prompt"}<textarea rows={6} value={edit.content} onChange={(event) => set({ content: event.target.value })} /></label>
      <label className="settings-editor-switch"><input type="checkbox" role="switch" aria-checked={edit.pinned} checked={edit.pinned} onChange={(event) => set({ pinned: event.target.checked })} />{zh ? "置顶" : "Pin to top"}</label>
      <div className="settings-actions"><button type="button" disabled={busy} onClick={() => setEdit(null)}>{zh ? "取消" : "Cancel"}</button><button type="submit" className="primary" disabled={busy || !edit.title.trim() || !edit.content.trim()}>{zh ? "保存" : "Save"}</button></div>
    </form> : null}
    {items === null ? <p role="status">{zh ? "正在读取…" : "Loading…"}</p>
      : items.length === 0 ? (edit ? null : <div className="settings-empty"><strong>{zh ? "还没有常用提示词" : "No saved prompts yet"}</strong><p>{zh ? "把反复要输入的要求存下来，例如「按我们的格式写周报」。" : "Save the instructions you keep typing, such as \"write the weekly report in our format\"."}</p></div>)
        : shown.length === 0 ? <div className="settings-empty"><strong>{zh ? "没有匹配的提示词" : "No matching prompts"}</strong></div>
          : <div className="settings-grid">{shown.map((item) => <article className="settings-card" key={item.id} aria-label={item.title}>
            <header><h4 title={item.title}>{item.title}</h4>{item.pinned ? <span className="settings-state is-on">{zh ? "置顶" : "Pinned"}</span> : null}</header>
            {item.category ? <div className="settings-tags"><span>{item.category}</span></div> : null}
            <p className="settings-clamp">{item.content}</p>
            <div className="settings-actions">
              <button type="button" disabled={busy} onClick={() => setEdit(item)}><Pencil size={13} />{zh ? "编辑" : "Edit"}</button>
              <button type="button" className="settings-link" disabled={busy} onClick={() => void run(() => savePromptTemplate(identity, { ...item, pinned: !item.pinned }))}>{item.pinned ? <PinOff size={13} /> : <Pin size={13} />}{item.pinned ? (zh ? "取消置顶" : "Unpin") : (zh ? "置顶" : "Pin")}</button>
              <button type="button" className="settings-link is-danger" disabled={busy} onClick={() => remove(item)}><Trash2 size={13} />{zh ? "删除" : "Delete"}</button>
            </div>
          </article>)}</div>}
  </section>;
}
