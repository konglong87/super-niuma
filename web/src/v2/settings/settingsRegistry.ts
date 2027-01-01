import type { LucideIcon } from "lucide-react";
import { Activity, ArrowLeftRight, BarChart3, Bot, Brain, Cpu, Database, FileJson2, Globe, Layers, Link2, ListChecks, Monitor, Network, Settings2, SlidersHorizontal, Sparkles, Star, Users, WandSparkles } from "lucide-react";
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
  icon: LucideIcon;
  zh: string;
  en: string;
  items: readonly SettingsNavItem[];
};

const item = (key: SettingsSection, icon: LucideIcon, zh: string, en: string, description: readonly [string, string], advanced = false, desktopOnly = false): SettingsNavItem => ({ key, icon, zh, en, description, advanced, desktopOnly });

// Seven top-level groups. A group with several pages shows them as sub-items while it is open;
// everything that only matters for troubleshooting or channel operation lives under "Advanced".
export const SETTINGS_NAV_GROUPS: readonly SettingsNavGroup[] = [
  {
    key: "general",
    icon: Settings2,
    zh: "通用",
    en: "General",
    items: [
      item("general", Settings2, "通用设置", "General", ["管理语言、主题和会话界面偏好。", "Manage language, theme and conversation preferences."]),
      item("appearance", WandSparkles, "外观与背景", "Appearance · Skin", ["调整背景、遮罩和内容层的视觉效果。", "Tune backgrounds, overlays and content surfaces."]),
      item("pet", Bot, "桌面宠物", "Pet", ["配置陪伴角色的显示、位置和动画。", "Configure the companion's visibility, placement and animation."])
    ]
  },
  {
    key: "models",
    icon: Cpu,
    zh: "模型",
    en: "Models",
    items: [
      item("models", Cpu, "快速配置", "Quick setup", ["先配置主模型，再按需设置备用模型、电脑操作和图片生成。", "Set up your primary model first, then optional fallbacks, computer use and images."]),
      item("models-advanced", Settings2, "高级配置", "Advanced", ["管理主模型连接与备用模型。", "Manage the primary connection and fallback models."]),
      item("models-computer", Monitor, "电脑操作", "Computer use", ["选择电脑操作使用哪些能看图的模型。", "Choose which vision models computer use may call."]),
      item("models-images", Sparkles, "图片生成", "Image generation", ["单独配置图片模型与生成限制。", "Configure the image model and generation limits."]),
      item("models-gateway", Network, "网关", "Gateway", ["把模型和路由组开放给本机其他 Agent 使用。", "Share models and route groups with other agents on this computer."], false, true)
    ]
  },
  {
    key: "agents",
    icon: Layers,
    zh: "智能体",
    en: "Agents",
    items: [
      item("profiles", Layers, "智能体", "Agent definitions", ["设定智能体是谁、能做什么、有哪些权限。", "Decide who an agent is, what it can do and what it may touch."]),
      item("teams", Users, "团队", "Teams", ["把多个智能体组成协作团队。", "Compose collaborative teams from profiles."])
    ]
  },
  {
    key: "library",
    icon: Star,
    zh: "内容库",
    en: "Library",
    items: [
      item("prompts", Star, "常用提示词", "Common prompts", ["维护可复用的提示词模板。", "Maintain reusable prompt templates."]),
      item("memory", Brain, "记忆", "Memory", ["查看和维护桌面端持久记忆。", "View and maintain desktop memory."]),
      item("skills", Sparkles, "技能", "Skills", ["查看和维护智能体可以使用的技能。", "View and maintain injectable skills."])
    ]
  },
  {
    key: "connections",
    icon: Link2,
    zh: "连接",
    en: "Connections",
    items: [
      item("web-search", Globe, "联网搜索", "Web search", ["选择搜索网页和读取正文用哪些服务。", "Choose the services that search the web and read pages."]),
      item("feishu", WandSparkles, "飞书", "Feishu connections", ["把智能体接进飞书，在群聊和私聊里回复。", "Connect an agent to Feishu so it can answer in chats and groups."])
    ]
  },
  {
    key: "status",
    icon: Activity,
    zh: "运行状态",
    en: "Observability",
    items: [
      item("observability", Activity, "服务观测", "Service health", ["查看服务是否正常、用量和最近的运行记录。", "Read service health, telemetry and recorded usage."]),
      item("gateway-traffic", ArrowLeftRight, "网关流量", "Gateway traffic", ["看其他 Agent 经网关发出的每个请求：由谁应答、为什么改道、用了多少 Token。", "Every request other agents sent through the gateway: who answered, why it was rerouted and the tokens it used."], false, true),
      item("gateway-usage", BarChart3, "用量", "Usage", ["经网关的 Token 用量走势、按路由和来源的分布，以及供应商官方接口给出的额度。", "Gateway token usage over time, by route and by source, and the allowance providers report through their own APIs."], false, true)
    ]
  },
  {
    key: "advanced",
    icon: SlidersHorizontal,
    zh: "高级",
    en: "Advanced",
    items: [
      item("agent", Bot, "默认智能体", "Entry assignments", ["选择桌面、手机和聊天渠道分别使用哪个智能体。", "Choose which published agent definition each entry point uses."], true),
      item("provisioning", Monitor, "后台服务", "Worker runtime", ["聊天渠道靠后台服务收发消息，在这里启动、重启或停止。", "Chat channels send and receive through background services; start, restart or stop them here."], true),
      item("session-backend", Database, "会话存储", "Session storage", ["选择聊天记录保存在哪里，切换后会重启本机服务。", "Choose the desktop chat event store; the local service restarts after switching."], true, true),
      item("json", FileJson2, "配置文件", "Settings JSON", ["直接编辑配置文件，内容与模型设置同步。", "Edit the global settings document, synchronized with the model form."], true),
      item("effective", ListChecks, "当前配置", "Effective configuration", ["查看实际生效的配置，用于排查问题。", "Compare resolved files, server startup defaults and session configuration."], true)
    ]
  }
];

