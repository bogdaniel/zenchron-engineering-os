import { useState } from 'react';
import { Button, Select, Text, TextInput } from '@mantine/core';
import { useGitHubRepositoryOptions } from './ObjectiveGitHubIssue';
import type { Objective } from './objectivesView';

const maxImport = 20;

/** Parses "12, 15,18" into distinct issue numbers, or explains what is wrong. */
function parseNumbers(text: string): number[] | string {
  const parts = text.split(',').map((part) => part.trim()).filter(Boolean);
  if (!parts.length) return 'Enter issue numbers separated by commas.';
  if (parts.some((part) => !/^[1-9]\d*$/.test(part))) return 'Issue numbers must be positive whole numbers.';
  const numbers = [...new Set(parts.map(Number))];
  return numbers.length > maxImport ? `Import at most ${maxImport} issues at a time.` : numbers;
}

/** Imports existing issues of a product repository as Tasks under an Objective (#628). Live only. */
export function GitHubIssueImport({ item, live, onChanged }: { item: Objective; live: boolean; onChanged: () => void }) {
  const options = useGitHubRepositoryOptions(item, live);
  const [projectID, setProjectID] = useState('');
  const [numbers, setNumbers] = useState('');
  const [error, setError] = useState('');
  const [imported, setImported] = useState<Objective[]>([]);
  const [saving, setSaving] = useState(false);
  const [open, setOpen] = useState(false);
  const unavailable = live ? undefined : 'Unavailable in Mock: issues are imported in Live only.';

  async function submit() {
    const parsed = parseNumbers(numbers);
    setError('');
    setImported([]);
    if (typeof parsed === 'string') {
      setError(parsed);
      return;
    }
    setSaving(true);
    try {
      const response = await fetch(`/api/v1/objectives/${encodeURIComponent(item.id)}/github-issues/import`, { method: 'POST',
        headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ project_id: projectID, numbers: parsed }) });
      if (!response.ok) throw new Error((await response.text()).trim() || `Request failed (${response.status})`);
      const body = await response.json() as { created: Objective[] };
      setImported(body.created);
      setNumbers('');
      onChanged();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not import the GitHub issues.');
    } finally {
      setSaving(false);
    }
  }

  if (!open) {
    return <span className="objective-github-import-closed">
      <Button size="compact-xs" variant="subtle" aria-expanded={false} disabled={Boolean(unavailable)}
        onClick={() => setOpen(true)}>Import GitHub issues…</Button>
      {unavailable && <Text size="xs" c="dimmed">Live only</Text>}
    </span>;
  }
  return <div className="objective-github-import" role="group" aria-label="Import GitHub issues">
    <Button size="compact-xs" variant="subtle" aria-expanded onClick={() => setOpen(false)}>Hide issue import</Button>
    <Select size="xs" label="Product repository" data={options} value={projectID || null} disabled={Boolean(unavailable)}
      onChange={(value) => setProjectID(value ?? '')}
      placeholder={options.length || !live ? 'Choose a GitHub repository' : 'No GitHub repository linked to this product'} />
    <TextInput size="xs" label="Issue numbers" description={`Comma-separated, at most ${maxImport}`} placeholder="12, 15, 18"
      value={numbers} disabled={Boolean(unavailable)} onChange={(event) => setNumbers(event.currentTarget.value)} />
    <Button size="xs" variant="light" title={unavailable} disabled={Boolean(unavailable) || !projectID || !numbers.trim()}
      loading={saving} onClick={() => void submit()}>Import GitHub issues</Button>
    {imported.length > 0 && <Text size="xs" role="status">Imported {imported.length} Task{imported.length === 1 ? '' : 's'}:{' '}
      {imported.map((task) => `#${task.github_issue?.number} ${task.title}`).join(', ')}</Text>}
    {error && <Text role="alert" className="form-error">{error}</Text>}
  </div>;
}
