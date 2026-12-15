import type { ReactNode } from 'react';
import { Button } from '@mantine/core';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { z } from 'zod';
import './run-evidence.css';

/** A worker's risk classification and mutation guard outcome for the commit it names (#1024). */
export const riskVerificationSchema = z.object({
  commit: z.string(), guard: z.string(), reason: z.string(),
  domains: z.array(z.object({ name: z.string(), path: z.string().optional() })).nullable().optional(),
  mutants: z.array(z.object({ file: z.string(), line: z.number(), killed: z.boolean(), timed_out: z.boolean().optional() }))
    .optional(),
});

/** Fields a run carries as execution evidence; merged into the run schema used across the dashboard. */
export const runEvidenceFields = {
  repository: z.string().optional(), issue_number: z.number().optional(), issue_title: z.string().optional(),
  issue_url: z.string().optional(), base_commit: z.string().optional(), provider: z.string().optional(),
  provider_version: z.string().optional(), termination_reason: z.string().optional(),
  verification: z.string().optional(), publication: z.string().optional(),
  risk_verification: riskVerificationSchema.optional(),
  publication_authorizations: z.array(z.object({ commit_sha: z.string(), graph_id: z.string().optional(),
    graph_revision: z.number().optional(), plan_revision: z.number().optional(), plan_hash: z.string().optional(),
    by: z.string(), at: z.string(), attempt: z.number() })).optional(),
  usage: z.object({ input_tokens: z.number(), output_tokens: z.number(), cost_usd: z.number().optional() }).optional(),
  attempt_log: z.array(z.object({
    attempt: z.number(), worker_id: z.string(), started_at: z.string(), finished_at: z.string().optional(),
    status: z.string().optional(), termination_reason: z.string().optional(), commit_sha: z.string().optional(),
    verification_environment: z.object({ kind: z.string(), platform: z.string(), image: z.string().optional(),
      cpus: z.number().optional(), memory_mib: z.number().optional(), host_groups: z.array(z.string()).optional(),
      vm_groups: z.array(z.string()).optional() }).optional(),
  })).optional(),
  // Reported by GitHub webhooks for the run's published commit and pull request.
  checks: z.array(z.object({
    name: z.string(), status: z.string(), conclusion: z.string().optional(), commit_sha: z.string(),
  })).optional(),
  github_reviews: z.array(z.object({
    id: z.number(), state: z.string(), author: z.string(), commit_sha: z.string(),
    imported: z.boolean().optional(), queued: z.boolean().optional(),
  })).optional(),
};
const evidenceRunSchema = z.object({
  id: z.string(), status: z.string(), worker_name: z.string(), branch: z.string(), commit_sha: z.string().optional(),
  graph_id: z.string().optional(),
  pull_request_number: z.number().optional(), pull_request_url: z.string().optional(), ...runEvidenceFields,
});
type EvidenceRun = z.infer<typeof evidenceRunSchema>;

const eventsSchema = z.array(z.object({
  sequence: z.number(), attempt: z.number(), at: z.string(), kind: z.string(), message: z.string(),
}));
const syncReviewsResultSchema = z.object({ imported: z.number().int().nonnegative() });
const pullRequestSchema = z.object({
  state: z.string(), merged: z.boolean(),
  review_stage: z.enum(['feedback_not_addressed', 'remediation_in_progress', 'awaiting_human_rereview', 'fresh_approval_received']).optional(),
  merge_blocked_by_review: z.boolean().optional(),
  checks: z.array(z.object({ name: z.string(), status: z.string(), conclusion: z.string().nullable().optional() })).nullable(),
  reviews: z.array(z.object({
    id: z.number(), state: z.string(), user: z.object({ login: z.string() }),
  })).nullable().optional(),
});

const passingConclusions = ['success', 'neutral', 'skipped'];
const reviewStates: Record<string, string> = {
  approved: 'Approved', changes_requested: 'Changes requested', commented: 'Commented', dismissed: 'Dismissed',
};
const reviewStageLabels: Record<string, string> = {
  feedback_not_addressed: 'Feedback not addressed', remediation_in_progress: 'Remediation in progress',
  awaiting_human_rereview: 'Remediation complete · awaiting human re-review',
  fresh_approval_received: 'Fresh approval received',
};

type Check = { name: string; status: string; conclusion?: string | null };
type Review = { id: number; state: string; author: string };

