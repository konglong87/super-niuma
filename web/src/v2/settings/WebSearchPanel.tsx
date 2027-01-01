import { useCallback, useEffect, useRef, useState } from "react";
import { CircleAlert, CircleCheck, ExternalLink, Laptop, Loader2 } from "lucide-react";
import { getWebSearchServices, testWebSearchService, type WebSearchService, type WebSearchTestResult } from "../../lib/api";
import { useI18n } from "../../lib/i18n";
import { openExternalURL } from "../../lib/openExternal";
import { settingsValue, type GlobalSettingsDraft } from "./globalSettingsDraft";
import { useWebSearchText } from "./webSearchCopy";
import { OrderStrip, moved } from "./OrderStrip";
import { SettingsSaveBar } from "./SettingsSaveBar";
import { useAutoSave } from "./useAutoSave";
import "./globalSettings.css";
import "./webSearch.css";

type Account = { apiKey?: string; baseURL?: string };
type WebSearchDoc = { endpoint?: string; order?: string[]; reader?: string; providers?: Record<string, Account> } & Record<string, unknown>;
type Action = "search" | "read";
type Test = "running" | WebSearchTestResult;

// Letter tiles in each service's own hue; no third-party logo is bundled.
const HUES: Record<string, string> = {
  "bing-cn": "#0f7b83", exa: "#2f5bea", anysearch: "#7a4bd6", parallel: "#4a5160", keenable: "#1677c8",
  firecrawl: "#d9480f", tavily: "#b7791f", bocha: "#c02f5b", zhipu: "#3450c8", searxng: "#2b7a4b",
};

const REASONS: Record<string, string> = {
  key_invalid: "Key 无效或没有权限，请检查是否复制完整。",
  quota_or_rate_limit: "额度用完或限流了。稍后再试，或填自己的 Key。",
  network: "连不上，请检查网络或代理。",
  blocked_by_sandbox: "被沙箱的网络设置拦住了。",
  not_configured: "地址不对，或实例没有开启 JSON 格式。",
  no_results: "能连上，但没有返回结果。",
};

const text = (value: unknown): string => typeof value === "string" ? value.trim() : "";

/** Same rule as the server: enabled services that have what they need, or the default. */
export function effectiveOrder(doc: WebSearchDoc, services: WebSearchService[], fallback: string): string[] {
  const usable = (Array.isArray(doc.order) ? doc.order : []).filter((slug, at, all) => {
    const service = services.find((s) => s.slug === slug);
    return service && all.indexOf(slug) === at && isConfigured(service, doc.providers?.[slug]);
  });
  return usable.length ? usable : [fallback];
}

function isConfigured(service: WebSearchService, account?: Account): boolean {
  return (service.key !== "required" || Boolean(text(account?.apiKey))) && (!service.needs_url || Boolean(text(account?.baseURL)));
}

/** A new service goes last, but ahead of the default when that closes the list as the safety net. */
export function enableService(order: string[], slug: string, fallback: string): string[] {
  if (order.includes(slug)) return order;
  return order.at(-1) === fallback ? [...order.slice(0, -1), slug, fallback] : [...order, slug];
}

function customEndpoint(doc: WebSearchDoc): boolean {
  if (doc.order?.length || !text(doc.endpoint)) return false;
  try { return new URL(text(doc.endpoint)).hostname !== "cn.bing.com"; } catch { return true; }
}

function Tile({ service, name }: { service: WebSearchService; name: string }) {
  return <span className="settings-tile" aria-hidden="true" style={{ "--tile": HUES[service.slug ?? ""] } as React.CSSProperties}>{[...name][0]}</span>;
}

function TestLine({ test, action }: { test?: Test; action: Action }) {
  const t = useWebSearchText();
  if (!test) return null;
  if (test === "running") return <p className="settings-result" role="status"><Loader2 size={14} className="settings-spin" />{t("测试中…")}</p>;
  if (!test.ok) return <p className="settings-result is-bad" role="status"><CircleAlert size={14} />{t(REASONS[test.reason ?? ""] ?? "服务出错，请稍后再试。")}</p>;
  const seconds = `${((test.latency_ms ?? 0) / 1000).toFixed(1)} s`;
  return <p className="settings-result is-good" role="status"><CircleCheck size={14} />{t("可用")} · {seconds}{action === "search" ? ` · ${test.count} ${t("条结果")}` : ""}</p>;
}

