import { useCallback, useEffect, useState } from "react";
import { ArrowDown, ArrowUp, Copy, CopyPlus, GripVertical, KeyRound, Plus, Trash2, X } from "lucide-react";
import { getDesktopServiceBridge } from "../desktopServiceBridge";
import { useGatewayText } from "./gatewayCopy";
import { OrderStrip } from "./OrderStrip";
import "./gatewaySettings.css";

export type GatewayRoute = { name: string; model: string; base_url: string; protocol: string; primary?: boolean };
export type GatewayGroup = { id: string; name: string; members: string[]; disabled?: string[]; builtin?: boolean };
export type GatewayAttempt = { route: string; status?: number; reason: string; ms: number };
export type GatewayDecision = { at: string; path: string; model: string; agent?: string; route?: string; status: number; ms: number; attempts: GatewayAttempt[]; streaming?: boolean; input_tokens?: number; output_tokens?: number; rerouted?: boolean };
export type GatewaySettings = { enabled: boolean; port?: number; key?: string; cooldown_seconds?: number; first_byte_timeout_seconds?: number; groups?: GatewayGroup[] };
export type GatewayView = {
  settings: GatewaySettings; status: { running: boolean; address: string; error?: string }; base_url: string;
  routes: GatewayRoute[]; groups: GatewayGroup[]; free_first: GatewayGroup; recent: GatewayDecision[]; requests: number; failures: number;
};
type GatewayBridge = {
  GetGateway: () => Promise<GatewayView>;
  SaveGateway: (settingsJSON: string) => Promise<GatewayView>;
  ResetGatewayKey: () => Promise<GatewayView>;
};

/** The gateway lives in the desktop process; the plain web UI has no bridge to it. */
export function gatewayBridge(): GatewayBridge | null {
  const app = getDesktopServiceBridge() as unknown as Partial<GatewayBridge> | null;
  return app?.GetGateway && app.SaveGateway && app.ResetGatewayKey ? app as GatewayBridge : null;
}

const COOLDOWNS = [0, 30, 60, 120] as const;
const TIMEOUTS = [0, 30, 60, 120] as const;
const POLL_MS = 3000;

function durationLabel(t: (s: string) => string, seconds: number, zeroLabel: string): string {
  if (seconds === 0) return t(zeroLabel);
  return seconds < 60 ? `${seconds} ${t("秒")}` : `${seconds / 60} ${t("分钟")}`;
}

/** Settings without the key: the key is never sent from the page. */
function editable(settings: GatewaySettings): GatewaySettings {
  const { key: _key, ...rest } = settings;
  return rest;
}

function slugFor(name: string, taken: Set<string>): string {
  const base = name.trim().toLowerCase().replace(/[^a-z0-9-]+/g, "-").replace(/^-+|-+$/g, "") || "group";
  let id = base;
  for (let n = 2; taken.has(id); n++) id = `${base}-${n}`;
  return id;
}

