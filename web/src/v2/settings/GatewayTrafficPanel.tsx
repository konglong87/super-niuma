import { useCallback, useEffect, useState } from "react";
import { ArrowRight, ChevronDown, ChevronRight, RefreshCw } from "lucide-react";
import { getDesktopServiceBridge } from "../desktopServiceBridge";
import type { GatewayDecision, GatewayView } from "./GatewayPanel";
import { useGatewayText } from "./gatewayCopy";
import "./gatewaySettings.css";

export type TrafficRange = "live" | "today" | "7d" | "30d";
export type GatewayTraffic = {
  requests: number; rerouted: number; failed: number; input_tokens: number; output_tokens: number; average_ms: number;
  agents: Array<{ agent: string; requests: number; failed: number }>;
  routes: Array<{ route: string; answered: number; failed: number; input_tokens: number; output_tokens: number }>;
};
export type TrafficView = { range: TrafficRange; summary: GatewayTraffic; decisions: GatewayDecision[]; truncated?: boolean };
type TrafficBridge = { GetGatewayTraffic: (range: TrafficRange) => Promise<TrafficView>; GetGateway: () => Promise<GatewayView> };

function trafficBridge(): TrafficBridge | null {
  const app = getDesktopServiceBridge() as unknown as Partial<TrafficBridge> | null;
  return app?.GetGatewayTraffic && app.GetGateway ? app as TrafficBridge : null;
}

const RANGES: Array<{ id: TrafficRange; label: string }> = [
  { id: "live", label: "实时" }, { id: "today", label: "今天" }, { id: "7d", label: "7 天" }, { id: "30d", label: "30 天" },
];
const POLL_MS = 3000;
type Filter = "all" | "rerouted" | "failed";

const failedStatus = (status: number) => status === 0 || status >= 400;

/** Plain-language reason for one attempt; the gateway records it in English. */
export function attemptReason(t: (s: string) => string, reason: string): string {
  if (reason === "answered") return t("已应答");
  if (reason === "caller went away") return t("调用方已断开");
  let m = /^upstream (\d+), trying the next route$/.exec(reason);
  if (m) return `${t("上游返回")} ${m[1]}${t("，换下一个")}`;
  m = /^skipped: cooling down for (.+)$/.exec(reason);
  if (m) return `${t("冷却中，跳过")}（${m[1]}）`;
  if (reason.startsWith("skipped: speaks")) return t("接口协议不同，跳过");
  if (reason.startsWith("skipped: route is missing")) return t("缺少 Key、地址或模型，跳过");
  m = /^no answer within (\d+)s$/.exec(reason);
  if (m) return `${m[1]} ${t("秒内没有响应，换下一个")}`;
  if (reason.startsWith("network: ")) return `${t("网络错误")}：${reason.slice(9)}`;
  if (reason.startsWith("upstream: ")) return `${t("上游出错")}：${reason.slice(10)}`;
  if (reason.startsWith("failed after answering: ")) return `${t("应答中途失败")}：${reason.slice(24)}`;
  return reason;
}

function formatTokens(n: number): string {
  return n >= 1_000_000 ? `${(n / 1_000_000).toFixed(1)}M` : n >= 1000 ? `${(n / 1000).toFixed(1)}K` : String(n);
}

