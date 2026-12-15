import { useQuery } from '@tanstack/react-query';
import { z } from 'zod';
import { livePageHref } from './livePageHref';
import './workspace-intelligence.css';

const engineeringKnowledgeSchema = z.object({
  product_id: z.string(), generated_at: z.string().datetime(),
  knowledge_revision: z.number().int().nonnegative(),
  complete: z.boolean(), incomplete_reason: z.string().optional(),
  history: z.object({
    archived_read: z.number().int(), missing: z.number().int(), unreadable: z.number().int(), not_read: z.number().int(),
  }),
  findings: z.array(z.object({
    graph_id: z.string(), message_id: z.string(), objective_id: z.string(), repository: z.string(),
    unit: z.string(), title: z.string(), file: z.string(), created_at: z.string().datetime(),
    addressed: z.boolean(), source_commit: z.string(),
    classification: z.string().optional(), contract_source: z.string().optional(),
  })),
  decisions: z.array(z.object({
    graph_id: z.string(), message_id: z.string(), objective_id: z.string(), unit: z.string(),
    question: z.string(), resolution: z.string(), resolved_by: z.string(),
    resolved_at: z.string().datetime(), graph_status: z.string(),
  })),
  regression_obligations: z.array(z.object({
    id: z.string(), repository: z.string(), criterion: z.string(), method: z.string(),
    status: z.string(), objective_id: z.string(), objective_revision: z.number().int(), origin_graph: z.string(),
    origin_run: z.string(), origin_candidate: z.string(), origin_evidence: z.string(),
    files: z.array(z.string()), since: z.string().datetime().optional(),
  })),
  limits: z.object({
    findings: z.number().int(), decisions: z.number().int(), regression_obligations: z.number().int(),
    archived_graph_reads: z.number().int(),
  }),
  truncated: z.object({
    findings: z.boolean(), decisions: z.boolean(), regression_obligations: z.boolean(),
  }),
});

async function loadEngineeringKnowledge(productID: string) {
  const response = await fetch(
    `/api/v1/products/${encodeURIComponent(productID)}/engineering-knowledge`,
  );
  if (!response.ok) {
    throw Object.assign(new Error(`Could not load engineering knowledge (${response.status})`), {
      status: response.status,
    });
  }
  const data = engineeringKnowledgeSchema.parse(await response.json());
  if (data.product_id !== productID) {
    throw new Error('Engineering knowledge response does not match the selected product');
  }
  return data;
}

const sourceHref = (objectiveID: string, graphID: string) => livePageHref('objectives', {
  objective: objectiveID, tab: 'plan', graph_id: graphID,
});
const formatTime = (value: string) => new Date(value).toLocaleString();
const shortCommit = (value: string) => value ? value.slice(0, 12) : 'unrecorded';
type KnowledgeFinding = z.infer<typeof engineeringKnowledgeSchema>['findings'][number];
// #1032: a handoff never addresses an external assumption, and nothing revalidates one yet.
const findingStatus = (item: KnowledgeFinding) => item.classification === 'external-assumption'
  ? 'External assumption · not revalidated' : item.addressed ? 'Addressed' : 'Open';

function SourceLink({ objectiveID, graphID, children }: {
  objectiveID: string; graphID: string; children: React.ReactNode;
}) {
  if (!objectiveID || !graphID) return <span>{children}</span>;
  return <a href={sourceHref(objectiveID, graphID)}>{children}</a>;
}

export function EngineeringKnowledge({ productID, mock = false }: {
  productID: string; mock?: boolean;
}) {
  const query = useQuery({
    queryKey: ['engineering-knowledge', productID],
    queryFn: () => loadEngineeringKnowledge(productID), enabled: !mock,
  });
  if (mock) return <p className="workspace-intelligence-note">
    Engineering knowledge is unavailable in Mock mode.
  </p>;
  if (query.isLoading) return <p className="workspace-intelligence-note" role="status">
    Loading engineering knowledge…
  </p>;
  if (query.isError) return <p className="workspace-intelligence-note" role="alert">
    {'status' in query.error && query.error.status === 404
      ? 'Engineering knowledge is denied or unavailable for this product.'
      : query.error instanceof Error ? query.error.message : 'Engineering knowledge could not be loaded.'}</p>;
  const data = query.data;
  if (!data) return <p className="workspace-intelligence-note" role="status">
    Engineering knowledge is not available yet.
  </p>;
  const empty = !data.findings.length && !data.decisions.length && !data.regression_obligations.length;
  if (empty && data.complete) return <p className="workspace-intelligence-note">
    No engineering findings, decisions, or regression obligations are recorded.
  </p>;
  if (empty) return <p className="workspace-intelligence-note" role="status">Knowledge coverage is incomplete
    {data.incomplete_reason ? `: ${data.incomplete_reason}` : '; no records are available.'}</p>;
  return <section className="workspace-intelligence-list" aria-label="Engineering knowledge">
    {!data.complete && <p role="status">
      Knowledge coverage is incomplete{data.incomplete_reason ? `: ${data.incomplete_reason}` : '.'}
    </p>}
    <p>Knowledge revision {data.knowledge_revision} · generated {formatTime(data.generated_at)}</p>
    {data.findings.length > 0 && <section><h4>Findings</h4><ul>
      {data.findings.map((item, index) => <li key={`${item.graph_id}-${item.message_id}-${index}`}>
        <SourceLink objectiveID={item.objective_id} graphID={item.graph_id}>
          {item.title || item.file || 'Untitled finding'}</SourceLink>
        <small>{item.repository} · {item.file || 'file unrecorded'} · {findingStatus(item)}</small>
        {item.contract_source && <small>Contract source: {item.contract_source}</small>}
        <small>Recorded {formatTime(item.created_at)} · source commit {shortCommit(item.source_commit)}</small>
      </li>)}</ul>
      {data.truncated.findings && <p role="status">
        Findings are truncated at {data.limits.findings} records.
      </p>}</section>}
    {data.decisions.length > 0 && <section><h4>Resolved decisions</h4><ul>
      {data.decisions.map((item, index) => <li key={`${item.graph_id}-${item.message_id}-${index}`}>
        <SourceLink objectiveID={item.objective_id} graphID={item.graph_id}>{item.question}</SourceLink>
        <small>{item.resolution} · {item.resolved_by || 'Resolver unrecorded'} · resolved {formatTime(item.resolved_at)}</small>
      </li>)}</ul>
      {data.truncated.decisions && <p role="status">
        Decisions are truncated at {data.limits.decisions} records.
      </p>}</section>}
    {data.regression_obligations.length > 0 && <section><h4>Regression obligations</h4><ul>
      {data.regression_obligations.map((item, index) => <li key={`${item.id}-${index}`}>
        <SourceLink objectiveID={item.objective_id} graphID={item.origin_graph}>{item.criterion}</SourceLink>
        <small>{item.repository} · {item.method} · {item.status}</small>
        <small>Since {item.since ? formatTime(item.since) : 'unrecorded'} · run {item.origin_run || 'unrecorded'} · candidate {
          shortCommit(item.origin_candidate)} · evidence {item.origin_evidence || 'unrecorded'}</small>
        {item.files.map((file, fileIndex) => <small key={`${file}-${fileIndex}`}>{file}</small>)}</li>)}</ul>
      {data.truncated.regression_obligations && <p role="status">
        Obligations are truncated at {data.limits.regression_obligations} records.
      </p>}</section>}
  </section>;
}
