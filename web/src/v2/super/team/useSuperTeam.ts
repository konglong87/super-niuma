import { useCallback, useEffect, useRef, useState } from "react";
import { missing, teamError, type TeamBridge, type TeamError } from "./teamClient";
import { TEAM_LIMITS, type AuditItem, type MemoryView, type PromptView, type TaskDetail, type TaskView, type TeamSnapshot } from "./teamTypes";

export type TeamData = {
  snapshot: TeamSnapshot | null;
  tasks: TaskView[];
  pendingTasks: TaskView[];
  waitingTexts: Record<string, string>;
  waitingTruncated: Record<string, boolean>;
  memories: MemoryView[];
  prompts: PromptView[];
  audit: AuditItem[];
  auditNext: string;
  detail: TaskDetail | null;
};
const EMPTY: TeamData = { snapshot: null, tasks: [], pendingTasks: [], waitingTexts: {}, waitingTruncated: {}, memories: [], prompts: [], audit: [], auditNext: "", detail: null };
type Session = { active: boolean; mutating: boolean; revision: number; refresh: () => void; pause: () => void };

const auditKey = (item: AuditItem) => `${item.at}|${item.kind}|${item.task_id ?? ""}|${item.actor ?? ""}|${item.summary}`;
function mergeAudit(first: AuditItem[], previous: AuditItem[]): AuditItem[] {
  const seen = new Set<string>();
  return [...first, ...previous].filter((item) => { const key = auditKey(item); if (seen.has(key)) return false; seen.add(key); return true; })
    .sort((a, b) => (a.at < b.at ? 1 : a.at > b.at ? -1 : 0));
}
const list = <T,>(value: unknown): T[] => (Array.isArray(value) ? (value as T[]) : []);

