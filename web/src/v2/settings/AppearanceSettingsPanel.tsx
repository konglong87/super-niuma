import { ImagePlus, Link, Trash2, Upload } from "lucide-react";
import { useRef, type ChangeEvent, type JSX } from "react";
import { useI18n } from "../../lib/i18n";
import { settingsValue, type GlobalSettingsDraft, type SettingsPath } from "./globalSettingsDraft";
import { APPEARANCE_ROOT, APPEARANCE_FIELD_LABELS, DEFAULT_APPEARANCE, readableOn, readVisualSettings, THEME_COLORS } from "./globalVisualSettings";
import { SettingsSaveBar } from "./SettingsSaveBar";
import { useAutoSave } from "./useAutoSave";
import type { DesktopBackgroundImage, DesktopBackgroundMode } from "../desktopServiceBridge";

type DesktopBackgroundControls = {
  available: boolean;
  background: DesktopBackgroundImage;
  busy: boolean;
  error: string;
  save: (dataURL: string, name: string) => Promise<DesktopBackgroundImage | null>;
  setMode: (mode: DesktopBackgroundMode) => Promise<DesktopBackgroundImage | null>;
  clear: () => Promise<boolean>;
};

type Props = { draft: GlobalSettingsDraft; desktopBackground: DesktopBackgroundControls; theme: "light" | "dark" };

const paths = {
  enabled: [...APPEARANCE_ROOT, "enabled"] as const,
  backgroundColor: [...APPEARANCE_ROOT, "backgroundColor"] as const,
  backgroundImage: [...APPEARANCE_ROOT, "backgroundImage"] as const,
  overlayOpacity: [...APPEARANCE_ROOT, "overlayOpacity"] as const,
  sidebarSurfaceOpacity: [...APPEARANCE_ROOT, "sidebarSurfaceOpacity"] as const,
  emptyBlur: [...APPEARANCE_ROOT, "emptyBlur"] as const,
  conversationBlur: [...APPEARANCE_ROOT, "conversationBlur"] as const,
  composerBlur: [...APPEARANCE_ROOT, "composerBlur"] as const,
  bubbleOpacity: [...APPEARANCE_ROOT, "bubbleOpacity"] as const
} as const;

function label(language: "en" | "zh", value: readonly [string, string]): string {
  return value[language === "zh" ? 0 : 1];
}

function toggleValue(value: unknown): boolean {
  return value === true;
}

function numberValue(value: unknown, fallback: number): number {
  return typeof value === "number" && Number.isFinite(value) ? value : fallback;
}

function Field({ draft, path, name, type = "text", min, max, step, fallback, colorFallback = "", placeholder, percentage = false }: { draft: GlobalSettingsDraft; path: SettingsPath; name: readonly [string, string]; type?: "text" | "color" | "range" | "number"; min?: number; max?: number; step?: number; fallback?: number; colorFallback?: string; placeholder?: string; percentage?: boolean }): JSX.Element {
  const { language } = useI18n();
  const current = settingsValue(draft.doc, path);
  const text = typeof current === "string" && current ? current : colorFallback;
  const value = type === "range" || type === "number" ? numberValue(current, fallback ?? min ?? 0) : text;
  return <label className={`visual-settings-field${type === "range" ? " visual-settings-range" : ""}`}>
    <span>{label(language, name)}</span>
    <input aria-label={label(language, name)} type={type} value={value} min={min} max={max} step={step} placeholder={placeholder} onChange={(event) => draft.setField(path, type === "range" || type === "number" ? Number(event.target.value) : event.target.value)} />
    {type === "range" ? <output>{typeof value === "number" ? (percentage ? Math.round(value * 100) : value) : 0}{percentage ? "%" : " px"}</output> : null}
  </label>;
}

function Toggle({ draft, path, name }: { draft: GlobalSettingsDraft; path: SettingsPath; name: readonly [string, string] }): JSX.Element {
  const { language } = useI18n();
  const text = label(language, name);
  return <label className="visual-settings-toggle"><span>{text}</span><input aria-label={text} role="switch" type="checkbox" aria-checked={toggleValue(settingsValue(draft.doc, path))} checked={toggleValue(settingsValue(draft.doc, path))} onChange={(event) => draft.setField(path, event.target.checked)} /></label>;
}

