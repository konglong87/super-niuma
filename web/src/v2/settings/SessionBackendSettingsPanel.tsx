import { CheckCircle2, Database, LoaderCircle, RotateCw } from "lucide-react";
import { useEffect, useState, type JSX } from "react";
import { useI18n } from "../../lib/i18n";
import type { DesktopServiceBridge } from "../desktopServiceBridge";

type SessionBackend = "jsonl" | "sqlite";

type Props = {
  bridge: DesktopServiceBridge | null;
  onDirtyChange: (dirty: boolean) => void;
  onBusyChange: (busy: boolean) => void;
};

export function SessionBackendSettingsPanel({ bridge, onDirtyChange, onBusyChange }: Props): JSX.Element {
  const { language } = useI18n();
  const zh = language === "zh";
  const [saved, setSaved] = useState<SessionBackend>("jsonl");
  const [draft, setDraft] = useState<SessionBackend>("jsonl");
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [status, setStatus] = useState("");
  const [error, setError] = useState("");
  const available = Boolean(bridge?.GetSessionBackend && bridge.SetSessionBackend);

  useEffect(() => {
    let active = true;
    onBusyChange(true);
    if (!bridge?.GetSessionBackend) {
      setLoading(false);
      onBusyChange(false);
      return;
    }
    void bridge.GetSessionBackend().then((value) => {
      if (!active) return;
      const backend: SessionBackend = value === "sqlite" ? "sqlite" : "jsonl";
      setSaved(backend);
      setDraft(backend);
    }).catch((reason: unknown) => {
      if (!active) return;
      setError(reason instanceof Error ? reason.message : (zh ? "读取会话存储配置失败" : "Unable to read session storage settings"));
    }).finally(() => {
      if (!active) return;
      setLoading(false);
      onBusyChange(false);
    });
    return () => { active = false; };
  }, [bridge, onBusyChange, zh]);

  const dirty = draft !== saved;
  useEffect(() => { onDirtyChange(dirty); }, [dirty, onDirtyChange]);

  async function save(): Promise<void> {
    if (!bridge?.SetSessionBackend || !dirty) return;
    setSaving(true);
    onBusyChange(true);
    setStatus("");
    setError("");
    try {
      await bridge.SetSessionBackend(draft);
      setSaved(draft);
      setStatus(zh ? "已保存，本地服务已重启。" : "Saved. The local service has restarted.");
    } catch (reason: unknown) {
      setError(reason instanceof Error ? reason.message : (zh ? "保存会话存储配置失败" : "Unable to save session storage settings"));
    } finally {
      setSaving(false);
      onBusyChange(false);
    }
  }

  if (!available) {
    return <section className="settings-section session-backend-panel"><div className="settings-notice">{zh ? "会话存储设置仅适用于 desktop-v2。" : "Session storage settings are available only in desktop-v2."}</div></section>;
  }

  return <div className="session-backend-panel">
    <section className="settings-section">
      <div className="session-backend-heading"><div><h2>{zh ? "聊天记录存在哪里" : "Chat event storage"}</h2><p>{zh ? "只影响聊天内容的保存位置，会话列表始终存在本机数据库里。" : "SQLite continues to manage the desktop session index and control state; this selects the authoritative store for chat event content."}</p></div><span className="session-backend-current"><Database size={16} />{saved.toUpperCase()}</span></div>
      <label className="session-backend-field" htmlFor="session-backend-select">
        {zh ? "保存方式" : "Session storage mode"}
        <select
          aria-label={zh ? "保存方式" : "Session storage mode"}
          className="session-backend-native-select"
          disabled={loading || saving}
          id="session-backend-select"
          onChange={(event) => { setDraft(event.target.value === "sqlite" ? "sqlite" : "jsonl"); setStatus(""); }}
          value={draft}
        >
          <option value="jsonl">{zh ? "文本文件 JSONL（默认）" : "JSONL (default, low SQLite write frequency)"}</option>
          <option value="sqlite">{zh ? "数据库 SQLite（遇到兼容问题时用）" : "SQLite (rollback and compatibility mode)"}</option>
        </select>
      </label>
      <div className="settings-notice session-backend-notice"><RotateCw size={16} /><span>{zh ? "保存时会重启本机服务。已有的聊天记录不会自动搬到新的位置。" : "The choice applies at service startup. Saving restarts the local service; events are not dual-written or migrated automatically."}</span></div>
      {loading ? <p className="session-backend-status" role="status"><LoaderCircle className="session-backend-spinner" size={15} />{zh ? "正在读取…" : "Reading…"}</p> : null}
      {status ? <p className="session-backend-status session-backend-success" role="status"><CheckCircle2 size={15} />{status}</p> : null}
      {error ? <p className="session-backend-status session-backend-error" role="alert">{error}</p> : null}
      {dirty ? <div className="settings-save-bar"><span>{zh ? "保存后会重启本机服务" : "Saving restarts the local service"}</span><button type="button" disabled={saving} onClick={() => { setDraft(saved); setError(""); }}>{zh ? "放弃" : "Discard"}</button><button className="primary" disabled={loading || saving} onClick={() => void save()} type="button">{saving ? (zh ? "重启中…" : "Restarting…") : (zh ? "保存并重启" : "Save and restart")}</button></div> : null}
    </section>
  </div>;
}
