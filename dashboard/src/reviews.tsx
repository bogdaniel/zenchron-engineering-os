import { ActionIcon, Button, Menu, Modal, TextInput } from '@mantine/core';
import { useMediaQuery } from '@mantine/hooks';
import { useQuery } from '@tanstack/react-query';
import { useEffect, useMemo, useState } from 'react';
import { Group, Panel, Separator } from 'react-resizable-panels';
import {
  IconChevronDown, IconClockHour4, IconCode, IconDots, IconFileText, IconGitBranch, IconGitMerge, IconGitPullRequest,
  IconLock, IconMessageCircle, IconShieldCheck,
} from '@tabler/icons-react';
import type { AgentRun } from './agentsData';
import { runCandidate } from './LocalBranchReview';
import type { RunCandidate } from './LocalBranchReview';
import { MetricCard } from './MetricCard';
import { PageHeading } from './PageHeading';
import type { Project } from './projects';
import { mockPullRequestDiff, useMockReviews } from './review-preview';
import { ReviewDetail } from './ReviewDetail';
import { ReviewQueue } from './ReviewQueue';
import { ReviewSummary } from './ReviewSummary';
import { loadDiff, summarizeDiff, useLivePullRequestDiff, useLiveReviews } from './reviewsView';
import type { DetailTab, ReviewSection } from './reviewsView';
import './reviews.css';
import './reviews-detail.css';
import './reviews-preview.css';
import './reviews-feedback.css';

// Overview reads a run's diff through this module.
export { loadDiff };

const metrics = [
  ['Pull Requests', IconGitPullRequest], ['In Review', IconMessageCircle], ['Review Queue', IconFileText],
  ['Avg. Review Time', IconClockHour4], ['Merge Success Rate', IconGitMerge], ['Policy Gate Pass', IconShieldCheck],
] as const;
const queueTabs = [
  ['pull-requests', 'Pull Requests', IconGitPullRequest], ['issues', 'Issues', IconFileText],
  ['local-branches', 'Local branches', IconGitBranch],
] as const;
/** Tabs that open a detail tab of the selected item instead of changing the queue. */
const shortcutTabs = [
  ['code-review', 'Code Review', 'code-changes', IconCode], ['evidence', 'Evidence', 'evidence', IconShieldCheck],
  ['governance', 'Merge Governance', 'approvals', IconGitMerge], ['policies', 'Policies', 'checklist', IconLock],
  ['trusted-main', 'Trusted-main', 'approvals', IconGitMerge],
] as const;
const dateRanges = [7, 14, 30];

function pullRequestFromAddress() {
  const value = Number(new URLSearchParams(window.location.search).get('pull'));
  return Number.isInteger(value) && value > 0 ? value : null;
}

