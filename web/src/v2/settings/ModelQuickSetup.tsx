import { useState } from "react";
import { Activity, Check, CircleAlert, Cpu, Pencil, Plus } from "lucide-react";
import { SETTINGS_SECRET_SENTINEL, settingsValue, type GlobalSettingsDraft } from "./globalSettingsDraft";
import { PROVIDER_TYPES, FALLBACK_PROVIDERS } from "./modelSettingsConstants";
import { Field, stringValue } from "./modelSettingsFields";
import { useModelSettingsText } from "./modelSettingsCopy";
import type { ModelSection } from "./ModelSettingsTabs";
import { FreeModelCatalog } from "./FreeModelCatalog";
import { OrderStrip, moved } from "./OrderStrip";
import { useAutoSave } from "./useAutoSave";

function hostOf(url: string): string {
  try { return new URL(url).host; } catch { return url; }
}

/** The model in charge: which one, whether it answered a test, and the form to change it. */
function PrimaryModel({ draft, onNavigate }: { draft: GlobalSettingsDraft; onNavigate: (value: ModelSection) => void }) {
  const t = useModelSettingsText();
  const model = stringValue(settingsValue(draft.doc, ["model"]));
  const provider = stringValue(settingsValue(draft.doc, ["provider"]));
  const baseURL = stringValue(settingsValue(draft.doc, ["baseURL"]));
  const authToken = settingsValue(draft.doc, ["authToken"]);
  const apiKey = settingsValue(draft.doc, ["apiKey"]);
  const [choice, setChoice] = useState<boolean | null>(null);
  const editing = choice ?? !model;
  const useToken = typeof authToken === "string" && !apiKey;
  const stored = apiKey === SETTINGS_SECRET_SENTINEL || authToken === SETTINGS_SECRET_SENTINEL;
  // A successful fallback test must never label the primary connection as working.
  const connection = draft.connection?.provider === undefined ? draft.connection : null;
  const testing = draft.operation === "test";
  const title = testing ? t("测试中…") : connection ? t(connection.kind === "chat_connection" ? (connection.ok ? "对话测试成功" : "对话测试失败") : connection.ok ? "模型目录可访问" : "模型目录连接失败") : t("尚未测试");
  const options = PROVIDER_TYPES.map(([value, label]) => [value, value === "" ? t("沿用现有默认值") : value === "custom" ? t("自定义服务") : value === "openai-compatible" ? t("OpenAI 兼容服务") : label] as const);
  return <section className="model-status" aria-label={t("主模型")}>
    <div className="model-status-head">
      <div className="model-status-icon" data-result={connection ? connection.ok ? "success" : "error" : "unknown"}>{connection ? connection.ok ? <Check size={19} /> : <CircleAlert size={19} /> : <Cpu size={19} />}</div>
      <div className="model-status-copy">
        <strong>{model || t("还没有主模型")}</strong>
        <small>{model ? [hostOf(baseURL) || provider || t("沿用现有默认值"), stored ? t("Key 已保存") : ""].filter(Boolean).join(" · ") : t("填写下面的信息，或者从「添加模型服务」里选一个。")}</small>
      </div>
      <span className={`settings-state${connection ? connection.ok ? " is-on" : " is-bad" : ""}`} role="status">{title}</span>
      <div className="settings-actions">
        <button type="button" disabled={!model || draft.busy} title={t("会读取模型目录，再发一句最短的对话，检查 Key、模型和工具调用。")} onClick={() => void draft.testProvider()}><Activity size={13} />{t("测试")}</button>
        {model ? <button type="button" aria-expanded={editing} onClick={() => setChoice(!editing)}><Pencil size={13} />{t(editing ? "收起" : "编辑")}</button> : null}
      </div>
    </div>
    {connection && !connection.ok && connection.message ? <p className="settings-result is-bad">{connection.message}</p> : null}
    {editing ? <div className="model-quick-form">
      <div className="global-settings-grid">
        <Field draft={draft} path={["provider"]} label={t("模型服务")} options={options} />
        <Field draft={draft} path={["model"]} label={t("模型名称")} placeholder={t("填写服务商提供的模型 ID")} />
        <Field draft={draft} path={["baseURL"]} label="API 地址" placeholder="https://api.example.com/v1" full />
        <Field key={useToken ? "token" : "key"} draft={draft} path={[useToken ? "authToken" : "apiKey"]} label={useToken ? "Auth Token" : "API Key"} type="password" full />
      </div>
      <div className="model-advanced-hint">
        <details className="model-credential-help"><summary>{t("密钥与连接说明")}</summary>
          <p>{t("凭据也可能由环境变量或服务端配置提供；这里留空不代表未配置。")}</p>
          <p>{t("已保存的密钥保持脱敏；留在原值时不会替换。新输入的密钥会随测试或保存请求发送到当前配置服务，请仅使用可信服务。")}</p>
          <p>{t("以下为配置值，不会自动探测或改写 API 协议。")}</p>
        </details>
        <button type="button" onClick={() => onNavigate("providers")}>{t("协议与其他认证方式")}</button>
      </div>
    </div> : null}
  </section>;
}

