import { useCallback, useEffect, useState } from "react";
import { RefreshCw } from "lucide-react";
import { getDesktopServiceBridge } from "../desktopServiceBridge";
import type { GatewayTraffic } from "./GatewayTrafficPanel";
import { useGatewayText } from "./gatewayCopy";
import "./gatewaySettings.css";

export type UsageRange = "today" | "7d" | "30d";
export type UsageBucket = { start: string; requests: number; failed: number; input_tokens: number; output_tokens: number };
export type GatewayQuota = {
  route: string; provider: string; label?: string; free_tier?: boolean; usage?: number; limit?: number; limit_remaining?: number;
  free_daily_limit?: number; free_used?: number; used_today: number; error?: string;
};
export type UsageView = { range: UsageRange; step: "hour" | "day"; summary: GatewayTraffic; buckets: UsageBucket[]; quotas: GatewayQuota[] };
type UsageBridge = { GetGatewayUsage: (range: UsageRange) => Promise<UsageView> };

function usageBridge(): UsageBridge | null {
  const app = getDesktopServiceBridge() as unknown as Partial<UsageBridge> | null;
  return app?.GetGatewayUsage ? app as UsageBridge : null;
}

const RANGES: Array<{ id: UsageRange; label: string }> = [{ id: "today", label: "今天" }, { id: "7d", label: "7 天" }, { id: "30d", label: "30 天" }];
const POLL_MS = 10000;

export function formatTokens(n: number): string {
  return n >= 1_000_000 ? `${(n / 1_000_000).toFixed(1)}M` : n >= 1000 ? `${(n / 1000).toFixed(1)}K` : String(n);
}

function bucketLabel(b: UsageBucket, step: "hour" | "day"): string {
  const d = new Date(b.start);
  return step === "hour" ? `${String(d.getHours()).padStart(2, "0")}:00` : `${d.getMonth() + 1}/${d.getDate()}`;
}

/** Round the axis maximum up to 1, 2 or 5 times a power of ten; at least 10, so an empty chart has three different ticks. */
export function niceMax(value: number): number {
  if (value <= 10) return 10;
  const power = 10 ** Math.floor(Math.log10(value));
  return [1, 2, 5, 10].map((m) => m * power).find((m) => m >= value) ?? 10 * power;
}

function UsageChart({ buckets, step }: { buckets: UsageBucket[]; step: "hour" | "day" }) {
  const t = useGatewayText();
  const [hover, setHover] = useState<number | null>(null);
  const width = 720;
  const height = 200;
  const pad = { top: 12, right: 8, bottom: 24, left: 44 };
  const plotW = width - pad.left - pad.right;
  const plotH = height - pad.top - pad.bottom;
  const max = niceMax(Math.max(0, ...buckets.map((b) => b.input_tokens + b.output_tokens)));
  const slot = plotW / Math.max(buckets.length, 1);
  const barW = Math.max(3, Math.min(24, slot * 0.6));
  const y = (v: number) => (v / max) * plotH;
  const every = step === "hour" ? 3 : buckets.length > 10 ? 5 : 1;
  const active = hover === null ? null : buckets[hover];
  return <figure className="gateway-chart">
    <div className="gateway-legend" aria-hidden="true">
      <span><i className="gateway-swatch gateway-swatch-in" />{t("输入 Token")}</span>
      <span><i className="gateway-swatch gateway-swatch-out" />{t("输出 Token")}</span>
    </div>
    <div className="gateway-plot">
    <svg viewBox={`0 0 ${width} ${height}`} role="img" aria-label={t("Token 用量图")}>
      {[0, 0.5, 1].map((f) => <g key={f}>
        <line className="gateway-grid" x1={pad.left} x2={width - pad.right} y1={pad.top + plotH - f * plotH} y2={pad.top + plotH - f * plotH} />
        <text className="gateway-axis" x={pad.left - 6} y={pad.top + plotH - f * plotH + 4} textAnchor="end">{formatTokens(Math.round(f * max))}</text>
      </g>)}
      {buckets.map((b, i) => {
        const x = pad.left + i * slot + (slot - barW) / 2;
        const base = pad.top + plotH;
        const hin = y(b.input_tokens);
        const hout = y(b.output_tokens);
        const gap = hin > 0 && hout > 0 ? 2 : 0;
        return <g key={b.start}>
          {hin > 0 && <rect className="gateway-bar-in" x={x} y={base - hin} width={barW} height={hin} rx={2} />}
          {hout > 0 && <rect className="gateway-bar-out" x={x} y={base - hin - gap - hout} width={barW} height={hout} rx={2} />}
          {i % every === 0 && <text className="gateway-axis" x={x + barW / 2} y={height - 6} textAnchor="middle">{bucketLabel(b, step)}</text>}
        </g>;
      })}
    </svg>
    <div className="gateway-hits" style={{ left: `${(pad.left / width) * 100}%`, right: `${(pad.right / width) * 100}%`, top: `${(pad.top / height) * 100}%`, bottom: `${(pad.bottom / height) * 100}%` }}>
      {buckets.map((b, i) => <button type="button" key={b.start} data-index={i}
        aria-label={`${bucketLabel(b, step)} · ${t("输入 Token")} ${b.input_tokens} · ${t("输出 Token")} ${b.output_tokens} · ${t("请求")} ${b.requests}`}
        onMouseEnter={() => setHover(i)} onMouseLeave={() => setHover((h) => h === i ? null : h)} onFocus={() => setHover(i)} onBlur={() => setHover((h) => h === i ? null : h)} />)}
    </div>
    {active && <div className="gateway-tooltip" role="status" style={{ left: `${((pad.left + (hover ?? 0) * slot + slot / 2) / width) * 100}%` }}>
      <strong>{bucketLabel(active, step)}</strong>
      <span><i className="gateway-swatch gateway-swatch-in" />{t("输入 Token")} {formatTokens(active.input_tokens)}</span>
      <span><i className="gateway-swatch gateway-swatch-out" />{t("输出 Token")} {formatTokens(active.output_tokens)}</span>
      <span>{t("请求")} {active.requests}{active.failed ? ` · ${active.failed} ${t("失败")}` : ""}</span>
    </div>}
    </div>
  </figure>;
}