function ServiceCard({ service, position, only, account, test, busy, onEnable, onDisable, onFirst, onTest, onConnect, onRemoveKey }: {
  service: WebSearchService; position: number; only: boolean; account?: Account; test?: Test; busy: boolean;
  onEnable: () => void; onDisable: () => void; onFirst: () => void; onTest: () => void;
  onConnect: (account: Account) => Promise<boolean>; onRemoveKey: () => void;
}) {
  const t = useWebSearchText();
  const { language } = useI18n();
  const [value, setValue] = useState("");
  const [open, setOpen] = useState(false);
  const [linkFailed, setLinkFailed] = useState(false);
  const name = (language === "en" ? service.name_en : service.name) ?? "";
  const enabled = position >= 0;
  const ready = isConfigured(service, account);
  const hasKey = Boolean(text(account?.apiKey));
  const showForm = open || !ready;
  const label = t(service.needs_url ? "实例地址，例如 https://search.example.com" : "粘贴 API Key");
  const keyTag = service.needs_url ? "自己部署" : service.key === "required" ? "需要密钥" : service.key === "optional" ? "免密钥可用" : "免密钥";

  async function submit(event: React.FormEvent): Promise<void> {
    event.preventDefault();
    if (busy || !value.trim()) return;
    if (await onConnect(service.needs_url ? { baseURL: value.trim() } : { apiKey: value.trim() })) { setValue(""); setOpen(false); }
  }
  async function openSignup(): Promise<void> {
    setLinkFailed(false);
    try { await openExternalURL(service.signup_url ?? ""); } catch { setLinkFailed(true); }
  }

  return <article className={`settings-card${enabled ? " is-on" : ""}${position === 0 ? " is-first" : ""}`} data-slug={service.slug} aria-label={name}>
    <header><Tile service={service} name={name} /><h4>{name}</h4>
      <span className={`settings-state${enabled ? " is-on" : ""}`}>{position === 0 ? t("首选") : enabled ? `${t("备用")} ${position}` : t("未启用")}</span></header>
    <div className="settings-tags"><span className={service.key !== "required" && !service.needs_url ? "is-free" : undefined}>{t(keyTag)}</span><span>{t(service.can_read ? "搜索 + 正文" : "搜索")}</span>{hasKey && <span>{t("已填 Key")}</span>}</div>
    <p>{language === "en" ? service.description_en : service.description}</p>
    <TestLine test={test} action="search" />
    {showForm && <form onSubmit={(event) => void submit(event)}>
      <input type={service.needs_url ? "url" : "password"} autoComplete="off" spellCheck={false} aria-label={`${label} · ${name}`} placeholder={label} value={value} onChange={(event) => setValue(event.target.value)} />
      <div className="settings-actions">
        <button type="submit" className="primary" disabled={busy || !value.trim()}>{t(enabled ? "测试并保存" : "测试并启用")}</button>
        {service.signup_url && <button type="button" className="settings-link" onClick={() => void openSignup()}>{t("获取 Key")}<ExternalLink size={12} /></button>}
        {ready && <button type="button" className="settings-link" onClick={() => { setOpen(false); setValue(""); }}>{t("收起")}</button>}
      </div>
      {linkFailed && <p className="settings-result is-bad" role="alert">{t("打不开网页，请手动访问官网。")}</p>}
    </form>}
    {!showForm && <div className="settings-actions">
      {!enabled && <button type="button" disabled={busy} onClick={onEnable}>{t("启用")}</button>}
      {position > 0 && <button type="button" disabled={busy} onClick={onFirst}>{t("设为首选")}</button>}
      <button type="button" className="settings-link" disabled={busy} onClick={onTest}>{t("测试")}</button>
      {enabled && !only && <button type="button" className="settings-link" disabled={busy} onClick={onDisable}>{t("停用")}</button>}
      {(service.key !== "none" || service.needs_url) && <button type="button" className="settings-link" disabled={busy} onClick={() => setOpen(true)}>{t(service.needs_url ? "更换地址" : hasKey ? "更换 Key" : "填写 Key")}</button>}
      {hasKey && <button type="button" className="settings-link" disabled={busy} onClick={onRemoveKey}>{t("移除 Key")}</button>}
    </div>}
  </article>;
}

