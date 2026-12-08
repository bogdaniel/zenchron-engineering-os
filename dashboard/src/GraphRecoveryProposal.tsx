import { useState } from 'react';
import { Button } from '@mantine/core';
import type { OrchestrationSource, RecoveryProposal, WorkGraph } from './orchestration';

/** Whether the plan that will be proposed admits the unit's candidate: the label follows the plan, not the summary. */
function reused(proposal: RecoveryProposal, key: string) {
  return Boolean(proposal.plan.units.find((unit) => unit.key === key)?.from_run);
}

/** Targeted recovery of a failed or cancelled graph (#279): reuse accepted candidates, re-run the rest. */
export function GraphRecoveryProposal({ graph, source }: { graph: WorkGraph; source: OrchestrationSource }) {
  const [proposal, setProposal] = useState<RecoveryProposal>();
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  if (graph.status !== 'failed' && graph.status !== 'cancelled') return null;
  async function attempt(action: () => Promise<void>, failure: string) {
    setBusy(true);
    setError('');
    try {
      await action();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : failure);
    } finally {
      setBusy(false);
    }
  }
  const load = () => attempt(async () => setProposal(await source.loadRecovery!(graph.id)), 'Could not read the recovery plan.');
  const propose = () => attempt(async () => {
    await source.propose!({ project_id: proposal!.project_id, plan: proposal!.plan });
    setProposal(undefined);
  }, 'Could not propose the recovery plan.');
  return <section className="plan-recovery" aria-label="Recovery plan">
    {!proposal && <Button size="xs" color="violet" variant="light" loading={busy}
      disabled={!source.loadRecovery || !source.propose} title={source.readOnlyReason || undefined}
      onClick={() => void load()}>Propose recovery plan</Button>}
    {proposal && <>
      <p className="work-unit-reason">Accepted candidates are admitted as they are; everything else runs again, and every
        review checks the result. The proposal still needs approval.</p>
      <ul className="work-units" aria-label="Recovery of each unit">
        {proposal.units.map((unit) => <li className="work-unit" key={unit.key}>
          <b>{unit.key} · {reused(proposal, unit.key) ? 'Reused' : 'Runs again'}</b>
          <span className="work-unit-reason">{unit.reason}</span>
        </li>)}
      </ul>
      <Button size="xs" color="violet" loading={busy} onClick={() => void propose()}>Propose this recovery plan</Button>
      <Button size="xs" variant="subtle" disabled={busy} onClick={() => setProposal(undefined)}>Discard</Button>
    </>}
    {error && <p className="work-unit-failure" role="alert">{error}</p>}
  </section>;
}