function QuotaCard({ quota }: { quota: GatewayQuota }) {
  const t = useGatewayText();
  const limit = quota.free_daily_limit ?? 0;
  // The provider's own count covers every client of the key; without it, only gateway requests are known.
  const official = quota.free_used !== undefined;
  const used = official ? quota.free_used ?? 0 : quota.used_today;
  return <article className="gateway-quota" data-route={quota.route}>
    <header><strong>{quota.provider}</strong><span className="gateway-muted">{quota.route}</span>
      {quota.free_tier !== undefined && <span className="gateway-tag">{quota.free_tier ? t("免费层") : t("已充值")}</span>}</header>
    {quota.error ? <p className="global-settings-error">{t("读取额度失败")}：{quota.error}</p> : <>
      {limit > 0 && <div className="gateway-meter-row">
        <span>{t(official ? "今天已用的免费请求" : "今天经网关用掉的免费请求")}</span><strong>{used} / {limit}</strong>
        <meter className="gateway-meter" min={0} max={limit} value={Math.min(used, limit)} aria-label={t(official ? "今天已用的免费请求" : "今天经网关用掉的免费请求")} />
        {official && <small className="gateway-muted">{t("供应商官方统计，含所有使用这个 Key 的客户端；其中经网关")} {quota.used_today}</small>}
      </div>}
      <dl className="gateway-quota-facts">
        <dt>{t("累计花费")}</dt><dd>{quota.usage !== undefined ? `$${quota.usage.toFixed(4)}` : "—"}</dd>
        <dt>{t("额度上限")}</dt><dd>{quota.limit !== undefined ? `$${quota.limit}` : t("不限")}</dd>
        {quota.limit_remaining !== undefined && <><dt>{t("剩余")}</dt><dd>${quota.limit_remaining.toFixed(4)}</dd></>}
      </dl>
    </>}
  </article>;
}

