import { useState } from 'react';
import type { FormEvent } from 'react';
import { Badge, Button, MultiSelect, Select, TextInput } from '@mantine/core';
import { livePageHref } from './livePageHref';
import { authorName } from './authorName';
import { confirmedRevision, pendingRevision, requirementStatement, storyRequest, storySchema } from './storiesData';
import type { Proposal, Story } from './storiesData';

const statusTone: Record<string, string> = { proposed: 'violet', approved: 'teal', rejected: 'red', merged: 'gray' };

type WorkItem = { id: string; title: string; kind: string };

function ProposalCard({ story, proposal, onSaved, workItems }:
  { story: Story; proposal: Proposal; onSaved: (story: Story) => void; workItems: WorkItem[] }) {
  const [error, setError] = useState('');
  const [saving, setSaving] = useState('');
  const [mergeInto, setMergeInto] = useState('');
  const [splitIDs, setSplitIDs] = useState<string[]>([]);
  const [addTo, setAddTo] = useState('');
  const targets = workItems.filter((item) => item.kind === proposal.kind);
  const requirements = new Map(story.requirements.map((item) => [item.id, item]));
  const statement = (id: string) => {
    const requirement = requirements.get(id);
    return requirement ? requirementStatement(requirement) : id;
  };
  const base = `/api/v1/stories/${encodeURIComponent(story.id)}/proposals`;
  const others = story.proposals.filter((other) => other.id !== proposal.id && other.status === 'proposed');
  // The server refuses approval while a requirement is not confirmed or has wording pending beside it (#631).
  const approvalBlocked = proposal.requirement_ids.map((id) => {
    const requirement = requirements.get(id);
    if (!requirement) {
      return `Approval waits for “${id}”: the requirement was withdrawn or no longer exists; `
        + 'remove it from this proposal.';
    }
    if (!confirmedRevision(requirement)) {
      return `Approval waits for “${statement(id)}”: no confirmed revision is in force; confirm it first, `
        + 'or remove it from this proposal.';
    }
    if (pendingRevision(requirement)) {
      return `Approval waits for “${statement(id)}”: confirm or reject its pending revision, `
        + 'or remove it from this proposal.';
    }
    return '';
  }).find(Boolean) ?? '';
  const blockedNoteID = `proposal-${proposal.id}-approval-blocked`;
  const blockedDescription = approvalBlocked ? blockedNoteID : undefined;

  async function act(label: string, work: () => Promise<Story>) {
    setSaving(label);
    setError('');
    try {
      onSaved(await work());
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not save the proposal.');
    } finally {
      setSaving('');
    }
  }
  const patch = (body: Record<string, unknown>) => storyRequest(`${base}/${proposal.id}`, storySchema,
    { ...body, expected_revision: proposal.revision }, 'PATCH');
  // A split moves the chosen requirements into a new proposal, then removes them from this one.
  const split = async () => {
    await storyRequest(base, storySchema, { title: `${proposal.title} (split)`, description: proposal.description,
      kind: proposal.kind, requirement_ids: splitIDs });
    const result = await patch({ requirement_ids: proposal.requirement_ids.filter((id) => !splitIDs.includes(id)) });
    setSplitIDs([]);
    return result;
  };

  return <li className="story-proposal">
    <div className="story-requirement-head">
      <Badge color={statusTone[proposal.status]} variant="light" size="xs">{proposal.status}</Badge>
      <Badge variant="outline" size="xs">{proposal.kind === 'task' ? 'Task' : 'Objective'}</Badge>
      <small>{authorName(proposal.proposed_by)} · revision {proposal.revision}
        {proposal.decided_by && ` · ${proposal.status} by ${authorName(proposal.decided_by)}`}</small>
    </div>
    <b>{proposal.title}</b>
    {proposal.description && <p>{proposal.description}</p>}
    {proposal.rationale && <p className="story-proposal-rationale">Why: {proposal.rationale}</p>}
    <ul aria-label={`Requirements delivered by ${proposal.title}`}>
      {proposal.requirement_ids.map((id) => {
        const requirement = requirements.get(id);
        const pending = requirement && pendingRevision(requirement);
        return <li key={id}>{statement(id)}
          {pending && <small className="story-requirement-pending-note"> · revision {pending.revision} {pending.status}, not in force</small>}</li>;
      })}</ul>
    {proposal.objective_id && <a href={livePageHref('objectives', { objective: proposal.objective_id })}>
      {proposal.objective_id === proposal.id ? `Open the approved ${proposal.kind}` : 'Open the work item it was added to'}</a>}
    {error && <p role="alert" className="work-unit-failure">{error}</p>}
    {proposal.status === 'proposed' && approvalBlocked && <p id={blockedNoteID} role="status"
      className="story-requirement-pending-note">{approvalBlocked}</p>}
    {proposal.status === 'proposed' && <div className="story-proposal-actions">
      <Button size="compact-xs" color="teal" variant="light" loading={saving === 'approve'} disabled={Boolean(saving || approvalBlocked)}
        aria-describedby={blockedDescription}
        aria-label={`Approve proposal: ${proposal.title}`} onClick={() => void act('approve', () => storyRequest(
          `${base}/${proposal.id}/approve`, storySchema, { expected_revision: proposal.revision }))}>Approve</Button>
      {targets.length > 0 && <>
        <Select size="xs" aria-label={`Add ${proposal.title} to an existing work item`} placeholder="Or add to existing…"
          value={addTo || null} searchable clearable onChange={(value) => setAddTo(value ?? '')}
          data={targets.map((item) => ({ value: item.id, label: `${item.title} (${item.kind})` }))} />
        <Button size="compact-xs" color="teal" variant="subtle" disabled={!addTo || Boolean(saving || approvalBlocked)} loading={saving === 'add'}
          aria-describedby={blockedDescription}
          aria-label={`Add proposal ${proposal.title} to the chosen work item`} onClick={() => void act('add', () => storyRequest(
            `${base}/${proposal.id}/approve`, storySchema, { expected_revision: proposal.revision, objective_id: addTo }))}>
          Approve into it</Button>
      </>}
      <Button size="compact-xs" color="red" variant="subtle" loading={saving === 'reject'} disabled={Boolean(saving)}
        aria-label={`Reject proposal: ${proposal.title}`} onClick={() => void act('reject', () => patch({ status: 'rejected' }))}>
        Reject</Button>
      {others.length > 0 && <>
        <Select size="xs" aria-label={`Merge ${proposal.title} into`} placeholder="Merge into…" value={mergeInto || null}
          data={others.map((other) => ({ value: other.id, label: other.title }))} onChange={(value) => setMergeInto(value ?? '')} />
        <Button size="compact-xs" variant="subtle" disabled={!mergeInto || Boolean(saving)} loading={saving === 'merge'}
          aria-label={`Merge proposal: ${proposal.title}`}
          onClick={() => void act('merge', () => patch({ status: 'merged', merged_into: mergeInto }))}>Merge</Button>
      </>}
      {proposal.requirement_ids.length > 1 && <>
        <MultiSelect size="xs" aria-label={`Requirements to split from ${proposal.title}`} placeholder={splitIDs.length ? undefined : 'Split requirements…'}
          value={splitIDs} data={proposal.requirement_ids.map((id) => ({ value: id, label: statement(id) }))}
          onChange={setSplitIDs} />
        <Button size="compact-xs" variant="subtle" loading={saving === 'split'} onClick={() => void act('split', split)}
          aria-label={`Split proposal: ${proposal.title}`}
          disabled={!splitIDs.length || splitIDs.length === proposal.requirement_ids.length || Boolean(saving)}>Split</Button>
      </>}
    </div>}
  </li>;
}

