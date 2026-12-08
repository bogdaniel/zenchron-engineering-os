import { Badge } from '@mantine/core';
import { useQuery } from '@tanstack/react-query';
import { z } from 'zod';

const repositorySchema = z.object({
  project_id: z.string(),
  repository: z.string(),
  availability: z.string(),
  latest_status: z.string().optional(),
  freshness: z.enum(['current', 'stale', 'unknown']),
  model_commit: z.string().optional(),
  current_commit: z.string().optional(),
  model_run_id: z.string().optional(),
  agent_name: z.string().optional(),
  created_at: z.string().optional(),
  provenance: z.string().optional(),
  problems: z.array(z.string()),
  modules: z.array(z.object({ path: z.string(), purpose: z.string(), language: z.string() })),
  dependencies: z.array(z.object({ from: z.string(), to: z.string() })),
  architecture_references: z.array(z.object({ path: z.string(), purpose: z.string(), url: z.string() })),
  history: z.array(z.object({ module: z.string(), ref: z.string(), note: z.string() })),
  truncated: z.boolean(),
});
const intelligenceSchema = z.object({
  product_id: z.string(),
  generated_at: z.string(),
  repositories: z.array(repositorySchema),
  hidden_repositories: z.number(),
});
type IntelligenceRepository = z.infer<typeof repositorySchema>;

async function loadRepositoryIntelligence(productID: string) {
  const response = await fetch(`/api/v1/products/${encodeURIComponent(productID)}/repository-intelligence`);
  if (!response.ok) throw new Error(`Could not load repository intelligence (${response.status})`);
  const body = intelligenceSchema.parse(await response.json());
  if (body.product_id !== productID) throw new Error('Repository intelligence does not match the selected product');
  return body;
}

const short = (sha?: string) => sha?.slice(0, 12) ?? '';
const availabilityLabel: Record<string, string> = {
  admitted: 'Modelled', running: 'Modelling', failed: 'Model failed', not_modelled: 'Not modelled',
};

/** A GitHub link for a #number or commit reference, when the repository is on GitHub. */
function historyHref(repository: string, ref: string) {
  if (!repository.startsWith('github.com/')) return undefined;
  return ref.startsWith('#') ? `https://${repository}/issues/${ref.slice(1)}` : `https://${repository}/commit/${ref}`;
}

function Freshness({ entry }: { entry: IntelligenceRepository }) {
  const detail = entry.freshness === 'current' ? `model matches checkout ${short(entry.current_commit)}`
    : entry.freshness === 'stale' ? `model at ${short(entry.model_commit)}, checkout at ${short(entry.current_commit)}`
      : 'checkout offline or head not reported';
  return <Badge className={`workspace-intelligence-freshness ${entry.freshness}`} variant="light"
    aria-label={`Freshness: ${entry.freshness}, ${detail}`} title={detail}>{entry.freshness}</Badge>;
}

function RepositoryEntry({ entry }: { entry: IntelligenceRepository }) {
  const modelled = entry.modules.length > 0;
  return <article className="workspace-intelligence-entry" aria-label={`Repository intelligence for ${entry.repository}`}>
    <header>
      <h3>{entry.repository}</h3>
      <Badge variant="light" className="workspace-intelligence-availability">{availabilityLabel[entry.availability] ?? entry.availability}</Badge>
      {modelled && <Freshness entry={entry} />}
    </header>
    {entry.latest_status && <p className="workspace-mock-empty">The latest model run {entry.latest_status === 'running'
      ? 'is still running' : 'failed'}; showing the last admitted model.</p>}
    {entry.problems.map((problem) => <p key={problem} className="workspace-mock-empty" role="alert">{problem}</p>)}
    {!modelled && entry.availability === 'not_modelled'
      && <p className="workspace-mock-empty">No repository model has been requested for this repository.</p>}
    {modelled && <>
      <p className="workspace-intelligence-provenance">{entry.provenance || 'Provenance not recorded'} · commit <code>{short(entry.model_commit)}</code>
        {entry.agent_name && <> · {entry.agent_name}</>}{entry.created_at && <> · {new Date(entry.created_at).toLocaleString()}</>}</p>
      <details>
        <summary>Modules ({entry.modules.length})</summary>
        <ul>{entry.modules.map((module) => <li key={module.path}><code>{module.path}</code> {module.purpose}
          {module.language && <small> · {module.language}</small>}</li>)}</ul>
      </details>
      <details>
        <summary>Dependencies ({entry.dependencies.length})</summary>
        {entry.dependencies.length ? <ul>{entry.dependencies.map((dependency) => <li key={`${dependency.from}->${dependency.to}`}>
          <code>{dependency.from}</code> → <code>{dependency.to}</code></li>)}</ul>
          : <p className="workspace-mock-empty">No dependencies recorded in this model.</p>}
      </details>
      <details>
        <summary>Architecture references ({entry.architecture_references.length}{entry.truncated ? ', truncated' : ''})</summary>
        {entry.architecture_references.length ? <ul>{entry.architecture_references.map((reference) => <li key={reference.path}>
          <a href={reference.url} target="_blank" rel="noreferrer">{reference.path}</a> {reference.purpose}</li>)}</ul>
          : <p className="workspace-mock-empty">No documents under docs/adr, docs/specs or docs/architecture in this model.</p>}
      </details>
      <details>
        <summary>History ({entry.history.length})</summary>
        {entry.history.length ? <ul>{entry.history.map((change) => {
          const href = historyHref(entry.repository, change.ref);
          return <li key={`${change.module}-${change.ref}-${change.note}`}><code>{change.module}</code>{' '}
            {href ? <a href={href} target="_blank" rel="noreferrer">{change.ref}</a> : change.ref} {change.note}</li>;
        })}</ul> : <p className="workspace-mock-empty">No history recorded in this model.</p>}
      </details>
    </>}
  </article>;
}

/** Repository models of the product, per linked repository (#279). Mock shows an explicit unavailable note. */
export function WorkspaceRepositoryIntelligence({ productID, preview }: { productID?: string; preview: boolean }) {
  const query = useQuery({ queryKey: ['repository-intelligence', productID], enabled: !preview && Boolean(productID), retry: false,
    queryFn: () => loadRepositoryIntelligence(productID!) });
  if (preview) return <p className="workspace-mock-empty">Repository intelligence is unavailable in this preview fixture.</p>;
  if (!productID) return <p className="workspace-mock-empty">Add a product to see repository intelligence.</p>;
  if (query.isError) return <p className="workspace-mock-empty" role="alert">{query.error.message}</p>;
  if (!query.data) return <p className="workspace-mock-empty">Loading repository intelligence…</p>;
  const { repositories, hidden_repositories: hidden } = query.data;
  return <div className="workspace-intelligence">
    {!repositories.length && <p className="workspace-mock-empty">No repositories linked yet.</p>}
    {repositories.map((entry) => <RepositoryEntry key={entry.project_id} entry={entry} />)}
    {hidden > 0 && <p className="workspace-mock-empty">{hidden} linked {hidden === 1 ? 'repository is' : 'repositories are'} not
      shown because you do not have access.</p>}
  </div>;
}
