import { useQuery } from '@tanstack/react-query';
import { z } from 'zod';
import { providerLabel } from './AgentRouting';

// GET /api/v1/agent-evaluations (#820, #840, #864): outcomes per provider version, model, role and repository.
// Sums whose coverage is zero are unknown, not zero; every rate shows its denominator.
const cohortSchema = z.object({
  provider: z.string(), provider_version: z.string(), model: z.string(), role: z.string(), repository: z.string(),
  runs: z.number(), evidence: z.string(), succeeded: z.number(), failed: z.number(), cancelled: z.number(),
  first_attempt_succeeded: z.number(), terminations: z.record(z.string(), z.number()).nullish().transform((v) => v ?? {}),
  verification_passed: z.number(), verification_failed: z.number(), median_active_seconds: z.number(),
  input_tokens: z.number(), output_tokens: z.number(), runs_with_usage: z.number(), cost_usd: z.number(),
  runs_with_partial_usage: z.number().optional(),
  runs_with_cost: z.number(), reviewed_units: z.number().default(0), independently_accepted: z.number().default(0),
  accepted_first_review: z.number().default(0), review_findings: z.number().default(0), later_findings: z.number().default(0),
  remediation_passes: z.number().default(0), review_verdicts: z.number().default(0), review_accepts: z.number().default(0),
  escaped_findings: z.number().default(0), delivered_candidates: z.number().default(0),
  attested_candidates: z.number().default(0), escaped_defects: z.number().default(0),
  escaped_defects_state: z.enum(['unknown', 'verified_zero', 'recorded']).default('unknown'),
});
export const evaluationSchema = z.object({
  cohorts: z.array(cohortSchema).nullish().transform((v) => v ?? []),
  unknown: z.array(z.string()).nullish().transform((v) => v ?? []),
});
export type Evaluation = z.infer<typeof evaluationSchema>;
type Cohort = Evaluation['cohorts'][number];

async function loadEvaluation(): Promise<Evaluation> {
  const response = await fetch('/api/v1/agent-evaluations');
  if (!response.ok) throw new Error(`${response.status}: ${(await response.text()).trim() || 'evaluation request failed'}`);
  const parsed = evaluationSchema.safeParse(await response.json());
  if (!parsed.success) throw new Error('the control plane answered with an unexpected shape');
  return parsed.data;
}

const ratio = (count: number, of: number) => of === 0 ? 'none recorded' : `${count} of ${of}`;
const unknownLabels: Record<string, string> = { escaped_defects_after_merge: 'escaped defects after merge',
  cost_usd: 'cost', supervision_minutes: 'supervision time' };

function escaped(cohort: Cohort) {
  if (cohort.delivered_candidates === 0) return 'no delivered candidates';
  if (cohort.escaped_defects_state === 'unknown') return `unknown (${cohort.attested_candidates} of ${cohort.delivered_candidates} delivered candidates attested)`;
  if (cohort.escaped_defects_state === 'verified_zero') return `verified zero over ${cohort.delivered_candidates} delivered candidates`;
  return `${cohort.escaped_defects} recorded over ${cohort.delivered_candidates} delivered candidates`;
}