function NewProposal({ story, onSaved }: { story: Story; onSaved: (story: Story) => void }) {
  const confirmed = story.requirements.flatMap((item) => {
    const revision = confirmedRevision(item);
    return revision ? [{ value: item.id, label: revision.statement }] : [];
  });
  const [title, setTitle] = useState('');
  const [kind, setKind] = useState('objective');
  const [requirementIDs, setRequirementIDs] = useState<string[]>([]);
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);

  async function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setSaving(true);
    setError('');
    try {
      onSaved(await storyRequest(`/api/v1/stories/${encodeURIComponent(story.id)}/proposals`, storySchema,
        { title, kind, requirement_ids: requirementIDs }));
      setTitle('');
      setRequirementIDs([]);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not create the proposal.');
    } finally {
      setSaving(false);
    }
  }

  if (!confirmed.length) return <p>Confirm a requirement before proposing Objectives for it.</p>;
  return <form className="story-proposal-new" onSubmit={create}>
    <TextInput size="xs" label="Proposal title" value={title} maxLength={200} onChange={(event) => setTitle(event.currentTarget.value)} />
    <Select size="xs" label="Proposal type" value={kind} allowDeselect={false} onChange={(value) => setKind(value ?? 'objective')}
      data={[{ value: 'objective', label: 'Objective' }, { value: 'task', label: 'Task' }]} />
    <MultiSelect size="xs" label="Delivers confirmed requirements" value={requirementIDs} onChange={setRequirementIDs}
      placeholder={requirementIDs.length ? undefined : 'Choose requirements'}
      data={confirmed} />
    <Button type="submit" size="xs" loading={saving} disabled={!title.trim() || !requirementIDs.length}>Propose</Button>
    {error && <p role="alert" className="work-unit-failure">{error}</p>}
  </form>;
}

/** Objective and Task proposals for a story's confirmed requirements, and the person's decisions on them (#623). */
export function StoryProposals({ story, onSaved, workItems = [] }:
  { story: Story; onSaved: (story: Story) => void; workItems?: WorkItem[] }) {
  return <section className="story-requirements" aria-label={`Objective proposals of ${story.title}`}>
    <h4>Objective proposals ({story.proposals.filter((proposal) => proposal.status === 'proposed').length} open)</h4>
    <p className="story-requirements-note">Approving creates the Objective or Task in this product, linked to the
      requirement revisions it delivers, or adds them to an existing work item so several Stories feed one Objective. Nothing is dispatched until its plan is approved.</p>
    {story.proposals.length ? <ul className="story-requirement-list">{story.proposals.map((proposal) =>
      <ProposalCard key={proposal.id} story={story} proposal={proposal} onSaved={onSaved} workItems={workItems} />)}</ul>
      : story.requirements.some((item) => confirmedRevision(item)) && <p>No proposals yet. AI discovery suggests them once requirements are confirmed, or propose one here.</p>}
    <NewProposal story={story} onSaved={onSaved} />
  </section>;
}
