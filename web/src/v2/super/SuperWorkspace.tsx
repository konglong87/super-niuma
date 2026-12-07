import "../ui/primitives.css";
import { ClipboardList, Info, Plus, RefreshCw } from "lucide-react";
import { useCallback, useEffect, useRef, useState, type FormEvent, type JSX } from "react";
import { useI18n } from "../../lib/i18n";
import type { ControlRun } from "../desktopServiceBridge";
import { WORK_ORDER_STATUS, WORK_ORDER_LIMITS, type SuperClient } from "./client";
import { SUPER_COPY } from "./copy";
import { useSuperWorkOrders } from "./useSuperWorkOrders";
import { OrderDrawer } from "./OrderDrawer";
import { PlatformPanel } from "./PlatformPanel";
import { WorkOrderStepper } from "./WorkOrderStepper";
import { getSuperPlatformBridge } from "./platformClient";
import { sameRunsForStages, workOrderStages } from "./workOrderStages";
import { TEAM_COPY } from "./team/teamCopy";
import { TeamPanel } from "./team/TeamPanel";
import "./team/team.css";
import "./superWorkspace.css";

type Props = { client: SuperClient | null; active?: boolean };
export function SuperWorkspace({ client, active = true }: Props): JSX.Element {
  const { language } = useI18n();
  const copy = SUPER_COPY[language === "zh" ? "zh" : "en"];
  const model = useSuperWorkOrders(client);
  const teamCopy = TEAM_COPY[language === "zh" ? "zh" : "en"];
  const platformBridge = getSuperPlatformBridge();
  const [view, setView] = useState<"orders" | "team">("orders");
  const [title, setTitle] = useState("");
  const [objective, setObjective] = useState("");
  const [criteria, setCriteria] = useState("");
  const [workspace, setWorkspace] = useState("");
  const [drawerOpen, setDrawerOpen] = useState(false);
  const newButton = useRef<HTMLButtonElement>(null);
  const submitting = useRef(false);
  const [runs, setRuns] = useState<ControlRun[]>([]);
  const keepRuns = useCallback((next: ControlRun[]) => setRuns((previous) => sameRunsForStages(previous, next) ? previous : next), []);
  const selected = model.selected;
  const stages = workOrderStages(runs, selected?.id);
  function submit(event: FormEvent): void {
    event.preventDefault();
    if (!title.trim() || !objective.trim() || !criteria.trim()) return;
    submitting.current = true;
    void model.create({ title: title.trim(), objective: objective.trim(), acceptance_criteria: criteria.split("\n").map((line) => line.trim()).filter(Boolean), workspace: workspace.trim() });
  }
  // Close and clear the drawer only once the create call succeeded; failures keep the draft and show the error in it.
  useEffect(() => {
    if (!submitting.current || model.busy) return;
    submitting.current = false;
    if (model.notice !== "saved" && model.notice !== "cancelledNotice") return;
    setDrawerOpen(false); setTitle(""); setObjective(""); setCriteria(""); setWorkspace("");
  }, [model.busy, model.notice]);
  return <section className="super-workspace" aria-label={copy.title} aria-busy={model.busy}>
    <header className="super-header">
      <div className="super-header-title"><h1>{copy.title}</h1><p>{copy.subtitle}</p></div>
      <fieldset className="ui-segmented super-segments" aria-label={teamCopy.segmentLabel}>
        <button type="button" aria-pressed={view === "orders"} onClick={() => setView("orders")}>{teamCopy.segmentOrders}</button>
        <button type="button" aria-pressed={view === "team"} onClick={() => setView("team")}>{teamCopy.segmentTeam}</button>
      </fieldset>
      <div className="super-actions">{view === "orders" ? <button className="ui-btn ui-btn-ghost ui-btn-icon" type="button" aria-label={copy.refresh} title={copy.refresh} disabled={!client || model.busy} onClick={() => void model.refresh()}><RefreshCw aria-hidden="true" size={16} /></button> : null}</div>
    </header>
    {view === "team" ? <TeamPanel active={active} /> : null}
    <div hidden={view !== "orders"}>
    <details className="super-hint"><summary><Info aria-hidden="true" size={15} /><strong>{copy.intake}</strong><span>{copy.noteShort}</span><em>{copy.noteToggle}</em></summary><p>{copy.note}</p></details>
    {!client ? <p role="alert">{copy.unavailableBridge}</p> : null}
    {model.error && !drawerOpen ? <p className="super-error" role="alert">{copy[model.error]}</p> : null}
    <p className="super-notice" role="status">{model.notice ? copy[model.notice] : model.busy ? copy.loading : ""}</p>
    <div className="super-columns">
      <section className="ui-card super-card super-master" aria-label={copy.list}>
        <div className="super-master-head"><h2>{copy.list} <small>{model.orders.length}</small></h2>
          <button ref={newButton} className="ui-btn ui-btn-primary ui-btn-sm super-new" type="button" disabled={!client} onClick={() => setDrawerOpen(true)}><Plus aria-hidden="true" size={14} />{copy.newOrder}</button></div>
        <small>{copy.limit}</small>
        {model.orders.length === 0 && model.busy ? <div className="super-skeleton-list" aria-hidden="true">{[0, 1, 2].map((item) => <span key={item} className="ui-skeleton ui-skeleton-block" />)}</div> : null}
        {model.orders.length === 0 && !model.busy ? <div className="ui-empty super-empty"><ClipboardList aria-hidden="true" className="ui-empty-icon" size={22} /><p className="ui-empty-text">{copy.empty}</p>
          <button className="ui-btn ui-btn-sm" type="button" disabled={!client} onClick={() => setDrawerOpen(true)}>{copy.newOrder}</button></div> : null}
        <ul className="super-order-list">{model.orders.map((order) => <li key={order.id}><button className="ui-btn" aria-pressed={selected?.id === order.id} type="button" onClick={() => model.setSelectedID(order.id)}><span>{order.title}</span><small className={`ui-badge super-order-status${order.status === WORK_ORDER_STATUS.recorded ? " ui-badge-accent" : ""}`}>{copy[order.status]}</small></button></li>)}</ul>
      </section>
      <section className="ui-card super-card super-detail" aria-label={copy.criteriaTitle}>
        {selected ? <>
          <div className="super-detail-head"><h2>{selected.title}</h2><span className="ui-badge super-badge">{copy[selected.status]}</span></div>
          <WorkOrderStepper stages={stages} label={copy.stagesLabel} names={copy} states={copy} />
          {platformBridge ? <small>{copy.progressInConsole}</small> : null}
          <h3>{copy.objectiveTitle}</h3><p className="super-objective">{selected.objective}</p>
          <h3>{copy.criteriaTitle}</h3><ul>{selected.acceptance_criteria.map((criterion, index) => (
            // biome-ignore lint/suspicious/noArrayIndexKey: criteria are static, possibly duplicate text that is never reordered.
            <li key={index}>{criterion}</li>))}</ul>
          <dl><dt>{copy.workspace}</dt><dd>{selected.workspace || copy.noWorkspace}</dd><dt>{copy.id}</dt><dd>{selected.id}</dd></dl>
          <button className="ui-btn ui-btn-danger super-cancel" disabled={model.busy || selected.status === WORK_ORDER_STATUS.cancelled} type="button" onClick={() => void model.cancel(selected.id)}>{copy.cancel}</button>
        </> : model.busy ? <div className="super-skeleton-list" aria-hidden="true"><span className="ui-skeleton ui-skeleton-line" /><span className="ui-skeleton ui-skeleton-block" /><span className="ui-skeleton ui-skeleton-line" /></div>
          : <div className="ui-empty"><ClipboardList aria-hidden="true" className="ui-empty-icon" size={22} /><p className="ui-empty-text">{copy.select}</p></div>}
      </section>
    </div>
    <PlatformPanel key={platformBridge ? "platform" : "intake"} bridge={platformBridge} orders={model.orders} active={active && view === "orders"} onRunsChange={keepRuns} />
    <OrderDrawer open={drawerOpen} title={copy.form} closeLabel={copy.closeForm} onClose={() => setDrawerOpen(false)} fallbackFocus={newButton}>
      <form className="super-drawer-form" onSubmit={submit}>
        <div className="super-drawer-body">
          {model.error ? <p className="super-error" role="alert">{copy[model.error]}</p> : null}
          <div className="super-field"><label htmlFor="super-title">{copy.name}</label><input className="ui-input" id="super-title" required maxLength={WORK_ORDER_LIMITS.title} value={title} onChange={(event) => setTitle(event.target.value)} /></div>
          <div className="super-field"><label htmlFor="super-objective">{copy.objective}</label><textarea className="ui-textarea" id="super-objective" required maxLength={WORK_ORDER_LIMITS.objective} rows={3} value={objective} onChange={(event) => setObjective(event.target.value)} /></div>
          <div className="super-field"><label htmlFor="super-criteria">{copy.criteria}</label><textarea className="ui-textarea" id="super-criteria" required maxLength={WORK_ORDER_LIMITS.criteria} rows={3} value={criteria} onChange={(event) => setCriteria(event.target.value)} /></div>
          <div className="super-field"><label htmlFor="super-workspace">{copy.workspace}</label><input className="ui-input" id="super-workspace" maxLength={WORK_ORDER_LIMITS.workspace} value={workspace} onChange={(event) => setWorkspace(event.target.value)} aria-describedby="super-workspace-hint" />
            <small id="super-workspace-hint">{copy.workspaceHint}</small></div>
        </div>
        <footer className="super-drawer-footer">
          <button className="ui-btn" type="button" onClick={() => setDrawerOpen(false)}>{copy.cancelForm}</button>
          <button className="ui-btn ui-btn-primary super-primary" disabled={!client || model.busy || !title.trim() || !objective.trim() || !criteria.trim()} type="submit">{model.busy ? copy.saving : copy.create}</button>
        </footer>
      </form>
    </OrderDrawer>
    </div>
  </section>;
}
