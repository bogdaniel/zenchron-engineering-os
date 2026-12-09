import { useState } from 'react';
import { Button, Checkbox, Text, Textarea } from '@mantine/core';
import { ReadOnlyRunRequest } from './ReadOnlyRunRequest';
import type { Objective } from './objectivesView';

// The check result can be long; its toggle wraps instead of overflowing the narrow Structure value column.
const acceptanceToggleClasses = { root: 'objective-acceptance-toggle', label: 'objective-acceptance-toggle-label' };

/** The latest advisory AI acceptance check, and in Live a way to run one. A check never accepts by itself. */
function AcceptanceCheck({ item, live, onChanged }: { item: Objective; live: boolean; onChanged: () => void }) {
  const [open, setOpen] = useState(false);
  const latest = item.acceptance_checks.at(-1);
  const met = latest?.verdicts.filter((verdict) => verdict.met).length ?? 0;
  return <span className="objective-acceptance-check">
    {latest && <small role="status">AI check ({latest.agent_name}, revision {latest.objective_revision}): {latest.status === 'admitted'
      ? `${met} of ${latest.verdicts.length} criteria met` : latest.status === 'running' ? 'running…' : latest.problems.join(' ')}</small>}
    {latest?.verdicts.filter((verdict) => !verdict.met).map((verdict) => <small key={verdict.criterion}>Not met: {verdict.criterion}
      {verdict.evidence && ` (${verdict.evidence})`}</small>)}
    {live && !item.acceptance && <Button size="compact-xs" variant="light" classNames={acceptanceToggleClasses} onClick={() => setOpen(!open)}>{open ? 'Hide AI check' : 'Run AI acceptance check'}</Button>}
    {live && !item.acceptance && open && <ReadOnlyRunRequest productID={item.product_id} label="Check acceptance" agentLabel="Checking agent (read-only)"
      scope="acceptance" running={latest?.status === 'running'} onStart={async (input) => {
        const response = await fetch(`/api/v1/objectives/${encodeURIComponent(item.id)}/acceptance-check`, { method: 'POST',
          headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(input) });
        if (!response.ok) throw new Error((await response.text()).trim() || `Request failed (${response.status})`);
        onChanged();
      }} />}
  </span>;
}

/** A person's acceptance of a completed work item, or the reason it cannot be accepted yet (#630). */
export function ObjectiveAcceptance({ item, live, onChanged }: { item: Objective; live: boolean; onChanged: () => void }) {
  return <>
    <AcceptanceDecision item={item} live={live} onChanged={onChanged} />
    {item.product_id && <AcceptanceCheck item={item} live={live} onChanged={onChanged} />}
  </>;
}

function AcceptanceDecision({ item, live, onChanged }: { item: Objective; live: boolean; onChanged: () => void }) {
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);
  const [evidence, setEvidence] = useState('');
  const [attest, setAttest] = useState(false);
  if (item.acceptance) {
    return <span>Accepted by {item.acceptance.accepted_by} on {new Date(item.acceptance.accepted_at).toLocaleDateString()}
      {` · revision ${item.acceptance.revision} · ${item.acceptance.basis === 'work_graphs'
        ? `${item.acceptance.graph_ids.length} completed WorkGraph(s)` : 'manual evidence (attested)'} · ${item.acceptance.evidence}`}</span>;
  }
  if (item.status !== 'completed') return <span>Not accepted · complete the work first</span>;
  if (!live) return <span>Not accepted · acceptance is recorded in Live only</span>;
  async function accept() {
    setSaving(true);
    setError('');
    try {
      const response = await fetch(`/api/v1/objectives/${encodeURIComponent(item.id)}/accept`, { method: 'POST',
        headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ expected_revision: item.revision, evidence, ...(attest ? { attest: true } : {}) }) });
      if (!response.ok) throw new Error((await response.text()).trim() || `Request failed (${response.status})`);
      onChanged();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not record the acceptance.');
    } finally {
      setSaving(false);
    }
  }
  return <span className="objective-github-issue objective-acceptance-form">Completed, not yet accepted
    <Textarea className="objective-acceptance-evidence" size="xs" autosize minRows={1} maxRows={6} aria-label={`Acceptance evidence for ${item.title}`} placeholder="What did you verify, and how?"
      value={evidence} maxLength={2000} onChange={(event) => setEvidence(event.currentTarget.value)} />
    <Checkbox size="xs" checked={attest} onChange={(event) => setAttest(event.currentTarget.checked)}
      label="No WorkGraph delivered this; I attest to the manual evidence" />
    <Button size="compact-xs" variant="light" color="teal" loading={saving} disabled={!evidence.trim()} onClick={() => void accept()}
      aria-label={`Accept ${item.title}`}>Accept</Button>
    {error && <Text role="alert" className="form-error">{error}</Text>}
  </span>;
}