export function GatewayPanel({ onOpenTraffic }: { onOpenTraffic?: () => void } = {}) {
  const t = useGatewayText();
  const bridge = gatewayBridge();
  const [view, setView] = useState<GatewayView | null>(null);
  const [error, setError] = useState("");
  const [copied, setCopied] = useState("");
  const [showKey, setShowKey] = useState(false);
  const [client, setClient] = useState<"openai" | "claude">("openai");
  const [adding, setAdding] = useState<Record<string, string>>({});
  const [drag, setDrag] = useState<{ group: string; index: number } | null>(null);

  const refresh = useCallback(async () => {
    if (!bridge) return;
    try { setView(await bridge.GetGateway()); setError(""); } catch (e) { setError(String(e)); }
  }, [bridge]);
  useEffect(() => {
    void refresh();
    const timer = window.setInterval(() => { if (!document.hidden) void refresh(); }, POLL_MS);
    return () => window.clearInterval(timer);
  }, [refresh]);

  if (!bridge) return <section className="gateway-panel"><p className="gateway-muted">{t("网关运行在桌面端里，请在牛马桌面版中设置。")}</p></section>;
  if (!view) return <section className="gateway-panel"><p role="status">{error ? `${t("读取网关失败")}：${error}` : t("正在读取网关…")}</p></section>;

  async function save(next: GatewaySettings): Promise<void> {
    if (!bridge) return;
    try { setView(await bridge.SaveGateway(JSON.stringify(editable(next)))); setError(""); } catch (e) { setError(String(e)); }
  }
  async function resetKey(): Promise<void> {
    if (!bridge || !window.confirm(t("重置后，已接入的 Agent 要换成新 Key 才能继续使用。确定重置吗？"))) return;
    try { setView(await bridge.ResetGatewayKey()); } catch (e) { setError(String(e)); }
  }
  async function copy(label: string, text: string): Promise<void> {
    try { await navigator.clipboard.writeText(text); setCopied(label); window.setTimeout(() => setCopied(""), 1500); } catch { setError(t("复制失败，请手动选择复制。")); }
  }

  const settings = view.settings;
  const stored = settings.groups ?? [];
  const routeByName = new Map(view.routes.map((r) => [r.name, r]));
  const key = settings.key ?? "";
  const cooldown = settings.cooldown_seconds ?? 60;
  const timeout = settings.first_byte_timeout_seconds ?? 0;
  const setGroups = (groups: GatewayGroup[]) => void save({ ...settings, groups });
  const patchGroup = (id: string, patch: Partial<GatewayGroup>) => setGroups(stored.map((g) => g.id === id ? { ...g, ...patch } : g));
  const updateGroup = (id: string, members: string[]) => patchGroup(id, { members });
  function moveMember(group: GatewayGroup, from: number, to: number): void {
    if (from === to || to < 0 || to >= group.members.length) return;
    const members = [...group.members];
    const [moved] = members.splice(from, 1);
    members.splice(to, 0, moved);
    updateGroup(group.id, members);
  }
  function toggleMember(group: GatewayGroup, name: string, on: boolean): void {
    const disabled = (group.disabled ?? []).filter((m) => m !== name);
    patchGroup(group.id, { disabled: on ? disabled : [...disabled, name] });
  }
  function addGroup(template: GatewayGroup | null): void {
    const taken = new Set(view?.groups.map((g) => g.id));
    const name = template?.name ?? t("我的路由组");
    const id = template && !taken.has(template.id) ? template.id : slugFor(template?.id ?? "my-group", taken);
    setGroups([...stored, { id, name, members: template ? [...template.members] : [] }]);
  }
  const protocolNote = (route?: GatewayRoute): string => !route || route.protocol === "openai-chat-completions" ? "" : route.protocol === "openai-responses" ? t("仅 Responses") : t("网关暂不支持");
  const shownKey = showKey ? key : `${key.slice(0, 10)}…`;
  const snippetWith = (k: string) => `OPENAI_BASE_URL=${view.base_url}\nOPENAI_API_KEY=${k}\n# ${t("模型名填路由组 ID，例如")} never-stuck`;
  const snippet = snippetWith(key);
  // Claude Code adds /v1/messages itself, so its base URL has no /v1.
  const claudeWith = (k: string) => [
    `export ANTHROPIC_BASE_URL=${view.base_url.replace(/\/v1$/, "")}`,
    `export ANTHROPIC_AUTH_TOKEN=${k}`,
    "export ANTHROPIC_MODEL=never-stuck",
    "export ANTHROPIC_DEFAULT_HAIKU_MODEL=never-stuck",
    "export CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS=1",
  ].join("\n");
  const claudeSnippet = claudeWith(key);
  const statusText = view.status.error ? t("出错") : view.status.running ? t("运行中") : t("已关闭");

  return <section className="gateway-panel" aria-label={t("网关")}>
    <div className="gateway-main">
    <header className="gateway-head">
      <div>
        <h3>{t(settings.enabled ? "网关已打开" : "网关已关闭")} <span className={`gateway-state${view.status.running ? " is-on" : ""}${view.status.error ? " is-error" : ""}`}>{statusText}</span></h3>
        <p className="gateway-muted">{t("让这台电脑上的其他 Agent（Codex、Claude Code、Cursor 等）使用你配好的模型。只在本机开放，要带网关 Key。")}</p>
      </div>
      <input type="checkbox" role="switch" aria-label={t("开启网关")} aria-checked={settings.enabled} checked={settings.enabled} onChange={(e) => void save({ ...settings, enabled: e.target.checked })} />
    </header>
    {view.status.error && <p className="global-settings-error" role="alert">{view.status.error}</p>}
    {error && <p className="global-settings-error" role="alert">{error}</p>}

    <dl className="gateway-facts">
      <dt>{t("地址")}</dt>
      <dd><code>{view.base_url}</code><button type="button" className="gateway-icon" aria-label={t("复制地址")} onClick={() => void copy("url", view.base_url)}><Copy size={14} /></button>{copied === "url" && <span className="gateway-copied">{t("已复制")}</span>}</dd>
      <dt>{t("网关 Key")}</dt>
      <dd>{key ? <><code>{shownKey}</code>
        <button type="button" className="gateway-link" onClick={() => setShowKey(!showKey)}>{t(showKey ? "隐藏" : "显示")}</button>
        <button type="button" className="gateway-icon" aria-label={t("复制 Key")} onClick={() => void copy("key", key)}><Copy size={14} /></button>
        {copied === "key" && <span className="gateway-copied">{t("已复制")}</span>}
        <button type="button" className="gateway-link" onClick={() => void resetKey()}><KeyRound size={13} />{t("重置 Key")}</button></>
        : <span className="gateway-muted">{t("开启网关后自动生成")}</span>}</dd>
      <dt>{t("端口")}</dt>
      <dd><input className="gateway-port" type="number" min={1024} max={65535} defaultValue={settings.port || 15721} aria-label={t("端口")}
        onBlur={(e) => { const port = Number(e.target.value); if (port && port !== (settings.port || 15721)) void save({ ...settings, port }); }} /></dd>
    </dl>
    </div>

    <section className="gateway-section">
      <div className="gateway-section-head"><h4>{t("接入其他 Agent")}</h4>
        <fieldset className="ui-segmented" aria-label={t("接入其他 Agent")}><button type="button" aria-pressed={client === "openai"} onClick={() => setClient("openai")}>Codex · OpenCode · Cursor</button><button type="button" aria-pressed={client === "claude"} onClick={() => setClient("claude")}>Claude Code</button></fieldset></div>
      <p className="gateway-muted">{t(client === "openai" ? "在 Agent 里填这个地址和 Key，模型名填路由组 ID 或路由名。支持 Chat Completions 和 Responses。" : "在终端执行下面几行后再启动 claude。这个终端里的 Claude Code 会改用网关，不再用你的 Claude 订阅登录；关掉终端即恢复。")}</p>
      <div className="gateway-code"><pre className="gateway-snippet">{client === "openai" ? snippetWith(shownKey) : claudeWith(shownKey)}</pre>
        <button type="button" onClick={() => void copy("snippet", client === "openai" ? snippet : claudeSnippet)}><Copy size={14} />{copied === "snippet" ? t("已复制") : t("复制配置")}</button></div>
    </section>

    <section className="gateway-section">
      <div className="gateway-section-head">
        <h4>{t("路由组")}</h4>
        <div className="gateway-actions">
          {!view.groups.some((g) => g.id === view.free_first.id) && <button type="button" onClick={() => addGroup(view.free_first)}><Plus size={14} />{t("添加「免费优先」")}</button>}
          <button type="button" onClick={() => addGroup(null)}><Plus size={14} />{t("新建空组")}</button>
        </div>
      </div>
      <p className="gateway-muted">{t("一个组按顺序尝试成员：前一个限流、报错或超时，在还没输出任何内容前自动换下一个。")}</p>
      {view.groups.map((group) => {
        const custom = !group.builtin;
        const off = new Set(group.disabled ?? []);
        const candidates = view.routes.filter((r) => !group.members.includes(r.name));
        return <article key={group.id} className="gateway-group" data-group={group.id}>
          <header>
            {custom
              ? <input key={`${group.id}-${group.name}`} className="gateway-group-name" aria-label={t("路由组名称")} defaultValue={group.name}
                  onBlur={(e) => { const name = e.target.value.trim(); if (name && name !== group.name) patchGroup(group.id, { name }); else e.target.value = group.name; }}
                  onKeyDown={(e) => { if (e.key === "Enter") e.currentTarget.blur(); }} />
              : <strong>{t(group.name)}</strong>}
            <code className="gateway-id" title={t("模型名")}>{group.id}</code>
            {group.builtin ? <>
              <span className="gateway-muted">{t("自动：跟随主模型和备用链")}</span>
              <button type="button" className="gateway-copy-group" onClick={() => addGroup({ id: `${group.id}-copy`, name: `${t(group.name)}${t("（副本）")}`, members: [...group.members] })}><CopyPlus size={14} />{t("复制为自定义组")}</button>
            </> : <button type="button" className="gateway-icon" aria-label={`${t("删除")} ${group.name}`} onClick={() => setGroups(stored.filter((g) => g.id !== group.id))}><Trash2 size={14} /></button>}
          </header>
          {custom && group.members.length > 1 && <p className="gateway-muted gateway-hint">{t("拖动成员调整顺序；关掉的成员保留位置但会被跳过。")}</p>}
          {group.members.length === 0 ? <p className="gateway-muted">{t("还没有成员。")}</p> : group.builtin ? <OrderStrip label={t(group.name)} items={group.members.map((name) => ({ id: name, name, note: protocolNote(routeByName.get(name)) || undefined }))} /> : <ol className="gateway-members">
            {group.members.map((name, index) => {
              const route = routeByName.get(name);
              const enabled = !off.has(name);
              const dragging = drag?.group === group.id && drag.index === index;
              return <li key={name} className={`${enabled ? "" : "is-off"}${dragging ? " is-dragging" : ""}`} draggable={custom}
                onDragStart={custom ? (e) => { e.dataTransfer?.setData("text/plain", name); setDrag({ group: group.id, index }); } : undefined}
                onDragOver={custom ? (e) => { if (drag?.group === group.id) e.preventDefault(); } : undefined}
                onDrop={custom ? (e) => { e.preventDefault(); if (drag?.group === group.id) moveMember(group, drag.index, index); setDrag(null); } : undefined}
                onDragEnd={custom ? () => setDrag(null) : undefined}>
                {custom && <GripVertical className="gateway-grip" size={14} aria-hidden="true" />}
                <span className="gateway-member-name">{name}</span>
                <span className="gateway-muted">{route?.model}</span>
                {protocolNote(route) && <span className="gateway-tag">{protocolNote(route)}</span>}
                {custom && <span className="gateway-member-actions">
                  <input type="checkbox" role="switch" aria-checked={enabled} checked={enabled} aria-label={`${t("启用")} ${name}`} onChange={(e) => toggleMember(group, name, e.target.checked)} />
                  <button type="button" className="gateway-icon" aria-label={t("上移")} disabled={index === 0} onClick={() => moveMember(group, index, index - 1)}><ArrowUp size={13} /></button>
                  <button type="button" className="gateway-icon" aria-label={t("下移")} disabled={index === group.members.length - 1} onClick={() => moveMember(group, index, index + 1)}><ArrowDown size={13} /></button>
                  <button type="button" className="gateway-icon" aria-label={t("移除")} onClick={() => patchGroup(group.id, { members: group.members.filter((m) => m !== name), disabled: (group.disabled ?? []).filter((m) => m !== name) })}><X size={13} /></button>
                </span>}
              </li>;
            })}
          </ol>}
          {custom && candidates.length > 0 && <div className="gateway-add-member">
            <select aria-label={t("添加成员")} value={adding[group.id] ?? ""} onChange={(e) => setAdding({ ...adding, [group.id]: e.target.value })}>
              <option value="">{t("选择要添加的路由…")}</option>
              {candidates.map((r) => <option key={r.name} value={r.name}>{r.name} · {r.model}</option>)}
            </select>
            <button type="button" disabled={!adding[group.id]} onClick={() => { updateGroup(group.id, [...group.members, adding[group.id]]); setAdding({ ...adding, [group.id]: "" }); }}>{t("添加")}</button>
          </div>}
        </article>;
      })}
    </section>

    <section className="gateway-section">
      <h4>{t("切换规则")}</h4>
      <div className="gateway-rule"><span>{t("失败后冷却")}<small className="gateway-muted">{t("出错的成员先跳过一段时间；对方要求等更久时按对方的来。")}</small></span>
        <fieldset className="ui-segmented" aria-label={t("失败后冷却")}>{COOLDOWNS.map((s) => <button type="button" key={s} aria-pressed={cooldown === s} onClick={() => void save({ ...settings, cooldown_seconds: s })}>{durationLabel(t, s, "关闭")}</button>)}</fieldset></div>
      <div className="gateway-rule"><span>{t("迟迟不响应")}<small className="gateway-muted">{t("超过这个时间还没开始回应，就换下一个成员。")}</small></span>
        <fieldset className="ui-segmented" aria-label={t("迟迟不响应")}>{TIMEOUTS.map((s) => <button type="button" key={s} aria-pressed={timeout === s} onClick={() => void save({ ...settings, first_byte_timeout_seconds: s })}>{durationLabel(t, s, "一直等")}</button>)}</fieldset></div>
    </section>

    <section className="gateway-section">
      <div className="gateway-section-head">
        <h4>{t("最近请求")} <span className="gateway-muted">{view.requests} {t("次")} · {view.failures} {t("次失败")}</span></h4>
        {onOpenTraffic && <button type="button" className="gateway-link" onClick={onOpenTraffic}>{t("查看网关流量")}</button>}
      </div>
      {view.recent.length === 0 ? <p className="gateway-muted">{t("网关启动以来还没有请求。")}</p>
        : <p className="gateway-muted">{t("最近一次")}：{new Date(view.recent[0].at).toLocaleTimeString()} · <code>{view.recent[0].model}</code> → {view.recent[0].route || "—"} · {view.recent[0].status || "—"}</p>}
    </section>
  </section>;
}
