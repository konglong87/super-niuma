import { useCallback, useEffect, useState } from "react";
import { Eye, EyeOff, Plus, Power, RefreshCw, RotateCcw, Search } from "lucide-react";
import { getLocalSkill, getTenantSkill, listLocalSkills, listTenantSkills, rollbackTenantSkill, saveSkill, saveTenantSkill } from "../../lib/api";
import { useI18n } from "../../lib/i18n";
import type { IdentityConfig, LocalSkillRecord, SkillRecord } from "../../lib/types";
import { messageOf, useActive } from "./P2ManagementPanel";

const SOURCES: Record<string, readonly [string, string]> = { user: ["个人", "Personal"], project: ["项目", "Project"], plugin: ["插件", "Plugin"], builtin: ["内置", "Built-in"] };
type Form = { key: string; name: string; content: string };
const BLANK: Form = { key: "", name: "", content: "" };

const versionOf = (item: SkillRecord): number => Number(item.version ?? 0);
const ownID = (item: SkillRecord): string => `own:${String(item.skill_key)}:${versionOf(item)}`;
const localID = (item: LocalSkillRecord): string => `local:${item.path || item.name}`;

export function SkillManager({ identity }: { identity: IdentityConfig }) {
  const zh = useI18n().language === "zh";
  const active = useActive();
  const [tab, setTab] = useState<"local" | "own">("local");
  const [query, setQuery] = useState("");
  const [source, setSource] = useState("");
  const [local, setLocal] = useState<LocalSkillRecord[]>([]);
  const [own, setOwn] = useState<SkillRecord[]>([]);
  const [localError, setLocalError] = useState("");
  const [ownError, setOwnError] = useState("");
  const [open, setOpen] = useState("");
  const [details, setDetails] = useState<Record<string, LocalSkillRecord | SkillRecord>>({});
  const [detailError, setDetailError] = useState("");
  const [form, setForm] = useState<Form | null>(null);
  const [status, setStatus] = useState("");
  const [busy, setBusy] = useState(false);

  const refresh = useCallback(async () => {
    setBusy(true);
    setLocalError("");
    setOwnError("");
    setDetailError("");
    setOpen("");
    setDetails({});
    await Promise.all([
      listLocalSkills(identity).then((records) => { if (active.current) setLocal(records); }, (reason) => { if (active.current) setLocalError(messageOf(reason)); }),
      listTenantSkills(identity).then((records) => { if (active.current) setOwn(records); }, (reason) => { if (active.current) setOwnError(messageOf(reason)); }),
    ]);
    if (active.current) setBusy(false);
  }, [identity, active]);
  useEffect(() => { void refresh(); }, [refresh]);

  async function run(action: () => Promise<string>): Promise<void> {
    if (busy) return;
    setBusy(true);
    setStatus("");
    setOwnError("");
    try {
      const message = await action();
      if (!active.current) return;
      setStatus(message);
      await refresh();
    } catch (reason) {
      if (active.current) setOwnError(messageOf(reason));
    } finally {
      if (active.current) setBusy(false);
    }
  }
  async function toggle(id: string, load: () => Promise<LocalSkillRecord | SkillRecord>): Promise<void> {
    setDetailError("");
    if (open === id) { setOpen(""); return; }
    setOpen(id);
    if (details[id]) return;
    try {
      const detail = await load();
      if (active.current) setDetails((previous) => ({ ...previous, [id]: detail }));
    } catch (reason) {
      if (active.current) setDetailError(messageOf(reason));
    }
  }
  const save = (): Promise<void> => run(async () => {
    if (!form) return "";
    await saveSkill(identity, { skill_key: form.key.trim(), name: form.name.trim() || form.key.trim(), content_md: form.content.trim(), enabled: true });
    if (active.current) setForm(null);
    return zh ? "已保存。" : "Saved.";
  });
  const setEnabled = (item: SkillRecord): Promise<void> => run(async () => {
    await saveTenantSkill(identity, { ...item, enabled: !item.enabled });
    const name = item.name || item.skill_key;
    return zh ? `${name} 已${item.enabled ? "停用" : "启用"}。` : `${name} ${item.enabled ? "disabled" : "enabled"}.`;
  });
  function rollback(item: SkillRecord): void {
    const key = String(item.skill_key ?? "");
    const version = versionOf(item);
    if (!key || !version || !window.confirm(zh ? `确认把 ${key} 回滚到 v${version}？这会创建一个新的当前版本。` : `Roll back ${key} to v${version}? This creates a new current version.`)) return;
    void run(async () => {
      const result = await rollbackTenantSkill(identity, key, version);
      return zh ? `已回滚到 v${version}，当前版本为 v${result.version}。` : `Rolled back to v${version}; current version is v${result.version}.`;
    });
  }

  const words = query.trim().toLowerCase();
  const sourceOf = (item: LocalSkillRecord): string => item.plugin ? "plugin" : String(item.source || "");
  const sources = [...new Set(local.map(sourceOf).filter(Boolean))].sort();
  const sourceName = (value: string): string => SOURCES[value]?.[zh ? 0 : 1] ?? value;
  const shownLocal = local.filter((item) => (!source || sourceOf(item) === source) && `${item.name} ${item.description ?? ""} ${item.plugin ?? ""}`.toLowerCase().includes(words));
  // One card per skill, the newest version; older ones are listed inside it.
  const byKey = new Map<string, SkillRecord[]>();
  for (const item of own) byKey.set(String(item.skill_key ?? ""), [...(byKey.get(String(item.skill_key ?? "")) ?? []), item]);
  const shownOwn = [...byKey.values()].map((versions) => [...versions].sort((a, b) => versionOf(b) - versionOf(a)))
    .filter(([latest]) => `${latest.name ?? ""} ${latest.skill_key ?? ""}`.toLowerCase().includes(words));
  const viewLabel = (id: string): string => open === id ? (zh ? "收起" : "Hide") : (zh ? "查看详情" : "View details");
  const viewIcon = (id: string) => open === id ? <EyeOff size={13} /> : <Eye size={13} />;
  const body = (id: string, render: (detail: LocalSkillRecord | SkillRecord) => React.ReactNode) => open !== id ? null
    : <div className="settings-detail">{details[id] ? render(details[id]) : detailError ? <p role="alert" className="settings-error">{detailError}</p> : <p role="status">{zh ? "正在读取详情…" : "Loading details…"}</p>}</div>;

  return <section className="p2-management-panel" aria-label={zh ? "技能" : "Skills"}>
    <div className="settings-toolbar">
      <fieldset className="ui-segmented" aria-label={zh ? "技能来源" : "Skill kind"}>
        <button type="button" aria-pressed={tab === "local"} onClick={() => setTab("local")}>{zh ? "本机技能" : "On this computer"} {local.length}</button>
        <button type="button" aria-pressed={tab === "own"} onClick={() => setTab("own")}>{zh ? "自建技能" : "Your skills"} {byKey.size}</button>
      </fieldset>
      <label className="settings-search"><Search size={14} aria-hidden="true" /><input type="search" value={query} aria-label={zh ? "搜索技能" : "Search skills"} placeholder={zh ? "搜索技能" : "Search skills"} onChange={(event) => setQuery(event.target.value)} /></label>
      {tab === "local" && sources.length > 1 ? <select className="settings-filter" aria-label={zh ? "按来源筛选" : "Filter by source"} value={source} onChange={(event) => setSource(event.target.value)}><option value="">{zh ? "全部来源" : "All sources"}</option>{sources.map((value) => <option key={value} value={value}>{sourceName(value)}</option>)}</select> : null}
      <div className="settings-actions">
        <button className="settings-icon-button" type="button" onClick={() => void refresh()} disabled={busy} aria-label={zh ? "刷新" : "Refresh"} title={zh ? "刷新" : "Refresh"}><RefreshCw size={15} /></button>
        {tab === "own" ? <button type="button" className="settings-new" disabled={Boolean(form)} onClick={() => { setForm(BLANK); setStatus(""); }}><Plus size={15} />{zh ? "新建技能" : "New skill"}</button> : null}
      </div>
    </div>
    {tab === "local" ? <>
      <p className="settings-lead">{zh ? "来自这台电脑、项目和插件，这里只能查看。安装和卸载请用命令行或插件管理。" : "From this computer, your projects and plugins; view only. To install or uninstall, use the CLI or plugin manager."}</p>
      {localError ? <p role="alert" className="settings-error">{localError}</p> : null}
      {shownLocal.length ? <div className="settings-grid">{shownLocal.map((item) => { const id = localID(item); const name = item.name || item.local_name || item.path; return <article className={`settings-card${open === id ? " is-open" : ""}`} key={id} aria-label={name}>
        <header><h4 title={name}>{name}</h4>{sourceOf(item) ? <span className="settings-state">{sourceName(sourceOf(item))}</span> : null}</header>
        {item.description ? <p className={open === id ? undefined : "settings-clamp"}>{item.description}</p> : null}
        {item.plugin || item.version || item.legacy ? <div className="settings-tags">{item.plugin ? <span>{item.plugin}</span> : null}{item.version ? <span>v{item.version}</span> : null}{item.legacy ? <span>{zh ? "旧式命令" : "Legacy command"}</span> : null}</div> : null}
        {body(id, (detail) => { const skill = detail as LocalSkillRecord; return <><p><code>{item.path}</code></p>{skill.user_invocable === false ? <p>{zh ? "只由智能体自动使用，不能手动调用。" : "Used by agents only; cannot be called by hand."}</p> : null}<pre>{skill.content || (zh ? "没有可显示的内容。" : "Nothing to show.")}</pre></>; })}
        <div className="settings-actions"><button type="button" aria-expanded={open === id} onClick={() => void toggle(id, () => getLocalSkill(identity, item.name))}>{viewIcon(id)}{viewLabel(id)}</button></div>
      </article>; })}</div>
        : busy || localError ? null : <div className="settings-empty"><strong>{local.length ? (zh ? "没有匹配的技能" : "No matching skills") : (zh ? "这台电脑上还没有技能" : "No skills on this computer yet")}</strong></div>}
    </> : <>
      <p className="settings-lead">{zh ? "在牛马里写的技能，只对当前账号生效。每次保存都会留下版本，可以回滚。" : "Skills written in Niuma, for this account only. Every save keeps a version you can roll back to."}</p>
      {ownError ? <p role="alert" className="settings-error">{ownError}</p> : null}
      {status ? <p role="status" className="p2-management-status">{status}</p> : null}
      {form ? <form className="settings-editor" aria-label={zh ? "新建技能" : "New skill"} onSubmit={(event) => { event.preventDefault(); void save(); }}>
        <label>{zh ? "标识（英文，同名会存成新版本）" : "ID (an existing ID gets a new version)"}<input disabled={busy} value={form.key} placeholder="weekly-report" onChange={(event) => setForm({ ...form, key: event.target.value })} /></label>
        <label>{zh ? "名称（可不填）" : "Name (optional)"}<input disabled={busy} value={form.name} onChange={(event) => setForm({ ...form, name: event.target.value })} /></label>
        <label className="full">{zh ? "技能内容（Markdown）" : "Instructions (Markdown)"}<textarea disabled={busy} rows={8} value={form.content} onChange={(event) => setForm({ ...form, content: event.target.value })} /></label>
        <div className="settings-actions full"><button type="button" disabled={busy} onClick={() => setForm(null)}>{zh ? "取消" : "Cancel"}</button><button type="submit" className="primary" disabled={busy || !form.key.trim() || !form.content.trim()}>{zh ? "保存" : "Save"}</button></div>
      </form> : null}
      {shownOwn.length ? <div className="settings-grid">{shownOwn.map(([latest, ...older]) => { const id = ownID(latest); const showing = [latest, ...older].some((item) => open === ownID(item)); return <article className={`settings-card${showing ? " is-open" : ""}`} key={String(latest.skill_key)} aria-label={String(latest.name || latest.skill_key)}>
        <header><h4>{latest.name || latest.skill_key}</h4><span className={`settings-state${latest.enabled ? " is-on" : ""}`}>{latest.enabled ? (zh ? "已启用" : "Enabled") : (zh ? "已停用" : "Disabled")}</span></header>
        <div className="settings-tags"><span>{latest.skill_key}</span><span>{zh ? `当前版本 v${versionOf(latest)}` : `Current v${versionOf(latest)}`}</span></div>
        {[latest, ...older].map((item) => <div key={ownID(item)}>{body(ownID(item), (detail) => <pre>{(detail as SkillRecord).content_md || (zh ? "没有可显示的内容。" : "Nothing to show.")}</pre>)}</div>)}
        <div className="settings-actions"><button type="button" aria-expanded={open === id} onClick={() => void toggle(id, () => getTenantSkill(identity, String(latest.skill_key), versionOf(latest)))}>{viewIcon(id)}{viewLabel(id)}</button><button type="button" className="settings-link" disabled={busy} onClick={() => void setEnabled(latest)}><Power size={13} />{latest.enabled ? (zh ? "停用" : "Disable") : (zh ? "启用" : "Enable")}</button></div>
        {older.length ? <details className="settings-history"><summary>{zh ? `历史版本 ${older.length}` : `Earlier versions ${older.length}`}</summary><ul>{older.map((item) => <li key={ownID(item)}><span>v{versionOf(item)}</span><div className="settings-actions"><button type="button" className="settings-link" aria-expanded={open === ownID(item)} onClick={() => void toggle(ownID(item), () => getTenantSkill(identity, String(item.skill_key), versionOf(item)))}>{viewLabel(ownID(item))}</button><button type="button" className="settings-link" disabled={busy} onClick={() => rollback(item)}><RotateCcw size={13} />{zh ? `回滚到 v${versionOf(item)}` : `Roll back to v${versionOf(item)}`}</button></div></li>)}</ul></details> : null}
      </article>; })}</div>
        : busy || ownError || form ? null : <div className="settings-empty"><strong>{own.length ? (zh ? "没有匹配的技能" : "No matching skills") : (zh ? "还没有自建技能" : "No skills of your own yet")}</strong>{own.length ? null : <p>{zh ? "把一套固定做法写成技能，智能体需要时会自己取用。" : "Write a routine down as a skill and agents pick it up when it fits."}</p>}</div>}
    </>}
  </section>;
}
