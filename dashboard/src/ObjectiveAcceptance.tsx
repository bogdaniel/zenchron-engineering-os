import { useState } from 'react';
import { Button, Text } from '@mantine/core';
import type { Objective } from './objectivesView';

/** A person's acceptance of a completed work item, or the reason it cannot be accepted yet (#630). */
export function ObjectiveAcceptance({ item, live, onChanged }: { item: Objective; live: boolean; onChanged: () => void }) {
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);
  if (item.acceptance) {
    return <span>Accepted by {item.acceptance.accepted_by} on {new Date(item.acceptance.accepted_at).toLocaleDateString()}
      {item.acceptance.note && ` · ${item.acceptance.note}`}</span>;
  }
  if (item.status !== 'completed') return <span>Not accepted · complete the work first</span>;
  if (!live) return <span>Not accepted · acceptance is recorded in Live only</span>;
  async function accept() {
    setSaving(true);
    setError('');
    try {
      const response = await fetch(`/api/v1/objectives/${encodeURIComponent(item.id)}/accept`, { method: 'POST',
        headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ expected_revision: item.revision }) });
      if (!response.ok) throw new Error((await response.text()).trim() || `Request failed (${response.status})`);
      onChanged();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not record the acceptance.');
    } finally {
      setSaving(false);
    }
  }
  return <span className="objective-github-issue">Completed, not yet accepted
    <Button size="compact-xs" variant="light" color="teal" loading={saving} onClick={() => void accept()}
      aria-label={`Accept ${item.title}`}>Accept</Button>
    {error && <Text role="alert" className="form-error">{error}</Text>}
  </span>;
}