export function GatewayTrafficPanel({ onOpenGateway }: { onOpenGateway?: () => void }) {
  const t = useGatewayText();
  const bridge = trafficBridge();
  const [range, setRange] = useState<TrafficRange>("today");
  const [view, setView] = useState<TrafficView | null>(null);
  const [gateway, setGateway] = useState<GatewayView | null>(null);
  const [error, setError] = useState("");
  const [filter, setFilter] = useState<Filter>("all");
  const [agent, setAgent] = useState("");
  const [open, setOpen] = useState<string | null>(null);

  const refresh = useCallback(async () => {
    if (!bridge) return;
    try {
      const [traffic, gw] = await Promise.all([bridge.GetGatewayTraffic(range), bridge.GetGateway()]);
      setView(traffic); setGateway(gw); setError("");
    } catch (e) { setError(String(e)); }
  }, [bridge, range]);
  useEffect(() => {
    void refresh();
    if (range === "7d" || range === "30d") return;
    const timer = window.setInterval(() => { if (!document.hidden) void refresh(); }, POLL_MS);
    return () => window.clearInterval(timer);
  }, [refresh, range]);

  if (!bridge) return <section className="gateway-panel"><p className="gateway-muted">{t("网关运行在桌面端里，请在牛马桌面版中查看。")}</p></section>;

  const summary = view?.summary;
  const decisions = (view?.decisions ?? []).filter((d) =>
    (filter === "all" || (filter === "rerouted" ? d.rerouted : failedStatus(d.status))) && (!agent || (d.agent || "unknown") === agent));
  const running = gateway?.status.running;

  return <section className="gateway-panel gateway-traffic" aria-label={t("网关流量")}>
    <div className="gateway-section-head">
      <fieldset className="ui-segmented" aria-label={t("时间范围")}>
        {RANGES.map((r) => <button type="button" key={r.id} aria-pressed={range === r.id} onClick={() => { setRange(r.id); setOpen(null); }}>{t(r.label)}</button>)}
      </fieldset>
      <button type="button" className="gateway-icon" aria-label={t("刷新")} onClick={() => void refresh()}><RefreshCw size={14} /></button>
    </div>
    {error && <p className="global-settings-error" role="alert">{error}</p>}
    {gateway && !running && <p className="gateway-notice">{t("网关没有在运行，其他 Agent 的请求不会出现在这里。")}{onOpenGateway && <button type="button" className="gateway-link" onClick={onOpenGateway}>{t("去开启网关")}</button>}</p>}

    {summary && <>
      <section className="gateway-flow" aria-label={t("流向")}>
        <div className="gateway-flow-column">
          <h4>{t("来自")}</h4>
          {summary.agents.length === 0 ? <p className="gateway-muted">—</p> : summary.agents.map((a) => <div key={a.agent} className="gateway-flow-item"><span>{a.agent === "unknown" ? t("未知") : a.agent}</span><span className="gateway-muted">{a.requests}{a.failed ? ` · ${a.failed} ${t("失败")}` : ""}</span></div>)}
        </div>
        <ArrowRight className="gateway-flow-arrow" size={18} aria-hidden="true" />
        <div className="gateway-flow-hub">
          <strong>{t("牛马网关")}</strong>
          <span className="gateway-muted">{gateway?.status.address ?? ""}</span>
          <span className={`gateway-state${running ? " is-on" : ""}`}>{running ? t("运行中") : t("已关闭")}</span>
        </div>
        <ArrowRight className="gateway-flow-arrow" size={18} aria-hidden="true" />
        <div className="gateway-flow-column">
          <h4>{t("路由")}</h4>
          {summary.routes.length === 0 ? <p className="gateway-muted">—</p> : summary.routes.map((r) => <div key={r.route} className="gateway-flow-item"><span>{r.route}</span><span className="gateway-muted">{r.answered} {t("次应答")}{r.failed ? <span className="gateway-bad"> · {r.failed} {t("次失败或跳过")}</span> : null}</span></div>)}
        </div>
      </section>

      <dl className="gateway-stats">
        <div><dt>{t("请求")}</dt><dd>{summary.requests}</dd></div>
        <div><dt>{t("改道")}</dt><dd>{summary.rerouted}</dd></div>
        <div><dt>{t("Agent 收到的错误")}</dt><dd className={summary.failed ? "gateway-bad" : undefined}>{summary.failed}</dd></div>
        <div><dt>{t("输入 Token")}</dt><dd>{formatTokens(summary.input_tokens)}</dd></div>
        <div><dt>{t("输出 Token")}</dt><dd>{formatTokens(summary.output_tokens)}</dd></div>
        <div><dt>{t("平均耗时")}</dt><dd>{summary.average_ms} ms</dd></div>
      </dl>
    </>}

    <div className="gateway-section-head">
      <fieldset className="ui-segmented" aria-label={t("筛选")}>
        {(["all", "rerouted", "failed"] as const).map((f) => <button type="button" key={f} aria-pressed={filter === f} onClick={() => setFilter(f)}>{t(f === "all" ? "全部" : f === "rerouted" ? "改道" : "失败")}</button>)}
      </fieldset>
      {summary && summary.agents.length > 1 && <select aria-label={t("来自")} value={agent} onChange={(e) => setAgent(e.target.value)}>
        <option value="">{t("全部来源")}</option>
        {summary.agents.map((a) => <option key={a.agent} value={a.agent}>{a.agent === "unknown" ? t("未知") : a.agent}</option>)}
      </select>}
    </div>
    {!view ? <p role="status">{t("正在读取…")}</p> : decisions.length === 0
      ? <p className="gateway-muted">{range === "live" ? t("网关启动以来还没有请求。") : t("这段时间没有请求。")}</p>
      : <div className="settings-table-wrap"><table className="gateway-table">
        <thead><tr><th aria-label={t("展开")} /><th>{t("时间")}</th><th>{t("来自")}</th><th>{t("模型")}</th><th>{t("最终路由")}</th><th>{t("状态")}</th><th>Token</th><th>{t("耗时")}</th></tr></thead>
        <tbody>{decisions.map((d) => {
          const key = `${d.at}-${d.path}-${d.model}`;
          const expanded = open === key;
          return [<tr key={key} className={`gateway-traffic-row${d.rerouted ? " is-rerouted" : ""}`} onClick={() => setOpen(expanded ? null : key)}>
            <td><button type="button" className="gateway-icon" aria-expanded={expanded} aria-label={t("查看每次尝试")}>{expanded ? <ChevronDown size={13} /> : <ChevronRight size={13} />}</button></td>
            <td>{range === "live" || range === "today" ? new Date(d.at).toLocaleTimeString() : new Date(d.at).toLocaleString()}</td>
            <td>{d.agent || "—"}</td><td><code>{d.model}</code></td>
            <td>{d.route || "—"}{d.rerouted && <span className="gateway-tag">{t("改道")}</span>}</td>
            <td className={failedStatus(d.status) ? "gateway-bad" : "gateway-good"}>{d.status || "—"}</td>
            <td>{d.input_tokens || d.output_tokens ? `${formatTokens(d.input_tokens ?? 0)} / ${formatTokens(d.output_tokens ?? 0)}` : "—"}</td>
            <td>{d.ms} ms</td>
          </tr>,
          expanded ? <tr key={`${key}-attempts`} className="gateway-attempt-row"><td /><td colSpan={7}><ol className="gateway-attempt-list">
            {d.attempts.map((a) => <li key={`${a.route}-${a.reason}-${a.ms}`}><strong>{a.route}</strong>{a.status ? <span className={failedStatus(a.status) ? "gateway-bad" : "gateway-good"}> {a.status}</span> : null}<span className="gateway-muted"> · {attemptReason(t, a.reason)}{a.ms ? ` · ${a.ms} ms` : ""}</span></li>)}
          </ol></td></tr> : null];
        })}</tbody>
      </table></div>}
    {view?.truncated && <p className="gateway-muted">{t("只显示最近 300 条。")}</p>}
  </section>;
}
