const zh = {
  segmentLabel: "视图", segmentOrders: "工单", segmentTeam: "团队",
  title: "Bot 团队", intro: "名册、待处理事项、任务、技能与例程，以及完整审计。所有数据只在本机。",
  unavailable: "团队功能不可用", loading: "正在加载团队…", refresh: "刷新团队", pollError: "团队数据读取失败，将自动重试。",
  notReady: "团队尚未就绪，请先在平台配置中启用团队。", overview: "团队概览", filterAll: "全部", tabsLabel: "团队内容",
  errors: {
    unknown: "该条目已不存在，已刷新", conflict: "已被修改，已刷新", capacity: "已达到数量上限", invalid: "输入无效，请检查后重试", unavailable: "团队功能暂时不可用", no_eligible_bot: "没有可分派的 Bot",
  },
  roster: {
    title: "名册", empty: "还没有 Bot。新建一个，给它职责和工具授权。", create: "新建 Bot", edit: "编辑", enable: "启用", disable: "停用", disabled: "已停用",
    handle: "Handle", displayName: "显示名", role: "角色", responsibility: "职责", profile: "平台 Profile", worker: "执行", reviewer: "审查",
    save: "保存", saving: "保存中…", close: "关闭", current: "当前任务", more: "{name} 的更多操作", noCurrent: "暂无任务", handleHint: "小写字母开头，仅含小写字母、数字、连字符，2–32 位，创建后不可改。",
    errors: { handle: "Handle 格式无效", name: "请填写显示名", responsibility: "请填写职责（不超过 1000 字节）", profile: "请填写平台 Profile" },
  },
  activity: { idle: "空闲", working: "工作中", waiting: "等待中", blocked: "受阻" },
  inbox: {
    title: "待处理", empty: "没有需要你处理的事项。", memories: "记忆候选", blocked: "阻塞的任务", clarify: "等待澄清",
    approve: "批准", reject: "拒绝记忆", confirmReject: "确认拒绝", cancel: "取消任务", confirmCancel: "确认取消", back: "返回", unblock: "解除阻塞",
    pickBot: "指定 Bot", resubmit: "重新提交", noBot: "没有可选的执行 Bot", original: "原文", layer: "层级", truncated: "原文过长，已被截断，无法重新提交。请在任务详情里查看，并重新创建任务。",
  },
  tasks: {
    title: "任务", empty: "没有任务。", filter: "按状态筛选", all: "全部状态", open: "查看详情", close: "收起", attempt: "第 {n} 次尝试",
    original: "原文", assignments: "分派依据", artifacts: "产物", handoffs: "交接", handoffOut: "交出", handoffIn: "收到", timeline: "事件时间线",
    showTimeline: "展开事件时间线", hideTimeline: "收起事件时间线", noAssignments: "还没有分派记录", noArtifacts: "没有产物", noHandoffs: "没有交接", noEvents: "没有事件",
    candidates: "候选", excluded: "排除", model: "模型", reason: "理由", version: "版本", detailLoading: "正在加载详情…", clarify: "等待澄清",
  },
  states: {
    recorded: "已登记", waiting: "等待澄清", routed: "已分派", running: "执行中", needs_review: "待审查", in_review: "审查中", done: "已完成", blocked: "已阻塞", cancelled: "已取消",
  },
  basis: { explicit: "显式指定", rule: "规则命中", llm: "模型选择", fallback: "默认兜底" },
  prompts: {
    title: "技能与例程", empty: "还没有技能或例程。", create: "新建", edit: "编辑", enable: "启用", disable: "停用", disabled: "已停用",
    name: "名称", kind: "类型", skill: "技能", routine: "例程", bot: "绑定 Bot", noBot: "不绑定", schedule: "cron（分 时 日 月 周）", scheduleHint: "5 段，例如 0 9 * * 1-5",
    body: "正文", save: "保存", saving: "保存中…", close: "关闭", lastSlot: "上次触发",
    errors: { name: "名称格式无效", body: "请填写正文（不超过 8 KiB）", bot: "例程必须绑定 Bot", schedule: "cron 必须是 5 段" },
  },
  audit: {
    title: "审计", empty: "没有审计记录。", filter: "按类型筛选", all: "全部类型", more: "加载更多", task: "任务", actor: "操作者",
    kinds: { task_event: "任务事件", assignment: "分派", handoff: "交接", memory: "记忆" },
  },
  layers: { global: "全局", bot: "Bot", chat: "聊天", user: "用户" },
} as const;

type Widen<T> = T extends string ? string : { [K in keyof T]: Widen<T[K]> };
export type TeamCopy = Widen<typeof zh>;

