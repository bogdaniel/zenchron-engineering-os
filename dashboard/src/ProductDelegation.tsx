import { useState } from 'react';
import { Button, MultiSelect, NumberInput, Switch, Text } from '@mantine/core';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { loadAgents } from './agentsData';
import { loadProducts } from './productEditor';
import { projectsSchema } from './projects';
import { storyRequest } from './storiesData';
import { loadWorkflows } from './workflowModel';
import { ProductBacklog } from './ProductBacklog';

/**
 * Live editor for a product's plan-approval delegation (#629). Manual approval is the default; a delegation lets
 * Zenchron approve only plans compiled from the chosen engineering workflows, using the chosen agents and checkouts,
 * within the limits. It never approves Objectives, publishes, merges or accepts work.
 */
export function ProductDelegation({ productID }: { productID: string }) {
  const queryClient = useQueryClient();
  const products = useQuery({ queryKey: ['products'], queryFn: loadProducts, retry: false });
  const workflows = useQuery({ queryKey: ['workflows'], queryFn: loadWorkflows, retry: false });
  const agents = useQuery({ queryKey: ['agents'], queryFn: loadAgents, retry: false });
  const projects = useQuery({ queryKey: ['projects'], retry: false, queryFn: () => storyRequest('/api/v1/projects', projectsSchema) });
  const product = products.data?.find((item) => item.id === productID);
  const current = product?.delegation;
  const [workflowIDs, setWorkflowIDs] = useState<string[] | null>(null);
  const [agentIDs, setAgentIDs] = useState<string[] | null>(null);
  const [repositoryIDs, setRepositoryIDs] = useState<string[] | null>(null);
  const [limits, setLimits] = useState<{ parallel?: number; plans?: number; runs?: number; active?: number }>({});
  const [paused, setPaused] = useState<boolean | null>(null);
  const [advance, setAdvance] = useState<boolean | null>(null);
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);
  const chosen = {
    workflow_ids: workflowIDs ?? current?.workflow_ids ?? [], agent_ids: agentIDs ?? current?.agent_ids ?? [],
    repository_ids: repositoryIDs ?? current?.repository_ids ?? [],
    max_parallel: limits.parallel ?? current?.max_parallel ?? 2, max_plans_per_item: limits.plans ?? current?.max_plans_per_item ?? 1,
    max_runs_per_month: limits.runs ?? current?.max_runs_per_month ?? 50, paused: paused ?? current?.paused ?? false,
    advance_backlog: advance ?? current?.advance_backlog ?? false,
    max_active_items: (advance ?? current?.advance_backlog) ? limits.active ?? (current?.max_active_items || 1) : 0,
  };
  const workflowOptions = (workflows.data ?? []).filter((workflow) => workflow.scope === '' || workflow.scope === 'engineering')
    .map((workflow) => ({ value: workflow.id, label: `${workflow.name} · v${workflow.version}` }));
  const agentOptions = (agents.data ?? []).filter((agent) => agent.status === 'active').map((agent) => ({ value: agent.id, label: agent.name }));
  const repositoryOptions = (projects.data ?? []).filter((project) => product?.repository_ids.includes(project.id))
    .map((project) => ({ value: project.id, label: project.git_remote || project.name }));

  async function send(method: 'PUT' | 'DELETE') {
    setSaving(true);
    setError('');
    try {
      const response = await fetch(`/api/v1/products/${encodeURIComponent(productID)}/delegation`, { method,
        headers: { 'Content-Type': 'application/json' }, ...(method === 'PUT' ? { body: JSON.stringify(chosen) } : {}) });
      if (!response.ok) throw new Error((await response.text()).trim() || `Request failed (${response.status})`);
      setWorkflowIDs(null); setAgentIDs(null); setRepositoryIDs(null); setLimits({}); setPaused(null); setAdvance(null);
      await queryClient.invalidateQueries({ queryKey: ['products'] });
      await queryClient.invalidateQueries({ queryKey: ['product-backlog', productID] });
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not save the delegation.');
    } finally {
      setSaving(false);
    }
  }

  if (products.isLoading) return <p role="status">Loading delegation…</p>;
  if (products.isError || !product) return <p role="alert">Could not load this product's delegation.</p>;
  return <section className="product-delegation" aria-label="Plan approval delegation">
    <p className="story-requirements-note">{current
      ? `Delegated by ${current.delegated_by} on ${new Date(current.delegated_at).toLocaleDateString()}${current.paused ? ' · paused' : ''}.`
      : 'Not delegated: every plan is approved by a person.'} Delegated approval goes through the same checks as a person's,
      under the delegating person's current access. Objectives, publication, merges and acceptance always stay with people.</p>
    <MultiSelect size="xs" label="Engineering workflows" data={workflowOptions} value={chosen.workflow_ids} onChange={setWorkflowIDs}
      placeholder="Choose workflows" searchable />
    <MultiSelect size="xs" label="Agent profiles" data={agentOptions} value={chosen.agent_ids} onChange={setAgentIDs}
      placeholder="Choose agent profiles" searchable />
    <MultiSelect size="xs" label="Repositories" data={repositoryOptions} value={chosen.repository_ids} onChange={setRepositoryIDs}
      placeholder="Choose product repositories" />
    <div className="product-delegation-limits">
      <NumberInput size="xs" label="Max parallel units" min={1} max={20} value={chosen.max_parallel}
        onChange={(value) => setLimits({ ...limits, parallel: Number(value) || 1 })} />
      <NumberInput size="xs" label="Automatic plans per item" min={1} max={10} value={chosen.max_plans_per_item}
        onChange={(value) => setLimits({ ...limits, plans: Number(value) || 1 })} />
      <NumberInput size="xs" label="Agent runs per month" min={1} max={10000} value={chosen.max_runs_per_month}
        onChange={(value) => setLimits({ ...limits, runs: Number(value) || 1 })} />
    </div>
    <Switch size="xs" label="Advance the approved backlog" checked={chosen.advance_backlog}
      description="Zenchron proposes each unblocked, never-planned item in scope in due-date order; approval still follows this delegation."
      onChange={(event) => setAdvance(event.currentTarget.checked)} />
    {chosen.advance_backlog && <NumberInput size="xs" label="Items active at once" min={1} max={20} value={chosen.max_active_items}
      onChange={(value) => setLimits({ ...limits, active: Number(value) || 1 })} />}
    <Switch size="xs" label="Pause delegated approval" checked={chosen.paused} onChange={(event) => setPaused(event.currentTarget.checked)} />
    <div className="objective-github-actions">
      <Button size="xs" loading={saving} disabled={!chosen.workflow_ids.length || !chosen.agent_ids.length || !chosen.repository_ids.length}
        onClick={() => void send('PUT')}>{current ? 'Save delegation' : 'Delegate plan approval'}</Button>
      {current && <Button size="xs" variant="light" color="red" disabled={saving} onClick={() => void send('DELETE')}>Revoke</Button>}
    </div>
    {error && <Text role="alert" className="form-error">{error}</Text>}
    {current?.advance_backlog && <ProductBacklog productID={productID} />}
  </section>;
}
