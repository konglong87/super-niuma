import { settingsValue, type GlobalSettingsDraft } from "./globalSettingsDraft";
import { useGlobalSettingsText } from "./globalSettingsCopy";
import { FALLBACK_PROVIDERS, IMAGE_ROOT } from "./modelSettingsConstants";
import { Field, StringListField, SwitchField, stringValue } from "./modelSettingsFields";
import { SettingsSaveBar } from "./SettingsSaveBar";
import { useAutoSave } from "./useAutoSave";

export function ModelImageSettings({ draft }: { draft: GlobalSettingsDraft }) {
  const t = useGlobalSettingsText();
  const { auto, pending } = useAutoSave(draft);
  const value = settingsValue(draft.doc, FALLBACK_PROVIDERS);
  const providers = Array.isArray(value) ? value : [];
  const namedProviders = providers.map((provider) => stringValue(settingsValue(provider, ["name"]))).filter(Boolean);
  const imageProviders: Array<readonly [string, string]> = [["", "继承默认"], ...namedProviders.map((name): [string, string] => [name, name])];
  return (
    <section className="settings-stack">
    <div className="settings-switches">
      <SwitchField draft={auto} path={[...IMAGE_ROOT, "enabled"]} label="启用图片生成" hint="打开后，牛马可以在任务里画图和改图。" />
      <SwitchField draft={auto} path={[...IMAGE_ROOT, "previewInContext"]} label="让模型看到生成的图片" hint="方便接着修改，会多用一些 Token。" />
    </div>
    <div className="global-settings-grid">
      <Field draft={auto} path={[...IMAGE_ROOT, "defaultProvider"]} label="用哪个服务画图" options={imageProviders} />
      <Field draft={draft} path={[...IMAGE_ROOT, "defaultModel"]} label="图片模型" />
      <Field draft={draft} path={[...IMAGE_ROOT, "size"]} label="图片尺寸" placeholder="auto" />
      <Field draft={auto} path={[...IMAGE_ROOT, "quality"]} label="图片质量" options={[["", "继承默认"], ["auto", "Auto"], ["low", "Low"], ["medium", "Medium"], ["high", "High"]]} />
    </div><details className="global-settings-advanced"><summary>{t("格式与数量限制")}</summary><div className="global-settings-grid">
      <Field draft={auto} path={[...IMAGE_ROOT, "provider"]} label="旧版供应商设置" options={imageProviders} />
      <Field draft={draft} path={[...IMAGE_ROOT, "model"]} label="旧版模型设置" />
      <Field draft={auto} path={[...IMAGE_ROOT, "outputFormat"]} label="输出格式" options={[["", "继承默认"], ["png", "PNG"], ["jpeg", "JPEG"], ["webp", "WebP"]]} />
      <Field draft={auto} path={[...IMAGE_ROOT, "background"]} label="图片背景" options={[["", "继承默认"], ["auto", "Auto"], ["transparent", "透明"], ["opaque", "不透明"]]} />
      {([["maxImages", "最大图片数量"], ["timeoutSeconds", "请求超时（秒）"], ["maxConcurrent", "最大并发"], ["retentionDays", "保留天数"], ["maxPromptChars", "提示词字符上限"], ["maxInputBytes", "输入大小上限（字节）"]] as const).map(([key, label]) => <Field key={key} draft={draft} path={[...IMAGE_ROOT, key]} label={label} type="number" />)}
      <div className="full"><SwitchField draft={auto} path={[...IMAGE_ROOT, "asyncChannelEnabled"]} label="聊天渠道里在后台画图" hint="画好后再发到群里，不占住对话。" /></div>
      <StringListField draft={draft} path={[...IMAGE_ROOT, "asyncChannelAccountKeys"]} label="只对这些渠道账号生效（一行一个，留空为全部）" />
    </div></details><details className="global-settings-advanced"><summary>{t("后台画图任务")}</summary><div className="global-settings-grid">
      {([["pollIntervalMs", "轮询间隔（毫秒）"], ["maxConcurrent", "同时处理数"], ["maxAttempts", "最大尝试次数"], ["heartbeatSeconds", "心跳间隔（秒）"], ["leaseSeconds", "租约时长（秒）"], ["finalizeTimeoutSeconds", "完成阶段超时（秒）"], ["maxQueuedPerTenant", "每个空间排队上限"], ["maxQueuedPerUser", "每用户排队上限"]] as const).map(([key, label]) => <Field key={key} draft={draft} path={[...IMAGE_ROOT, "worker", key]} label={label} type="number" />)}
    </div></details>
    <SettingsSaveBar draft={draft} pending={pending} /></section>
  );
}
