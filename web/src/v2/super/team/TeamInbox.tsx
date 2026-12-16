import { CheckCircle2 } from "lucide-react";
import { useState, type JSX } from "react";
import { invoke } from "./teamClient";
import type { TaskView } from "./teamTypes";
import { ConfirmButton, EmptyState, pendingTotal, type SectionProps } from "./TeamParts";

type Props = SectionProps;
function ResubmitRow({ task, bridge, model, copy }: Props & { task: TaskView }): JSX.Element {
  const workers = (model.data.snapshot?.bots ?? []).filter((bot) => bot.enabled && bot.role === "worker");
  const [handle, setHandle] = useState("");
  const text = model.data.waitingTexts[task.id] ?? "";
  // A cut text is not the whole request; submitting it again would change what the task asks for.
  const truncated = model.data.waitingTruncated[task.id] === true;
  const chosen = handle || workers[0]?.handle || "";
  async function resubmit() {
    const { key, settle } = model.submitKey(JSON.stringify([task.id, text, chosen]));
    const ok = await model.act(async () => {
      try { await invoke(bridge, "SubmitSuperTask", key, text, chosen, ""); } catch (failure) { settle(); throw failure; }
      // The new task replaces the one that was waiting for a decision.
      await invoke(bridge, "CancelSuperTask", task.id, task.version);
    });
    if (ok) settle();
  }
  return <li className="super-team-item">
    <div><strong>{task.title}</strong><p className="super-team-text super-team-text-clamp" title={text}><small>{copy.inbox.original}：</small>{text}</p>{truncated ? <p className="super-team-notice" role="note">{copy.inbox.truncated}</p> : null}</div>
    {workers.length === 0 ? <small>{copy.inbox.noBot}</small> : <div className="super-team-row-actions">
      <label><span className="webui2-visually-hidden">{copy.inbox.pickBot}</span>
        <select className="ui-select ui-select-sm" value={chosen} onChange={(event) => setHandle(event.target.value)}>{workers.map((bot) => <option key={bot.handle} value={bot.handle}>{bot.display_name} (@{bot.handle})</option>)}</select></label>
      <button className="ui-btn ui-btn-sm" type="button" disabled={model.busy || !chosen || !text || truncated} onClick={() => void resubmit()}>{copy.inbox.resubmit}</button>
    </div>}
  </li>;
}

export function TeamInbox(props: Props): JSX.Element {
  const { bridge, model, copy } = props;
  const { memories, pendingTasks } = model.data;
  const blocked = pendingTasks.filter((task) => task.state === "blocked");
  const waiting = pendingTasks.filter((task) => task.state === "waiting");
  const total = pendingTotal(model);
  return <section className="ui-card super-team-section super-team-inbox" aria-labelledby="super-team-inbox" data-attention={total > 0}>
    <div className="super-team-heading"><h3 id="super-team-inbox" tabIndex={-1}>{copy.inbox.title}</h3>
      <span className={`ui-badge ${total > 0 ? "ui-badge-brand" : ""}`} data-testid="team-inbox-count">{total}</span></div>
    {memories.length + blocked.length + waiting.length === 0 ? <EmptyState icon={<CheckCircle2 size={22} />} text={copy.inbox.empty} /> : null}
    {memories.length ? <><h4>{copy.inbox.memories}</h4><ul className="super-team-list">{memories.map((memory) => <li className="super-team-item" key={memory.id}>
      <div><p className="super-team-text super-team-text-clamp" title={memory.text}>{memory.text}</p><small className="super-team-muted"><span className="ui-badge super-badge">{copy.layers[memory.layer] ?? memory.layer}</span>{memory.key ? ` ${memory.key}` : null}</small></div>
      <div className="super-team-row-actions">
        <button className="ui-btn ui-btn-sm" type="button" disabled={model.busy} onClick={() => void model.act(() => invoke(bridge, "ApproveSuperMemory", memory.id, memory.version))}>{copy.inbox.approve}</button>
        <ConfirmButton label={copy.inbox.reject} confirmLabel={copy.inbox.confirmReject} backLabel={copy.inbox.back} disabled={model.busy} danger
          onConfirm={() => void model.act(() => invoke(bridge, "RejectSuperMemory", memory.id, memory.version))} />
      </div>
    </li>)}</ul></> : null}
    {blocked.length ? <><h4>{copy.inbox.blocked}</h4><ul className="super-team-list">{blocked.map((task) => <li className="super-team-item" key={task.id}>
      <div><strong>{task.title}</strong>{task.assignee ? <small> @{task.assignee}</small> : null}</div>
      <div className="super-team-row-actions">
        <button className="ui-btn ui-btn-sm" type="button" disabled={model.busy} onClick={() => void model.act(() => invoke(bridge, "UnblockSuperTask", task.id, task.version))}>{copy.inbox.unblock}</button>
        <ConfirmButton label={copy.inbox.cancel} confirmLabel={copy.inbox.confirmCancel} backLabel={copy.inbox.back} disabled={model.busy} danger
          onConfirm={() => void model.act(() => invoke(bridge, "CancelSuperTask", task.id, task.version))} />
      </div>
    </li>)}</ul></> : null}
    {waiting.length ? <><h4>{copy.inbox.clarify}</h4><ul className="super-team-list">{waiting.map((task) => <ResubmitRow key={task.id} task={task} {...props} />)}</ul></> : null}
  </section>;
}
