import { Eye } from "lucide-react";
import { useId, useState, type JSX } from "react";
import { useI18n } from "../../lib/i18n";
import { settingsValue, type GlobalSettingsDraft, type SettingsPath } from "./globalSettingsDraft";
import { DEFAULT_PET, PET_FIELD_LABELS, PET_ROOT, readVisualSettings } from "./globalVisualSettings";
import { DEFAULT_PET_MODEL, petAssetOptions } from "../components/petAssets";
import { loadPetDevicePreferences, savePetDevicePreferences } from "../components/petDevicePreferences";
import { PetScene } from "../components/PetScene";
import { SettingsSaveBar } from "./SettingsSaveBar";
import { SettingsSelect } from "./SettingsSelect";
import { useAutoSave } from "./useAutoSave";

type Props = { draft: GlobalSettingsDraft };

const paths = {
  enabled: [...PET_ROOT, "enabled"] as const,
  visible: [...PET_ROOT, "visible"] as const,
  model: [...PET_ROOT, "model"] as const,
  scale: [...PET_ROOT, "scale"] as const,
  right: [...PET_ROOT, "right"] as const,
  bottom: [...PET_ROOT, "bottom"] as const,
  animation: [...PET_ROOT, "animation"] as const,
  statusBubble: [...PET_ROOT, "statusBubble"] as const,
  fontScale: [...PET_ROOT, "fontScale"] as const
} as const;

function text(language: "en" | "zh", value: readonly [string, string]): string {
  return value[language === "zh" ? 0 : 1];
}

function bool(value: unknown, fallback = false): boolean {
  return typeof value === "boolean" ? value : fallback;
}

function number(value: unknown, fallback: number): number {
  return typeof value === "number" && Number.isFinite(value) ? value : fallback;
}

function NumberField({ draft, path, name, min, max, step = 1, fallback }: { draft: GlobalSettingsDraft; path: SettingsPath; name: readonly [string, string]; min: number; max: number; step?: number; fallback: number }): JSX.Element {
  const { language } = useI18n();
  const title = text(language, name);
  const value = number(settingsValue(draft.doc, path), fallback);
  return <label className="visual-settings-field visual-settings-range"><span>{title}</span><input aria-label={title} type="range" min={min} max={max} step={step} value={value} onChange={(event) => draft.setField(path, Number(event.target.value))} /><output>{value}</output></label>;
}

function Toggle({ draft, path, name, fallback = false }: { draft: GlobalSettingsDraft; path: SettingsPath; name: readonly [string, string]; fallback?: boolean }): JSX.Element {
  const { language } = useI18n();
  const title = text(language, name);
  const checked = bool(settingsValue(draft.doc, path), fallback);
  return <label className="visual-settings-toggle"><span>{title}</span><input aria-label={title} aria-checked={checked} role="switch" type="checkbox" disabled={draft.loading || !draft.doc || Boolean(draft.syntaxError)} checked={checked} onChange={(event) => draft.setField(path, event.target.checked)} /></label>;
}