/** Who answers when the primary model cannot. */
function FallbackOrder({ draft, onNavigate }: { draft: GlobalSettingsDraft; onNavigate: (value: ModelSection) => void }) {
  const t = useModelSettingsText();
  const { auto } = useAutoSave(draft);
  const value = settingsValue(draft.doc, FALLBACK_PROVIDERS);
  const providers = Array.isArray(value) ? value : [];
  const enabled = settingsValue(draft.doc, ["fallback", "enabled"]) === true;
  const primary = stringValue(settingsValue(draft.doc, ["model"]));
  if (!primary && !providers.length) return null;
  // Rows may share a name, so the position is part of the id.
  const items = [{ id: "primary", name: `${t("主模型")} ${primary}`.trim() }, ...providers.map((provider, index) => ({ id: `${index}:${stringValue(settingsValue(provider, ["name"]))}`, name: stringValue(settingsValue(provider, ["name"])) || stringValue(settingsValue(provider, ["model"])) || `${t("供应商")} ${index + 1}` }))];
  return <section className="model-fallback" aria-label={t("出错时换谁")}>
    <div className="model-fallback-head">
      <div><h3 className="settings-subtitle">{t("出错时换谁")}</h3><p className="settings-lead">{t(providers.length ? "主模型限流、报错或连不上时，按顺序换下一个。" : "还没有备用模型。再添加一个服务，主模型出错时就能自动换过去。")}</p></div>
      {providers.length ? <label className="model-fallback-switch">{t("自动切换")}<input type="checkbox" role="switch" aria-checked={enabled} checked={enabled} onChange={(event) => auto.setField(["fallback", "enabled"], event.target.checked)} /></label> : null}
    </div>
    {providers.length ? <div className={enabled ? undefined : "is-off"}><OrderStrip label={t("出错时换谁")} items={items} fixedFirst disabled={draft.busy} onMove={(from, to) => auto.setField(FALLBACK_PROVIDERS, moved(providers, from - 1, to - 1))} /></div> : null}
    {providers.length ? <div className="settings-actions"><button type="button" className="settings-link" onClick={() => onNavigate("providers")}>{t("管理备用模型")}</button></div> : null}
  </section>;
}

export function ModelQuickSetup({ draft, onNavigate }: { draft: GlobalSettingsDraft; onNavigate: (value: ModelSection) => void }) {
  const t = useModelSettingsText();
  return <div className="model-quick">
    <PrimaryModel draft={draft} onNavigate={onNavigate} />
    <FallbackOrder draft={draft} onNavigate={onNavigate} />
    <FreeModelCatalog draft={draft} custom={<div className="settings-card" data-service="custom">
      <header><span className="settings-tile" aria-hidden="true"><Plus size={16} /></span><h4>{t("自定义服务")}</h4></header>
      <p>{t("其他服务或自己部署的模型：填写地址、Key 和模型名。")}</p>
      <div className="settings-actions"><button type="button" onClick={() => onNavigate("providers")}>{t("去添加")}</button></div>
    </div>} />
  </div>;
}
