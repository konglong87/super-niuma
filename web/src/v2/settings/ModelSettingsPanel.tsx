import { useState } from "react";
import type { ModelSettingsSection } from "../routes";
import { settingsValue, type GlobalSettingsDraft } from "./globalSettingsDraft";
import { FALLBACK_PROVIDERS, PRIMARY_PROVIDER } from "./modelSettingsConstants";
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
  const [selectedProvider, setSelectedProvider] = useState(PRIMARY_PROVIDER);
  const value = settingsValue(draft.doc, FALLBACK_PROVIDERS);
  const providers = Array.isArray(value) ? value : [];
  function navigate(value: ModelSection): void {
    // Links from Quick setup open the primary connection, not the last fallback viewed.
    if (value === "providers") setSelectedProvider(PRIMARY_PROVIDER);
    onNavigate?.(ROUTE_FOR[value]);
  }
  // These two save each change by themselves; disabling them meanwhile would drop the keyboard focus.
  const instant = section === "models-computer" || section === "models-images";
  return <fieldset className="global-settings-form model-settings-form" data-section={section} disabled={(instant ? draft.loading : draft.busy) || !draft.doc || Boolean(draft.syntaxError)}>
    {section === "models" && <ModelQuickSetup draft={draft} onNavigate={navigate} />}
    {section === "models-advanced" && <>
      <ModelProviderSettings draft={draft} selected={selectedProvider} onSelect={setSelectedProvider} />
    </>}
    {section === "models-computer" && <ComputerUseRouting draft={draft} providers={providers} />}
    {section === "models-images" && <ModelImageSettings draft={draft} />}
  </fieldset>;
}