export function WebSearchPanel({ draft }: { draft: GlobalSettingsDraft }) {
  const t = useWebSearchText();
  const { language } = useI18n();
  const [catalog, setCatalog] = useState<{ services: WebSearchService[]; fallback: string } | null>(null);
  const [loadError, setLoadError] = useState(false);
  const [tests, setTests] = useState<Record<string, Test>>({});
  const { auto, pending } = useAutoSave(draft, 0);
  const { identity } = draft;
  const identityKey = JSON.stringify([identity.apiBase, identity.apiToken, identity.tenantKey, identity.userId, identity.deviceId]);
  const generation = useRef(0);

  // biome-ignore lint/correctness/useExhaustiveDependencies: identity content is tracked through identityKey.
  const load = useCallback(() => {
    const current = ++generation.current;
    setLoadError(false);
    getWebSearchServices(identity)
      .then((response) => { if (current === generation.current) setCatalog({ services: response.services ?? [], fallback: response.default ?? "" }); })
      .catch(() => { if (current === generation.current) setLoadError(true); });
  }, [identityKey]);
  useEffect(() => { load(); return () => { generation.current++; }; }, [load]);

  const latest = useRef(draft);
  latest.current = draft;
  if (loadError) return <div className="global-settings-panel"><div className="global-settings-error" role="alert"><span>{t("无法读取搜索服务，请重试。")}</span><button type="button" onClick={load}>{t("重试")}</button></div></div>;
  if (!catalog || !draft.doc) return <div className="global-settings-panel">{draft.syntaxError ? <p className="global-settings-error" role="alert">{t("设置文件有语法错误，请先在「配置文件」页修正。")}</p> : draft.error ? <SettingsSaveBar draft={draft} /> : <p role="status">{t("正在读取搜索服务…")}</p>}</div>;

  const { services, fallback } = catalog;
  const read = (): WebSearchDoc => (settingsValue(latest.current.doc, ["webSearch"]) ?? {}) as WebSearchDoc;
  const doc = read();
  const order = effectiveOrder(doc, services, fallback);
  const custom = customEndpoint(doc);
  const testing = Object.values(tests).includes("running");
  const busy = draft.busy || pending || testing || draft.conflict;
  const name = (service?: WebSearchService): string => (language === "en" ? service?.name_en : service?.name) ?? "";
  const readers = services.filter((service) => service.can_read);
  const reader = readers.some((service) => service.slug === doc.reader) ? doc.reader : "";

  const change = (next: WebSearchDoc): void => auto.setField(["webSearch"], next);
  const setOrder = (next: string[]): void => change({ ...read(), order: next.length ? next : undefined });
  const currentOrder = (): string[] => effectiveOrder(read(), services, fallback);

  async function runTest(slug: string, action: Action, account?: Account): Promise<boolean> {
    const id = `${action}:${slug}`;
    const current = read();
    const webSearch = account ? { ...current, providers: { ...current.providers, [slug]: account } } : current;
    setTests((previous) => ({ ...previous, [id]: "running" }));
    let result: WebSearchTestResult;
    // Never log a failure here: the request carries the pasted key.
    try { result = await testWebSearchService(identity, { doc: { webSearch }, provider: slug, action }); } catch { result = { ok: false, reason: "service_error" }; }
    setTests((previous) => ({ ...previous, [id]: result }));
    return Boolean(result.ok);
  }
  async function connect(slug: string, account: Account): Promise<boolean> {
    if (!await runTest(slug, "search", account)) return false;
    const current = read();
    change({ ...current, providers: { ...current.providers, [slug]: account }, order: enableService(currentOrder(), slug, fallback) });
    return true;
  }
  function removeKey(service: WebSearchService): void {
    const slug = service.slug ?? "";
    const current = read();
    const { [slug]: _removed, ...providers } = current.providers ?? {};
    const next = service.key === "required" ? currentOrder().filter((entry) => entry !== slug) : current.order;
    setTests(({ [`search:${slug}`]: _stale, ...rest }) => rest);
    change({ ...current, providers: Object.keys(providers).length ? providers : undefined, order: next?.length ? next : undefined });
  }
  return <div className="global-settings-panel web-search-panel">
    <section className="web-search-order" aria-label={t("使用顺序")}>
      <div><h3>{t("使用顺序")}</h3><p>{t(custom ? "配置文件里的搜索地址正在使用。启用下面任一服务后改用服务。" : "从第一个开始搜；限流、连不上或没有结果时，自动换下一个。")}</p></div>
      {custom ? <div className="settings-order"><span className="settings-order-chip"><span className="settings-order-step">1</span><strong>{t("自定义地址")}</strong><code>{text(doc.endpoint)}</code></span></div>
        : <OrderStrip label={t("使用顺序")} disabled={busy} items={order.map((slug) => ({ id: slug, name: name(services.find((s) => s.slug === slug)) }))} onMove={(from, to) => setOrder(moved(order, from, to))} />}
    </section>

    <section aria-label={t("网页搜索")}>
      <h3>{t("网页搜索")}</h3><p>{t("新启用的服务排在必应中国前面，由必应兜底。启用后，搜索词会发给该服务。")}</p>
      <div className="settings-grid">{services.map((service) => { const slug = service.slug ?? ""; return <ServiceCard key={slug} service={service}
        position={custom ? -1 : order.indexOf(slug)} only={order.length === 1 && slug === fallback} account={doc.providers?.[slug]} test={tests[`search:${slug}`]} busy={busy}
        onEnable={() => setOrder(custom && slug === fallback ? [slug] : enableService(currentOrder(), slug, fallback))}
        onDisable={() => setOrder(currentOrder().filter((entry) => entry !== slug))}
        onFirst={() => setOrder([slug, ...currentOrder().filter((entry) => entry !== slug)])}
        onTest={() => void runTest(slug, "search")} onConnect={(account) => connect(slug, account)} onRemoveKey={() => removeKey(service)} />; })}</div>
    </section>

    <section aria-label={t("正文读取")}>
      <h3>{t("正文读取")}</h3><p>{t("打开网页、取出正文时用哪种方式。内网和本机地址始终由本机读取。")}</p>
      <div className="settings-grid" role="radiogroup" aria-label={t("正文读取")}>
        {[undefined, ...readers].map((service) => { const slug = service?.slug ?? ""; const checked = reader === slug; return <div key={slug || "local"} className={`settings-card web-search-reader${checked ? " is-on is-first" : ""}`} data-reader={slug || "local"}>
          <label><input type="radio" name="web-search-reader" value={slug} checked={checked} disabled={busy} onChange={() => change({ ...read(), reader: slug || undefined })} />
            {service ? <Tile service={service} name={name(service)} /> : <span className="settings-tile" aria-hidden="true"><Laptop size={16} /></span>}
            <strong>{service ? name(service) : t("本机直接读取")}</strong>{checked && <span className="settings-state is-on">{t("使用中")}</span>}</label>
          <p>{t(service ? "网址会发给该服务；失败时改由本机读取。" : "直接打开网页，网址不经过第三方。需要运行脚本的网页可能读不全。")}</p>
          {service && <><TestLine test={tests[`read:${slug}`]} action="read" /><div className="settings-actions"><button type="button" disabled={busy} aria-label={`${t("测试")} ${t("正文读取")} ${name(service)}`} onClick={() => void runTest(slug, "read")}>{t("测试")}</button></div></>}
        </div>; })}
      </div>
    </section>

    <SettingsSaveBar draft={draft} pending={pending} />
  </div>;
}
