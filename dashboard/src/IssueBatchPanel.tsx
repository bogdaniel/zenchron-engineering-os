import { useState } from 'react';
import { Badge, Button, Select, Text, TextInput } from '@mantine/core';
import { useQuery } from '@tanstack/react-query';
import { z } from 'zod';
import { projectsSchema } from './projects';
import { storyRequest } from './storiesData';
import { forgetSubmission, submissionID } from './submissionID';

const batchSchema = z.object({
  id: z.string(), counts: z.record(z.string(), z.number()), replayed: z.boolean().optional(),
  runs: z.array(z.object({ issue_number: z.number(), issue_title: z.string(), run_id: z.string(), status: z.string(),
    pull_request_url: z.string().optional(), handoff: z.string().optional(), needs_handoff: z.boolean().optional() })),
});

/** Parses "7, 12 15" into distinct positive issue numbers, or null when any part is not one. */
export function parseIssueNumbers(value: string): number[] | null {
  const parts = value.split(/[\s,]+/).filter(Boolean);
  const numbers = parts.map((part) => Number(part.replace(/^#/, '')));
  if (!parts.length || numbers.some((number) => !Number.isInteger(number) || number < 1)) return null;
  return [...new Set(numbers)];
}

/**
 * Live issue batch (#268): one governed run per GitHub issue for this agent, under the existing worker concurrency,
 * with one aggregate status instead of one view per run.
 */
export function IssueBatchPanel({ agentID }: { agentID: string }) {
  const projects = useQuery({ queryKey: ['projects'], retry: false, queryFn: () => storyRequest('/api/v1/projects', projectsSchema) });
  const options = (projects.data ?? []).filter((project) => project.worker_status === 'online')
    .map((project) => ({ value: project.id, label: project.git_remote || project.name }));
  const [projectID, setProjectID] = useState('');
  const [issues, setIssues] = useState('');
  const [batchID, setBatchID] = useState('');
  const [error, setError] = useState('');
  const [starting, setStarting] = useState(false);
  const [replayed, setReplayed] = useState(false);
  const numbers = parseIssueNumbers(issues);
  const batch = useQuery({ queryKey: ['issue-batch', batchID], enabled: Boolean(batchID), retry: false,
    queryFn: () => storyRequest(`/api/v1/issue-batches/${encodeURIComponent(batchID)}`, batchSchema),
    refetchInterval: (query) => query.state.data?.runs.some((run) => run.status === 'queued' || run.status === 'running') ? 5_000 : false });

  // A plain group, not a form: the panel renders inside the agent editor's form, and forms cannot nest.
  async function start() {
    if (!projectID || !numbers || starting) return;
    setStarting(true);
    setError('');
    setReplayed(false);
    const input = { agent_id: agentID, project_id: projectID, issue_numbers: numbers };
    try {
      const created = await storyRequest('/api/v1/issue-batches', batchSchema, { ...input, id: submissionID(input) });
      forgetSubmission(input);
      setBatchID(created.id);
      setReplayed(Boolean(created.replayed));
    } catch (cause) {
      // A conflict means this id cannot be resubmitted (a partly queued batch was cancelled).
      if (cause instanceof Error && cause.cause === 409) forgetSubmission(input);
      setError(cause instanceof Error ? cause.message : 'Could not start the batch.');
    } finally {
      setStarting(false);
    }
  }

  return <section className="issue-batch" aria-label="Issue batch">
    <h4>Run a batch of GitHub issues</h4>
    <p className="story-requirements-note">One governed run per issue (at most 20). Every issue is checked first, and the
      worker's concurrency limit decides how many run at once.</p>
    <div className="issue-batch-form" role="group" aria-label="Batch input">
      <Select size="xs" label="Checkout" data={options} value={projectID || null} onChange={(value) => setProjectID(value ?? '')}
        placeholder={options.length ? 'Choose an online checkout' : 'No online checkout'} />
      <TextInput size="xs" label="Issue numbers" placeholder="7, 12, 15" value={issues}
        onChange={(event) => setIssues(event.currentTarget.value)} error={issues && !numbers ? 'List issue numbers separated by commas' : undefined} />
      <Button type="button" size="xs" loading={starting} disabled={!projectID || !numbers || numbers.length > 20}
        onClick={() => void start()}>Start batch</Button>
    </div>
    {error && <Text role="alert" className="form-error">{error}</Text>}
    {replayed && <Text role="alert" className="story-requirements-note">
      This batch was already started, so nothing new was queued. Start batch again to run these issues again.
    </Text>}
    {batch.data && <div role="status" className="issue-batch-status">
      <small>{Object.entries(batch.data.counts).map(([status, count]) => `${count} ${status.replace('_', ' ')}`).join(' · ')}</small>
      <ul aria-label="Batch runs">{batch.data.runs.map((run) => <li key={run.run_id}>
        <Badge size="xs" variant="light" color={run.needs_handoff ? 'orange' : run.status === 'succeeded' ? 'teal' : 'gray'}>
          {run.needs_handoff ? 'needs handoff' : run.status}</Badge> #{run.issue_number} {run.issue_title}
        {run.handoff && <small> · {run.handoff}</small>}
        {run.pull_request_url && <a href={run.pull_request_url} target="_blank" rel="noreferrer"> Pull request</a>}
      </li>)}</ul>
    </div>}
  </section>;
}
