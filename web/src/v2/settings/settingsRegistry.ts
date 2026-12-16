import type { LucideIcon } from "lucide-react";
import { Activity, Bot, Brain, Cpu, Database, FileJson2, Layers, ListChecks, Monitor, Settings2, Sparkles, Star, Users, WandSparkles } from "lucide-react";
import type { SettingsSection } from "../routes";

export type SettingsNavItem = {
  key: SettingsSection;
  icon: LucideIcon;
  zh: string;
  en: string;
  description: readonly [string, string];
  advanced?: boolean;
  desktopOnly?: boolean;
};

export type SettingsNavGroup = {
  key: string;
  zh: string;
  en: string;
  items: readonly SettingsNavItem[];
};

const item = (key: SettingsSection, icon: LucideIcon, zh: string, en: string, description: readonly [string, string], advanced = false, desktopOnly = false): SettingsNavItem => ({ key, icon, zh, en, description, advanced, desktopOnly });

export const SETTINGS_NAV_GROUPS: readonly SettingsNavGroup[] = [
  {
    key: "workspace",
    zh: "工作区",
    en: "Workspace",
    items: [
      item("general", Settings2, "通用设置", "General", ["管理语言、主题和会话界面偏好。", "Manage language, theme and conversation preferences."]),
      item("appearance", WandSparkles, "外观与背景", "Appearance · Skin", ["调整背景、遮罩和内容层的视觉效果。", "Tune backgrounds, overlays and content surfaces."]),
      item("pet", Bot, "桌面宠物", "Pet", ["配置陪伴角色的显示、位置和动画。", "Configure the companion's visibility, placement and animation."])
    ]
  },
  {
    key: "operations",
    zh: "运行配置",
    en: "Operations",
    items: [
      item("models", Cpu, "模型", "Models", ["先配置主模型，再按需设置备用模型、电脑操作和图片生成。", "Set up your primary model first, then optional fallbacks, computer use and images."]),
      item("observability", Activity, "运行状态", "Observability", ["查看服务是否正常、用量和最近的运行记录。", "Read service health, telemetry and recorded usage."]),
      item("profiles", Layers, "智能体", "Agent definitions", ["设置智能体的身份、能力、权限和发布版本。", "Define an agent's identity, capabilities, permissions and published versions."]),
      item("feishu", WandSparkles, "飞书", "Feishu connections", ["连接飞书账号并绑定机器人。", "Connect Feishu accounts and prepare bot bindings; Worker controls live elsewhere."]),
      item("teams", Users, "团队", "Teams", ["把多个智能体组成协作团队。", "Compose collaborative teams from profiles."])
    ]
  },
  {
    key: "library",
    zh: "内容库",
    en: "Library",
    items: [
      item("prompts", Star, "常用提示词", "Common prompts", ["维护可复用的提示词模板。", "Maintain reusable prompt templates."]),
      item("memory", Brain, "记忆", "Memory", ["查看和维护桌面端持久记忆。", "View and maintain desktop memory."]),
      item("skills", Sparkles, "技能", "Skills", ["查看和维护智能体可以使用的技能。", "View and maintain injectable skills."])
    ]
  },
  {
    key: "advanced",
    zh: "高级",
    en: "Advanced",
    items: [
      item("agent", Bot, "默认智能体", "Entry assignments", ["选择桌面、手机和聊天渠道分别使用哪个智能体。", "Choose which published agent definition each entry point uses."], true),
      item("provisioning", Monitor, "后台服务", "Worker runtime", ["检查、启动、重启或停止聊天渠道的后台服务。", "Preflight, start, restart, stop and inspect channel Worker status."], true),
      item("session-backend", Database, "会话存储", "Session storage", ["选择聊天记录保存在哪里，切换后会重启本机服务。", "Choose the desktop chat event store; the local service restarts after switching."], true, true),
      item("json", FileJson2, "配置文件", "Settings JSON", ["直接编辑配置文件，内容与模型设置同步。", "Edit the global settings document, synchronized with the model form."], true),
      item("effective", ListChecks, "当前配置", "Effective configuration", ["查看实际生效的配置，用于排查问题。", "Compare resolved files, server startup defaults and session configuration."], true)
    ]
  }
];

export const SETTINGS_NAV_ITEMS = SETTINGS_NAV_GROUPS.flatMap((group) => group.items);

export function settingsNavItem(section: SettingsSection): SettingsNavItem {
  return SETTINGS_NAV_ITEMS.find((item) => item.key === section) ?? SETTINGS_NAV_ITEMS[0];
}