const en: TeamCopy = {
  segmentLabel: "View", segmentOrders: "Work orders", segmentTeam: "Team",
  title: "Bot team", intro: "Roster, pending items, tasks, skills and routines, and the full audit trail. All data stays on this machine.",
  unavailable: "Team features are unavailable", loading: "Loading the team…", refresh: "Refresh team", pollError: "Team data could not be read. Retrying automatically.",
  notReady: "The team is not ready. Enable the team in the platform configuration first.", overview: "Team overview", filterAll: "All", tabsLabel: "Team content",
  errors: {
    unknown: "That item no longer exists. Refreshed.", conflict: "Changed elsewhere. Refreshed.", capacity: "The limit has been reached", invalid: "Invalid input. Check it and retry.", unavailable: "Team features are temporarily unavailable", no_eligible_bot: "No bot is available to take the task",
  },
  roster: {
    title: "Roster", empty: "No bots yet. Create one and give it a responsibility and tool grants.", create: "New bot", edit: "Edit", enable: "Enable", disable: "Disable", disabled: "Disabled",
    handle: "Handle", displayName: "Display name", role: "Role", responsibility: "Responsibility", profile: "Platform profile", worker: "Worker", reviewer: "Reviewer",
    save: "Save", saving: "Saving…", close: "Close", current: "Current task", more: "More actions for {name}", noCurrent: "No task right now", handleHint: "Starts with a lowercase letter; lowercase letters, digits and hyphens only; 2–32 characters; fixed after creation.",
    errors: { handle: "Invalid handle", name: "Enter a display name", responsibility: "Enter a responsibility (at most 1000 bytes)", profile: "Enter a platform profile" },
  },
  activity: { idle: "Idle", working: "Working", waiting: "Waiting", blocked: "Blocked" },
  inbox: {
    title: "Pending", empty: "Nothing needs your attention.", memories: "Memory candidates", blocked: "Blocked tasks", clarify: "Waiting for clarification",
    approve: "Approve", reject: "Reject memory", confirmReject: "Confirm reject", cancel: "Cancel task", confirmCancel: "Confirm cancel", back: "Back", unblock: "Unblock",
    pickBot: "Assign to bot", resubmit: "Resubmit", noBot: "No worker bot available", original: "Original text", layer: "Layer", truncated: "The original text was too long and has been cut, so it cannot be resubmitted. Create the task again instead.",
  },
  tasks: {
    title: "Tasks", empty: "No tasks.", filter: "Filter by state", all: "All states", open: "Details", close: "Collapse", attempt: "Attempt {n}",
    original: "Original text", assignments: "Assignment", artifacts: "Artifacts", handoffs: "Handoffs", handoffOut: "Sent", handoffIn: "Received", timeline: "Event timeline",
    showTimeline: "Show event timeline", hideTimeline: "Hide event timeline", noAssignments: "No assignment yet", noArtifacts: "No artifacts", noHandoffs: "No handoffs", noEvents: "No events",
    candidates: "Candidates", excluded: "Excluded", model: "Model", reason: "Reason", version: "Version", detailLoading: "Loading details…", clarify: "Waiting for clarification",
  },
  states: {
    recorded: "Recorded", waiting: "Needs clarification", routed: "Assigned", running: "Running", needs_review: "Awaiting review", in_review: "In review", done: "Done", blocked: "Blocked", cancelled: "Cancelled",
  },
  basis: { explicit: "Explicit", rule: "Rule", llm: "Model choice", fallback: "Default fallback" },
  prompts: {
    title: "Skills and routines", empty: "No skills or routines yet.", create: "New", edit: "Edit", enable: "Enable", disable: "Disable", disabled: "Disabled",
    name: "Name", kind: "Type", skill: "Skill", routine: "Routine", bot: "Bound bot", noBot: "Not bound", schedule: "cron (min hour day month weekday)", scheduleHint: "5 fields, e.g. 0 9 * * 1-5",
    body: "Body", save: "Save", saving: "Saving…", close: "Close", lastSlot: "Last fired",
    errors: { name: "Invalid name", body: "Enter a body (at most 8 KiB)", bot: "A routine must be bound to a bot", schedule: "cron must have 5 fields" },
  },
  audit: {
    title: "Audit", empty: "No audit records.", filter: "Filter by type", all: "All types", more: "Load more", task: "Task", actor: "Actor",
    kinds: { task_event: "Task event", assignment: "Assignment", handoff: "Handoff", memory: "Memory" },
  },
  layers: { global: "Global", bot: "Bot", chat: "Chat", user: "User" },
};

export const TEAM_COPY: Record<"zh" | "en", TeamCopy> = { zh, en };