/** What still stands between the run's pull request and a merge decision, from its checks and reviews. */
function outstanding(checks: Check[], reviews: Review[]) {
  const failing = checks.filter((check) => check.status === 'completed' && !passingConclusions.includes(check.conclusion ?? '')).length;
  const pending = checks.filter((check) => check.status !== 'completed').length;
  // A comment-only review does not change the reviewer's outstanding decision.
  const latest = new Map<string, string>();
  for (const review of reviews) {
    const state = review.state.toLowerCase();
    if (state === 'approved' || state === 'changes_requested' || state === 'dismissed') latest.set(review.author, state);
  }
  const requesters = [...latest].filter(([, state]) => state === 'changes_requested').map(([author]) => author);
  const parts = [
    failing ? `${failing} failing check${failing === 1 ? '' : 's'}` : '',
    pending ? `${pending} check${pending === 1 ? '' : 's'} running` : '',
    requesters.length ? `changes requested by ${requesters.join(', ')}` : '',
  ].filter(Boolean);
  return parts.length ? parts.join(' · ') : checks.length || reviews.length ? 'Nothing outstanding' : 'No checks or reviews reported';
}

async function loadJSON<T>(path: string, schema: z.ZodType<T>, label: string) {
  const response = await fetch(path);
  if (!response.ok) throw new Error(`${label} unavailable (${response.status})`);
  return schema.parse(await response.json());
}

const labels: Record<string, string> = {
  passed: 'Passed', failed: 'Failed', not_configured: 'Not configured on the worker', published: 'Pull request published',
  push_failed: 'Branch push failed', pull_request_failed: 'Branch pushed; pull request not created',
  awaiting_authorization: 'Awaiting human publication authorization',
  no_changes: 'No changes to publish', completed: 'Completed', provider_exit: 'Provider reported a failure',
  provider_unavailable: 'Provider unavailable; attempt not charged',
  wall_clock_timeout: 'Wall-clock limit reached', inactivity_timeout: 'Inactivity limit reached',
  tool_timeout: 'Tool-activity limit reached', cancelled: 'Cancelled', lease_lost: 'Worker lease lost',
  lease_expired: 'Worker lease expired', verification_failed: 'Verification failed', worker_error: 'Worker error',
  succeeded: 'Succeeded',
};
const label = (value: string | undefined, fallback: string) => (value ? labels[value] ?? value : fallback);
const shortCommit = (value: string | undefined) => (value ? value.slice(0, 12) : 'None');

const guardLabels: Record<string, string> = {
  killed: 'killed', survived: 'survived', unsupported: 'unsupported', not_selected: 'not selected',
};

// riskVerificationLabel states the risk domains, the guard outcome and its reason, naming an earlier commit's record.
export function riskVerificationLabel(risk: z.infer<typeof riskVerificationSchema>, candidate?: string) {
  const domains = risk.domains?.length ? risk.domains.map((domain) => domain.name.replace('_', ' ')).join(', ') : 'none';
  const mutants = risk.mutants ?? [];
  const killed = mutants.filter((mutant) => mutant.killed).length;
  const counted = mutants.length ? ` ${killed} of ${mutants.length}` : '';
  const stale = candidate && risk.commit !== candidate ? ` · recorded for earlier commit ${risk.commit.slice(0, 12)}` : '';
  return `Risk: ${domains} · mutation guard ${guardLabels[risk.guard] ?? risk.guard}${counted} · ${risk.reason}${stale}`;
}

// verificationEnvironmentLabel says where an attempt's verification ran, as its worker reported it (#873).
export function verificationEnvironmentLabel(environment: { kind: string; platform: string; image?: string; cpus?: number;
  memory_mib?: number; host_groups?: string[]; vm_groups?: string[] }) {
  if (environment.kind === 'isolated_vm') {
    return `Verification ran in an isolated VM · ${environment.image ?? 'unknown image'} · ${environment.cpus ?? '?'} CPUs, `
      + `${environment.memory_mib ?? '?'} MiB · ${environment.platform}`;
  }
  if (environment.kind === 'mixed') {
    const placement = environment.host_groups?.length && environment.vm_groups?.length
      ? ` · host: ${environment.host_groups.join(', ')} · VM: ${environment.vm_groups.join(', ')}` : '';
    return `Verification ran on the host, confined, and in an isolated VM · ${environment.image ?? 'unknown image'} · `
      + `${environment.platform}${placement}`;
  }
  if (environment.kind === 'host_confined') return `Verification ran on the host, confined · ${environment.platform}`;
  if (environment.kind === 'host_unconfined') return `Verification ran on the host without confinement · ${environment.platform}`;
  return `Verification environment ${environment.kind} · ${environment.platform}`;
}

