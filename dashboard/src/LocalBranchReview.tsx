import { useState } from 'react';
import { Badge, Button, Textarea } from '@mantine/core';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import type { AgentRun } from './agentsData';
import { CodeDiff } from './reviews-preview-diff';
import { RunGraphContext } from './RunGraphContext';

// The compact dark comment box shared by the local-branch and GitHub review composers.
export const composerClasses = {
  root: 'reviews-composer-field', wrapper: 'reviews-composer-wrapper', input: 'reviews-composer-input',
};

async function postRunAction(runID: string, action: string, failure: string, body?: unknown) {
  const response = await fetch(`/api/v1/agent-runs/${runID}/${action}`, body === undefined ? { method: 'POST' } : {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body),
  });
  if (!response.ok) throw new Error((await response.text()).trim() || `${failure} (${response.status})`);
}

/** The run candidate a diff shows: its commit, empty before the run committed, at the diff's attempt (#1107). */
export type RunCandidate = { head: string; attempt?: number };
export function runCandidate(diff?: { commit_sha?: string; diff_attempt?: number }): RunCandidate | undefined {
  return diff?.diff_attempt ? { head: diff.commit_sha ?? '', attempt: diff.diff_attempt } : undefined;
}
const describeCandidate = (candidate: RunCandidate) =>
  `${candidate.head ? `commit ${candidate.head.slice(0, 12)}` : 'no commit'} (attempt ${candidate.attempt})`;
/**
 * reviewed is the candidate whose diff the operator viewed on Code changes; current is the one the diff now shows.
 * acceptCurrent re-binds the review to current and is offered only while that diff is on screen.
 */
export type RunReview = { reviewed?: RunCandidate; current?: RunCandidate; acceptCurrent?: () => void };

/** An agent run's isolated branch diff with its commit, truncation notice, and pull-request publication state. */
export function LocalBranchDiff({ run, diff, truncated }: { run: AgentRun; diff: string; truncated: boolean }) {
  return <div className="reviews-diff-view">
    <RunGraphContext run={run} />
    <div className="reviews-diff-meta">
      <span>{run.branch} → {run.base_branch || 'base branch'}</span>
      {run.commit_sha && <span>Local commit {run.commit_sha.slice(0, 7)}</span>}
      {truncated && <Badge color="yellow">Diff truncated at 128 KiB</Badge>}
    </div>
    {run.pull_request_url ? (
      <a className="reviews-pull-request-link" href={run.pull_request_url} target="_blank" rel="noreferrer">
        Open pull request #{run.pull_request_number} ↗
      </a>
    ) : run.pull_request_error ? (
      <span className="reviews-action-error" role="status">{run.pull_request_error}</span>
    ) : run.pull_request_enabled && run.status === 'succeeded' ? (
      <span className="reviews-provider-readonly" role="status">Pushing branch and opening pull request…</span>
    ) : run.status === 'succeeded' && run.commit_sha ? (
      <span className="reviews-provider-readonly">Automatic pull-request creation needs a GitHub origin and control-plane token.</span>
    ) : null}
    <CodeDiff label="Local branch diff" value={diff || 'No file changes in this run.'} />
  </div>;
}

