import { describe, expect, it } from "vitest";
import { SETTINGS_NAV_ITEMS, searchSettings } from "./settingsRegistry";

describe("settings navigation semantics", () => {
  it("uses distinct beginner-facing names for definition, assignment, account and lifecycle concerns", () => {
    const byKey = new Map(SETTINGS_NAV_ITEMS.map((item) => [item.key, item]));
    const conceptKeys = ["profiles", "agent", "feishu", "provisioning"] as const;
    expect(byKey.get("profiles")?.zh).toBe("智能体");
    expect(byKey.get("agent")?.zh).toBe("默认智能体");
    expect(byKey.get("feishu")?.zh).toBe("飞书");
    expect(byKey.get("provisioning")?.zh).toBe("后台服务");
    expect(new Set(conceptKeys.map((key) => byKey.get(key)?.zh)).size).toBe(4);
  });

  it("finds pages by name, group, description and keyword in both languages, names first", () => {
    const keys = (query: string) => searchSettings(query).map((item) => item.key);
    expect(keys("网关")[0]).toBe("models-gateway");
    expect(keys("深色")).toEqual(["general"]);
    expect(keys("dark theme")).toEqual(["general"]);
    expect(keys("KEY")).toEqual(expect.arrayContaining(["models", "web-search"]));
    expect(keys("  ")).toEqual([]);
    expect(keys("不存在的东西")).toEqual([]);
  });
});
