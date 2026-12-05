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

/** The GitHub issue that tracks a work item, as last observed, with a refresh (#628). */
export function GitHubIssueSummary({ item, onChanged }: { item: Objective; onChanged: () => void }) {
  const [error, setError] = useState('');
  const [refreshing, setRefreshing] = useState(false);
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
  return <span className="objective-github-issue">
    <a href={issue.url} target="_blank" rel="noreferrer">{issue.repository}#{issue.number}</a>
    <Badge size="xs" variant="light" color={issue.state === 'closed' ? 'gray' : 'teal'}>{issue.state}</Badge>
    <small>“{issue.title}” · synced {new Date(issue.synced_at).toLocaleString()}
      {issue.parent_issue > 0 && ` · sub-issue of #${issue.parent_issue}`}</small>
    {issue.sub_issue_problem && <small role="status">{issue.sub_issue_problem}</small>}
    <Button size="compact-xs" variant="subtle" loading={refreshing} onClick={() => void refresh()}
      aria-label={`Refresh GitHub issue ${issue.repository}#${issue.number}`}>Refresh</Button>
    {error && <Text role="alert" className="form-error">{error}</Text>}
  </span>;
}

/** Live dialog that links an existing issue or opens a new one for a work item. */
export function GitHubIssueDialog({ item, opened, onClose, onChanged }: {
  item: Objective; opened: boolean; onClose: () => void; onChanged: () => void;
}) {
  const products = useQuery({ queryKey: ['products'], queryFn: loadProducts, retry: false, enabled: opened });
  const projects = useQuery({ queryKey: ['projects'], retry: false, enabled: opened,
    queryFn: () => storyRequest('/api/v1/projects', projectsSchema) });
  const [projectID, setProjectID] = useState('');
  const [number, setNumber] = useState<number | ''>('');
  const [error, setError] = useState('');
  const [saving, setSaving] = useState('');
  const [confirmNotCreated, setConfirmNotCreated] = useState(false);
  const unknownOutcome = Boolean(item.github_issue?.pending && item.github_issue.sent);
  const repositoryIDs = products.data?.find((product) => product.id === item.product_id)?.repository_ids ?? [];
  const options = (projects.data ?? []).filter((project) => repositoryIDs.includes(project.id)
    && project.git_remote.startsWith('github.com/')).map((project) => ({ value: project.id, label: project.git_remote }));

  async function submit(kind: 'link' | 'create') {
    setSaving(kind);
    setError('');
    try {
      await send(`/api/v1/objectives/${encodeURIComponent(item.id)}/github-issue`,
        kind === 'link' ? { project_id: projectID, number }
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
