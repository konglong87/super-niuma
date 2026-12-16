import { useState } from "react";
import type { ModelSettingsSection } from "../routes";
import { settingsValue, type GlobalSettingsDraft } from "./globalSettingsDraft";
import { FALLBACK_PROVIDERS, PRIMARY_PROVIDER } from "./modelSettingsConstants";
import { useModelSettingsText } from "./modelSettingsCopy";
import type { ModelSection } from "./ModelSettingsTabs";
import { ModelQuickSetup } from "./ModelQuickSetup";
import { ModelProviderSettings } from "./ModelProviderSettings";
import { ComputerUseRouting } from "./ModelComputerSettings";
import { ModelImageSettings } from "./ModelImageSettings";

/** The model pages that edit settings.json; the gateway page has its own store. */
export type ModelDocumentSection = Exclude<ModelSettingsSection, "models-gateway">;

const ROUTE_FOR: Record<ModelSection, ModelDocumentSection> = {
  quick: "models", providers: "models-advanced", computer: "models-computer", images: "models-images",
};

// Each model page is a sub-item of the Models group in the settings sidebar.
export function ModelSettingsPanel({ draft, section = "models", onNavigate }: {
  draft: GlobalSettingsDraft; section?: ModelDocumentSection; onNavigate?: (section: ModelDocumentSection) => void;
}) {
  const t = useModelSettingsText();
  const [selectedProvider, setSelectedProvider] = useState(PRIMARY_PROVIDER);
  const value = settingsValue(draft.doc, FALLBACK_PROVIDERS);
  const providers = Array.isArray(value) ? value : [];
  function navigate(value: ModelSection): void {
    // Links from Quick setup open the primary connection, not the last fallback viewed.
    if (value === "providers") setSelectedProvider(PRIMARY_PROVIDER);
    onNavigate?.(ROUTE_FOR[value]);
  }
  return <fieldset className="global-settings-form model-settings-form" data-section={section} disabled={draft.busy || !draft.doc || Boolean(draft.syntaxError)}>
    {section === "models" && <ModelQuickSetup draft={draft} onNavigate={navigate} />}
    {section === "models-advanced" && <>
      <h3>{t("高级模型设置")}</h3><p className="model-help">{t("管理主模型连接与备用模型。改动仅保存在草稿中，点击保存后才写入配置。")}</p>
      <ModelProviderSettings draft={draft} selected={selectedProvider} onSelect={setSelectedProvider} />
    </>}
    {section === "models-computer" && <ComputerUseRouting draft={draft} providers={providers} />}
    {section === "models-images" && <ModelImageSettings draft={draft} />}
  </fieldset>;
}