export function AppearanceSettingsPanel({ draft, desktopBackground, theme }: Props): JSX.Element {
  const { language } = useI18n();
  const zh = language === "zh";
  const disabled = draft.loading || !draft.doc || Boolean(draft.syntaxError);
  const { auto, pending } = useAutoSave(draft);
  const enabled = toggleValue(settingsValue(draft.doc, paths.enabled));
  const { appearance } = readVisualSettings(draft.doc, desktopBackground.background);
  const hardToRead = enabled && !appearance.backgroundImage && !readableOn(appearance.backgroundColor, theme, appearance.overlayOpacity);
  const fileInput = useRef<HTMLInputElement>(null);
  const backgroundMode = desktopBackground.available && desktopBackground.background.mode === "local" ? "local" : "external";
  const onFileChange = async (event: ChangeEvent<HTMLInputElement>): Promise<void> => {
    const file = event.target.files?.[0];
    event.target.value = "";
    if (!file) return;
    const dataURL = await readFileAsDataURL(file);
    await desktopBackground.save(dataURL, file.name);
  };
  const selectLocalBackground = (): void => {
    if (desktopBackground.background.data_url) {
      void desktopBackground.setMode("local");
      return;
    }
    fileInput.current?.click();
  };
  return <div className="visual-settings-panel">
    <section className="visual-settings-section">
      <input ref={fileInput} type="file" accept="image/png,image/jpeg,image/webp,image/gif" hidden onChange={(event) => void onFileChange(event)} />
      <div className="visual-settings-section-heading"><div><h2>{zh ? "自定义背景" : "Custom background"}</h2><p>{enabled ? (zh ? "改动会立刻显示在当前页面，并自动保存。" : "Changes show on this page right away and save themselves.") : (zh ? "打开后可以换背景，并调整下面的效果。" : "Turn this on to change the background and the effects below.")}</p></div><Toggle draft={auto} path={paths.enabled} name={APPEARANCE_FIELD_LABELS.enabled} /></div>
      <fieldset className="visual-settings-grid" disabled={disabled || !enabled}>
        <div className="visual-settings-color">
          <Field draft={auto} path={paths.backgroundColor} name={APPEARANCE_FIELD_LABELS.backgroundColor} type="color" colorFallback={THEME_COLORS[theme].background} />
          {appearance.backgroundColor ? <div className="settings-actions">{hardToRead ? <span role="status">{theme === "dark" ? (zh ? "这个颜色在深色主题下太亮，字会看不清。" : "Too light for the dark theme: text will be hard to read.") : (zh ? "这个颜色在浅色主题下太深，字会看不清。" : "Too dark for the light theme: text will be hard to read.")}</span> : null}<button type="button" className="settings-link" onClick={() => auto.setField(paths.backgroundColor, "")}>{zh ? "跟随主题" : "Follow the theme"}</button></div> : null}
        </div>
        {desktopBackground.available ? <div className="visual-settings-field visual-settings-background-source">
          <span>{zh ? "背景图片来源" : "Background source"}</span>
          <div className="visual-settings-source-options" role="group" aria-label={zh ? "背景图片来源" : "Background source"}>
            <button type="button" aria-pressed={backgroundMode === "external"} disabled={disabled || desktopBackground.busy} onClick={() => void desktopBackground.setMode("external")}><Link size={15} />{zh ? "外部链接" : "External URL"}</button>
            <button type="button" aria-pressed={backgroundMode === "local"} disabled={disabled || desktopBackground.busy} onClick={selectLocalBackground}><ImagePlus size={15} />{zh ? "本地图片" : "Local image"}</button>
          </div>
        </div> : <Field draft={auto} path={paths.backgroundImage} name={APPEARANCE_FIELD_LABELS.backgroundImage} placeholder="https://..." />}
        {desktopBackground.available && backgroundMode === "external" ? <Field draft={auto} path={paths.backgroundImage} name={APPEARANCE_FIELD_LABELS.backgroundImage} placeholder="https://..." /> : null}
        {desktopBackground.available && backgroundMode === "local" ? <div className="visual-settings-field visual-settings-local-background">
          <span>{zh ? "本地背景图片" : "Local background image"}</span>
          {desktopBackground.background.data_url ? <div className="visual-settings-local-background-card">
            <img src={desktopBackground.background.data_url} alt={desktopBackground.background.name || (zh ? "当前本地背景" : "Current local background")} />
            <div><strong>{desktopBackground.background.name || (zh ? "本地图片" : "Local image")}</strong><small>{zh ? "图片已保存到桌面端本地目录" : "Stored in the desktop app data directory"}</small></div>
          </div> : <div className="visual-settings-local-background-empty">{zh ? "尚未选择本地图片" : "No local image selected"}</div>}
          <div className="visual-settings-local-background-actions">
            <button type="button" disabled={disabled || desktopBackground.busy} onClick={() => fileInput.current?.click()}><Upload size={15} />{desktopBackground.background.data_url ? (zh ? "替换图片" : "Replace image") : (zh ? "选择图片" : "Choose image")}</button>
            {desktopBackground.background.data_url ? <button type="button" disabled={disabled || desktopBackground.busy} onClick={() => void desktopBackground.clear()}><Trash2 size={15} />{zh ? "移除" : "Remove"}</button> : null}
          </div>
        </div> : null}
        <Field draft={auto} path={paths.overlayOpacity} name={APPEARANCE_FIELD_LABELS.overlayOpacity} type="range" min={0} max={1} step={0.05} fallback={DEFAULT_APPEARANCE.overlayOpacity} percentage />
        <Field draft={auto} path={paths.sidebarSurfaceOpacity} name={APPEARANCE_FIELD_LABELS.sidebarSurfaceOpacity} type="range" min={0} max={1} step={0.01} fallback={DEFAULT_APPEARANCE.sidebarSurfaceOpacity} percentage />
        <Field draft={auto} path={paths.bubbleOpacity} name={APPEARANCE_FIELD_LABELS.bubbleOpacity} type="range" min={0.2} max={1} step={0.05} fallback={DEFAULT_APPEARANCE.bubbleOpacity} percentage />
      </fieldset>
    </section>
    <section className="visual-settings-section">
      <div className="visual-settings-section-heading"><div><h2>{zh ? "背景模糊" : "Background blur"}</h2><p>{zh ? "数值越大，文字后面的背景越模糊，越容易看清字。" : "Higher values blur what is behind the text, which makes it easier to read."}</p></div></div>
      <fieldset className="visual-settings-grid" disabled={disabled || !enabled}>
        <Field draft={auto} path={paths.emptyBlur} name={APPEARANCE_FIELD_LABELS.emptyBlur} type="range" min={0} max={24} step={1} fallback={DEFAULT_APPEARANCE.emptyBlur} />
        <Field draft={auto} path={paths.conversationBlur} name={APPEARANCE_FIELD_LABELS.conversationBlur} type="range" min={0} max={24} step={1} fallback={DEFAULT_APPEARANCE.conversationBlur} />
        <Field draft={auto} path={paths.composerBlur} name={APPEARANCE_FIELD_LABELS.composerBlur} type="range" min={0} max={24} step={1} fallback={DEFAULT_APPEARANCE.composerBlur} />
      </fieldset>
    </section>
    {desktopBackground.error ? <p className="visual-settings-error" role="alert">{desktopBackground.error}</p> : null}
    <SettingsSaveBar draft={draft} pending={pending} savedText={zh ? "已保存。" : "Saved."} />
  </div>;
}

function readFileAsDataURL(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.addEventListener("load", () => resolve(typeof reader.result === "string" ? reader.result : ""));
    reader.addEventListener("error", () => reject(reader.error ?? new Error("Unable to read the selected image.")));
    reader.readAsDataURL(file);
  });
}
