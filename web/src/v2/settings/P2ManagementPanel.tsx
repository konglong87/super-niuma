import { useEffect, useMemo, useRef, useState } from "react";
import type { IdentityConfig } from "../../lib/types";
import { MemoryManager } from "./MemoryManager";
import { SkillManager } from "./SkillManager";

type Props = { identity: IdentityConfig; section: "memory" | "skills" };
const managementSections = ["memory", "skills"] as const;

export function P2ManagementPanel(props: Props) {
  const { identity } = props;
  return <ManagementEditors key={JSON.stringify([identity.apiBase, identity.apiToken, identity.tenantKey, identity.userId])} {...props} />;
}

function ManagementEditors({ identity, section }: Props) {
  const [visited, setVisited] = useState(() => new Set([section]));
  useEffect(() => { setVisited((previous) => previous.has(section) ? previous : new Set([...previous, section])); }, [section]);
  const { apiBase, apiToken, mobileJwt, tenantKey, userId, deviceId, model, provider, role } = identity;
  const stable = useMemo(() => ({ apiBase, apiToken, mobileJwt, tenantKey, userId, deviceId, model, provider, role }), [
    apiBase, apiToken, mobileJwt, tenantKey, userId, deviceId, model, provider, role
  ]);
  // Keep drafts and pending completions owned by their original section.
  return managementSections.map((value) => visited.has(value) || value === section
    ? <div key={value} hidden={value !== section}>{value === "memory" ? <MemoryManager identity={stable} /> : <SkillManager identity={stable} />}</div>
    : null);
}

/** False once the component is gone, so a late response cannot touch another identity's page. */
export function useActive() {
  const active = useRef(true);
  useEffect(() => { active.current = true; return () => { active.current = false; }; }, []);
  return active;
}

export const messageOf = (reason: unknown): string => reason instanceof Error ? reason.message : String(reason);
