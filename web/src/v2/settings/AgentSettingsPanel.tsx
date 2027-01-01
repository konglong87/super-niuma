import { RefreshCcw, Save } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { ApiError, getAgentProfileAssignment, listAgentProfiles, saveAgentProfileAssignment } from "../../lib/api";
import { useI18n } from "../../lib/i18n";
import type { AgentProfileAssignment, AgentProfileRecord } from "../../lib/types";
import type { ProfileSettingsPanelProps } from "./ProfileSettingsPanel";
import "./profile-settings.css";

const SURFACES = [
  { key: "web_chat", en: "Web chat", zh: "网页对话" },
  { key: "mobile_chat", en: "Mobile chat", zh: "手机对话" },
  { key: "tenant_agent", en: "Tenant agent", zh: "接口调用" },
  { key: "channel_dm", en: "Channel direct messages", zh: "聊天渠道私聊" },
  { key: "channel_team", en: "Channel teams", zh: "聊天渠道群聊" },
] as const;
type Surface = typeof SURFACES[number]["key"];
type Assignments = Partial<Record<Surface, AgentProfileAssignment | null>>;
type Errors = Partial<Record<Surface, string>>;
const errorMessage = (error: unknown) => error instanceof Error ? error.message : String(error);

export function AgentSettingsPanel({ identity, onDirtyChange, onBusyChange, refreshVersion = 0 }: ProfileSettingsPanelProps & { refreshVersion?: number }) {
  const { language } = useI18n();
  const zh = language === "zh";
  const [profiles, setProfiles] = useState<AgentProfileRecord[]>([]);
  const [assignments, setAssignments] = useState<Assignments>({});
  const [edits, setEdits] = useState<Partial<Record<Surface, number>>>({});
  const [errors, setErrors] = useState<Errors>({});
  const [status, setStatus] = useState("");
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [reload, setReload] = useState(0);
  const [stale, setStale] = useState(false);
  const seenRefreshVersion = useRef(refreshVersion);
  const dirtyCallback = useRef(onDirtyChange);
  dirtyCallback.current = onDirtyChange;
  const changed = SURFACES.filter(({ key }) => edits[key] !== undefined && edits[key] !== (assignments[key]?.profile_id || 0));
  const dirty = changed.length > 0;
  const published = profiles.filter((profile) => profile.status === "published" && profile.id > 0);

  useEffect(() => { dirtyCallback.current?.(dirty); }, [dirty]);
  useEffect(() => { onBusyChange?.(saving); }, [saving, onBusyChange]);
  useEffect(() => () => dirtyCallback.current?.(false), []);

  useEffect(() => {
    if (seenRefreshVersion.current === refreshVersion) return;
    seenRefreshVersion.current = refreshVersion;
    if (dirty || saving) setStale(true);
    else setReload((value) => value + 1);
  }, [refreshVersion, dirty, saving]);

  useEffect(() => {
    let active = true;
    setLoading(true); setError(""); setStatus(""); setStale(false);
    async function load() {
      const results = await Promise.allSettled([
        listAgentProfiles(identity),
        ...SURFACES.map(({ key }) => getAgentProfileAssignment(identity, key)),
      ]);
      if (!active) return;
      const catalog = results[0];
      if (catalog.status === "rejected") {
        setError(errorMessage(catalog.reason)); setProfiles([]);
      } else setProfiles(catalog.value as AgentProfileRecord[]);
      const next: Assignments = {};
      const nextErrors: Errors = {};
      SURFACES.forEach(({ key }, index) => {
        const result = results[index + 1];
        if (result.status === "fulfilled") next[key] = result.value as AgentProfileAssignment;
        else if (result.reason instanceof ApiError && result.reason.status === 404) next[key] = null;
        else nextErrors[key] = errorMessage(result.reason);
      });
      setAssignments(next); setErrors(nextErrors); setEdits({}); setLoading(false);
    }
    void load();
    return () => { active = false; };
  }, [identity.apiBase, identity.apiToken, identity.tenantKey, identity.userId, reload]);

  async function save() {
    if (saving || !dirty) return;
    setSaving(true); setError(""); setStatus("");
    try {
      // Read back each completed write so partial failures retain only pending edits.
      for (const { key } of changed) {
        const profileId = edits[key];
        if (!profileId || !published.some((profile) => profile.id === profileId)) throw new Error(zh ? "请选择已发布的智能体" : "Select a published profile");
        await saveAgentProfileAssignment(identity, { surface: key, profile_id: profileId });
        const confirmed = await getAgentProfileAssignment(identity, key);
        if (confirmed.profile_id !== profileId) throw new Error(zh ? "保存后核对不一致，请刷新后重试" : "Assignment readback differs; refresh and retry");
        setAssignments((previous) => ({ ...previous, [key]: confirmed }));
        setEdits((previous) => { const next = { ...previous }; delete next[key]; return next; });
      }
      setStatus(zh ? "已保存。" : "Assignments saved");
    } catch (reason) { setError(errorMessage(reason)); }
    finally { setSaving(false); }
  }

  return <div className="webui2-agent-settings" aria-busy={loading || saving}>
    <div className="settings-toolbar">
      <p className="settings-lead">{zh ? "每个入口用哪个智能体来回复。只能选已发布的智能体。" : "Which agent answers at each entry point. Only published agents can be chosen."}</p>
      <div className="settings-actions"><button type="button" className="settings-icon-button" title={zh ? "刷新分配" : "Refresh assignments"} aria-label={zh ? "刷新分配" : "Refresh assignments"} disabled={loading || saving} onClick={() => { if (!dirty || window.confirm(zh ? "放弃尚未保存的修改？" : "Discard unsaved changes?")) setReload((value) => value + 1); }}><RefreshCcw size={15} /></button></div>
    </div>
    <p className="settings-notice" role="note">{zh ? "桌面版的会话目前不读取这里的设置，新建会话时选智能体即可。在这里保存，不会改变已有会话和正在运行的任务。" : "Desktop sessions do not read these choices yet; pick the agent when you start a session. Saving here changes neither existing sessions nor running tasks."}</p>
    {error ? <p role="alert" className="settings-profile-error">{error}</p> : null}
    {status ? <p role="status" className="settings-profile-status">{status}</p> : null}
    {stale ? <p role="status" className="settings-profile-stale">{zh ? "智能体有更新。你还没保存的修改已保留，刷新后可以选最新版本。" : "Profiles changed. Unsaved assignments are preserved; refresh to load newly published versions."}</p> : null}
    {loading ? <p role="status">{zh ? "正在读取…" : "Loading assignments..."}</p> : <>
      <div className="settings-assignment-list">
        {SURFACES.map(({ key, en, zh: label }) => {
          const assignedId = assignments[key]?.profile_id || 0;
          const assignedProfile = profiles.find((profile) => profile.id === assignedId);
          const value = edits[key] ?? assignedId;
          return <div className="settings-assignment-row" key={key}>
            <div><label htmlFor={`assignment-${key}`}>{zh ? label : en}</label></div>
            <div><select id={`assignment-${key}`} value={value} disabled={saving || Boolean(errors[key]) || Boolean(error && profiles.length === 0)} onChange={(event) => { setEdits((previous) => ({ ...previous, [key]: Number(event.target.value) })); setStatus(""); }}>
              <option value={0} disabled>{zh ? "选择智能体" : "Select a published profile"}</option>
              {assignedId && !published.some((profile) => profile.id === assignedId) ? <option value={assignedId} disabled>{assignedProfile?.display_name || `Profile #${assignedId}`} · {zh ? "当前设置" : "Current assignment"}</option> : null}
              {published.map((profile) => <option key={profile.id} value={profile.id}>{profile.display_name} · v{profile.profile_version}</option>)}
            </select><small>{errors[key] ? errors[key] : assignedProfile ? `${zh ? "当前" : "Current"}: ${assignedProfile.display_name} · v${assignedProfile.profile_version}` : assignedId ? `Profile #${assignedId}` : (zh ? "未设置" : "Not assigned")}</small></div>
            <span className="settings-assignment-state">{edits[key] !== undefined && edits[key] !== assignedId ? (zh ? "未保存" : "Unsaved") : errors[key] ? (zh ? "读取失败" : "Load failed") : assignedId ? (zh ? "已设置" : "Assigned") : "-"}</span>
          </div>;
        })}
      </div>
      {!published.length && !error ? <p>{zh ? "还没有已发布的智能体。先到「智能体」页创建并发布一个。" : "No published agents yet. Create and publish one on the Agents page first."}</p> : null}
      {dirty || saving ? <div className="settings-save-bar"><span>{zh ? "有未保存的修改" : "Unsaved changes"}</span><button type="button" disabled={saving} onClick={() => setEdits({})}>{zh ? "放弃" : "Discard"}</button><button type="button" className="primary" disabled={loading || saving || !dirty} onClick={() => void save()}><Save size={14} />{saving ? (zh ? "保存中..." : "Saving...") : (zh ? "保存更改" : "Save assignments")}</button></div> : null}
    </>}
  </div>;
}
