import { Button, Switch } from '@mantine/core';
import { useState } from 'react';
import {
  IconAlertTriangle, IconCheck, IconDownload, IconRefresh, IconFileText, IconGitBranch, IconGitMerge, IconLock, IconMinus, IconPlus, IconShieldCheck,
} from '@tabler/icons-react';
import { PanelCard } from './PanelCard';
import { PanelHeading } from './PanelHeading';
import { GitHubMarkdown } from './reviews-markdown';
import type { GitHubIssue, GitHubPullRequest, PullRequestView, QueueStatus, ReviewsSource } from './reviewsView';

const statTiles = [
  ['Files Changed', 'files', IconFileText], ['Lines Added', 'added', IconPlus], ['Commits', 'commits', IconGitBranch],
  ['Lines Removed', 'removed', IconMinus], ['Risk Score', 'risk', IconAlertTriangle],
  ['Evidence Completeness', 'evidence', IconShieldCheck],
] as const;

/** The right-hand pane: description, change statistics, required checks, review actions, and merge governance. */
export function ReviewSummary({ source, context, copy, view, status, pullRequest, issue, inspectedHeadSHA,
  acceptCurrentHead, diffLoading, diffError, onOpenConversations, onMessage }: {
  source: ReviewsSource;
  context: string;
  copy: string;
  view: PullRequestView;
  status?: QueueStatus;
  pullRequest?: GitHubPullRequest;
  issue?: GitHubIssue;
  /** The head whose diff was viewed on Code changes (#1060), or re-bound with acceptCurrentHead. */
  inspectedHeadSHA?: string;
  acceptCurrentHead?: () => void;
  diffLoading: boolean;
  diffError: Error | null;
  onOpenConversations: () => void;
  onMessage: (message: string) => void;
}) {
  const [mergePending, setMergePending] = useState(false);
  const merge = async () => {
    if (!pullRequest || !source.merge || !inspectedHeadSHA || inspectedHeadSHA !== pullRequest.head.sha || mergePending) return;
    setMergePending(true);
    try {
      onMessage(await source.merge(pullRequest, inspectedHeadSHA));
    } catch (error) {
      onMessage(error instanceof Error ? error.message : 'GitHub could not merge this pull request.');
    } finally {
      setMergePending(false);
    }
  };
  return <PanelCard className="reviews-summary" withBorder>
    <PanelHeading className="reviews-panel-heading" title="Review Summary" description={context} actions={<IconShieldCheck size={17} />} />
    <GitHubMarkdown className="reviews-summary-copy reviews-markdown" value={copy} />
    <div className="reviews-summary-stats">
      {statTiles.map(([label, key, Icon]) => <div className={`reviews-preview-summary-metric ${key}`} key={label}>
        <span><Icon size={12} aria-hidden="true" />{label}</span>
        <b className={view.stats[key] === undefined ? 'reviews-unavailable-value' : undefined}>{view.stats[key] ?? 'Unavailable'}</b>
        {key === 'evidence' && view.evidencePercent !== undefined && <div className="reviews-preview-evidence-progress" role="progressbar"
          aria-label="Evidence completeness" aria-valuemin={0} aria-valuemax={100} aria-valuenow={view.evidencePercent}>
          <i style={{ width: `${view.evidencePercent}%` }} />
        </div>}
      </div>)}
    </div>
    <div className="reviews-checks-heading"><b>Required checks</b><span>{view.checks?.summary ?? 'Unavailable'}</span></div>
    {view.checks ? <div className="reviews-check-empty reviews-preview-checks">
      {view.checks.items.map(([label, duration]) => <span key={label}>✓ {label}<b>{duration}</b></span>)}
    </div> : <div className="reviews-check-empty"><IconLock size={16} /> Checks and policy results need provider data.</div>}
    <div className="reviews-summary-actions">
      <div className="reviews-summary-review-actions">
        <Button className="reviews-summary-action" variant="confirm" leftSection={<IconCheck size={14} aria-hidden="true" />}
          disabled={!source.approve || !pullRequest}
          title={source.approve ? undefined : 'The control plane cannot approve pull requests; approve on GitHub'}
          onClick={() => pullRequest && source.approve && onMessage(source.approve(pullRequest))}>{status?.value === 'approved' ? 'Approved' : 'Approve'}</Button>
        {pullRequest && <Button className="reviews-summary-action" variant="glow"
          leftSection={<IconRefresh size={14} aria-hidden="true" />} onClick={() => {
          source.requestChanges?.(pullRequest);
          onOpenConversations();
        }}>{status?.value === 'changes-requested' ? 'Changes requested' : 'Request changes'}</Button>}
        {issue && <Button className="reviews-summary-action" variant="surface" onClick={onOpenConversations}>Add comment</Button>}
      </div>
      <Button className="reviews-merge-button" variant="glow" leftSection={<IconGitMerge size={14} aria-hidden="true" />}
        disabled={!source.merge || !pullRequest?.head.sha || !inspectedHeadSHA ||
        inspectedHeadSHA !== pullRequest.head.sha || diffLoading || Boolean(diffError) || mergePending || Boolean(view.mergeBlockedReason)}
        loading={mergePending} fullWidth
        title={view.mergeBlockedReason ?? (!source.merge ? 'Merging is done on GitHub; this view does not provide a merge operation'
          : inspectedHeadSHA === pullRequest?.head.sha ? undefined
            : inspectedHeadSHA ? 'The pull request head moved; review the current head before merging'
              : diffLoading ? 'Loading the current pull request revision for review'
                : 'Inspect the current pull request diff before merging')}
        onClick={() => void merge()}>{view.mergeLabel}</Button>
      <Button className="reviews-summary-action" variant="surface" disabled={!source.exportEvidence || !pullRequest} fullWidth
        leftSection={<IconDownload size={14} aria-hidden="true" />}
        title={source.exportEvidence ? undefined : 'The control plane holds no evidence bundle for GitHub items'}
        onClick={() => pullRequest && source.exportEvidence?.(pullRequest)}>Export evidence</Button>
    </div>
    {pullRequest?.head.sha && inspectedHeadSHA && inspectedHeadSHA !== pullRequest.head.sha && <div className="reviews-stale-head">
      <span className="reviews-action-error" role="alert">The pull request head moved from {inspectedHeadSHA.slice(0, 12)} to
        {' '}{pullRequest.head.sha.slice(0, 12)} after it was inspected. Review the current changes before merging.</span>
      <Button className="reviews-compact-action" variant="surface" disabled={!acceptCurrentHead}
        onClick={acceptCurrentHead}>I reviewed the current head for merge</Button>
    </div>}
    <div className="reviews-governance-heading"><IconGitMerge size={15} /><b>Merge Governance</b></div>
    <div className="reviews-governance-row"><span>Merge strategy</span><b>{view.governance.strategy ?? 'Unavailable'}</b></div>
    <div className="reviews-governance-row"><span>Target branch</span><b>{view.governance.target || 'Unavailable'}</b></div>
    {pullRequest && <div className="reviews-governance-row"><span>Inspected head</span>
      <b>{inspectedHeadSHA?.slice(0, 12) ?? (diffLoading ? 'Loading' : 'Not inspected')}</b></div>}
    <div className="reviews-governance-row"><span>Policy</span><b>{view.governance.policy ?? 'Unavailable'}</b></div>
    <div className="reviews-governance-row"><span>Auto-merge (when ready)</span><Switch size="xs" aria-label="Auto-merge when ready"
      classNames={{ root: 'reviews-auto-merge', track: 'reviews-auto-merge-track' }}
      checked={source.autoMerge?.checked ?? false} disabled={!source.autoMerge}
      title={source.autoMerge ? undefined : 'Auto-merge is configured on GitHub'}
      onChange={(event) => source.autoMerge?.set(event.currentTarget.checked)} /></div>
  </PanelCard>;
}
