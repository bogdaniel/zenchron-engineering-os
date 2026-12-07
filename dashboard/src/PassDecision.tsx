import { useState } from 'react';
import { Button } from '@mantine/core';
import { authorName } from './authorName';

/** A pass status as people read it, e.g. "waiting for decision" instead of the stored enum. */
export const passStatusLabel = (status: string) => status.replaceAll('_', ' ');

export type RunDecision = { question: string; options: string[]; answer: string; answered_by: string };

/** A read-only pass's decision request: only a person answers it, and the answer starts a new pass (#625). */
export function PassDecision({ decision, status, onResolve }: {
  decision: RunDecision; status: string; onResolve: (resolution: string) => Promise<void>;
}) {
  const [error, setError] = useState('');
  const [saving, setSaving] = useState('');
  if (status === 'decided') {
    return <small>Asked: {decision.question} · decided by {authorName(decision.answered_by)}: {decision.answer}</small>;
  }

  async function resolve(resolution: string) {
    setSaving(resolution);
    setError('');
    try {
      await onResolve(resolution);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not record the decision.');
    } finally {
      setSaving('');
    }
  }

  return <div className="story-discovery-decision" role="group" aria-label={`Decision needed: ${decision.question}`}>
    <p>{decision.question}</p>
    <div className="story-requirement-actions">{decision.options.map((option) =>
      <Button key={option} size="compact-xs" variant="light" loading={saving === option} disabled={Boolean(saving)}
        onClick={() => void resolve(option)}>{option}</Button>)}</div>
    {error && <p role="alert" className="work-unit-failure">{error}</p>}
  </div>;
}