function CohortCard({ cohort }: { cohort: Cohort }) {
  // #1000: a run cut off before reporting everything makes the sums a lower bound.
  const atLeast = (cohort.runs_with_partial_usage ?? 0) > 0 ? 'at least ' : '';
  const usage = cohort.runs_with_usage === 0 ? 'unknown'
    : `${atLeast}${cohort.input_tokens} input / ${cohort.output_tokens} output over ${ratio(cohort.runs_with_usage, cohort.runs)} runs`;
  const cost = cohort.runs_with_cost === 0 ? 'unknown (no run reported a cost)'
    : `${atLeast}$${cohort.cost_usd.toFixed(2)} over ${ratio(cohort.runs_with_cost, cohort.runs)} runs${cohort.runs_with_cost < cohort.runs ? ' (partial)' : ''}`;
  const terminations = Object.entries(cohort.terminations).map(([reason, count]) => `${reason} ${count}`).join(', ');
  return <li className="agent-cohort">
    <b>{cohort.role} · {cohort.repository || 'unknown repository'}</b>
    <span>{cohort.provider_version ? providerLabel(cohort.provider, cohort.provider_version) : `${cohort.provider} version unknown`}
      {' · model '}{cohort.model || 'unknown'}</span>
    <span className={cohort.evidence === 'insufficient' ? 'agent-cohort-insufficient' : undefined}>
      Evidence: {cohort.evidence} ({cohort.runs} run{cohort.runs === 1 ? '' : 's'})</span>
    <dl>
      <dt>Outcome</dt><dd>{cohort.succeeded} succeeded · {cohort.failed} failed · {cohort.cancelled} cancelled
        {terminations && ` · ${terminations}`}</dd>
      <dt>First-attempt success</dt><dd>{ratio(cohort.first_attempt_succeeded, cohort.runs)}</dd>
      <dt>Verification</dt><dd>{cohort.verification_passed} passed · {cohort.verification_failed} failed</dd>
      {/* The median is over timed runs only and is 0 when none was timed; the response has no timed-run count. */}
      <dt>Median active time</dt><dd>{cohort.median_active_seconds > 0 ? `${Math.round(cohort.median_active_seconds)} s` : 'unknown'}</dd>
      <dt>Independent review</dt><dd>{cohort.reviewed_units === 0 ? 'no reviewed units recorded'
        : <>{cohort.independently_accepted} of {cohort.reviewed_units} units accepted · {cohort.accepted_first_review} on first
          review · {cohort.review_findings} findings · {cohort.remediation_passes} remediation passes ·{' '}
          {cohort.later_findings} found later</>}</dd>
      {cohort.review_verdicts > 0 && <><dt>As reviewer</dt><dd>{ratio(cohort.review_accepts, cohort.review_verdicts)} verdicts accept ·{' '}
        {cohort.escaped_findings} findings escaped its review</dd></>}
      <dt>Escaped defects</dt><dd>{escaped(cohort)}</dd>
      <dt>Tokens</dt><dd>{usage}</dd>
      <dt>Cost</dt><dd>{cost}</dd>
    </dl>
  </li>;
}

export function EvaluationCohorts({ evaluation, provider }: { evaluation: Evaluation; provider: string }) {
  const cohorts = evaluation.cohorts.filter((cohort) => cohort.provider === provider);
  return <>
    {cohorts.length === 0 ? <p className="agents-run-empty">No settled runs of {provider} are recorded in repositories you can read.</p>
      : <ul className="agent-cohorts" aria-label="Evaluation cohorts">{cohorts.map((cohort) =>
        <CohortCard key={`${cohort.provider_version}|${cohort.model}|${cohort.role}|${cohort.repository}`} cohort={cohort} />)}</ul>}
    {evaluation.unknown.length > 0 && <p className="agent-cohort-note">Not measured:{' '}
      {evaluation.unknown.map((item) => unknownLabels[item] ?? item).join(', ')}.</p>}
  </>;
}

/** Recorded outcomes of runs by this profile's provider, split by version, model, role and repository. */
export function AgentEvaluation({ provider, sample }: { provider: string; sample?: Evaluation }) {
  const query = useQuery({ queryKey: ['agent-evaluations'], queryFn: loadEvaluation, enabled: !sample, retry: false });
  const evaluation = sample ?? query.data;
  return <section className="agents-preview-variable-panel" aria-label="Agent evaluation">
    <h4>Evaluation by cohort</h4>
    <p>Cohorts never mix provider versions or models. Evidence below "moderate" is not enough to rank on.</p>
    {evaluation ? <EvaluationCohorts evaluation={evaluation} provider={provider} />
      : query.isError ? <p role="alert">Could not load evaluation: {query.error.message}</p>
        : <p role="status">Loading evaluation…</p>}
  </section>;
}