export function PetSettingsPanel({ draft }: Props): JSX.Element {
  const { language } = useI18n();
  const zh = language === "zh";
  const modelID = useId();
  const animationID = useId();
  const disabled = draft.loading || !draft.doc || Boolean(draft.syntaxError);
  const { auto, pending } = useAutoSave(draft);
  const [deviceHidden, setDeviceHidden] = useState(() => loadPetDevicePreferences().hidden);
  const previewSettings = {
    enabled: bool(settingsValue(draft.doc, paths.enabled)),
    visible: bool(settingsValue(draft.doc, paths.visible), true),
    model: typeof settingsValue(draft.doc, paths.model) === "string" ? String(settingsValue(draft.doc, paths.model)) : DEFAULT_PET_MODEL,
    scale: number(settingsValue(draft.doc, paths.scale), 1),
    right: number(settingsValue(draft.doc, paths.right), 24),
    bottom: number(settingsValue(draft.doc, paths.bottom), 20),
    animation: typeof settingsValue(draft.doc, paths.animation) === "string" ? String(settingsValue(draft.doc, paths.animation)) : "idle",
    statusBubble: bool(settingsValue(draft.doc, paths.statusBubble), true),
    fontScale: number(settingsValue(draft.doc, paths.fontScale), 1)
  };
  const showOnThisDevice = (): void => {
    const next = { ...loadPetDevicePreferences(), hidden: false };
    savePetDevicePreferences(next);
    setDeviceHidden(false);
  };
  return <div className="visual-settings-panel">
    <section className="visual-settings-section pet-settings-section">
      <div className="visual-settings-section-heading"><div><h2>{zh ? "陪伴角色" : "Companion character"}</h2><p>{previewSettings.enabled ? (zh ? "右边是效果预览，改动自动保存。" : "The preview is on the right; changes save themselves.") : (zh ? "右边是效果预览。打开后它会陪在窗口角落。" : "The preview is on the right. Turn it on and it keeps you company in the corner of the window.")}</p></div><Toggle draft={auto} path={paths.enabled} name={PET_FIELD_LABELS.enabled} /></div>
      {deviceHidden ? <p className="pet-device-note" role="status">
        <span>{zh ? "宠物已在此设备上关闭。" : "The pet is closed on this device."}</span>
        <button type="button" onClick={showOnThisDevice}><Eye size={15} />{zh ? "在本设备重新显示" : "Show on this device"}</button>
      </p> : null}
      <div className="pet-settings-layout">
        <fieldset className="visual-settings-grid" disabled={disabled || !previewSettings.enabled}>
          <Toggle draft={auto} path={paths.visible} name={PET_FIELD_LABELS.visible} fallback />
          <label className="visual-settings-field" htmlFor={modelID}><span>{text(language, PET_FIELD_LABELS.model)}</span><SettingsSelect id={modelID} ariaLabel={text(language, PET_FIELD_LABELS.model)} value={previewSettings.model} onChange={(value) => auto.setField(paths.model, value)} options={petAssetOptions(zh ? "zh" : "en")} /></label>
          <label className="visual-settings-field" htmlFor={animationID}><span>{text(language, PET_FIELD_LABELS.animation)}</span><SettingsSelect id={animationID} ariaLabel={text(language, PET_FIELD_LABELS.animation)} value={previewSettings.animation} onChange={(value) => auto.setField(paths.animation, value)} options={[{ value: "idle", label: zh ? "待机" : "Idle" }, { value: "focus", label: zh ? "专注" : "Focus" }, { value: "celebrate", label: zh ? "庆祝" : "Celebrate" }]} /></label>
          <NumberField draft={auto} path={paths.scale} name={PET_FIELD_LABELS.scale} min={0.5} max={2} step={0.05} fallback={DEFAULT_PET.scale} />
          <NumberField draft={auto} path={paths.right} name={PET_FIELD_LABELS.right} min={0} max={160} fallback={DEFAULT_PET.right} />
          <NumberField draft={auto} path={paths.bottom} name={PET_FIELD_LABELS.bottom} min={0} max={160} fallback={DEFAULT_PET.bottom} />
          <Toggle draft={auto} path={paths.statusBubble} name={PET_FIELD_LABELS.statusBubble} fallback />
          <NumberField draft={auto} path={paths.fontScale} name={PET_FIELD_LABELS.fontScale} min={0.75} max={1.5} step={0.05} fallback={DEFAULT_PET.fontScale} />
        </fieldset>
        <div className="pet-settings-preview" role="img" aria-label={zh ? "宠物预览" : "Pet preview"}><PetScene settings={{ ...readVisualSettings(draft.doc).pet, enabled: true, visible: true }} status="running" /></div>
      </div>
    </section>
    <SettingsSaveBar draft={draft} pending={pending} savedText={zh ? "已保存。" : "Saved."} />
  </div>;
}