/** Comment on a run, request changes (queues a follow-up attempt), or cancel it while it is active. */
export function LocalBranchActions({ run, onCommented, review }: {
  run?: AgentRun; onCommented: () => void; review: RunReview;
}) {
  const queryClient = useQueryClient();
  const [comment, setComment] = useState('');
  const latestAttempt = (run?.attempt_log ?? []).at(-1);
  const hasAttemptBaseline = Boolean(latestAttempt?.source_baseline);
  const attemptFeedback = Boolean(run?.status === 'failed' && latestAttempt?.attempt === run.attempts &&
    latestAttempt.status === 'failed' && latestAttempt.finished_at && latestAttempt.execution_id &&
    hasAttemptBaseline && !latestAttempt.result_commit_sha);
  const canComment = Boolean(run && (attemptFeedback || run.commit_sha &&
    ['succeeded', 'failed', 'cancelled'].includes(run.status) && run.diff_available));
  const { reviewed, current } = review;
  // #1107: feedback is sent only for the candidate that was viewed; a later attempt replacing the diff blocks it.
  const bound = reviewed !== undefined && current !== undefined && reviewed.head === current.head
    && reviewed.attempt === current.attempt;
  const candidateMoved = !attemptFeedback && reviewed !== undefined && current !== undefined && !bound;
  const feedbackBound = attemptFeedback || bound;
  const reviewAction = useMutation({
    mutationFn: ({ action, body }: { action: 'comments' | 'request-changes'; body: string }) => {
      const attempt = run!.attempt_log?.at(-1);
      const payload = attemptFeedback ? { comment: body,
        feedback_type: action === 'comments' ? 'attempt-diagnostic' : 'attempt-remediation',
        attempt: attempt!.attempt, execution_id: attempt!.execution_id!, source_baseline: attempt!.source_baseline ?? '' }
        : { comment: body, commit_sha: reviewed!.head, diff_attempt: reviewed!.attempt };
      return postRunAction(run!.id, action, 'Review action failed', payload);
    },
    onSuccess: async () => {
      setComment('');
      onCommented();
      await queryClient.invalidateQueries({ queryKey: ['agent-runs'] });
    },
  });
  const cancelRun = useMutation({
    mutationFn: () => postRunAction(run!.id, 'cancel', 'Cancel failed'),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['agent-runs'] }),
  });
  return <>
    <div className="reviews-comment-composer">
      <Textarea
        aria-label="Review comment"
        placeholder={attemptFeedback ? 'Describe this failed attempt or the retry needed…' : 'Leave a comment or describe the changes needed…'}
        value={comment}
        onChange={(event) => setComment(event.currentTarget.value)}
        maxLength={1000}
        minRows={2}
        maxRows={3}
        disabled={!canComment || reviewAction.isPending}
        classNames={composerClasses}
      />
      {attemptFeedback && !run?.diff_available && <span className="reviews-action-hint">Feedback is bound to this failed attempt, worker execution, and source baseline.</span>}
      {run && canComment && !attemptFeedback && !run.can_request_changes && (
        <span className="reviews-action-hint">
          Request changes requires an online worker with the profile's coding CLI ready, code-write permission, and a remaining attempt.
        </span>
      )}
      {attemptFeedback && run && !run.can_request_attempt_remediation && (
        <span className="reviews-action-hint">
          Attempt remediation requires an online worker with the profile's coding CLI ready, code-write permission, and a remaining attempt.
        </span>
      )}
      {canComment && run?.diff_available && !reviewed && (
        <span className="reviews-action-hint">Open Code changes to review this run's diff before sending feedback.</span>
      )}
      {canComment && candidateMoved && <div className="reviews-stale-head">
        <span className="reviews-action-error" role="alert">
          The diff moved from {describeCandidate(reviewed!)} to {describeCandidate(current!)} after it was reviewed.
          Review the current changes on Code changes before submitting.
        </span>
        <Button className="reviews-compact-action" variant="surface" disabled={!review.acceptCurrent}
          onClick={review.acceptCurrent}>I reviewed the current candidate</Button>
      </div>}
      {reviewAction.isError && <span className="reviews-action-error" role="alert">{reviewAction.error.message}</span>}
      <div>
        <Button
          className="reviews-compact-action"
          variant="surface"
          disabled={!canComment || !comment.trim() || reviewAction.isPending || !feedbackBound}
          onClick={() => reviewAction.mutate({ action: 'comments', body: comment.trim() })}
        >Add comment</Button>
        <Button
          className="reviews-compact-action"
          variant="glow"
          disabled={!(attemptFeedback ? run?.can_request_attempt_remediation : run?.can_request_changes) ||
            !comment.trim() || reviewAction.isPending || !feedbackBound}
          onClick={() => reviewAction.mutate({ action: 'request-changes', body: comment.trim() })}
        >Request changes</Button>
      </div>
    </div>
    <div className="reviews-review-actions">
      <Button
        className="reviews-compact-action"
        variant="surface"
        disabled={!run || !['queued', 'running'].includes(run.status) || run.cancel_requested || cancelRun.isPending}
        onClick={() => cancelRun.mutate()}
      >{run?.cancel_requested ? 'Stopping…' : 'Cancel run'}</Button>
      <span />
      {cancelRun.isError && <span className="reviews-action-error" role="alert">{cancelRun.error.message}</span>}
    </div>
  </>;
}
