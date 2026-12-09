import { useState } from 'react';
import { Button, Group, Radio, Select } from '@mantine/core';
import { requirementStatement, shortID } from './storiesData';
import type { Proposal, Story } from './storiesData';

export type WorkItem = { id: string; title: string; kind: string;
  requirement_refs: { story_id: string; requirement_id: string; revision: number }[] };

/** What approving does to one delivered requirement's link: the revision it pins, and the one it replaces. */
function revisionChange(story: Story, proposal: Proposal, id: string, target?: WorkItem) {
  const pinned = proposal.requirement_revisions[id];
  const held = target?.requirement_refs.find((ref) => ref.story_id === story.id && ref.requirement_id === id);
  if (!held) return `links revision ${pinned}`;
  return held.revision === pinned ? `already at revision ${pinned}, unchanged` : `revision ${held.revision} → ${pinned}`;
}

/**
 * The person's approval of a proposed Objective or Task (#789): create a new work item, or add its requirements to an
 * existing one of the same kind in this product. Nothing is preselected: Approve stays disabled until the person picks
 * a target, and its label states the effect, so one click never creates a work item by accident. Lists the requirement
 * revisions the approval links or re-pins.
 */
export function ProposalApproval({ story, proposal, workItems, blocked, blockedDescription, saving, onApprove }: {
  story: Story; proposal: Proposal; workItems: WorkItem[]; blocked: boolean; blockedDescription?: string; saving: string;
  onApprove: (objectiveID: string) => void;
}) {
  const [mode, setMode] = useState('');
  const [targetID, setTargetID] = useState('');
  const kindLabel = proposal.kind === 'task' ? 'Task' : 'Objective';
  const targets = workItems.filter((item) => item.kind === proposal.kind);
  const target = mode === 'existing' ? targets.find((item) => item.id === targetID) : undefined;
  const effect = mode === 'new' ? `Create new ${kindLabel}` : target ? `Add to ${target.title}` : '';
  const requirements = new Map(story.requirements.map((item) => [item.id, item]));

  return <div className="story-proposal-approval">
    <Radio.Group size="xs" label={`Approve ${proposal.title} as`} value={mode} onChange={setMode}>
      <Group gap="md" mt={4}>
        <Radio value="new" label="Create new item" />
        <Radio value="existing" label={`Add to existing ${kindLabel}`} disabled={!targets.length}
          description={targets.length ? undefined : `No other ${kindLabel} in this product`} />
      </Group>
    </Radio.Group>
    {mode === 'existing' && <Select size="xs" label={`Existing ${kindLabel} for ${proposal.title}`} searchable
      placeholder="Choose one" value={targetID || null} onChange={(value) => setTargetID(value ?? '')}
      data={targets.map((item) => ({ value: item.id, label: `${item.title} · ${shortID(item.id)}` }))} />}
    <ul aria-label={`Requirement revisions ${proposal.title} will link`} className="story-proposal-revisions">
      {proposal.requirement_ids.map((id) => {
        const requirement = requirements.get(id);
        return <li key={id}><code title={id}>{shortID(id)}</code> {requirement ? requirementStatement(requirement) : id}
          {' · '}{revisionChange(story, proposal, id, target)}</li>;
      })}</ul>
    <Button className="story-proposal-approve" size="compact-xs" color="teal" variant="light" loading={saving === 'approve'} aria-describedby={blockedDescription}
      disabled={Boolean(saving) || blocked || !effect}
      aria-label={`Approve proposal: ${proposal.title}${effect ? ` (${effect})` : ''}`}
      onClick={() => onApprove(target?.id ?? '')}>
      {effect || 'Choose a target to approve'}</Button>
  </div>;
}
