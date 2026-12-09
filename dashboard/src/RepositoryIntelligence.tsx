import { Badge } from '@mantine/core';
import { useQuery } from '@tanstack/react-query';
import { z } from 'zod';
import './workspace-intelligence.css';

const repositoryIntelligenceSchema = z.object({
  product_id: z.string(), generated_at: z.string().datetime(),
  repositories: z.array(z.object({
    project_id: z.string(), repository: z.string(), availability: z.string(), freshness: z.string(),
    model_commit: z.string().optional(), current_commit: z.string().optional(), model_run_id: z.string().optional(),
    agent_name: z.string().optional(), created_at: z.string().datetime().optional(), provenance: z.string().optional(),
    latest_status: z.string().optional(), problems: z.array(z.string()),
    modules: z.array(z.object({ path: z.string(), purpose: z.string(), language: z.string() })),
    dependencies: z.array(z.object({ from: z.string(), to: z.string() })),
    architecture_references: z.array(z.object({ path: z.string(), purpose: z.string(), url: z.string().url().optional() })),
    history: z.array(z.object({ module: z.string(), ref: z.string(), note: z.string() })), truncated: z.boolean(), problems_truncated: z.boolean(),
  })), hidden_repositories: z.number().int().nonnegative(),
});

async function loadRepositoryIntelligence(productID: string) {
  const response = await fetch(
    `/api/v1/products/${encodeURIComponent(productID)}/repository-intelligence`,
  );
  if (!response.ok) {
    throw Object.assign(new Error(`Could not load repository intelligence (${response.status})`), {
      status: response.status,
    });
  }
  const data = repositoryIntelligenceSchema.parse(await response.json());
  if (data.product_id !== productID) {
    throw new Error('Repository intelligence response does not match the selected product');
  }
  return data;
}

const availabilityLabels: Record<string, [string, string]> = {
  admitted: ['Model admitted', 'teal'], running: ['Modeling in progress', 'violet'], failed: ['Modeling failed', 'red'],
  not_modelled: ['Not modelled', 'gray'],
};
const freshnessLabels: Record<string, [string, string]> = {
  current: ['Current with checkout', 'teal'], stale: ['Stale: checkout moved on', 'orange'],
  unknown: ['Freshness unknown', 'gray'],
};

function StatusBadge({ labels, value }: { labels: Record<string, [string, string]>; value: string }) {
  const [label, color] = labels[value] ?? [value, 'gray'];
  return <Badge size="xs" variant="light" color={color}>{label}</Badge>;
}

export function RepositoryIntelligence({ productID, mock = false }: { productID: string; mock?: boolean }) {
  const query = useQuery({
    queryKey: ['repository-intelligence', productID],
    queryFn: () => loadRepositoryIntelligence(productID), enabled: !mock,
  });
  if (mock) return <p className="workspace-intelligence-note">
    Repository intelligence is unavailable in Mock mode.
  </p>;
  if (query.isLoading) return <p className="workspace-intelligence-note" role="status">
    Loading repository intelligence…
  </p>;
  if (query.isError) return <p className="workspace-intelligence-note" role="alert">
    {'status' in query.error && query.error.status === 404
      ? 'Repository intelligence is denied or unavailable for this product.'
      : query.error instanceof Error ? query.error.message : 'Repository intelligence could not be loaded.'}</p>;
  const data = query.data;
  if (!data) return <p className="workspace-intelligence-note" role="status">
    Repository intelligence is not available yet.
  </p>;
  if (!data.repositories.length) return <p className="workspace-intelligence-note">
    No accessible repositories have repository intelligence.
    {data.hidden_repositories > 0 && ` ${data.hidden_repositories} hidden by access policy.`}</p>;
  return <section className="workspace-intelligence-list" aria-label="Repository intelligence">
    {data.hidden_repositories > 0 && <p role="status">
      {data.hidden_repositories} {data.hidden_repositories === 1 ? 'repository' : 'repositories'} hidden by access policy.
    </p>}
    {data.repositories.map((repository) => <article key={repository.project_id}>
      <h4>{repository.repository || 'Repository not yet identified'}</h4>
      <div className="workspace-intelligence-badges">
        <StatusBadge labels={availabilityLabels} value={repository.availability} />
        <StatusBadge labels={freshnessLabels} value={repository.freshness} />
      </div>
      {repository.provenance && <p>Source: {repository.provenance}</p>}
      {repository.availability !== 'not_modelled' && repository.model_commit && <p>
        Model commit: {repository.model_commit}</p>}
      {repository.current_commit && <p>Current checkout commit: {repository.current_commit}</p>}
      {repository.problems.length > 0 && <ul aria-label={`${repository.repository} modeling status`}>
        {repository.problems.map((problem, index) => <li key={index}>{problem}</li>)}
      </ul>}
      {repository.problems_truncated && <p role="status">Modeling problems are truncated.</p>}
      {repository.modules.length > 0 && <><h5>Modules</h5><ul>{repository.modules.map((module, index) =>
        <li key={`${module.path}-${index}`}><b>{module.path}</b>{module.purpose && ` — ${module.purpose}`}
          {module.language && ` (${module.language})`}</li>)}</ul></>}
      {repository.dependencies.length > 0 && <><h5>Dependencies</h5><ul>{repository.dependencies.map((dependency, index) =>
        <li key={`${dependency.from}-${dependency.to}-${index}`}>{dependency.from} → {dependency.to}</li>)}</ul></>}
      {repository.architecture_references.length > 0 && <><h5>Architecture sources</h5><ul>
        {repository.architecture_references.map((reference, index) =>
        <li key={`${reference.path}-${index}`}>{reference.url ? <a href={reference.url} target="_blank"
          rel="noreferrer" aria-label={`Open source ${reference.path}`}>{reference.path}</a> : reference.path}
          {reference.purpose && ` — ${reference.purpose}`}</li>)}</ul></>}
      {repository.history.length > 0 && <><h5>Model history</h5><ul>{repository.history.map((item, index) =>
        <li key={`${item.module}-${item.ref}-${index}`}><b>{item.module}</b> · {item.ref}
          {item.note && ` — ${item.note}`}</li>)}</ul></>}
      {repository.truncated && <p role="status">
        Repository intelligence is truncated; some sources or model details are omitted.
      </p>}
    </article>)}
  </section>;
}
