import type { CSSProperties } from "react";
import type { SettingsDoc } from "../../lib/types";
import type { DesktopBackgroundImage } from "../desktopServiceBridge";
import { DEFAULT_PET_MODEL } from "../components/petAssets";
import { settingsValue, type SettingsPath } from "./globalSettingsDraft";

export const APPEARANCE_ROOT = ["appearance"] as const satisfies SettingsPath;
export const PET_ROOT = ["pet"] as const satisfies SettingsPath;

export type AppearanceSettings = {
  enabled: boolean;
  backgroundColor: string;
  backgroundImage: string;
  overlayOpacity: number;
  sidebarSurfaceOpacity: number;
  emptyBlur: number;
  conversationBlur: number;
  composerBlur: number;
  bubbleOpacity: number;
};

export type PetSettings = {
  enabled: boolean;
  visible: boolean;
  model: string;
  scale: number;
  right: number;
  bottom: number;
  animation: string;
  statusBubble: boolean;
  fontScale: number;
};

export type GlobalVisualSettings = {
  appearance: AppearanceSettings;
  pet: PetSettings;
};

export const DEFAULT_APPEARANCE: AppearanceSettings = {
  enabled: false,
  backgroundColor: "", // follow the theme
  backgroundImage: "",
  overlayOpacity: 0,
  sidebarSurfaceOpacity: 0.46,
  emptyBlur: 0,
  conversationBlur: 0,
  composerBlur: 0,
  bubbleOpacity: 1
};

export const DEFAULT_PET: PetSettings = {
  enabled: false,
  visible: true,
  model: DEFAULT_PET_MODEL,
  scale: 1,
  right: 24,
  bottom: 20,
  animation: "idle",
  statusBubble: true,
  fontScale: 1
};

const NUMBER_LIMITS = {
  overlayOpacity: [0, 1],
  sidebarSurfaceOpacity: [0, 1],
  emptyBlur: [0, 24],
  conversationBlur: [0, 24],
  composerBlur: [0, 24],
  bubbleOpacity: [0.2, 1],
  scale: [0.5, 2],
  right: [0, 160],
  bottom: [0, 160],
  fontScale: [0.75, 1.5]
} as const;

function booleanValue(value: unknown, fallback: boolean): boolean {
  return typeof value === "boolean" ? value : fallback;
}

function stringValue(value: unknown, fallback: string): string {
  return typeof value === "string" ? value : fallback;
}

function numberValue(value: unknown, fallback: number, limits: readonly [number, number]): number {
  if (typeof value !== "number" || !Number.isFinite(value)) return fallback;
  return Math.min(limits[1], Math.max(limits[0], value));
}

function colorValue(value: unknown, fallback: string): string {
  if (typeof value !== "string") return fallback;
  const trimmed = value.trim();
  return /^#[0-9a-f]{3,8}$/i.test(trimmed) ? trimmed : fallback;
}

function backgroundImageValue(value: unknown): string {
  if (typeof value !== "string") return "";
  const trimmed = value.trim();
  if (!trimmed) return "";
  return /^(?:https?:\/\/|\/|\.\/)/i.test(trimmed) ? trimmed : "";
}

export function readVisualSettings(doc: SettingsDoc | null | undefined, desktopBackground?: DesktopBackgroundImage | null): GlobalVisualSettings {
  const appearance = (settingsValue(doc, APPEARANCE_ROOT) || {}) as Record<string, unknown>;
  const pet = (settingsValue(doc, PET_ROOT) || {}) as Record<string, unknown>;
  const localBackground = desktopBackground?.mode === "local" && desktopBackground.data_url ? desktopBackground.data_url : "";
  return {
    appearance: {
      enabled: booleanValue(appearance.enabled, DEFAULT_APPEARANCE.enabled),
      backgroundColor: colorValue(appearance.backgroundColor, DEFAULT_APPEARANCE.backgroundColor),
      backgroundImage: localBackground || backgroundImageValue(appearance.backgroundImage),
      overlayOpacity: numberValue(appearance.overlayOpacity, DEFAULT_APPEARANCE.overlayOpacity, NUMBER_LIMITS.overlayOpacity),
      sidebarSurfaceOpacity: numberValue(appearance.sidebarSurfaceOpacity, DEFAULT_APPEARANCE.sidebarSurfaceOpacity, NUMBER_LIMITS.sidebarSurfaceOpacity),
      emptyBlur: numberValue(appearance.emptyBlur, DEFAULT_APPEARANCE.emptyBlur, NUMBER_LIMITS.emptyBlur),
      conversationBlur: numberValue(appearance.conversationBlur, DEFAULT_APPEARANCE.conversationBlur, NUMBER_LIMITS.conversationBlur),
      composerBlur: numberValue(appearance.composerBlur, DEFAULT_APPEARANCE.composerBlur, NUMBER_LIMITS.composerBlur),
      bubbleOpacity: numberValue(appearance.bubbleOpacity, DEFAULT_APPEARANCE.bubbleOpacity, NUMBER_LIMITS.bubbleOpacity)
    },
    pet: {
      enabled: booleanValue(pet.enabled, DEFAULT_PET.enabled),
      visible: booleanValue(pet.visible, DEFAULT_PET.visible),
      model: stringValue(pet.model, DEFAULT_PET.model),
      scale: numberValue(pet.scale, DEFAULT_PET.scale, NUMBER_LIMITS.scale),
      right: numberValue(pet.right, DEFAULT_PET.right, NUMBER_LIMITS.right),
      bottom: numberValue(pet.bottom, DEFAULT_PET.bottom, NUMBER_LIMITS.bottom),
      animation: stringValue(pet.animation, DEFAULT_PET.animation),
      statusBubble: booleanValue(pet.statusBubble, DEFAULT_PET.statusBubble),
      fontScale: numberValue(pet.fontScale, DEFAULT_PET.fontScale, NUMBER_LIMITS.fontScale)
    }
  };
}