// Words people look for that are not in a page's name or description.
const KEYWORDS: Partial<Record<SettingsSection, string>> = {
  general: "语言 中文 英文 深色 浅色 主题 思考过程 详情面板 浮条 language theme dark light thinking inspector",
  appearance: "背景 图片 模糊 透明度 background wallpaper blur opacity",
  pet: "宠物 动画 pet mascot",
  models: "key 密钥 免费 登录 openrouter 智谱 主模型 free model login api",
  "models-advanced": "供应商 备用 协议 地址 token 思考强度 provider fallback protocol base url effort",
  "models-computer": "截图 看图 视觉 screenshot vision",
  "models-images": "画图 生图 尺寸 质量 image size quality",
  "models-gateway": "路由组 codex claude code cursor 端口 route group port",
  prompts: "模板 置顶 template pin",
  memory: "偏好 记住 preference remember",
  skills: "插件 plugin skill.md",
  "web-search": "搜索 联网 正文 必应 exa tavily 博查 searxng bing firecrawl key",
  feishu: "lark 机器人 渠道 bot channel",
  observability: "健康 日志 事件 health log telemetry",
  "gateway-traffic": "请求 改道 失败 request reroute error",
  "gateway-usage": "token 额度 费用 quota cost chart",
  provisioning: "worker 启动 停止 重启 start stop restart",
  "session-backend": "jsonl sqlite 聊天记录 history",
  json: "settings.json 编辑 edit",
  effective: "排查 来源 生效 debug source",
};

/** Pages whose name, group, description or keywords contain every word of the query, names first. */
export function searchSettings(query: string): SettingsNavItem[] {
  const words = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
  if (!words.length) return [];
  const hits = SETTINGS_NAV_GROUPS.flatMap((group) => group.items.map((item) => {
    const name = `${item.zh} ${item.en}`.toLowerCase();
    const all = `${name} ${group.zh} ${group.en} ${item.description.join(" ")} ${KEYWORDS[item.key] ?? ""}`.toLowerCase();
    return { item, rank: !words.every((word) => all.includes(word)) ? -1 : words.every((word) => name.includes(word)) ? 0 : 1 };
  }));
  return hits.filter(({ rank }) => rank >= 0).sort((a, b) => a.rank - b.rank).map(({ item }) => item);
}

export const SETTINGS_NAV_ITEMS = SETTINGS_NAV_GROUPS.flatMap((group) => group.items);

export function settingsNavItem(section: SettingsSection): SettingsNavItem {
  return SETTINGS_NAV_ITEMS.find((item) => item.key === section) ?? SETTINGS_NAV_ITEMS[0];
}

export function settingsNavGroup(section: SettingsSection): SettingsNavGroup {
  return SETTINGS_NAV_GROUPS.find((group) => group.items.some((item) => item.key === section)) ?? SETTINGS_NAV_GROUPS[0];
}
