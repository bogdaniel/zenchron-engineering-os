import { useState } from 'react';
import { Badge, Button, Checkbox, Modal, NumberInput, Select, Text } from '@mantine/core';
import { useQuery } from '@tanstack/react-query';
import { loadProducts } from './productEditor';
import { projectsSchema } from './projects';
import { storyRequest } from './storiesData';
import type { Objective } from './objectivesView';

async function send(path: string, body?: unknown) {
  const response = await fetch(path, { method: 'POST', ...(body === undefined ? {}
    : { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) }) });
  if (!response.ok) throw new Error((await response.text()).trim() || `Request failed (${response.status})`);
}

const summaryLength = 160;

/** Short plain text of an issue or item version, without Zenchron's hidden marker comment. */
function summarize(text: string) {
  const plain = text.replace(/<!--[\s\S]*?-->/g, '').replace(/\s+/g, ' ').trim();
  return plain.length > summaryLength ? `${plain.slice(0, summaryLength)}…` : plain || '(empty)';
}

/** Both versions of an issue edited on GitHub after Zenchron wrote it, and the person's two choices. */
function IssueTextConflict({ zenchron, github, since, disabledReason, resolving, onResolve }: {
  zenchron: { title: string; text: string }; github: { title: string; text: string }; since: string;
  disabledReason?: string; resolving: string; onResolve: (keep: 'github' | 'zenchron') => void;
}) {
  return <div className="objective-github-conflict" role="group" aria-label="GitHub issue text conflict">
    <Text size="xs" role="status">Edited on GitHub{since && ` (seen ${new Date(since).toLocaleString()})`}. Zenchron will not
      overwrite it until you choose a version.</Text>
    <dl>
      <dt>Zenchron</dt><dd>“{zenchron.title}” · {summarize(zenchron.text)}</dd>
      <dt>GitHub</dt><dd>“{github.title}” · {summarize(github.text)}</dd>
    </dl>
    <span className="objective-github-conflict-actions">
      <Button size="compact-xs" variant="light" disabled={Boolean(disabledReason || resolving)} title={disabledReason}
        loading={resolving === 'github'} onClick={() => onResolve('github')}>Keep GitHub version</Button>
      <Button size="compact-xs" variant="light" disabled={Boolean(disabledReason || resolving)} title={disabledReason}
        loading={resolving === 'zenchron'} onClick={() => onResolve('zenchron')}>Re-apply Zenchron version</Button>
    </span>
  </div>;
}

/** Mock only: an illustrative, disabled conflict so the state can be reviewed without GitHub. */
export function MockGitHubIssueConflict({ item }: { item: Objective }) {
  return <span className="objective-github-issue">
    <small>Not linked. Mock illustration only, not a real conflict: how an issue edited on GitHub would appear.</small>
    <IssueTextConflict zenchron={{ title: item.title, text: item.description }}
      github={{ title: `${item.title} (edited on GitHub)`, text: 'Text someone changed directly on GitHub.' }} since=""
      disabledReason="Unavailable in Mock: conflicts are resolved in Live only." resolving="" onResolve={() => undefined} />
  </span>;
}

/** The GitHub issue that tracks a work item, as last observed, with a refresh (#628). */
export function GitHubIssueSummary({ item, onChanged }: { item: Objective; onChanged: () => void }) {
  const [error, setError] = useState('');
  const [refreshing, setRefreshing] = useState(false);
  const [resolving, setResolving] = useState('');
  const issue = item.github_issue;
  if (!issue) return null;
  if (issue.pending) {
    return <span>{issue.sent
      ? `Creation in ${issue.repository} was sent but not confirmed; it may exist. Check GitHub, then use GitHub issue… to link it or confirm none was created.`
      : `Creation in ${issue.repository} is unconfirmed. Use GitHub issue… and Create again; Zenchron checks for the existing issue first.`}</span>;
  }
  async function refresh() {
    setRefreshing(true);
    setError('');
    try {
      await send(`/api/v1/objectives/${encodeURIComponent(item.id)}/github-issue/refresh`);
      onChanged();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not refresh the GitHub issue.');
    } finally {
      setRefreshing(false);
    }
  }
  async function resolve(keep: 'github' | 'zenchron') {
    if (!issue) return;
    setResolving(keep);
    setError('');
    try {
      await send(`/api/v1/objectives/${encodeURIComponent(item.id)}/github-issue/resolve`, {
        keep,
        expected_revision: item.revision,
        ...(issue.sync_state === 'conflict'
          ? { expected_github_title: issue.github_title, expected_github_body: issue.github_body }
          : {}),
      });
      onChanged();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not resolve the GitHub issue conflict.');
      // Reload so the person immediately sees any newer GitHub or local version that rejected the stale decision (#942).
      onChanged();
    } finally {
      setResolving('');
    }
  }
  return <span className="objective-github-issue">
    <a href={issue.url} target="_blank" rel="noreferrer">{issue.repository}#{issue.number}</a>
    <Badge size="xs" variant="light" color={issue.state === 'closed' ? 'gray' : 'teal'}>{issue.state}</Badge>
    <small>“{issue.title}” · synced {new Date(issue.synced_at).toLocaleString()}
      {issue.parent_issue > 0 && ` · sub-issue of #${issue.parent_issue}`}</small>
    {issue.sub_issue_problem && <small role="status">{issue.sub_issue_problem}</small>}
    {issue.sync_state === 'conflict' && <IssueTextConflict zenchron={{ title: item.title, text: item.description }}
      github={{ title: issue.github_title, text: issue.github_body }} since={issue.conflict_at} resolving={resolving}
      onResolve={(keep) => void resolve(keep)} />}
    {issue.sync_state === 'unknown' && <small role="status">Created before edit detection: GitHub edits cannot be detected
      until you adopt its current text.{' '}
      <Button size="compact-xs" variant="subtle" loading={resolving === 'github'} disabled={Boolean(resolving)}
        onClick={() => void resolve('github')}>Adopt GitHub text</Button></small>}
    <Button size="compact-xs" variant="light" loading={refreshing} onClick={() => void refresh()}
      aria-label={`Refresh GitHub issue ${issue.repository}#${issue.number}`}>Refresh</Button>
    {error && <Text role="alert" className="form-error">{error}</Text>}
  </span>;
}

