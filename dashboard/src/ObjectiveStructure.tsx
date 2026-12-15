import { Badge } from '@mantine/core';
import { IconHierarchy } from '@tabler/icons-react';
import { ObjectiveAcceptance } from './ObjectiveAcceptance';
import { GitHubIssueSummary, MockGitHubIssueConflict } from './ObjectiveGitHubIssue';
import { GitHubIssueImport } from './ObjectiveGitHubIssueImport';
import { gitHubActorLabel } from './gitHubIdentity';
import type { Objective } from './objectivesView';

const kindLabels: Record<Objective['kind'], string> = { objective: 'Objective', task: 'Task', subtask: 'Subtask' };

export function workItemKindBadge(kind: Objective['kind']) {
  return <Badge className={`work-item-kind ${kind}`} variant="outline" size="xs">{kindLabels[kind]}</Badge>;
}

/** A plain top-level objective with no links keeps the approved six-card overview. */
export function hasStructure(item: Objective, items: Objective[]) {
  return item.kind !== 'objective' || item.parent_id !== '' || item.depends_on.length > 0 || item.requirement_refs.length > 0 ||
    item.related.length > 0 || items.some((other) => other.related.includes(item.id)) ||
    Boolean(item.github_issue) || Boolean(item.acceptance) ||
    items.some((other) => other.parent_id === item.id);
}

/** Parent, children and dependencies of one work item, each a button that selects the linked item. */
export function ObjectiveStructure({ item, items, live, workflows = [], onSelect, onChanged }: {
  item: Objective; items: Objective[]; live: boolean; workflows?: { value: string; label: string }[];
  onSelect: (item: Objective) => void; onChanged: () => void;
}) {
  const workflowName = (id: string) => id ? workflows.find((option) => option.value === id)?.label.replace(/ · v\d+$/, '') ?? id
    : 'none';
  const byID = new Map(items.map((other) => [other.id, other]));
  const parent = byID.get(item.parent_id);
  const children = items.filter((other) => other.parent_id === item.id);
  const dependencies = item.depends_on.map((id) => byID.get(id));
  const blockedBy = item.blocked_by.map((id) => byID.get(id)?.title ?? `${id.slice(0, 8)} (not visible)`);
  // A link shows on both items: the ones this item names and the ones naming it.
  const relatedIDs = [...new Set([...item.related, ...items.filter((other) => other.related.includes(item.id)).map((other) => other.id)])];
  const related = relatedIDs.map((id) => byID.get(id));
  const link = (other: Objective | undefined, id: string) => other
    ? <button type="button" className="objective-structure-link" onClick={() => onSelect(other)}>
      {workItemKindBadge(other.kind)}<span>{other.title}</span></button>
    : <span className="objective-structure-missing">{id.slice(0, 8)} (not visible)</span>;
  return <section className="objective-overview-card objective-structure" aria-label="Structure">
    <b className="objective-preview-heading"><span><IconHierarchy size={13} aria-hidden="true" />Structure</span>
      {workItemKindBadge(item.kind)}</b>
    <dl>
      <dt>Parent</dt><dd>{item.parent_id ? link(parent, item.parent_id) : 'None (top level)'}</dd>
      <dt>Children ({children.length})</dt>
      <dd>{children.length ? <ul>{children.map((child) => <li key={child.id}>{link(child, child.id)}</li>)}</ul> : 'None'}</dd>
      <dt>Requirements ({item.requirement_refs.length})</dt>
      <dd>{item.requirement_refs.length ? `Delivers ${item.requirement_refs.length} confirmed story requirement`
        + `${item.requirement_refs.length === 1 ? '' : 's'}, pinned at approval; see the product's Stories tab`
        : 'None linked'}</dd>
      <dt>Delivery</dt>
      <dd>{item.delivery ? <span>Merged {item.delivery.merge_commit.slice(0, 7)} by {item.delivery.merged_by}
        {item.delivery.merged_as && ` as ${gitHubActorLabel(item.delivery.merged_as)}`} on{' '}
        {new Date(item.delivery.merged_at).toLocaleDateString()}
        {item.delivery.pull_request_url && <> · <a href={item.delivery.pull_request_url} target="_blank" rel="noreferrer">
          pull request</a></>}</span> : 'Not delivered through a governed merge'}</dd>
      <dt>Acceptance</dt>
      <dd><ObjectiveAcceptance item={item} live={live} onChanged={onChanged} /></dd>
      <dt>GitHub issue</dt>
      <dd>{item.github_issue ? <GitHubIssueSummary item={item} onChanged={onChanged} />
        : live ? 'Not linked' : <MockGitHubIssueConflict item={item} />}</dd>
      {item.kind === 'objective' && <>
        <dt>Import GitHub issues</dt>
        <dd><GitHubIssueImport item={item} live={live} onChanged={onChanged} /></dd>
      </>}
      <dt>Depends on ({dependencies.length})</dt>
      <dd>{dependencies.length ? <ul>{dependencies.map((dependency, index) =>
        <li key={item.depends_on[index]}>{link(dependency, item.depends_on[index])}</li>)}</ul> : 'None'}</dd>
      {blockedBy.length > 0 && <>
        <dt>Blocked by</dt><dd>{blockedBy.join(', ')}</dd>
      </>}
      <dt>Workflow binding history ({item.workflow_history.length})</dt>
      <dd>{item.workflow_history.length ? <ol aria-label="Workflow binding history">{item.workflow_history.map((change, index) =>
        <li key={`${change.at}-${index}`}>{new Date(change.at).toLocaleDateString()} · {change.by || 'Local workspace'}:{' '}
          {workflowName(change.from)} → {workflowName(change.to)}{change.version > 0 && ` (version ${change.version})`}</li>)}</ol>
        : item.workflow_id ? 'Bound before binding history was recorded' : 'No binding changes recorded'}</dd>
      {related.length > 0 && <>
        <dt>Related ({related.length})</dt>
        <dd><ul>{related.map((other, index) => <li key={relatedIDs[index]}>{link(other, relatedIDs[index])}</li>)}</ul></dd>
      </>}
    </dl>
  </section>;
}

/** Items that may be chosen as item's parent: allowed kind, same product, not itself or a descendant. */
export function parentOptions(kind: Objective['kind'], productID: string, items: Objective[], selfID = '') {
  const allowed = kind === 'subtask' ? ['task', 'subtask'] : ['objective'];
  const descendants = new Set(selfID ? [selfID] : []);
  for (let grew = true; grew;) {
    grew = false;
    for (const other of items) {
      if (descendants.has(other.parent_id) && !descendants.has(other.id)) { descendants.add(other.id); grew = true; }
    }
  }
  return items.filter((other) => allowed.includes(other.kind) && other.product_id === productID && !descendants.has(other.id))
    .map((other) => ({ value: other.id, label: `${kindLabels[other.kind]}: ${other.title}` }));
}