export function useSuperTeam(bridge: TeamBridge | null, active = true) {
  const [data, setData] = useState<TeamData>(EMPTY);
  const [error, setError] = useState<TeamError | null>(null);
  const [pollError, setPollError] = useState(false);
  const [busy, setBusy] = useState(false);
  const [loading, setLoading] = useState(false);
  const [taskFilter, setTaskFilter] = useState("");
  const [selectedID, setSelectedID] = useState("");
  const session = useRef<Session | null>(null);
  const params = useRef({ taskFilter, selectedID });
  const deeper = useRef(false);
  const submitKeys = useRef(new Map<string, string>());
  const visible = useRef(active);

  // Hidden pages keep their state but run no timers; showing polls at once.
  useEffect(() => {
    const update = () => {
      const next = active && !(typeof document !== "undefined" && document.hidden);
      if (visible.current === next) return;
      visible.current = next;
      if (next) session.current?.refresh(); else session.current?.pause();
    };
    update();
    document.addEventListener("visibilitychange", update);
    return () => document.removeEventListener("visibilitychange", update);
  }, [active]);

  useEffect(() => {
    params.current = { taskFilter, selectedID };
    session.current?.refresh();
  }, [taskFilter, selectedID]);

  useEffect(() => {
    const current: Session = { active: true, mutating: false, revision: 0, refresh: () => {}, pause: () => {} };
    session.current = current;
    submitKeys.current.clear();
    deeper.current = false;
    setData(EMPTY); setError(null); setPollError(false); setBusy(false);
    setLoading(typeof bridge?.GetSuperTeam === "function");
    let timer: ReturnType<typeof setTimeout> | undefined;
    let reading = false;
    let queued = false;
    const live = () => current.active && session.current === current;
    const polling = () => live() && visible.current;

    async function load() {
      if (!bridge || typeof bridge.GetSuperTeam !== "function") return;
      const { taskFilter: filter, selectedID: selected } = params.current;
      const revision = current.revision;
      const call = <T,>(fn: (() => Promise<T>) | undefined): Promise<T> => (fn ? fn() : missing());
      const [team, tasks, pending, memories, prompts, audit, detail] = await Promise.allSettled([
        bridge.GetSuperTeam(),
        call(bridge.ListSuperTasks && (() => bridge.ListSuperTasks!(filter ? [filter] : [], TEAM_LIMITS.tasks))),
        call(bridge.ListSuperTasks && (() => bridge.ListSuperTasks!(["blocked", "waiting"], TEAM_LIMITS.tasks))),
        call(bridge.ListSuperMemories && (() => bridge.ListSuperMemories!("candidate"))),
        call(bridge.ListSuperPrompts && (() => bridge.ListSuperPrompts!())),
        call(bridge.GetSuperAudit && (() => bridge.GetSuperAudit!("", TEAM_LIMITS.auditPage))),
        selected ? call(bridge.GetSuperTask && (() => bridge.GetSuperTask!(selected))) : Promise.resolve(null),
      ]);
      if (!live()) return;
      const waiting = list<TaskView>(pending.status === "fulfilled" ? pending.value : []).filter((task) => task.state === "waiting").slice(0, TEAM_LIMITS.waitingDetails);
      const texts: Record<string, string> = {};
      const truncated: Record<string, boolean> = {};
      if (bridge.GetSuperTask) {
        await Promise.all(waiting.map(async (task) => {
          try { const found = await bridge.GetSuperTask!(task.id); texts[task.id] = found.text; truncated[task.id] = found.text_truncated === true; } catch { /* the card still shows the title */ }
        }));
      }
      if (!live() || current.mutating || revision !== current.revision) return;
      const failed = [team, tasks, pending, memories, prompts, audit, detail].some((result) => result.status === "rejected"
        && !(result.reason instanceof Error && result.reason.message === "team method missing"));
      setData((previous) => {
        const next = { ...previous };
        if (team.status === "fulfilled" && team.value && typeof team.value.ready === "boolean") next.snapshot = { ...team.value, bots: list(team.value.bots) };
        if (tasks.status === "fulfilled") next.tasks = list(tasks.value);
        if (pending.status === "fulfilled") { next.pendingTasks = list(pending.value); next.waitingTexts = texts; next.waitingTruncated = truncated; }
        if (memories.status === "fulfilled") next.memories = list(memories.value);
        if (prompts.status === "fulfilled") next.prompts = list(prompts.value);
        if (audit.status === "fulfilled" && audit.value) {
          const first = list<AuditItem>(audit.value.items);
          next.audit = deeper.current ? mergeAudit(first, previous.audit) : first;
          if (!deeper.current) next.auditNext = audit.value.next ?? "";
        }
        if (detail.status === "fulfilled") next.detail = detail.value && detail.value.task?.id === selected ? detail.value : null;
        else if (!selected) next.detail = null;
        return next;
      });
      setPollError(failed || team.status === "rejected");
    }
    async function poll() {
      if (!polling() || typeof bridge?.GetSuperTeam !== "function") return;
      if (reading || current.mutating) { queued = true; return; }
      if (timer) clearTimeout(timer);
      reading = true; queued = false;
      try { await load(); } catch { if (live()) setPollError(true); }
      reading = false;
      if (live()) setLoading(false);
      if (polling()) timer = setTimeout(() => void poll(), queued && !current.mutating ? 0 : TEAM_LIMITS.pollMS);
    }
    current.refresh = () => { void poll(); };
    current.pause = () => { if (timer) clearTimeout(timer); timer = undefined; };
    void poll();
    return () => { current.active = false; if (timer) clearTimeout(timer); };
  }, [bridge]);

  // Runs one write. A conflict or an unknown item always ends in a fresh read.
  const act = useCallback(async (action: () => Promise<unknown>): Promise<boolean> => {
    const current = session.current;
    if (!current?.active || current.mutating) return false;
    current.mutating = true; current.revision++;
    setBusy(true); setError(null);
    try {
      await action();
      return true;
    } catch (failure) {
      if (current.active && session.current === current) setError(teamError(failure));
      return false;
    } finally {
      current.mutating = false; current.revision++;
      if (current.active && session.current === current) { setBusy(false); current.refresh(); }
    }
  }, []);

  const loadMoreAudit = useCallback(async () => {
    const current = session.current;
    if (!current?.active || typeof bridge?.GetSuperAudit !== "function" || !data.auditNext) return;
    try {
      const page = await bridge.GetSuperAudit(data.auditNext, TEAM_LIMITS.auditPage);
      if (!current.active || session.current !== current) return;
      deeper.current = true;
      setData((previous) => ({ ...previous, audit: mergeAudit(previous.audit, list<AuditItem>(page.items)), auditNext: page.next ?? "" }));
    } catch (failure) { if (current.active && session.current === current) setError(teamError(failure)); }
  }, [bridge, data.auditNext]);

  // Reuses one key while an attempt is unresolved so a retry after a timeout stays idempotent.
  const submitKey = useCallback((identity: string) => {
    const key = submitKeys.current.get(identity) ?? crypto.randomUUID();
    submitKeys.current.set(identity, key);
    return { key, settle: () => { if (submitKeys.current.get(identity) === key) submitKeys.current.delete(identity); } };
  }, []);

  const refresh = useCallback(() => session.current?.refresh(), []);
  return { data, error, pollError, busy, loading, taskFilter, setTaskFilter, selectedID, setSelectedID, act, refresh, loadMoreAudit, submitKey };
}
