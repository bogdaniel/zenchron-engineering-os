import { useState } from 'react';
import { Badge, Button } from '@mantine/core';
import { ReadOnlyRunRequest } from './ReadOnlyRunRequest';
import { storyRequest, storySchema } from './storiesData';
import type { Discovery, Requirement, Story } from './storiesData';

/** Agent-authored records carry an "agent:" prefix; people are shown by login. */
export function authorName(by: string) {
  return by.startsWith('agent:') ? `AI (${by.slice(6)})` : by;
}

function authorLabel(by: string, agentPrefix: string, personPrefix: string) {
  return by.startsWith('agent:') ? `${agentPrefix} (${by.slice(6)})` : `${personPrefix} ${by}`;
}

const statusTone: Record<string, string> = { proposed: 'gray', conflicting: 'orange', confirmed: 'teal', rejected: 'red' };

function RequirementCard({ story, item, onSaved }: { story: Story; item: Requirement; onSaved: (story: Story) => void }) {
  const [error, setError] = useState('');
  const [saving, setSaving] = useState('');
  const current = item.revisions[item.revisions.length - 1];
  const entries = new Map(story.entries.map((entry) => [entry.id, entry]));

  async function decide(status: 'confirmed' | 'rejected') {
    setSaving(status);
    setError('');
    try {
      onSaved(await storyRequest(`/api/v1/stories/${encodeURIComponent(story.id)}/requirements/${encodeURIComponent(item.id)}`,
        storySchema, { status, expected_revision: item.revisions.length }, 'PATCH'));
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not save the decision.');
    } finally {
      setSaving('');
    }
  }

  return <li className="story-requirement">
    <div className="story-requirement-head">
      <Badge color={statusTone[current.status]} variant="light" size="xs">{current.status}</Badge>
      <Badge variant="outline" size="xs">{item.kind === 'functional' ? 'Functional' : 'Non-functional'}</Badge>
      <small>{authorLabel(item.revisions[0].by, 'Proposed by AI', 'Recorded by')}
        {current.revision > 1 && ` · ${current.status} by ${authorName(current.by)}`} · revision {current.revision}</small>
    </div>
    <p>{current.statement}</p>
    {current.acceptance_criteria.length > 0 && <ul aria-label="Acceptance criteria">
      {current.acceptance_criteria.map((line) => <li key={line}>{line}</li>)}</ul>}
    <details><summary>Sources ({item.sources.length}) and history ({item.revisions.length})</summary>
      <ul>{item.sources.map((id) => <li key={id}><q>{entries.get(id)?.text ?? id}</q></li>)}</ul>
      <ol>{item.revisions.map((revision) => <li key={revision.revision}>
        {revision.status} by {authorName(revision.by)} · {new Date(revision.at).toLocaleString()}</li>)}</ol>
    </details>
    {error && <p role="alert" className="work-unit-failure">{error}</p>}
    {(current.status === 'proposed' || current.status === 'conflicting') && <div className="story-requirement-actions">
      <Button size="compact-xs" variant="light" color="teal" loading={saving === 'confirmed'} disabled={Boolean(saving)}
        aria-label={`Confirm requirement: ${current.statement}`} onClick={() => void decide('confirmed')}>Confirm</Button>
      <Button size="compact-xs" variant="subtle" color="red" loading={saving === 'rejected'} disabled={Boolean(saving)}
        aria-label={`Reject requirement: ${current.statement}`} onClick={() => void decide('rejected')}>Reject</Button>
    </div>}
  </li>;
}

/** A discovery pass's decision request: only a person answers it, and the answer starts a new pass (#625). */
function DiscoveryDecision({ story, pass, onSaved }: { story: Story; pass: Discovery; onSaved: (story: Story) => void }) {
  const [error, setError] = useState('');
  const [saving, setSaving] = useState('');
  if (!pass.decision) return null;
  if (pass.status === 'decided') {
    return <small>Asked: {pass.decision.question} · decided by {authorName(pass.decision.answered_by)}: {pass.decision.answer}</small>;
  }

  async function resolve(resolution: string) {
    setSaving(resolution);
    setError('');
    try {
      onSaved(await storyRequest(`/api/v1/stories/${encodeURIComponent(story.id)}/discoveries/${encodeURIComponent(pass.run_id)}/decision`,
        storySchema, { resolution }));
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not record the decision.');
    } finally {
      setSaving('');
    }
  }

  return <div className="story-discovery-decision" role="group" aria-label={`Decision needed: ${pass.decision.question}`}>
    <p>{pass.decision.question}</p>
    <div className="story-requirement-actions">{pass.decision.options.map((option) =>
      <Button key={option} size="compact-xs" variant="light" loading={saving === option} disabled={Boolean(saving)}
        onClick={() => void resolve(option)}>{option}</Button>)}</div>
    {error && <p role="alert" className="work-unit-failure">{error}</p>}
  </div>;
}

/** Sourced requirements of a story, AI discovery passes, and the person-only confirm/reject decisions (#622). */
export function StoryRequirements({ story, onSaved, sample = false }: { story: Story; onSaved: (story: Story) => void; sample?: boolean }) {
  return <section className="story-requirements" aria-label={`Requirements of ${story.title}`}>
    <h4>Requirements ({story.requirements.length})</h4>
    <p className="story-requirements-note">AI proposals stay proposed until a person confirms them. Each cites the
      client entries it came from.</p>
    {story.requirements.length ? <ul className="story-requirement-list">{story.requirements.map((item) =>
      <RequirementCard key={item.id} story={story} item={item} onSaved={onSaved} />)}</ul>
      : <p>No requirements yet. Run discovery or record the client's words first.</p>}
    {story.discoveries.length > 0 && <h5 className="story-discoveries-heading">AI discovery passes</h5>}
    {story.discoveries.length > 0 && <ul className="story-discoveries" aria-label="Discovery passes">
      {story.discoveries.map((pass) => <li key={pass.run_id}>
        <Badge size="xs" variant="light" color={pass.status === 'failed' ? 'red' : pass.status === 'running' ? 'violet'
          : pass.status === 'waiting_for_decision' ? 'orange' : 'teal'}>
          {pass.status}</Badge> {pass.agent_name} · {new Date(pass.created_at).toLocaleString()}
        {pass.problems.map((problem) => <small key={problem}>{problem}</small>)}
        {!sample && <DiscoveryDecision story={story} pass={pass} onSaved={onSaved} />}
      </li>)}</ul>}
    {!sample && <ReadOnlyRunRequest productID={story.product_id} label="Run AI discovery" agentLabel="Discovery agent (read-only)" scope="discovery"
      running={story.discoveries.some((pass) => pass.status === 'running')}
      onStart={async (input) => onSaved(await storyRequest(`/api/v1/stories/${encodeURIComponent(story.id)}/discovery`,
        storySchema, input))} />}
  </section>;
}
