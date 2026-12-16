import type { ControlOption } from "../../components/AgentControls";

export type ComposerRuntimeValue = {
  provider: string;
  model: string;
  permissionMode: string;
  effort: string;
  promptMode: string;
};

// The workspace owns configuration and facts; the composer only edits the next run.
export type ComposerRuntimeControls = {
  value: ComposerRuntimeValue;
  providerOptions: ControlOption[];
  modelOptions: ControlOption[];
  locked: boolean;
  onChange: (value: ComposerRuntimeValue) => void;
  contextPercent: number | null;
  cacheHitPercent: number | null;
  /** Show only the provider and model pickers, for a draft that has no run yet (the home page). */
  compact?: boolean;
};

type CatalogProvider = { name: string; model: string };

// Provider and model choices shared by the conversation composer and the home composer.
export function runtimeCatalogOptions(value: ComposerRuntimeValue, providers: readonly CatalogProvider[], models: readonly string[], defaultModel: string | undefined, language: "en" | "zh"): { providerOptions: ControlOption[]; modelOptions: ControlOption[] } {
  const providerOptions: ControlOption[] = providers.map((provider) => ({ value: provider.name, label: `${provider.name} · ${provider.model}`, triggerLabel: provider.name }));
  if (value.provider && !providerOptions.some((option) => option.value === value.provider)) providerOptions.unshift({ value: value.provider, label: value.provider, triggerLabel: value.provider });
  if (!value.provider) providerOptions.unshift({ value: "", label: language === "zh" ? "默认 Provider" : "Default provider", triggerLabel: "Provider" });
  const modelOptions = [...new Set([value.model, defaultModel, ...providers.map((provider) => provider.model), ...models].filter((model): model is string => Boolean(model)))].map((model) => ({ value: model, label: model }));
  return { providerOptions, modelOptions };
}
