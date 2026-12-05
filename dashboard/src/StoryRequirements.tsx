import { useState } from 'react';
import type { FormEvent } from 'react';
import { Badge, Button, Select } from '@mantine/core';
import { useQuery } from '@tanstack/react-query';
import { loadAgents } from './agentsData';
import { loadProducts } from './productEditor';
import { projectsSchema } from './projects';
import { storyRequest, storySchema } from './storiesData';
import type { Requirement, Story } from './storiesData';

/** Agent-authored records carry an "agent:" prefix; people are shown by login. */
export function authorName(by: string) {
  return by.startsWith('agent:') ? `AI (${by.slice(6)})` : by;
}

function authorLabel(by: string, agentPrefix: string, personPrefix: string) {
  return by.startsWith('agent:') ? `${agentPrefix} (${by.slice(6)})` : `${personPrefix} ${by}`;
}

const statusTone: Record<string, string> = { proposed: 'gray', conflicting: 'orange', confirmed: 'teal', rejected: 'red' };

function RequirementCard({ story, item, onSaved }: { story: Story; item: Requirement; onSaved: (story: Story) => void }) {
  const [error, setError] = useState('');
  const [saving, setSaving] = useState('');
  const current = item.revisions[item.revisions.length - 1];
  const entries = new Map(story.entries.map((entry) => [entry.id, entry]));

  async function decide(status: 'confirmed' | 'rejected') {
    setSaving(status);
    setError('');
    try {
      onSaved(await storyRequest(`/api/v1/stories/${encodeURIComponent(story.id)}/requirements/${encodeURIComponent(item.id)}`,
        storySchema, { status, expected_revision: item.revisions.length }, 'PATCH'));
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not save the decision.');
    } finally {
      setSaving('');
    }
  }

  return <li className="story-requirement">
    <div className="story-requirement-head">
      <Badge color={statusTone[current.status]} variant="light" size="xs">{current.status}</Badge>
      <Badge variant="outline" size="xs">{item.kind === 'functional' ? 'Functional' : 'Non-functional'}</Badge>
      <small>{authorLabel(item.revisions[0].by, 'Proposed by AI', 'Recorded by')}
        {current.revision > 1 && ` · ${current.status} by ${authorName(current.by)}`} · revision {current.revision}</small>
    </div>
    <p>{current.statement}</p>
    {current.acceptance_criteria.length > 0 && <ul aria-label="Acceptance criteria">
      {current.acceptance_criteria.map((line) => <li key={line}>{line}</li>)}</ul>}
    <details><summary>Sources ({item.sources.length}) and history ({item.revisions.length})</summary>
      <ul>{item.sources.map((id) => <li key={id}><q>{entries.get(id)?.text ?? id}</q></li>)}</ul>
      <ol>{item.revisions.map((revision) => <li key={revision.revision}>
        {revision.status} by {authorName(revision.by)} · {new Date(revision.at).toLocaleString()}</li>)}</ol>
    </details>
    {error && <p role="alert" className="work-unit-failure">{error}</p>}
    {(current.status === 'proposed' || current.status === 'conflicting') && <div className="story-requirement-actions">
      <Button size="compact-xs" variant="light" color="teal" loading={saving === 'confirmed'} disabled={Boolean(saving)}
        aria-label={`Confirm requirement: ${current.statement}`} onClick={() => void decide('confirmed')}>Confirm</Button>
      <Button size="compact-xs" variant="subtle" color="red" loading={saving === 'rejected'} disabled={Boolean(saving)}
        aria-label={`Reject requirement: ${current.statement}`} onClick={() => void decide('rejected')}>Reject</Button>
    </div>}
  </li>;
}

function DiscoveryRequest({ story, onSaved }: { story: Story; onSaved: (story: Story) => void }) {
  const agents = useQuery({ queryKey: ['agents'], queryFn: loadAgents, retry: false });
  const products = useQuery({ queryKey: ['products'], queryFn: loadProducts, retry: false });
  const projects = useQuery({ queryKey: ['projects'], retry: false,
    queryFn: () => storyRequest('/api/v1/projects', projectsSchema) });
  const [agentID, setAgentID] = useState('');
  const [projectID, setProjectID] = useState('');
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);
  const repositoryIDs = products.data?.find((product) => product.id === story.product_id)?.repository_ids ?? [];
  const agentOptions = (agents.data ?? []).filter((agent) => agent.status === 'active' && !agent.tools.includes('code.write'))
    .map((agent) => ({ value: agent.id, label: agent.name }));
  const projectOptions = (projects.data ?? []).filter((project) => repositoryIDs.includes(project.id)
    && project.worker_status === 'online').map((project) => ({ value: project.id, label: project.name }));
  const running = story.discoveries.some((pass) => pass.status === 'running');

  async function start(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setSaving(true);
    setError('');
    try {
      onSaved(await storyRequest(`/api/v1/stories/${encodeURIComponent(story.id)}/discovery`, storySchema,
        { agent_id: agentID, project_id: projectID }));
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not start discovery.');
    } finally {
      setSaving(false);
    }
  }

  return <form className="story-discovery-request" onSubmit={start}>
    <Select size="xs" label="Discovery agent (read-only)" data={agentOptions} value={agentID || null}
      placeholder={agents.isError ? 'Agents unavailable' : agentOptions.length ? 'Choose an agent' : 'No read-only agent'}
      onChange={(value) => setAgentID(value ?? '')} />
    <Select size="xs" label="Product checkout" data={projectOptions} value={projectID || null}
      placeholder={projectOptions.length ? 'Choose a checkout' : 'No online checkout of this product'}
      onChange={(value) => setProjectID(value ?? '')} />
    <Button type="submit" size="xs" loading={saving} disabled={!agentID || !projectID || running}>
      {running ? 'Discovery running…' : 'Run AI discovery'}</Button>
    {error && <p role="alert" className="work-unit-failure">{error}</p>}
  </form>;
}

/** Sourced requirements of a story, AI discovery passes, and the person-only confirm/reject decisions (#622). */
export function StoryRequirements({ story, onSaved }: { story: Story; onSaved: (story: Story) => void }) {
  return <section className="story-requirements" aria-label={`Requirements of ${story.title}`}>
    <h4>Requirements ({story.requirements.length})</h4>
    <p className="story-requirements-note">AI proposals stay proposed until a person confirms them. Each cites the
      client entries it came from.</p>
    {story.requirements.length ? <ul className="story-requirement-list">{story.requirements.map((item) =>
      <RequirementCard key={item.id} story={story} item={item} onSaved={onSaved} />)}</ul>
      : <p>No requirements yet. Run discovery or record the client's words first.</p>}
    {story.discoveries.length > 0 && <h5 className="story-discoveries-heading">AI discovery passes</h5>}
    {story.discoveries.length > 0 && <ul className="story-discoveries" aria-label="Discovery passes">
      {story.discoveries.map((pass) => <li key={pass.run_id}>
        <Badge size="xs" variant="light" color={pass.status === 'failed' ? 'red' : pass.status === 'running' ? 'violet' : 'teal'}>
          {pass.status}</Badge> {pass.agent_name} · {new Date(pass.created_at).toLocaleString()}
        {pass.problems.map((problem) => <small key={problem}>{problem}</small>)}
      </li>)}</ul>}
    <DiscoveryRequest story={story} onSaved={onSaved} />
  </section>;
}