export function GatewayUsagePanel({ onOpenTraffic }: { onOpenTraffic?: () => void }) {
  const t = useGatewayText();
  const bridge = usageBridge();
  const [range, setRange] = useState<UsageRange>("today");
  const [view, setView] = useState<UsageView | null>(null);
  const [error, setError] = useState("");
  const [asTable, setAsTable] = useState(false);

  const refresh = useCallback(async () => {
    if (!bridge) return;
    try { setView(await bridge.GetGatewayUsage(range)); setError(""); } catch (e) { setError(String(e)); }
  }, [bridge, range]);
  useEffect(() => {
    void refresh();
    if (range !== "today") return;
    const timer = window.setInterval(() => { if (!document.hidden) void refresh(); }, POLL_MS);
    return () => window.clearInterval(timer);
  }, [refresh, range]);

  if (!bridge) return <section className="gateway-panel"><p className="gateway-muted">{t("网关运行在桌面端里，请在牛马桌面版中查看。")}</p></section>;
  const s = view?.summary;
  const totalTokens = (s?.input_tokens ?? 0) + (s?.output_tokens ?? 0);

  return <section className="gateway-panel gateway-usage" aria-label={t("用量")}>
    <div className="gateway-section-head">
      <fieldset className="ui-segmented" aria-label={t("时间范围")}>
        {RANGES.map((r) => <button type="button" key={r.id} aria-pressed={range === r.id} onClick={() => setRange(r.id)}>{t(r.label)}</button>)}
      </fieldset>
      <button type="button" className="gateway-icon" aria-label={t("刷新")} onClick={() => void refresh()}><RefreshCw size={14} /></button>
    </div>
    <p className="gateway-muted">{t("只统计经过网关的请求；牛马自己的对话用量在「服务观测」里。")}{onOpenTraffic && <button type="button" className="gateway-link" onClick={onOpenTraffic}>{t("查看每个请求")}</button>}</p>
    {error && <p className="global-settings-error" role="alert">{error}</p>}
    {!view ? <p role="status">{t("正在读取…")}</p> : <>
      {view.quotas.length > 0 && <div className="gateway-quotas">{view.quotas.map((q) => <QuotaCard key={q.route} quota={q} />)}</div>}
      <dl className="gateway-stats">
        <div><dt>{t("请求")}</dt><dd>{s?.requests ?? 0}</dd></div>
        <div><dt>{t("失败")}</dt><dd className={s?.failed ? "gateway-bad" : undefined}>{s?.failed ?? 0}</dd></div>
        <div><dt>{t("输入 Token")}</dt><dd>{formatTokens(s?.input_tokens ?? 0)}</dd></div>
        <div><dt>{t("输出 Token")}</dt><dd>{formatTokens(s?.output_tokens ?? 0)}</dd></div>
      </dl>
      <div className="gateway-section-head">
        <h4>{t("Token 用量")}</h4>
        <fieldset className="ui-segmented" aria-label={t("显示方式")}>
          <button type="button" aria-pressed={!asTable} onClick={() => setAsTable(false)}>{t("图表")}</button>
          <button type="button" aria-pressed={asTable} onClick={() => setAsTable(true)}>{t("表格")}</button>
        </fieldset>
      </div>
      {asTable ? <div className="settings-table-wrap"><table className="gateway-table gateway-bucket-table">
        <thead><tr><th>{t("时间")}</th><th>{t("请求")}</th><th>{t("失败")}</th><th>{t("输入 Token")}</th><th>{t("输出 Token")}</th></tr></thead>
        <tbody>{view.buckets.map((b) => <tr key={b.start}><td>{bucketLabel(b, view.step)}</td><td>{b.requests}</td><td>{b.failed}</td><td>{b.input_tokens}</td><td>{b.output_tokens}</td></tr>)}</tbody>
      </table></div> : <UsageChart buckets={view.buckets} step={view.step} />}

      <div className="gateway-breakdowns">
        <section aria-label={t("按路由")}>
          <h4>{t("按路由")}</h4>
          {s && s.routes.length > 0 ? <table className="gateway-table">
            <thead><tr><th>{t("路由")}</th><th>{t("应答")}</th><th>{t("失败或跳过")}</th><th>Token</th><th>{t("占比")}</th></tr></thead>
            <tbody>{s.routes.map((r) => {
              const tokens = r.input_tokens + r.output_tokens;
              return <tr key={r.route}><td>{r.route}</td><td>{r.answered}</td><td className={r.failed ? "gateway-bad" : undefined}>{r.failed}</td><td>{formatTokens(tokens)}</td><td>{totalTokens ? `${Math.round((tokens / totalTokens) * 100)}%` : "—"}</td></tr>;
            })}</tbody>
          </table> : <p className="gateway-muted">{t("这段时间没有请求。")}</p>}
        </section>
        <section aria-label={t("按来源")}>
          <h4>{t("按来源")}</h4>
          {s && s.agents.length > 0 ? <table className="gateway-table">
            <thead><tr><th>{t("来自")}</th><th>{t("请求")}</th><th>{t("失败")}</th></tr></thead>
            <tbody>{s.agents.map((a) => <tr key={a.agent}><td>{a.agent === "unknown" ? t("未知") : a.agent}</td><td>{a.requests}</td><td className={a.failed ? "gateway-bad" : undefined}>{a.failed}</td></tr>)}</tbody>
          </table> : <p className="gateway-muted">{t("这段时间没有请求。")}</p>}
        </section>
      </div>
    </>}
  </section>;
}