/** GitHub repositories of the item's product, as Select options. */
export function useGitHubRepositoryOptions(item: Objective, enabled: boolean) {
  const products = useQuery({ queryKey: ['products'], queryFn: loadProducts, retry: false, enabled });
  const projects = useQuery({ queryKey: ['projects'], retry: false, enabled,
    queryFn: () => storyRequest('/api/v1/projects', projectsSchema) });
  const repositoryIDs = products.data?.find((product) => product.id === item.product_id)?.repository_ids ?? [];
  return (projects.data ?? []).filter((project) => repositoryIDs.includes(project.id)
    && project.git_remote.startsWith('github.com/')).map((project) => ({ value: project.id, label: project.git_remote }));
}

/** Live dialog that links an existing issue or opens a new one for a work item. */
export function GitHubIssueDialog({ item, opened, onClose, onChanged }: {
  item: Objective; opened: boolean; onClose: () => void; onChanged: () => void;
}) {
  const [projectID, setProjectID] = useState('');
  const [number, setNumber] = useState<number | ''>('');
  const [error, setError] = useState('');
  const [saving, setSaving] = useState('');
  const [confirmNotCreated, setConfirmNotCreated] = useState(false);
  const [confirmPendingLink, setConfirmPendingLink] = useState(false);
  const unknownOutcome = Boolean(item.github_issue?.pending && item.github_issue.sent);
  const options = useGitHubRepositoryOptions(item, opened);

  async function submit(kind: 'link' | 'create') {
    setSaving(kind);
    setError('');
    try {
      await send(`/api/v1/objectives/${encodeURIComponent(item.id)}/github-issue`,
        kind === 'link'
          ? { project_id: projectID, number, ...(unknownOutcome && confirmPendingLink ? { confirm_pending_link: true } : {}) }
          : { project_id: projectID, create: true, ...(confirmNotCreated ? { confirm_not_created: true } : {}) });
      onChanged();
      onClose();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not link the GitHub issue.');
    } finally {
      setSaving('');
    }
  }

  return <Modal opened={opened} onClose={onClose} title={`GitHub issue for ${item.title}`} centered size="lg"
    classNames={{ body: 'objective-decomposition' }}>
    <Select size="xs" label="Product repository" data={options} value={projectID || null} onChange={(value) => setProjectID(value ?? '')}
      placeholder={options.length ? 'Choose a GitHub repository' : 'No GitHub repository linked to this product'} />
    <div className="objective-github-actions">
      <NumberInput size="xs" label="Existing issue number" min={1} value={number} allowDecimal={false}
        onChange={(value) => setNumber(typeof value === 'number' ? value : '')} />
      <Button size="xs" variant="light" disabled={!projectID || !number || Boolean(saving)} loading={saving === 'link'}
        onClick={() => void submit('link')}>Link existing issue</Button>
    </div>
    {unknownOutcome && <Checkbox size="xs" checked={confirmPendingLink} onChange={(event) => setConfirmPendingLink(event.currentTarget.checked)}
      label={`Confirm linking this issue in ${item.github_issue?.repository} even if its Zenchron marker was removed`} />}
    <p className="objective-decomposition-note">Or open a new issue. It contains only this item's title and description,
      plus a hidden marker that prevents duplicates. Story conversations, requirements and attachments are never
      published. Closing the issue does not accept the work.</p>
    {unknownOutcome && <Checkbox size="xs" checked={confirmNotCreated} onChange={(event) => setConfirmNotCreated(event.currentTarget.checked)}
      label={`I checked ${item.github_issue?.repository} on GitHub and no issue for this item exists`} />}
    <Button size="xs" disabled={!projectID || Boolean(saving)} loading={saving === 'create'} onClick={() => void submit('create')}>
      Create GitHub issue</Button>
    {error && <Text role="alert" className="form-error">{error}</Text>}
  </Modal>;
}
