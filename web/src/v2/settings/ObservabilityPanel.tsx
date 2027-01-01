import { RefreshCw } from "lucide-react";
import { useCallback, useEffect, useState, type JSX } from "react";
import { getStatus, listTelemetry, listTenantUsageDaily } from "../../lib/api";
import type { IdentityConfig, ServerStatus, TelemetryRecord, TenantUsageDaily } from "../../lib/types";
import { useI18n } from "../../lib/i18n";

type Props = { identity: IdentityConfig };
type Snapshot = { status: ServerStatus | null; events: TelemetryRecord[]; daily: TenantUsageDaily[] };

const EMPTY: Snapshot = { status: null, events: [], daily: [] };

// Plain names for the events people meet most; anything else shows its own name.
const EVENT_NAMES: Record<string, readonly [string, string]> = {
  "api.request": ["接口请求", "API request"],
  "model.request": ["模型调用", "Model call"],
  "agent.model.request": ["模型调用", "Model call"],
  "tool.execution": ["工具执行", "Tool run"],
  "agent.tool.execution": ["工具执行", "Tool run"],
  "query.run": ["任务运行", "Task run"],
  "agent.run": ["智能体运行", "Agent run"],
  "goal.turn": ["目标推进", "Goal step"],
  "session.recap": ["会话小结", "Session recap"],
  "mobile.chat.stream": ["手机对话", "Mobile chat"],
  "permission.decision": ["权限判断", "Permission decision"],
};
const BAD = new Set(["error", "failed", "failure", "timeout", "rejected"]);
const GOOD = new Set(["ok", "success", "succeeded", "completed", "finished"]);

/** "api.request.finished" belongs to "api.request"; its last word says which stage was recorded. */
export function describeEvent(name: string, zh: boolean): string {
  const known = EVENT_NAMES[name] ?? EVENT_NAMES[name.replace(/\.[^.]+$/, "")];
  return known ? known[zh ? 0 : 1] : name;
}

export function ObservabilityPanel({ identity }: Props): JSX.Element {
  const { language } = useI18n();
  const zh = language === "zh";
  const [snapshot, setSnapshot] = useState<Snapshot>(EMPTY);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [all, setAll] = useState(false);

  const refresh = useCallback(async (): Promise<void> => {
    setLoading(true);
    setError("");
    try {
      const [status, events, daily] = await Promise.all([getStatus(identity), listTelemetry(identity), listTenantUsageDaily(identity)]);
      setSnapshot({ status, events, daily });
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : (zh ? "读取运行状态失败" : "Unable to read service health"));
    } finally {
      setLoading(false);
    }
  }, [identity, zh]);

  useEffect(() => { void refresh(); }, [refresh]);

  const healthy = snapshot.status ? snapshot.status.ok !== false : null;
  const number = new Intl.NumberFormat(zh ? "zh-CN" : "en-US");
  const sum = (key: "request_count" | "total_tokens"): string => number.format(snapshot.daily.reduce((total, day) => total + (day[key] ?? 0), 0));
  const days = new Set(snapshot.daily.map((day) => day.usage_date)).size;
  const span = days ? (zh ? `最近 ${days} 天` : `last ${days} day${days > 1 ? "s" : ""}`) : (zh ? "暂无记录" : "no records");
  // Starts repeat what the finish says, and this page's own successful reads would bury everything else.
  const events = snapshot.events.filter((event) => all || (event.status !== "started" && !(event.name?.startsWith("api.request") && GOOD.has(event.status ?? ""))));
  const time = (event: TelemetryRecord): string => {
    const at = new Date(event.occurred_at || event.created_at || "");
    return Number.isNaN(at.getTime()) ? "—" : at.toLocaleString(zh ? "zh-CN" : "en-US", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", second: "2-digit" });
  };
  const outcome = (event: TelemetryRecord): JSX.Element | null => {
    const value = String(event.status || event.category || "");
    if (!value) return null;
    return <span className={`settings-state${GOOD.has(value) ? " is-on" : BAD.has(value) ? " is-bad" : ""}`}>{GOOD.has(value) ? (zh ? "成功" : "OK") : BAD.has(value) ? (zh ? "失败" : "Failed") : value === "started" ? (zh ? "开始" : "Started") : value}</span>;
  };
  const empty = (text: string): JSX.Element => <p className="observability-empty">{loading ? (zh ? "正在读取…" : "Reading…") : text}</p>;

  return <div className="observability-panel">
    {error ? <p className="settings-error" role="alert">{error}</p> : null}
    <div className="settings-toolbar">
      <span className={`settings-state observability-health${healthy === null ? "" : healthy ? " is-on" : " is-bad"}`} role="status">{healthy === null ? (loading ? (zh ? "正在检查…" : "Checking…") : (zh ? "状态未知" : "Unknown")) : healthy ? (zh ? "服务正常" : "Service is healthy") : (zh ? "服务异常" : "Service has a problem")}</span>
      <button type="button" onClick={() => void refresh()} disabled={loading}><RefreshCw size={15} />{loading ? (zh ? "读取中…" : "Reading…") : (zh ? "刷新" : "Refresh")}</button>
    </div>
    <dl className="settings-stats">
      <div><dt>{zh ? "对话请求" : "Chat requests"}</dt><dd>{sum("request_count")}</dd><small>{span}</small></div>
      <div><dt>{zh ? "Token 用量" : "Tokens"}</dt><dd>{sum("total_tokens")}</dd><small>{span}</small></div>
    </dl>
    <section><h3 className="settings-subtitle">{zh ? "每日用量" : "Daily usage"}</h3>{snapshot.daily.length ? <div className="settings-table-wrap"><table><thead><tr><th>{zh ? "日期" : "Date"}</th><th>{zh ? "模型" : "Model"}</th><th>{zh ? "请求" : "Requests"}</th><th>Token</th></tr></thead><tbody>{snapshot.daily.slice(0, 12).map((record, index) => <tr key={`${record.id ?? "day"}-${index}`}><td>{record.usage_date || "—"}</td><td>{record.model || "—"}</td><td>{record.request_count ?? "—"}</td><td>{record.total_tokens === undefined ? "—" : number.format(record.total_tokens)}</td></tr>)}</tbody></table></div> : empty(zh ? "还没有用量记录。" : "No usage recorded yet.")}</section>
    <section>
      <div className="observability-heading"><h3 className="settings-subtitle">{zh ? "最近的运行记录" : "Recent activity"}</h3><label><input type="checkbox" role="switch" aria-checked={all} checked={all} onChange={(event) => setAll(event.target.checked)} />{zh ? "显示全部" : "Show everything"}</label></div>
      {events.length ? <ul className="observability-list">{events.slice(0, 12).map((record, index) => <li key={`${record.id ?? "event"}-${index}`}><strong title={record.name}>{describeEvent(record.name || "", zh) || (zh ? "未命名事件" : "Unnamed event")}</strong>{outcome(record)}<time>{time(record)}</time></li>)}</ul> : empty(zh ? "最近没有模型调用、工具执行或出错的记录。" : "No recent model calls, tool runs or errors.")}
    </section>
  </div>;
}
