import { Badge } from '@mantine/core';
import { useQuery } from '@tanstack/react-query';
import { z } from 'zod';
import { livePageHref } from './livePageHref';

const knowledgeSchema = z.object({
  product_id: z.string(),
  generated_at: z.string(),
  knowledge_revision: z.number(),
  complete: z.boolean(),
  incomplete_reason: z.string().optional(),
  findings: z.array(z.object({ graph_id: z.string(), message_id: z.string(), objective_id: z.string(), repository: z.string(),
    unit: z.string(), title: z.string(), file: z.string().optional(), created_at: z.string(), addressed: z.boolean(),
    source_commit: z.string().optional() })),
  decisions: z.array(z.object({ graph_id: z.string(), message_id: z.string(), objective_id: z.string(), unit: z.string(),
    question: z.string(), resolution: z.string(), resolved_by: z.string(), resolved_at: z.string(), graph_status: z.string() })),
  regression_obligations: z.array(z.object({ id: z.string(), repository: z.string(), criterion: z.string(), method: z.string(),
    status: z.string(), objective_id: z.string(), objective_revision: z.number(), origin_graph: z.string(),
    origin_run: z.string(), origin_candidate: z.string(), origin_evidence: z.string(), files: z.array(z.string()).nullable(),
    since: z.string() })),
  limits: z.object({ findings: z.number(), decisions: z.number(), regression_obligations: z.number() }),
  truncated: z.object({ findings: z.boolean(), decisions: z.boolean(), regression_obligations: z.boolean() }),
});

async function loadEngineeringKnowledge(productID: string) {
  const response = await fetch(`/api/v1/products/${encodeURIComponent(productID)}/engineering-knowledge`);
  if (!response.ok) throw new Error(`Could not load engineering knowledge (${response.status})`);
  const body = knowledgeSchema.parse(await response.json());
  if (body.product_id !== productID) throw new Error('Engineering knowledge does not match the selected product');
  return body;
}

const objectiveHref = (objectiveID: string) => livePageHref('objectives', { objective: objectiveID, tab: 'plan' });
const when = (at: string) => new Date(at).toLocaleString();

function Section({ title, count, limit, truncated, empty, children }: {
  title: string; count: number; limit: number; truncated: boolean; empty: string; children: React.ReactNode;
}) {
  return <section className="workspace-intelligence-section" aria-label={title}>
    <h3>{title} ({count}{truncated ? `, newest ${limit} shown` : ''})</h3>
    {count ? <ul>{children}</ul> : <p className="workspace-mock-empty">{empty}</p>}
  </section>;
}

/** Findings, resolved decisions and regression obligations of the product (#279). Mock shows an unavailable note. */
export function WorkspaceEngineeringKnowledge({ productID, preview }: { productID?: string; preview: boolean }) {
  const query = useQuery({ queryKey: ['engineering-knowledge', productID], enabled: !preview && Boolean(productID), retry: false,
    queryFn: () => loadEngineeringKnowledge(productID!) });
  if (preview) return <p className="workspace-mock-empty">Engineering knowledge is unavailable in this preview fixture.</p>;
  if (!productID) return <p className="workspace-mock-empty">Add a product to see engineering knowledge.</p>;
  if (query.isError) return <p className="workspace-mock-empty" role="alert">{query.error.message}</p>;
  if (!query.data) return <p className="workspace-mock-empty">Loading engineering knowledge…</p>;
  const knowledge = query.data;
  return <div className="workspace-intelligence">
    <p className="workspace-intelligence-provenance">Knowledge revision {knowledge.knowledge_revision} · generated {when(knowledge.generated_at)}</p>
    {!knowledge.complete && <p className="workspace-mock-empty" role="alert">Incomplete: {knowledge.incomplete_reason
      ?? 'some sources could not be read'}. What is shown may be missing entries.</p>}
    <Section title="Review findings" count={knowledge.findings.length} limit={knowledge.limits.findings}
      truncated={knowledge.truncated.findings} empty="No findings recorded by finished work of this product.">
      {knowledge.findings.map((finding) => <li key={`${finding.graph_id}-${finding.message_id}-${finding.created_at}`}>
        <a href={objectiveHref(finding.objective_id)}>{finding.title || 'Untitled finding'}</a>
        <Badge variant="light" className={`workspace-intelligence-addressed${finding.addressed ? ' addressed' : ''}`}>
          {finding.addressed ? 'Addressed' : 'Not addressed'}</Badge>
        <small>{finding.file && <code>{finding.file}</code>} {finding.unit} · {finding.repository}
          {finding.source_commit && <> · base <code>{finding.source_commit.slice(0, 12)}</code></>} · {when(finding.created_at)}</small>
      </li>)}
    </Section>
    <Section title="Resolved decisions" count={knowledge.decisions.length} limit={knowledge.limits.decisions}
      truncated={knowledge.truncated.decisions} empty="No decisions of this product have been resolved.">
      {knowledge.decisions.map((decision) => <li key={`${decision.graph_id}-${decision.message_id}`}>
        <a href={objectiveHref(decision.objective_id)}>{decision.question}</a>
        <span className="workspace-intelligence-resolution">{decision.resolution}</span>
        <small>{decision.resolved_by} · {when(decision.resolved_at)} · {decision.unit} · graph {decision.graph_status}</small>
      </li>)}
    </Section>
    <Section title="Regression obligations" count={knowledge.regression_obligations.length}
      limit={knowledge.limits.regression_obligations} truncated={knowledge.truncated.regression_obligations}
      empty="No regression obligations recorded for this product.">
      {knowledge.regression_obligations.map((obligation) => <li key={obligation.id}>
        <a href={objectiveHref(obligation.objective_id)}>{obligation.criterion}</a>
        <Badge variant="light" className={`workspace-intelligence-obligation ${obligation.status}`}>{obligation.status}</Badge>
        <small>{obligation.method} · {obligation.repository} · candidate <code>{obligation.origin_candidate.slice(0, 12)}</code>
          {' '}· <a href={livePageHref('reviews', { run: obligation.origin_run })}>origin run</a> · since {when(obligation.since)}</small>
      </li>)}
    </Section>
  </div>;
}
