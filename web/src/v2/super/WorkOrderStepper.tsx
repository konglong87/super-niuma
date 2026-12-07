import { AlertTriangle, Ban, Check, Clock, Loader2, Minus, X, type LucideIcon } from "lucide-react";
import type { JSX } from "react";
import type { StageState, WorkOrderStages } from "./workOrderStages";

const STAGES = ["execution", "verification", "delivery"] as const;
const ICONS: Record<StageState, LucideIcon> = {
  notStarted: Minus, awaitingApproval: Clock, inProgress: Loader2, done: Check, failed: X, cancelled: Ban, needsAttention: AlertTriangle,
};
type Props = { stages: WorkOrderStages; label: string; names: Record<(typeof STAGES)[number], string>; states: Record<StageState, string> };
// Three-node stepper; colour and icon show the state, the text keeps it readable without either.
export function WorkOrderStepper({ stages, label, names, states }: Props): JSX.Element {
  return <ol className="super-stepper" aria-label={label}>{STAGES.map((stage) => {
    const state = stages[stage];
    const Icon = ICONS[state];
    return <li key={stage} className="super-step" data-state={state}>
      <span className="super-step-node" aria-hidden="true"><Icon size={14} strokeWidth={2.5} /></span>
      <span className="super-step-text"><span className="super-step-name">{names[stage]}</span><strong className="super-step-state">{states[state]}</strong></span>
    </li>;
  })}</ol>;
}
