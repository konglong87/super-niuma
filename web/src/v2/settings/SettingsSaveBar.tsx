import { Check, Loader2, RotateCcw, Save } from "lucide-react";
import { type RefObject, useEffect, useRef, useState } from "react";
import { useI18n } from "../../lib/i18n";
import { useGlobalSettingsText } from "./globalSettingsCopy";
import type { GlobalSettingsDraft } from "./globalSettingsDraft";

const SAVED_MESSAGE_MS = 4000;

/** True for a moment after a save ends while this page is the open one. Other visited pages stay mounted, but hidden. */
function useJustSaved(saved: boolean, bar: RefObject<HTMLElement | null>): boolean {
  const before = useRef(saved);
  const [shown, setShown] = useState(false);
  useEffect(() => {
    const ended = saved && !before.current && !bar.current?.closest("[hidden]");
    before.current = saved;
    setShown(ended);
    if (!ended) return;
    const timer = window.setTimeout(() => setShown(false), SAVED_MESSAGE_MS);
    return () => window.clearTimeout(timer);
  }, [saved, bar]);
  return shown;
}

/** Problems with the shared settings draft, and a bar that appears only while there is something to say. */
export function SettingsSaveBar({ draft, pending = false, savedText }: { draft: GlobalSettingsDraft; pending?: boolean; savedText?: string }) {
  const t = useGlobalSettingsText();
  const zh = useI18n().language === "zh";
  const bar = useRef<HTMLDivElement>(null);
  const justSaved = useJustSaved(draft.saved, bar);
  const saving = pending || draft.operation === "save" || draft.operation === "validate";
  const discard = (): void => { if (window.confirm(t("放弃未保存的修改，恢复到上次读取的配置？"))) draft.reset(); };
  return <>
    {draft.error ? <div className="global-settings-error" role="alert"><span>{t(draft.error)}</span><button type="button" disabled={draft.busy} onClick={() => { if (!draft.dirty || window.confirm(t("重新载入会放弃当前草稿，确定继续？"))) void draft.reload(); }}><RotateCcw size={15} />{t(draft.conflict ? "重新载入" : "重试读取")}</button></div> : null}
    {draft.validation && !draft.validation.valid ? <ul className="global-settings-error" role="alert">{draft.validation.issues.map((issue) => <li key={`${issue.field}-${issue.code}-${issue.message}`}><code>{issue.field || "settings"}</code>: {issue.message}</li>)}</ul> : null}
    <div ref={bar} className="settings-save-bar" role="status" aria-live="polite">
      {saving ? <span><Loader2 size={14} className="settings-spin" />{zh ? "保存中…" : "Saving…"}</span>
        : draft.dirty ? <><span>{zh ? "有未保存的修改" : "Unsaved changes"}</span>
          <button type="button" disabled={draft.busy} onClick={discard}>{zh ? "放弃" : "Discard"}</button>
          <button type="button" className="primary" disabled={draft.busy || !draft.doc || draft.conflict} onClick={() => void draft.save()}><Save size={14} />{t("保存更改")}</button></>
          : justSaved ? <span><Check size={14} />{savedText ?? (zh ? "已保存，从下一次任务开始生效。" : "Saved. Applies from the next task.")}</span> : null}
    </div>
  </>;
}
