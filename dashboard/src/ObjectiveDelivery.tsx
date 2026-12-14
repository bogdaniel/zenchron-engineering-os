import { useState } from 'react';
import { Badge, Button, Select, Text } from '@mantine/core';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { z } from 'zod';
import { livePageHref } from './livePageHref';
import { loadProducts } from './productEditor';
import { projectsSchema } from './projects';
import { storyRequest } from './storiesData';

const deliverySchema = z.array(z.object({
  id: z.string(), title: z.string(), kind: z.string(),
  state: z.enum(['ready', 'blocked', 'planned', 'executing', 'needs_attention', 'completed']),
  reason: z.string().default(''), plan_revision: z.number().default(0), graph_id: z.string().default(''),
  pull_request_url: z.string().default(''), issue_url: z.string().default(''), issue_state: z.string().default(''),
  accepted: z.boolean().default(false), cost_usd: z.number().default(0), cost_known_runs: z.number().default(0),
  cost_unknown_runs: z.number().default(0), cost_this_month_usd: z.number().default(0),
  input_tokens: z.number().default(0), output_tokens: z.number().default(0), usage_unknown_runs: z.number().default(0),
  usage_partial_runs: z.number().default(0),
  pull_request_urls: z.array(z.string()).default([]),
}));
const money = new Intl.NumberFormat('en-US', { style: 'currency', currency: 'USD' });
const tokens = new Intl.NumberFormat('en-US', { notation: 'compact' });

/** Reported token usage, never presenting runs without reported usage as zero tokens. */
function usageText(rows: { input_tokens: number; output_tokens: number; cost_known_runs: number; cost_unknown_runs: number;
  usage_unknown_runs: number; usage_partial_runs: number }[]) {
  const runs = rows.reduce((sum, row) => sum + row.cost_known_runs + row.cost_unknown_runs, 0);
  const unknown = rows.reduce((sum, row) => sum + row.usage_unknown_runs, 0);
  if (!runs) return 'usage: no runs yet';
  const without = unknown ? `${unknown} run${unknown === 1 ? '' : 's'} without reported usage` : '';
  if (unknown === runs) return `usage: ${without}`;
  const input = rows.reduce((sum, row) => sum + row.input_tokens, 0);
  const output = rows.reduce((sum, row) => sum + row.output_tokens, 0);
  // #1000: runs cut off before reporting everything make the sums a lower bound.
  const atLeast = rows.some((row) => row.usage_partial_runs) ? 'at least ' : '';
  return `usage: ${atLeast}${tokens.format(input)} input and ${tokens.format(output)} output tokens${without ? ` + ${without}` : ''}`;
}
/** Reported cost, never presenting a partial sum as the whole. */
function costText(usd: number, known: number, unknown: number, partial: boolean) {
  if (!known && !unknown) return 'No runs yet';
  if (!known) return 'Cost not reported';
  return `${partial ? 'at least ' : ''}${money.format(usd)}${unknown ? ` + ${unknown} run${unknown === 1 ? '' : 's'} without reported cost` : ''}`;
}
const stateTone: Record<string, string> = { ready: 'violet', blocked: 'gray', planned: 'blue', executing: 'teal',
  needs_attention: 'orange', completed: 'green' };

/**
 * Delivery of a composite Objective (#629): each child's state from its own plans and WorkGraphs, and proposals for
 * every ready child with its effective workflow. Each plan still needs its own approval; nothing starts here.
 */