export function ReviewsPage({ runs, runsLoading = false, runsFailed = false, projects, designPreview = false }: {
  runs: AgentRun[]; runsLoading?: boolean; runsFailed?: boolean; projects: Project[]; designPreview?: boolean;
}) {
  const stacked = useMediaQuery('(max-width: 1150px)');
  const mock = useMockReviews();
  const live = useLiveReviews(!designPreview, projects, { items: runs, loading: runsLoading, failed: runsFailed });
  const source = designPreview ? mock : live;
  const requestedRunID = new URLSearchParams(window.location.search).get('run');
  const [section, setSection] = useState<ReviewSection>(requestedRunID ? 'local-branches' : 'pull-requests');
  const [activeTab, setActiveTab] = useState<string>(requestedRunID ? 'local-branches' : 'pull-requests');
  const [detailTab, setDetailTab] = useState<DetailTab>(requestedRunID ? 'evidence' : 'code-changes');
  const [selectedRunID, setSelectedRunID] = useState<string | null>(requestedRunID);
  const [selectedNumbers, setSelectedNumbers] = useState({ 'pull-requests': pullRequestFromAddress(), issues: null as number | null });
  const selectedNumber = section === 'local-branches' ? null : selectedNumbers[section];
  const [search, setSearch] = useState('');
  const [filter, setFilter] = useState('all');
  const [newPullRequest, setNewPullRequest] = useState<{ title: string; branch: string } | null>(null);

  const term = search.trim().toLowerCase();
  const matches = (text: string) => text.toLowerCase().includes(term);
  const visiblePullRequests = source.pullRequests.items.filter((item) =>
    matches(`${item.number} ${item.title} ${item.user.login} ${item.head.ref}`)
      && (filter === 'all' || source.pullRequestStatus(item).value === filter));
  const visibleIssues = source.issues.items.filter((item) =>
    matches(`${item.number} ${item.title} ${item.user.login}`) && (filter === 'all' || item.state === filter));
  const pick = <T extends { number: number }>(items: T[]) => selectedNumber === null
    ? items[0] : items.find((item) => item.number === selectedNumber);
  const pullRequest = section === 'pull-requests' ? pick(visiblePullRequests) : undefined;
  const issue = section === 'issues' ? pick(visibleIssues) : undefined;
  const selectedListing = section === 'issues' ? source.issues : source.pullRequests;
  const selectedItemFilteredOut = section !== 'local-branches' && selectedNumber !== null
    && !selectedListing.loading && !selectedListing.failed && selectedListing.items.length > 0
    && !(section === 'issues' ? visibleIssues : visiblePullRequests).some((item) => item.number === selectedNumber);
  const run = section === 'local-branches'
    ? selectedRunID ? (designPreview ? source.runs.items : runs).find((item) => item.id === selectedRunID)
      : source.runs.items[0] : undefined;
  const runSummary = run?.output?.trim() ? run.output : run?.error?.trim() ? run.error : undefined;
  const missingRunSummary = runsLoading ? 'Loading the requested run…' : runsFailed
    ? 'The requested run could not be loaded.' : selectedRunID
      ? 'The requested run is unavailable or you do not have access to it.'
      : 'Select a local branch to review its agent run.';
  useEffect(() => {
    if (section !== 'local-branches' && selectedNumber === null && (pullRequest || issue)) {
      setSelectedNumbers((previous) => ({ ...previous, [section]: (pullRequest ?? issue)!.number }));
    }
    if (section === 'local-branches' && selectedRunID === null && run) setSelectedRunID(run.id);
  }, [section, selectedNumber, selectedRunID, pullRequest?.number, issue?.number, run?.id]);

  const selectionKey = section === 'pull-requests' ? `${source.repository}:pr:${pullRequest?.number ?? ''}`
    : section === 'issues' ? `${source.repository}:issue:${issue?.number ?? ''}`
      : `run:${run?.id ?? ''}`;
  const [feedbackTarget, setFeedbackTarget] = useState('');
  const [message, setMessage] = useState('');
  const [draft, setDraft] = useState('');
  // #1060, #1107: the candidate whose diff the operator viewed on the Code changes tab, bound to the selection it was
  // viewed for: a pull request head, or a run's commit at its diff attempt.
  const [inspection, setInspection] = useState<{ selectionKey: string } & RunCandidate>();
  const inspected = inspection?.selectionKey === selectionKey ? inspection : undefined;
  const inspectedHead = inspected?.head;
  // The review draft keeps the head it was started on until the operator reconfirms in the composer; merge
  // acknowledgement must not reconfirm it (#1106).
  const [reviewDraftHead, setReviewDraftHead] = useState<{ selectionKey: string; head?: string }>();
  const [viewedDiff, setViewedDiff] = useState<{ selectionKey: string; head: string }>();
  useEffect(() => {
    if (feedbackTarget === selectionKey) return;
    setFeedbackTarget(selectionKey);
    setDraft('');
    setReviewDraftHead(undefined);
    setMessage('');
  }, [feedbackTarget, selectionKey]);
  const selectionMessage = feedbackTarget === selectionKey ? message : '';
  const selectionDraft = feedbackTarget === selectionKey ? draft : '';
  const selectionReviewDraftHead = reviewDraftHead?.selectionKey === selectionKey ? reviewDraftHead.head : undefined;
  const setSelectionMessage = (value: string) => {
    setFeedbackTarget(selectionKey);
    setMessage(value);
  };
  const setSelectionDraft = (value: string) => {
    setFeedbackTarget(selectionKey);
    setDraft(value);
    if (value && reviewDraftHead?.selectionKey !== selectionKey) {
      setReviewDraftHead({ selectionKey, head: inspectedHead });
    }
  };
  const clearSelectionDraft = () => {
    setDraft('');
    setReviewDraftHead(undefined);
  };

  const liveDiff = useLivePullRequestDiff(!designPreview, source.project?.id, pullRequest?.number, pullRequest?.head.sha);
  const pullRequestDiff = designPreview ? { ...mockPullRequestDiff, headSHA: pullRequest?.head.sha } : liveDiff;
  const runDiff = useQuery({
    queryKey: ['agent-run-diff', section, run?.id, run?.diff_attempt],
    queryFn: () => loadDiff(run!.id),
    enabled: Boolean(run?.diff_available),
  });
  const currentRunCandidate = section === 'local-branches' ? runCandidate(runDiff.data) : undefined;
  // Only the first viewed candidate is recorded; a later one replacing it in place needs "I reviewed the current …".
  const viewedHead = section === 'pull-requests' && !selectedItemFilteredOut ? pullRequestDiff.headSHA : undefined;
  const viewed = detailTab !== 'code-changes' ? undefined
    : viewedHead ? { head: viewedHead } : currentRunCandidate;
  useEffect(() => {
    if (viewed && !inspected) setInspection({ selectionKey, ...viewed });
  }, [viewed?.head, viewed?.attempt, Boolean(inspected), selectionKey]);
  useEffect(() => {
    if (detailTab === 'code-changes' && viewedHead) setViewedDiff({ selectionKey, head: viewedHead });
  }, [detailTab, viewedHead, selectionKey]);
  const currentDiffWasViewed = viewedDiff?.selectionKey === selectionKey && viewedDiff.head === pullRequestDiff.headSHA;
  // Reconfirming needs the current diff to have been viewed; merge acknowledgement changes only the merge's head.
  const acceptCurrentHead = inspectedHead && currentDiffWasViewed
    ? () => setInspection({ selectionKey, head: pullRequestDiff.headSHA! }) : undefined;
  const acceptCurrentReviewHead = inspectedHead && currentDiffWasViewed
    ? () => setReviewDraftHead({ selectionKey, head: pullRequestDiff.headSHA! }) : undefined;
  const runStats = useMemo(() => {
    if (!runDiff.data) return undefined;
    const { files, added, removed } = summarizeDiff(runDiff.data.diff);
    // A truncated diff undercounts, so the totals are marked as lower bounds.
    const more = runDiff.data.truncated ? '+' : '';
    return { files: `${files}${more}`, added: `+${added}${more}`, removed: `−${removed}${more}` };
  }, [runDiff.data]);
  const pullRequestView = source.view(pullRequest, pullRequestDiff.patch);
  const view = section === 'local-branches'
    ? { ...pullRequestView, stats: runStats ?? {}, governance: { target: run?.base_branch } } : pullRequestView;

  const openQueue = (next: ReviewSection) => {
    setSection(next);
    setActiveTab(next);
    setDetailTab('code-changes');
    setSearch('');
    setFilter('all');
  };
  const resetFilters = () => {
    setSearch('');
    setFilter('all');
    setFeedbackTarget(section === 'pull-requests' ? `${source.repository}:pr:${selectedNumber ?? source.pullRequests.items[0]?.number ?? ''}`
      : section === 'issues' ? `${source.repository}:issue:${selectedNumber ?? source.issues.items[0]?.number ?? ''}`
        : `run:${selectedRunID ?? source.runs.items[0]?.id ?? ''}`);
    setMessage(source.resetFilters());
  };
  const createPullRequest = () => {
    const title = newPullRequest?.title.trim();
    const branch = newPullRequest?.branch.trim();
    if (!title || !branch || !source.createPullRequest) return;
    const number = source.createPullRequest(title, branch);
    openQueue('pull-requests');
    setSelectedNumbers((previous) => ({ ...previous, 'pull-requests': number }));
    setNewPullRequest(null);
  };
  const tabCounts: Record<ReviewSection, string | undefined> = {
    'pull-requests': source.pullRequestTotal,
    issues: source.issues.loading || source.issues.failed || !source.project ? undefined : String(source.issues.items.length),
    'local-branches': source.runs.loading || source.runs.failed ? undefined : String(source.runs.items.length),
  };
  return (
    <div className="reviews-page reviews-design-preview" data-preview={designPreview ? 'mock' : undefined}>
      <section className="reviews-metrics" aria-label="Review metrics">
        {metrics.map(([label, Icon], index) => <MetricCard className="reviews-metric" key={label} label={label}
          value={source.metrics[index]!.value} trend={source.metrics[index]!.trend} icon={<Icon size={17} />} />)}
      </section>
      <div className="reviews-title-row">
        <div className="reviews-title-copy">
          <IconGitPullRequest className="reviews-title-icon" size={24} />
          <PageHeading className="reviews-heading-copy" title="Reviews" description="Pull requests, code review, evidence, and merge governance." />
        </div>
      </div>
      <nav className="reviews-tabs" aria-label="Review sections">
        {queueTabs.filter(([key]) => source.sections.includes(key)).map(([key, label, Icon]) => <button type="button" key={key}
          aria-pressed={activeTab === key} className={activeTab === key ? 'reviews-tab selected' : 'reviews-tab'} onClick={() => openQueue(key)}>
          <Icon size={13} aria-hidden="true" />{label}{tabCounts[key] && <small>{tabCounts[key]}</small>}
        </button>)}
        {shortcutTabs.map(([key, label, target, Icon]) => <button type="button" key={key} aria-pressed={activeTab === key}
          className={activeTab === key ? 'reviews-tab selected' : 'reviews-tab'} onClick={() => { setActiveTab(key); setDetailTab(target); }}>
          <Icon size={13} aria-hidden="true" />{label}
        </button>)}
        <span className="reviews-tab-spacer" />
        <Menu withinPortal position="bottom-end">
          <Menu.Target><Button className="reviews-filter reviews-preview-filter" variant="surface" aria-label="Review date range"
            disabled={!source.dateRange} title={source.dateRange ? undefined : 'Open items are listed without a date filter'}>
            {source.dateRange ? <>Last {source.dateRange.days} Days</> : 'All Dates'} <IconChevronDown size={13} />
          </Button></Menu.Target>
          <Menu.Dropdown>{dateRanges.map((days) => <Menu.Item key={days}
            onClick={() => source.dateRange?.choose(days)}>Last {days} Days</Menu.Item>)}</Menu.Dropdown>
        </Menu>
        <Menu withinPortal position="bottom-end">
          <Menu.Target><Button className="reviews-filter reviews-preview-filter" variant="surface" aria-label="Review repository"
            disabled={source.repositories.length < 2}
            title={source.repositories.length < 2 ? 'No other GitHub repository is connected' : undefined}>
            {source.repositoryLabel} <IconChevronDown size={13} />
          </Button></Menu.Target>
          <Menu.Dropdown>{source.repositories.map((repository) => <Menu.Item key={repository.value}
            onClick={() => {
              source.chooseRepository(repository.value);
              setSelectedNumbers({ 'pull-requests': null, issues: null });
              setSelectedRunID(null);
            }}>{repository.label}</Menu.Item>)}</Menu.Dropdown>
        </Menu>
        <Menu withinPortal position="bottom-end">
          <Menu.Target><ActionIcon className="reviews-filter reviews-preview-filter" variant="surface" size={27} aria-label="More review filters">
            <IconDots size={15} /></ActionIcon></Menu.Target>
          <Menu.Dropdown><Menu.Item onClick={resetFilters}>Reset queue filters</Menu.Item></Menu.Dropdown>
        </Menu>
      </nav>
      {section === 'local-branches' && selectedRunID && !run && <p role={runsLoading ? 'status' : 'alert'}>
        {runsLoading ? 'Loading the requested run…' : runsFailed ? 'The requested run could not be loaded.'
          : 'The requested run is unavailable or you do not have access to it.'}
      </p>}
      <Group
        className={`reviews-workspace${stacked ? ' is-stacked' : ''}`}
        orientation={stacked ? 'vertical' : 'horizontal'}
        style={{ height: stacked ? '1090px' : 'calc(100vh - 290px)' }}
        defaultLayout={stacked
          ? { queue: 33, detail: 39, summary: 28 }
          : { queue: 24, detail: 52, summary: 24 }}
      >
        <Panel id="queue" className="reviews-pane" minSize={stacked ? '340px' : '220px'}>
          <ReviewQueue source={source} section={section} items={section === 'issues' ? visibleIssues : visiblePullRequests}
            searching={Boolean(term)} search={search} onSearch={setSearch} filter={filter} onFilter={setFilter}
            selectedNumber={(pullRequest ?? issue)?.number}
            onSelect={(number) => setSelectedNumbers((previous) => section === 'issues'
              ? { ...previous, issues: number } : { ...previous, 'pull-requests': number })}
            onSelectRun={setSelectedRunID}
            onNewPullRequest={() => setNewPullRequest({ title: '', branch: '' })} />
        </Panel>
        <Separator id="queue-detail-separator" className="reviews-resize-handle" aria-label="Resize pull request queue and review detail" />
        <Panel id="detail" className="reviews-pane" minSize="340px">
          <ReviewDetail key={selectionKey} source={source} section={section} view={view} pullRequest={pullRequest} issue={issue} run={run}
            selectedItemFilteredOut={selectedItemFilteredOut} pullRequestDiff={pullRequestDiff} runDiff={runDiff}
            detailTab={detailTab} onDetailTab={setDetailTab}
            runReview={{ reviewed: inspected?.attempt ? inspected : undefined, current: currentRunCandidate,
              acceptCurrent: detailTab === 'code-changes' && currentRunCandidate
                ? () => setInspection({ selectionKey, ...currentRunCandidate }) : undefined }}
            draft={{ value: selectionDraft, set: setSelectionDraft, clear: clearSelectionDraft,
              head: selectionReviewDraftHead, acceptCurrentHead: acceptCurrentReviewHead }}
            message={selectionMessage} onMessage={setSelectionMessage} />
        </Panel>
        <Separator id="detail-summary-separator" className="reviews-resize-handle" aria-label="Resize review detail and summary" />
        <Panel id="summary" className="reviews-pane" minSize={stacked ? '300px' : '205px'}>
          <ReviewSummary source={source} view={view} pullRequest={pullRequest} issue={issue}
            inspectedHeadSHA={inspectedHead} acceptCurrentHead={acceptCurrentHead}
            diffLoading={pullRequestDiff.loading} diffError={pullRequestDiff.error}
            status={pullRequest && source.pullRequestStatus(pullRequest)}
            context={section === 'local-branches' ? 'Local branch context' : pullRequest ? 'GitHub pull request context'
              : issue ? 'GitHub issue context' : 'Select a GitHub item for context'}
            copy={section === 'local-branches' ? runSummary
              ?? (run ? 'No review summary was recorded for this run.' : missingRunSummary)
              : (pullRequest ?? issue)?.body ?? 'Select a GitHub item to review its description.'}
            onOpenConversations={() => setDetailTab('conversations')} onMessage={setSelectionMessage} />
        </Panel>
      </Group>
      <Modal opened={newPullRequest !== null} onClose={() => setNewPullRequest(null)} title="New pull request · preview only" centered>
        <form onSubmit={(event) => { event.preventDefault(); createPullRequest(); }}>
          <TextInput label="Pull request title" aria-label="Pull request title" required value={newPullRequest?.title ?? ''}
            onChange={(event) => setNewPullRequest({ title: event.currentTarget.value, branch: newPullRequest?.branch ?? '' })} />
          <TextInput mt="sm" label="Source branch" aria-label="Source branch" required value={newPullRequest?.branch ?? ''}
            onChange={(event) => setNewPullRequest({ title: newPullRequest?.title ?? '', branch: event.currentTarget.value })} />
          <Button mt="md" type="submit" disabled={!newPullRequest?.title.trim() || !newPullRequest.branch.trim()}>Create preview PR</Button>
        </form>
      </Modal>
    </div>
  );
}
