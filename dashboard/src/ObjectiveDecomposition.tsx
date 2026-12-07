import { Badge, Modal } from '@mantine/core';
import { PassDecision } from './PassDecision';
import { ReadOnlyRunRequest } from './ReadOnlyRunRequest';
import type { Objective } from './objectivesView';

async function requestDecomposition(objectiveID: string, input: { agent_id: string; project_id: string; workflow_id?: string }) {
  const response = await fetch(`/api/v1/objectives/${encodeURIComponent(objectiveID)}/decomposition`, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(input),
  });
  if (!response.ok) throw new Error((await response.text()).trim() || `Request failed (${response.status})`);
}

async function resolveDecision(objectiveID: string, runID: string, resolution: string) {
  const response = await fetch(`/api/v1/objectives/${encodeURIComponent(objectiveID)}/decompositions/${encodeURIComponent(runID)}/decision`, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ resolution }),
  });
  if (!response.ok) throw new Error((await response.text()).trim() || `Request failed (${response.status})`);
}

/** Live dialog that starts a read-only AI decomposition of an Objective and lists its passes (#627). */
export function ObjectiveDecomposition({ item, opened, onClose, onStarted }: {
  item: Objective; opened: boolean; onClose: () => void; onStarted: () => void;
}) {
  const running = item.decompositions.some((pass) => pass.status === 'running' || pass.status === 'waiting_for_decision');
  return <Modal opened={opened} onClose={onClose} title={`Decompose ${item.title}`} centered size="lg"
    classNames={{ body: 'objective-decomposition' }}>
    <p className="objective-decomposition-note">A read-only agent reads the repository and proposes Tasks, Subtasks and
      their order. A valid result is added to this Objective's backlog; nothing is dispatched until a plan is approved.</p>
    {item.decompositions.length > 0 && <ul className="story-discoveries" aria-label="Decomposition passes">
      {item.decompositions.map((pass) => <li key={pass.run_id}>
        <Badge size="xs" variant="light" color={pass.status === 'failed' ? 'red' : pass.status === 'running' ? 'violet'
          : pass.status === 'waiting_for_decision' ? 'orange' : 'teal'}>
          {pass.status}</Badge> {pass.agent_name} · {new Date(pass.created_at).toLocaleString()}
        {pass.status === 'admitted' && <small>Added {pass.created.length} Tasks and Subtasks</small>}
        {pass.tasks.length > 0 && <ul aria-label="Proposed Tasks">
          {pass.tasks.map((task) => <li key={task.id}>
            <strong>{task.title}</strong>{task.existing_issue && <> · reuses issue #{task.existing_issue}</>}
            {task.rationale && <small>Why: {task.rationale}</small>}
          </li>)}</ul>}
        {pass.problems.map((problem) => <small key={problem}>{problem}</small>)}
        {pass.decision && <PassDecision decision={pass.decision} status={pass.status} onResolve={async (resolution) => {
          await resolveDecision(item.id, pass.run_id, resolution);
          onStarted();
        }} />}
      </li>)}</ul>}
    <ReadOnlyRunRequest productID={item.product_id} running={running} label="Decompose with AI" scope="decomposition"
      agentLabel="Decomposition agent (read-only)" onStart={async (input) => {
        await requestDecomposition(item.id, input);
        onStarted();
      }} />
  </Modal>;
}