/** Execution evidence for one agent run: identities, verification, publication, CI checks, attempts, and events. */
export function RunEvidence({ run }: { run: EvidenceRun }) {
  const active = run.status === 'queued' || run.status === 'running';
  const events = useQuery({
    queryKey: ['agent-run-events', run.id, run.status], refetchInterval: active ? 2_000 : false,
    queryFn: () => loadJSON(`/api/v1/agent-runs/${run.id}/events`, eventsSchema, 'Run events'),
  });
  const pullRequest = useQuery({
    queryKey: ['agent-run-pull-request', run.id, run.commit_sha], enabled: Boolean(run.pull_request_number), retry: false,
    queryFn: () => loadJSON(`/api/v1/agent-runs/${run.id}/pull-request`, pullRequestSchema, 'Pull request status'),
  });
  const usage = run.usage
    ? `${run.usage.input_tokens.toLocaleString()} input · ${run.usage.output_tokens.toLocaleString()} output tokens`
      + (run.usage.cost_usd === undefined ? '' : ` · $${run.usage.cost_usd.toFixed(2)} reported`)
    : 'Not reported';
  const facts: [string, ReactNode][] = [
    ['Issue', run.issue_number
      ? <a href={run.issue_url} target="_blank" rel="noreferrer">#{run.issue_number} {run.issue_title}</a> : 'Prompt-only run'],
    ['Provider', run.provider_version || run.provider || 'Not reported'],
    ['Worker', run.worker_name],
    ['Branch', run.branch],
    ['Base commit', shortCommit(run.base_commit)],
    ['Result commit', shortCommit(run.commit_sha)],
    ['Execution', label(run.termination_reason, active ? 'In progress' : 'Not reported')],
    ['Verification', label(run.verification, 'Not run')],
    ...(run.risk_verification ? [['Risk verification', riskVerificationLabel(run.risk_verification, run.commit_sha)] as [string, ReactNode]] : []),
    ['Publication', label(run.publication, 'Not published')],
    ['Pull request', run.pull_request_url
      ? <a href={run.pull_request_url} target="_blank" rel="noreferrer">#{run.pull_request_number} on GitHub ↗</a> : 'None'],
    ['Usage', usage],
  ];
  // GitHub's live answer when it has loaded; otherwise what webhooks stored for the published commit.
  const checks: Check[] = pullRequest.data?.checks
    ?? (run.checks ?? []).filter((check) => check.commit_sha === run.commit_sha);
  const reviews: Review[] = pullRequest.data?.reviews?.map((review) => ({ id: review.id, state: review.state, author: review.user.login }))
    ?? run.github_reviews ?? [];
  const received = new Map((run.github_reviews ?? []).map((review) => [review.id, review]));
  if (pullRequest.data) facts.push(['Pull request status', pullRequest.data.merged ? 'Merged'
    : pullRequest.data.state === 'open' ? 'Open' : 'Closed without merge']);
  if (pullRequest.data?.review_stage) facts.push(['Human review', reviewStageLabels[pullRequest.data.review_stage]]);
  if (pullRequest.data?.merge_blocked_by_review) facts.push(['Merge status', 'Blocked by an outstanding change request']);
  if (run.pull_request_number !== undefined) facts.push(['Review and CI', outstanding(checks, reviews)]);
  const publicationAuthorization = run.publication_authorizations?.find((item) => item.commit_sha === run.commit_sha &&
    !run.graph_id && !item.graph_id);
  if (publicationAuthorization) facts.push(['Publication authorized',
    `${publicationAuthorization.by} · ${new Date(publicationAuthorization.at).toLocaleString()} · ${shortCommit(publicationAuthorization.commit_sha)}`]);
  const queryClient = useQueryClient();
  const followUp = useMutation({
    mutationFn: async (action: 'sync-reviews' | 'publish') => {
      const response = await fetch(`/api/v1/agent-runs/${run.id}/${action}`, action === 'publish'
        ? { method: 'POST', headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ candidate_sha: run.commit_sha }) } : { method: 'POST' });
      if (!response.ok) throw new Error((await response.text()).trim() || `Request failed (${response.status})`);
      if (action === 'publish') return response.status === 202
        ? 'Authorization recorded; the worker will prepare the exact candidate.' : 'Pull request created.';
      const result = syncReviewsResultSchema.parse(await response.json());
      return result.imported ? `Imported ${result.imported} change request${result.imported === 1 ? '' : 's'} from GitHub.`
        : 'No new change requests on GitHub.';
    },
    onSuccess: () => Promise.all([
      queryClient.invalidateQueries({ queryKey: ['agent-runs'] }),
      queryClient.invalidateQueries({ queryKey: ['work-graphs'] }),
      queryClient.invalidateQueries({ queryKey: ['action-required'] }),
      queryClient.invalidateQueries({ queryKey: ['work-graph-report'] }),
    ]),
  });
  const attempts = run.attempt_log ?? [];
  return <div className="run-evidence">
    <dl className="run-evidence-facts" aria-label="Run evidence summary">
      {facts.map(([name, value]) => <div key={name}><dt>{name}</dt><dd>{value}</dd></div>)}
    </dl>
    {!active && (run.pull_request_number !== undefined || run.publication === 'pull_request_failed'
      || run.publication === 'awaiting_authorization') && (
      <div className="run-evidence-actions">
        {(run.publication === 'pull_request_failed' || run.publication === 'awaiting_authorization') && <Button size="compact-xs" variant="default"
          disabled={!run.commit_sha} loading={followUp.isPending} onClick={() => followUp.mutate('publish')}>
          {run.publication === 'awaiting_authorization' ? `Authorize PR creation for ${shortCommit(run.commit_sha)}`
            : 'Retry authorized pull request'}</Button>}
        {run.pull_request_number !== undefined && <Button size="compact-xs" variant="default"
          loading={followUp.isPending} onClick={() => followUp.mutate('sync-reviews')}>Import change requests from GitHub</Button>}
        {followUp.isError && <span role="alert">{followUp.error.message}</span>}
        {followUp.isSuccess && <span role="status">{followUp.data}</span>}
      </div>
    )}
    {run.pull_request_number !== undefined && <section aria-label="Pull request checks">
      <h4>Pull request checks</h4>
      {pullRequest.isLoading ? <p role="status">Loading checks…</p>
        : pullRequest.isError ? <p role="alert">{pullRequest.error.message}</p>
          : checks.length === 0 ? <p>No check runs reported for this commit yet.</p>
            : <ul>{checks.map((check, index) => <li key={`${check.name}-${index}`}>
              <b>{check.name}</b><span>{check.conclusion || check.status}</span></li>)}</ul>}
    </section>}
    {run.pull_request_number !== undefined && !pullRequest.isLoading && <section aria-label="Pull request reviews">
      <h4>Pull request reviews</h4>
      {reviews.length === 0 ? <p>No reviews submitted on this pull request yet.</p>
        : <ul>{reviews.map((review) => <li key={review.id}>
          <b>{review.author}</b>
          <span>{reviewStates[review.state.toLowerCase()] ?? review.state}
            {received.get(review.id)?.queued ? ' · follow-up attempt queued'
              : received.get(review.id)?.imported ? ' · feedback imported' : ''}</span>
        </li>)}</ul>}
    </section>}
    {attempts.length > 0 && <section aria-label="Run attempts">
      <h4>Attempts</h4>
      <ul>{attempts.map((attempt) => <li key={attempt.attempt}>
        <b>Attempt {attempt.attempt}</b>
        <span>{label(attempt.status, 'Running')}{attempt.commit_sha ? ` · commit ${shortCommit(attempt.commit_sha)}` : ''}
          {' · '}{new Date(attempt.started_at).toLocaleString()}</span>
        {attempt.verification_environment && <span className="run-verification-environment">
          {verificationEnvironmentLabel(attempt.verification_environment)}</span>}
      </li>)}</ul>
    </section>}
    <section aria-label="Run events">
      <h4>Events</h4>
      {events.isLoading ? <p role="status">Loading events…</p>
        : events.isError ? <p role="alert">{events.error.message}</p>
          : events.data?.length === 0 ? <p>No events recorded for this run.</p>
            : <ol className="run-evidence-events">{events.data?.map((event) => <li key={event.sequence}>
              <span className={`run-evidence-kind ${event.kind}`}>{event.kind}</span>
              <code>{event.message}</code>
              <time dateTime={event.at}>{new Date(event.at).toLocaleTimeString()}</time>
            </li>)}</ol>}
    </section>
  </div>;
}
