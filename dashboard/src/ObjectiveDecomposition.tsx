import { useState } from 'react';
import { Badge, Button, Checkbox, Modal } from '@mantine/core';
import { PassDecision, passStatusLabel } from './PassDecision';
import { ReadOnlyRunRequest } from './ReadOnlyRunRequest';
import type { Objective } from './objectivesView';

type DecompositionPass = Objective['decompositions'][number];

async function send(path: string, body: unknown) {
  const response = await fetch(path, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body),
  });
  if (!response.ok) throw new Error((await response.text()).trim() || `Request failed (${response.status})`);
}

const decompositionPath = (objectiveID: string) => `/api/v1/objectives/${encodeURIComponent(objectiveID)}/decomposition`;


/** Live dialog that starts a read-only AI decomposition of an Objective and lists its passes (#627). */
export function ObjectiveDecomposition({ item, items, opened, onClose, onStarted }: {
  item: Objective; items: Objective[]; opened: boolean; onClose: () => void; onStarted: () => void;
}) {
  const running = item.decompositions.some((pass) => pass.status === 'running');
  const waiting = item.decompositions.some((pass) => pass.status === 'waiting_for_decision');
  return <Modal opened={opened} onClose={onClose} title={`Decompose ${item.title}`} centered size="lg"
    classNames={{ body: 'objective-decomposition' }}>
    <p className="objective-decomposition-note">A read-only agent reads the repository and proposes Tasks, Subtasks and
      their order. You approve the Tasks to add to this Objective's backlog; nothing is dispatched until a plan is approved.</p>
    {item.decompositions.length > 0 && <ul className="story-discoveries" aria-label="Decomposition passes">
      {item.decompositions.map((pass) => <li key={pass.run_id}>
        <Badge size="xs" variant="light" color={pass.status === 'failed' ? 'red' : pass.status === 'running' ? 'violet'
          : pass.status === 'waiting_for_decision' ? 'orange' : 'teal'}>
          {passStatusLabel(pass.status)}</Badge> {pass.agent_name} · {new Date(pass.created_at).toLocaleString()}
        {pass.status === 'admitted' && <small>Added {pass.created.length} Tasks and Subtasks</small>}
        {pass.status === 'proposed' ? <PassReview objective={item} items={items} pass={pass} onApproved={onStarted} />
          : pass.tasks.length > 0 && <ul aria-label="Proposed Tasks">
            {pass.tasks.map((task) => <li key={task.id || task.key}><TaskSummary task={task} /></li>)}</ul>}
        {pass.problems.map((problem) => <small key={problem}>{problem}</small>)}
        {pass.decision && <PassDecision decision={pass.decision} status={pass.status} onResolve={async (resolution) => {
          await send(`/api/v1/objectives/${encodeURIComponent(item.id)}/decompositions/${encodeURIComponent(pass.run_id)}/decision`, { resolution });
          onStarted();
        }} />}
      </li>)}</ul>}
    <ReadOnlyRunRequest productID={item.product_id} running={running} waiting={waiting} label="Decompose with AI" scope="decomposition"
      agentLabel="Decomposition agent (read-only)" onStart={async (input) => {
        await send(decompositionPath(item.id), input);
        onStarted();
      }} />
  </Modal>;
}

function TaskSummary({ task }: { task: DecompositionPass['tasks'][number] }) {
  return <>
    <strong>{task.title}</strong>{task.existing_issue && <> · reuses issue #{task.existing_issue}</>}
    {(task.risk || task.effort) && <small>Estimate (agent): {[task.risk && `${task.risk} risk`,
      task.effort && `effort ${task.effort.toUpperCase()}`].filter(Boolean).join(', ')}</small>}
    {task.rationale && <small>Why: {task.rationale}</small>}
    {task.approved_by && <small>Approved by {task.approved_by}
      {task.approved_at && <> · {new Date(task.approved_at).toLocaleString()}</>}</small>}
  </>;
}

/** The scope diff and batch approval of a proposed pass. The approval carries the pass revision shown here, so the
 * server refuses it if the pass, the Objective or its children changed meanwhile. */
function PassReview({ objective, items, pass, onApproved }: {
  objective: Objective; items: Objective[]; pass: DecompositionPass; onApproved: () => void;
}) {
  const pending = pass.tasks.filter((task) => !task.id);
  const [chosen, setChosen] = useState<string[]>([]);
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);
  const created = new Set(pass.created);
  const unchanged = items.filter((other) => other.parent_id === objective.id && !created.has(other.id));
  const diff: [string, string[]][] = [
    ['New Tasks', pending.filter((task) => !task.existing_issue).map((task) => task.title)],
    ['Reuse existing issues', pending.filter((task) => task.existing_issue).map((task) => `${task.title} (#${task.existing_issue})`)],
    ['Existing children, unchanged', unchanged.map((other) => other.title)],
  ];

  async function approve() {
    setSaving(true);
    setError('');
    try {
      await send(`${decompositionPath(objective.id)}/${encodeURIComponent(pass.run_id)}/approval`,
        { revision: pass.revision, task_keys: chosen });
      setChosen([]);
      onApproved();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setSaving(false);
    }
  }

  return <>
    <section aria-label="Scope diff" className="objective-decomposition-diff">
      {diff.map(([label, titles]) => <div key={label}>
        <small>{label} ({titles.length})</small>
        <ul aria-label={label}>{titles.map((title) => <li key={title}>{title}</li>)}</ul>
      </div>)}
    </section>
    <ul aria-label="Proposed Tasks">
      {pass.tasks.map((task) => <li key={task.key} className="objective-decomposition-task">
        {!task.id && <Checkbox size="xs" aria-label={`Approve ${task.title}`} checked={chosen.includes(task.key)}
          onChange={(event) => setChosen(event.currentTarget.checked ? [...chosen, task.key]
            : chosen.filter((key) => key !== task.key))} />}
        <div className="objective-decomposition-task-summary"><TaskSummary task={task} /></div>
      </li>)}
    </ul>
    {pending.length > 0 && <Button size="xs" disabled={chosen.length === 0} loading={saving} onClick={() => void approve()}>
      Approve {chosen.length} selected {chosen.length === 1 ? 'Task' : 'Tasks'}</Button>}
    {error && <small role="alert">{error}</small>}
  </>;
}