/** What the page shows behind and in front of a custom background, as in styles.css. */
export const THEME_COLORS = {
  light: { background: "#f6f6f7", surface: "#ffffff", mutedText: "#63636b" },
  dark: { background: "#18181a", surface: "#212124", mutedText: "#a5a5ad" }
} as const;

const channels = (hex: string): number[] => [1, 3, 5].map((at) => Number.parseInt(hex.slice(at, at + 2), 16));
function luminance(rgb: number[]): number {
  const [r, g, b] = rgb.map((value) => { const c = value / 255; return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4; });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

/** Whether the page's text stays readable (WCAG AA, 4.5:1) on a #rrggbb background under the overlay. */
export function readableOn(color: string, theme: keyof typeof THEME_COLORS, overlayOpacity: number): boolean {
  if (!/^#[0-9a-f]{6}$/i.test(color)) return true;
  const { surface, mutedText } = THEME_COLORS[theme];
  const over = channels(surface);
  const seen = luminance(channels(color).map((value, i) => value * (1 - overlayOpacity) + over[i] * overlayOpacity));
  const text = luminance(channels(mutedText));
  return (Math.max(seen, text) + 0.05) / (Math.min(seen, text) + 0.05) >= 4.5;
}

export function visualSettingsStyle(settings: GlobalVisualSettings): CSSProperties {
  const { appearance } = settings;
  return {
    "--webui2-visual-background-color": appearance.backgroundColor || "var(--webui2-bg)",
    "--webui2-visual-background-image": appearance.backgroundImage ? `url("${appearance.backgroundImage.replaceAll('"', "")}")` : "none",
    "--webui2-visual-overlay-opacity": String(appearance.overlayOpacity),
    "--webui2-sidebar-surface-opacity": `${Math.round(appearance.sidebarSurfaceOpacity * 100)}%`,
    "--webui2-visual-empty-blur": `${appearance.emptyBlur}px`,
    "--webui2-visual-conversation-blur": `${appearance.conversationBlur}px`,
    "--webui2-visual-composer-blur": `${appearance.composerBlur}px`,
    "--webui2-visual-bubble-opacity": String(appearance.bubbleOpacity)
  } as CSSProperties;
}

export function visualSettingsForPreview(doc: SettingsDoc | null | undefined): GlobalVisualSettings | null {
  return doc ? readVisualSettings(doc) : null;
}

export const APPEARANCE_FIELD_LABELS = {
  enabled: ["启用自定义背景", "Use a custom background"],
  backgroundColor: ["背景颜色", "Background color"],
  backgroundImage: ["背景图片地址", "Background image URL"],
  overlayOpacity: ["遮罩深浅", "Overlay opacity"],
  sidebarSurfaceOpacity: ["侧栏不透明度", "Sidebar surface opacity"],
  emptyBlur: ["首页模糊", "Empty-state blur"],
  conversationBlur: ["对话区模糊", "Conversation blur"],
  composerBlur: ["输入框模糊", "Composer blur"],
  bubbleOpacity: ["气泡不透明度", "Bubble opacity"]
} as const;

export const PET_FIELD_LABELS = {
  enabled: ["启用桌面宠物", "Enable pet"],
  visible: ["在窗口里显示", "Show pet"],
  model: ["角色", "Character"],
  scale: ["大小", "Scale"],
  right: ["离右边的距离", "Default right offset"],
  bottom: ["离底边的距离", "Default bottom offset"],
  animation: ["动作", "Animation"],
  statusBubble: ["显示状态气泡", "Show status bubble"],
  fontScale: ["气泡文字大小", "Font scale"]
} as const;
