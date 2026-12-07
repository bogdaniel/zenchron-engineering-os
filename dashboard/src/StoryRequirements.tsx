import { useState } from 'react';
import { Badge, Button } from '@mantine/core';
import { authorName } from './authorName';
import { PassDecision, passStatusLabel } from './PassDecision';
import { ReadOnlyRunRequest } from './ReadOnlyRunRequest';
import { confirmedRevision, pendingRevision, storyRequest, storySchema } from './storiesData';
import type { Requirement, Story } from './storiesData';

type Revision = Requirement['revisions'][number];

function authorLabel(by: string, agentPrefix: string, personPrefix: string) {
  return by.startsWith('agent:') ? `${agentPrefix} (${by.slice(6)})` : `${personPrefix} ${by}`;
}

const statusTone: Record<string, string> = { proposed: 'blue', conflicting: 'orange', confirmed: 'teal', rejected: 'red' };

function RevisionWording({ revision }: { revision: Revision }) {
  return <>
    <p>{revision.statement}</p>
    {revision.acceptance_criteria.length > 0 && <ul aria-label={`Acceptance criteria of revision ${revision.revision}`}>
      {revision.acceptance_criteria.map((line) => <li key={line}>{line}</li>)}</ul>}
  </>;
}

/** The confirmed revision in force beside a pending one, so proposed wording never silently replaces agreed intent. */
function ConflictingRevisions({ inForce, pending }: { inForce: Revision; pending: Revision }) {
  return <div className="story-requirement-revisions">
    <section className="story-requirement-revision in-force" aria-label={`Revision ${inForce.revision}, in force`}>
      <small><b>In force</b> · revision {inForce.revision} · confirmed by {authorName(inForce.by)} · {new Date(inForce.at).toLocaleString()}</small>
      <RevisionWording revision={inForce} />
    </section>
    <section className="story-requirement-revision pending" aria-label={`Revision ${pending.revision}, ${pending.status}, not in force`}>
      <small><b>{pending.status === 'conflicting' ? 'Conflicting' : 'Proposed'}, not in force</b> · revision {pending.revision}
        {' · '}{authorLabel(pending.by, 'proposed by AI', 'proposed by')} · {new Date(pending.at).toLocaleString()}</small>
      <RevisionWording revision={pending} />
    </section>
  </div>;
}

function RequirementCard({ story, item, onSaved }: { story: Story; item: Requirement; onSaved: (story: Story) => void }) {
  const [error, setError] = useState('');
  const [saving, setSaving] = useState('');
  const current = item.revisions[item.revisions.length - 1];
  const inForce = confirmedRevision(item);
  const pending = pendingRevision(item);
  // The header names the revision in force; a pending revision's status shows only in its own block, and a rejected
  // rewording never displaces the revision in force.
  const head = inForce ?? current;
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
      <Badge color={statusTone[head.status]} variant="light" size="xs">{head.status}</Badge>
      <Badge variant="outline" size="xs">{item.kind === 'functional' ? 'Functional' : 'Non-functional'}</Badge>
      <small>{authorLabel(item.revisions[0].by, 'Proposed by AI', 'Recorded by')}
        {head.revision > 1 && ` · ${head.status} by ${authorName(head.by)}`} · revision {head.revision}</small>
    </div>
    {pending && inForce ? <ConflictingRevisions inForce={inForce} pending={pending} /> : <RevisionWording revision={head} />}
    <details><summary>Sources ({item.sources.length}) and history ({item.revisions.length})</summary>
      <ul>{item.sources.map((id) => <li key={id}><q>{entries.get(id)?.text ?? id}</q></li>)}</ul>
      <ol aria-label="Revision history">{item.revisions.map((revision) => <li key={revision.revision}>
        {revision.status} by {authorName(revision.by)} · {new Date(revision.at).toLocaleString()}
        {revision.revision === item.effective_revision && ' · in force'}: <q>{revision.statement}</q></li>)}</ol>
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
          {passStatusLabel(pass.status)}</Badge> {pass.agent_name} · {new Date(pass.created_at).toLocaleString()}
        {pass.problems.map((problem) => <small key={problem}>{problem}</small>)}
        {!sample && pass.decision && <PassDecision decision={pass.decision} status={pass.status} onResolve={async (resolution) => {
          onSaved(await storyRequest(`/api/v1/stories/${encodeURIComponent(story.id)}/discoveries/${encodeURIComponent(pass.run_id)}/decision`,
            storySchema, { resolution }));
        }} />}
      </li>)}</ul>}
    {!sample && <ReadOnlyRunRequest productID={story.product_id} label="Run AI discovery" agentLabel="Discovery agent (read-only)" scope="discovery"
      running={story.discoveries.some((pass) => pass.status === 'running')}
      waiting={story.discoveries.some((pass) => pass.status === 'waiting_for_decision')}
      onStart={async (input) => onSaved(await storyRequest(`/api/v1/stories/${encodeURIComponent(story.id)}/discovery`,
        storySchema, input))} />}
  </section>;
}
