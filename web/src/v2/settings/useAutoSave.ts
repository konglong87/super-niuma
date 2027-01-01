import { useCallback, useEffect, useRef, useState } from "react";
import type { GlobalSettingsDraft, SettingsPath } from "./globalSettingsDraft";

/**
 * For switches, menus and sliders: a change saves itself after a short pause. Pass `auto` to a control
 * in place of the draft. When another page has unfinished edits in the shared draft, the change only
 * joins them and waits for Save, so nothing is saved that the user did not finish.
 */
export function useAutoSave(draft: GlobalSettingsDraft, delay = 400): { auto: GlobalSettingsDraft; pending: boolean } {
  const latest = useRef(draft);
  latest.current = draft;
  const queue = useRef<Array<[SettingsPath, unknown]>>([]);
  const armed = useRef(false);
  const saving = useRef(false);
  const [changes, setChanges] = useState(0);

  const setField = useCallback((path: SettingsPath, value: unknown): void => {
    const current = latest.current;
    if (!current.dirty || saving.current) armed.current = true;
    // The draft drops edits while a request is running; keep them for right after.
    if (current.busy) queue.current.push([path, value]);
    else current.setField(path, value);
    setChanges((count) => count + 1);
  }, []);

  // biome-ignore lint/correctness/useExhaustiveDependencies: draft.raw and changes restart the pause after each edit.
  useEffect(() => {
    if (draft.busy) return;
    if (queue.current.length) {
      const edits = queue.current;
      queue.current = [];
      for (const [path, value] of edits) draft.setField(path, value);
      setChanges((count) => count + 1);
      return;
    }
    if (!draft.dirty) { armed.current = false; return; }
    if (!armed.current) return;
    const timer = window.setTimeout(() => {
      armed.current = false;
      saving.current = true;
      void latest.current.save().finally(() => { saving.current = false; });
    }, delay);
    return () => window.clearTimeout(timer);
  }, [changes, draft.busy, draft.raw, delay]);

  return { auto: { ...draft, setField }, pending: armed.current && draft.dirty };
}
