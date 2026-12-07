import { useState } from 'react';
import type { FormEvent } from 'react';
import { Button, Select } from '@mantine/core';
import { useQuery } from '@tanstack/react-query';
import { loadAgents } from './agentsData';
import { loadWorkflows } from './workflowModel';
import { loadProducts } from './productEditor';
import { projectsSchema } from './projects';
import { storyRequest } from './storiesData';

/**
 * Starts a non-code agent pass (story discovery, Objective decomposition): a read-only agent on an online checkout
 * of the product's repositories. Live only; the server repeats every check.
 */
export function ReadOnlyRunRequest({ productID, running, waiting = false, label, agentLabel, scope, onStart }: {
  productID: string; running: boolean; waiting?: boolean; label: string; agentLabel: string;
  /** Workflows of this purpose may steer the pass; 'specification' runs a file-writing agent with no workflow. */
  scope: 'discovery' | 'decomposition' | 'acceptance' | 'specification';
  onStart: (input: { agent_id: string; project_id: string; workflow_id?: string }) => Promise<void>;
}) {
  const workflows = useQuery({ queryKey: ['workflows'], queryFn: loadWorkflows, retry: false });
  const [workflowID, setWorkflowID] = useState('');
  const workflowOptions = (workflows.data ?? []).filter((workflow) => workflow.scope === scope)
    .map((workflow) => ({ value: workflow.id, label: `${workflow.name} · v${workflow.version}` }));
  const agents = useQuery({ queryKey: ['agents'], queryFn: loadAgents, retry: false });
  const products = useQuery({ queryKey: ['products'], queryFn: loadProducts, retry: false });
  const projects = useQuery({ queryKey: ['projects'], retry: false,
    queryFn: () => storyRequest('/api/v1/projects', projectsSchema) });
  const [agentID, setAgentID] = useState('');
  const [projectID, setProjectID] = useState('');
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);
  const repositoryIDs = products.data?.find((product) => product.id === productID)?.repository_ids ?? [];
  const agentOptions = (agents.data ?? []).filter((agent) => agent.status === 'active'
    && agent.tools.includes('code.write') === (scope === 'specification'))
    .map((agent) => ({ value: agent.id, label: agent.name }));
  const projectOptions = (projects.data ?? []).filter((project) => repositoryIDs.includes(project.id)
    && project.worker_status === 'online').map((project) => ({ value: project.id, label: project.name }));

  async function start(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setSaving(true);
    setError('');
    try {
      await onStart({ agent_id: agentID, project_id: projectID, ...(workflowID ? { workflow_id: workflowID } : {}) });
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not start the agent pass.');
    } finally {
      setSaving(false);
    }
  }

  return <form className="story-discovery-request" onSubmit={start}>
    <Select size="xs" label={agentLabel} data={agentOptions} value={agentID || null}
      placeholder={agents.isError ? 'Agents unavailable' : agentOptions.length ? 'Choose an agent' : 'No read-only agent'}
      onChange={(value) => setAgentID(value ?? '')} />
    <Select size="xs" label="Product checkout" data={projectOptions} value={projectID || null}
      placeholder={projectOptions.length ? 'Choose a checkout' : 'No online checkout of this product'}
      onChange={(value) => setProjectID(value ?? '')} />
    {scope !== 'specification' && <Select size="xs" label={`${scope[0].toUpperCase()}${scope.slice(1)} workflow (optional)`}
      data={workflowOptions} value={workflowID || null} clearable onChange={(value) => setWorkflowID(value ?? '')}
      placeholder={workflowOptions.length ? 'None' : `No ${scope} workflows saved`} />}
    <Button type="submit" size="xs" loading={saving} disabled={!agentID || !projectID || running || waiting}>
      {waiting ? 'Waiting for your decision' : running ? 'Agent pass running…' : label}</Button>
    {error && <p role="alert" className="work-unit-failure">{error}</p>}
  </form>;
}