export function ObjectiveDelivery({ objectiveID, productID }: { objectiveID: string; productID: string }) {
  const queryClient = useQueryClient();
  const delivery = useQuery({ queryKey: ['objective-delivery', objectiveID], retry: false, refetchInterval: 5_000,
    queryFn: () => storyRequest(`/api/v1/objectives/${encodeURIComponent(objectiveID)}/delivery`, deliverySchema) });
  const products = useQuery({ queryKey: ['products'], queryFn: loadProducts, retry: false });
  const projects = useQuery({ queryKey: ['projects'], retry: false, queryFn: () => storyRequest('/api/v1/projects', projectsSchema) });
  const [projectID, setProjectID] = useState('');
  const [proposing, setProposing] = useState(false);
  const [results, setResults] = useState<string[]>([]);
  const rows = delivery.data ?? [];
  const ready = rows.filter((row) => row.state === 'ready');
  const product = products.data?.find((item) => item.id === productID);
  const repositoryIDs = product?.repository_ids ?? [];
  const budgetCents = product?.monthly_budget_cents ?? 0;
  const totalCost = (delivery.data ?? []).reduce((sum, row) => sum + row.cost_usd, 0);
  // Only this month's cost is comparable to a monthly budget.
  const monthCost = (delivery.data ?? []).reduce((sum, row) => sum + row.cost_this_month_usd, 0);
  const checkouts = (projects.data ?? []).filter((project) => repositoryIDs.includes(project.id) && project.worker_status === 'online')
    .map((project) => ({ value: project.id, label: project.name }));

  async function proposeReady() {
    setProposing(true);
    const outcomes: string[] = [];
    for (const row of ready) {
      const response = await fetch(`/api/v1/objectives/${encodeURIComponent(row.id)}/plans`, { method: 'POST',
        headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ project_id: projectID }) });
      outcomes.push(response.ok ? `${row.title}: plan proposed`
        : `${row.title}: ${(await response.text()).trim() || `failed (${response.status})`}`);
    }
    setResults(outcomes);
    setProposing(false);
    await queryClient.invalidateQueries({ queryKey: ['objective-delivery', objectiveID] });
  }

  if (delivery.isLoading) return <p role="status">Loading child delivery…</p>;
  if (delivery.isError) return <div role="alert"><p>Could not load child delivery.</p>
    <Button size="compact-xs" variant="light" onClick={() => void delivery.refetch()}>Retry</Button></div>;
  if (!rows.length) return null;
  return <section className="story-requirements objective-delivery" aria-label="Child delivery">
    <h4>Child delivery ({rows.filter((row) => row.state === 'completed').length} of {rows.length} completed)</h4>
    <p className="story-requirements-note">Reported cost: {costText(totalCost, rows.reduce((sum, row) => sum + row.cost_known_runs, 0),
      rows.reduce((sum, row) => sum + row.cost_unknown_runs, 0), rows.some((row) => row.usage_partial_runs > 0))}
      {` · ${money.format(monthCost)} this month (UTC)`}
      {budgetCents ? `, ${Math.round(monthCost * 10_000 / budgetCents)}% of the product's ${money.format(budgetCents / 100)} monthly budget`
        : ' · no monthly product budget set'}
      {` · ${usageText(rows)}`}</p>
    <ul className="story-requirement-list">{rows.map((row) => <li key={row.id} className="story-requirement">
      <div className="story-requirement-head">
        <Badge size="xs" variant="light" color={stateTone[row.state]}>{row.state.replace('_', ' ')}</Badge>
        <a href={livePageHref('objectives', { objective: row.id, tab: 'plan' })}>{row.title}</a>
        {row.reason && <small>{row.reason}</small>}
        {row.pull_request_urls.map((url, index) => <a key={url} href={url} target="_blank" rel="noreferrer">
          {row.pull_request_urls.length > 1 ? `Pull request ${index + 1} of ${row.pull_request_urls.length}` : 'Pull request'}</a>)}
        {row.issue_url && <a href={row.issue_url} target="_blank" rel="noreferrer">Issue ({row.issue_state})</a>}
        <small>{row.accepted ? 'Accepted' : 'Not accepted'}</small>
        <small>{costText(row.cost_usd, row.cost_known_runs, row.cost_unknown_runs, row.usage_partial_runs > 0)}</small>
      </div>
    </li>)}</ul>
    <div className="objective-github-actions">
      <Select size="xs" label="Checkout for ready Tasks" data={checkouts} value={projectID || null}
        placeholder={checkouts.length ? 'Choose a checkout' : 'No online checkout of this product'}
        onChange={(value) => setProjectID(value ?? '')} />
      <Button size="xs" disabled={!projectID || !ready.length || proposing} loading={proposing}
        onClick={() => void proposeReady()}>Propose plans for {ready.length} ready</Button>
    </div>
    <p className="story-requirements-note">Each ready child gets a plan from its effective workflow. Approve each plan on
      the child's Plan tab; independent children then run in parallel WorkGraphs within worker capacity.</p>
    {results.length > 0 && <Text role="status" component="ul" size="xs" className="objective-delivery-results">{results.map((line) => <li key={line}>{line}</li>)}</Text>}
  </section>;
}
