import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Button, SegmentedControl } from '@mantine/core';
import { z } from 'zod';

// GET /api/v1/projects/{id}/agent-routing (#821): eligibility first, then the evidence ranking. Unknown cost stays unknown.
const candidateSchema = z.object({
  agent_id: z.string(), name: z.string(), provider: z.string(), provider_version: z.string().optional(),
  model: z.string().optional(), eligible: z.boolean(), exclusions: z.array(z.string()).nullish().transform((v) => v ?? []),
  rank: z.number().optional().default(0), evidence: z.string(), runs: z.number(), first_attempt_success_rate: z.number().optional(),
  cost_state: z.enum(['known', 'partial', 'unknown']), mean_known_cost_usd: z.number().optional(),
  median_active_seconds: z.number().optional(), reason: z.string().optional().default(''),
});
export const routingSchema = z.object({
  project_id: z.string(), repository: z.string().optional(), role: z.string(),
  budget: z.object({ product_id: z.string(), monthly_budget_usd: z.number().optional(), spent_known_usd: z.number(),
    unknown_cost_runs: z.number(), remaining_usd: z.number().optional(), runs_this_month: z.number(),
    max_runs_per_month: z.number().optional() }).optional(),
  candidates: z.array(candidateSchema).nullish().transform((v) => v ?? []),
});
export type Routing = z.infer<typeof routingSchema>;
type Role = 'producer' | 'reviewer';

async function loadRouting(projectID: string, role: Role, productID?: string): Promise<Routing> {
  const query = new URLSearchParams({ role, ...(productID ? { product_id: productID } : {}) });
  const response = await fetch(`/api/v1/projects/${encodeURIComponent(projectID)}/agent-routing?${query}`);
  if (!response.ok) throw new Error(`${response.status}: ${(await response.text()).trim() || 'routing request failed'}`);
  const parsed = routingSchema.safeParse(await response.json());
  if (!parsed.success) throw new Error('the control plane answered with an unexpected shape');
  return parsed.data;
}

const money = (value: number) => `$${value.toFixed(2)}`;
// Codex reports its version as "codex-cli 0.173.0"; the provider name is not repeated.
export const providerLabel = (provider: string, version?: string) =>
  !version ? provider : version.startsWith(provider) ? version : `${provider} ${version}`;
const shownCandidates = 5;

function costLabel(candidate: Routing['candidates'][number]) {
  if (candidate.cost_state === 'unknown') return 'cost unknown';
  const mean = candidate.mean_known_cost_usd === undefined ? 'unknown' : `${money(candidate.mean_known_cost_usd)} per run`;
  return candidate.cost_state === 'partial' ? `${mean} (partial: some runs reported no cost)` : mean;
}

function Budget({ budget }: { budget: NonNullable<Routing['budget']> }) {
  return <p className="work-unit-reason" aria-label="Routing budget">
    Budget: {budget.monthly_budget_usd === undefined ? 'no monthly budget' : `${money(budget.monthly_budget_usd)} monthly`}
    {' · '}{money(budget.spent_known_usd)} known spend this month
    {budget.unknown_cost_runs > 0 && ` plus ${budget.unknown_cost_runs} run${budget.unknown_cost_runs === 1 ? '' : 's'} with unknown cost`}
    {budget.remaining_usd !== undefined && ` · ${money(budget.remaining_usd)} remaining${budget.unknown_cost_runs > 0 ? ' at most' : ''}`}
    {' · '}{budget.runs_this_month} run{budget.runs_this_month === 1 ? '' : 's'}
    {budget.max_runs_per_month !== undefined && ` of ${budget.max_runs_per_month} allowed`} this month
  </p>;
}

export function RoutingTable({ routing }: { routing: Routing }) {
  const [all, setAll] = useState(false);
  const ranked = [...routing.candidates].sort((a, b) =>
    Number(b.eligible) - Number(a.eligible) || (a.rank || Infinity) - (b.rank || Infinity));
  return <>
    {routing.budget && <Budget budget={routing.budget} />}
    {ranked.length === 0 ? <p className="work-empty">No agent profile can take this role in this repository.</p>
      : <ol className="routing-candidates" aria-label={`Routing for the ${routing.role} role`}>{ranked
        .slice(0, all ? undefined : shownCandidates).map((candidate) =>
        <li key={candidate.agent_id}>
          <b>{candidate.eligible && candidate.rank > 0 ? `#${candidate.rank} ` : ''}{candidate.name}</b>
          {' · '}{providerLabel(candidate.provider, candidate.provider_version)}
          {' · model '}{candidate.model || 'unknown'}
          {candidate.eligible ? <>
            {' · '}{candidate.evidence === 'insufficient' ? `insufficient evidence (${candidate.runs} run${candidate.runs === 1 ? '' : 's'})`
              : `${candidate.evidence} evidence over ${candidate.runs} runs`}
            {candidate.first_attempt_success_rate !== undefined && ` · ${Math.round(candidate.first_attempt_success_rate * 100)}% first-attempt success`}
            {' · '}{costLabel(candidate)}
            {candidate.median_active_seconds !== undefined && ` · median ${Math.round(candidate.median_active_seconds)} s active`}
            {candidate.reason && <span className="work-unit-reason"> · {candidate.reason}</span>}
          </> : <span className="work-unit-failure"> · not eligible: {candidate.exclusions.join('; ') || 'no reason recorded'}</span>}
        </li>)}</ol>}
    {ranked.length > shownCandidates && <Button size="compact-xs" variant="subtle" onClick={() => setAll((value) => !value)}>
      {all ? 'Show fewer' : `Show all ${ranked.length} profiles`}</Button>}
  </>;
}

/** Explains which profiles Zenchron would route a role to in a repository, and why the others are excluded. */
export function AgentRouting({ projectID, productID, sample }: {
  projectID: string; productID?: string; sample?: Record<Role, Routing>;
}) {
  const [role, setRole] = useState<Role>('producer');
  const [open, setOpen] = useState(false);
  const query = useQuery({ queryKey: ['agent-routing', projectID, role, productID],
    queryFn: () => loadRouting(projectID, role, productID), enabled: open && !sample && Boolean(projectID), retry: false });
  return <section className="agent-routing" aria-label="Routing recommendation">
    <div className="work-graph-head"><b>Routing recommendation</b>
      <Button size="compact-xs" variant="subtle" aria-expanded={open} onClick={() => setOpen((value) => !value)}>
        {open ? 'Hide' : 'Show routing recommendation'}</Button>
      {open && <SegmentedControl size="xs" value={role} onChange={(value) => setRole(value === 'reviewer' ? 'reviewer' : 'producer')}
        data={[{ value: 'producer', label: 'Producer' }, { value: 'reviewer', label: 'Reviewer' }]} aria-label="Routing role" />}
    </div>
    {open && <><p className="work-unit-reason">Capability, independence, readiness and budget decide eligibility first; only eligible
      profiles are ranked by recorded outcomes. This is a recommendation; the approved plan's assignment governs.</p>
    {sample ? <RoutingTable routing={sample[role]} />
      : query.isLoading ? <p role="status">Loading routing recommendation…</p>
        : query.isError ? <p role="alert">Could not load routing: {query.error.message}</p>
          : query.data && <RoutingTable routing={query.data} />}</>}
  </section>;
}
