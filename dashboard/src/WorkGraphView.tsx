import { useMediaQuery } from '@mantine/hooks';
import { useEffect, useState } from 'react';
import { Badge, Button, Textarea } from '@mantine/core';
import { IconGitPullRequest } from '@tabler/icons-react';
import { openDecisions } from './orchestration';
import type { GraphMessage, OrchestrationSource, PlanUnit, WorkGraph, WorkUnit } from './orchestration';
import { livePageHref } from './livePageHref';
import './orchestration.css';

const messageLabels: Record<GraphMessage['type'], string> = {
  handoff: 'Handoff', collaboration_request: 'Request', finding: 'Finding', decision_request: 'Decision needed',
  decision_resolution: 'Decision', state_update: 'Update',
};
const shortCommit = (commit?: string) => commit ? commit.slice(0, 7) : '';

export function StateBadge({ state }: { state: string }) {
  return <Badge className={`work-state ${state}`} variant="light">{state}</Badge>;
}

/** What a unit is, who executes it, and what it waits for. A plan's units have no state yet. */
export function UnitFacts({ unit, agent, planned = false, live = false }: {
  unit: PlanUnit; agent: string; planned?: boolean; live?: boolean;
}) {
  return <>
    <span className="work-unit-title"><b>{unit.key}</b><span>{unit.title}</span></span>
    <span className="work-unit-meta">
      <span>{unit.kind}</span>
      <span>{unit.kind === 'integrate' ? 'Zenchron (deterministic merge)' : planned && live && unit.agent_id
        ? <a href={livePageHref('agents', { profile: unit.agent_id })}>{agent || unit.agent_id}</a> : agent || 'Unassigned'}</span>
      {unit.profile_version && <span>{planned ? 'Planned profile' : 'Recorded profile'} v{unit.profile_version}</span>}
      {unit.persona_id && <span>{planned ? 'Planned persona' : 'Recorded persona'} {unit.persona_id} · v{unit.persona_version ?? 'unknown'}</span>}
      {unit.assignment_reason && <span>Why this profile: {unit.assignment_reason}</span>}
      {unit.depends_on.length > 0 && <span>after {unit.depends_on.join(', ')}</span>}
      {unit.capabilities.length > 0 && <span>needs {unit.capabilities.join(', ')}</span>}
    </span>
  </>;
}

function Unit({ graph, unit, source, showRunLinks }: {
  graph: WorkGraph; unit: WorkUnit; source: OrchestrationSource; showRunLinks: boolean;
}) {
  const [error, setError] = useState('');
  return <li className="work-unit">
    <UnitFacts unit={unit} agent={unit.agent_name ?? ''} />
    <StateBadge state={unit.state} />
    {/* #824: a graph whose plan froze knowledge withdrawn for security dispatches nothing; the reason says what to do. */}
    {!unit.failure && unit.reason?.startsWith('Held:') ? <p className="work-unit-held" role="status"
      aria-label={`${unit.key} is held: ${unit.reason.slice('Held:'.length).trim()}`}><b>Held</b> {unit.reason.slice('Held:'.length).trim()}</p>
      : (unit.failure || unit.reason) && <p className={unit.failure ? 'work-unit-failure' : 'work-unit-reason'}>
        {unit.failure || unit.reason}</p>}
    <span className="work-unit-meta">
      {unit.candidate && <span>candidate <code>{shortCommit(unit.candidate)}</code></span>}
      {unit.verdict && <span>verdict: {unit.verdict}</span>}
      {unit.run_ids.length > 0 && <span>{unit.run_ids.length} run{unit.run_ids.length === 1 ? '' : 's'}</span>}
      {showRunLinks && unit.run_ids.map((runID) => <a key={runID} href={livePageHref('reviews', { run: runID })}
        aria-label={`Open run ${runID} in Reviews`} title={runID}>Review run {shortCommit(runID)} ↗</a>)}
      {unit.pull_request_url && <a href={unit.pull_request_url} target="_blank" rel="noreferrer">
        <IconGitPullRequest size={12} aria-hidden="true" /> Open pull request ↗</a>}
      {unit.publication_authorization_required && unit.run_ids.length > 0 && <Button id={`authorize-publication-${graph.id}`}
        size="compact-xs" color="violet" disabled={!source.authorizePublication} title={source.readOnlyReason || undefined}
        onClick={() => { setError(''); source.authorizePublication?.(unit.run_ids.at(-1)!, unit.candidate ?? '')
          .catch((cause: Error) => setError(cause.message)); }}>
        Authorize PR creation for {shortCommit(unit.candidate)}
      </Button>}
      {unit.state === 'failed' && <Button size="compact-xs" variant="default" disabled={!source.retryUnit}
        title={source.readOnlyReason || undefined}
        onClick={() => { setError(''); source.retryUnit?.(graph.id, unit.key).catch((cause: Error) => setError(cause.message)); }}>
        Retry {unit.key}</Button>}
    </span>
    {error && <p className="work-unit-failure" role="alert">{error}</p>}
  </li>;
}

function Decision({ graph, request, source }: { graph: WorkGraph; request: GraphMessage; source: OrchestrationSource }) {
  const [resolution, setResolution] = useState('');
  const [error, setError] = useState('');
  const [sending, setSending] = useState(false);
  const isRequestedAction = new URLSearchParams(window.location.search).get('decision') === request.id;
  useEffect(() => {
    if (isRequestedAction) document.getElementById(`work-decision-${request.id}`)?.querySelector('textarea')?.focus();
  }, [isRequestedAction, request.id]);
  async function resolve() {
    setSending(true);
    setError('');
    try {
      await source.resolve?.(graph.id, request.id, resolution.trim());
      setResolution('');
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not record the decision.');
    } finally {
      setSending(false);
    }
  }
  return <form id={`work-decision-${request.id}`} className="work-decision" aria-label={`Decision for ${request.from}`}
    onSubmit={(event) => { event.preventDefault(); void resolve(); }}>
    <b>{request.from} needs a decision</b>
    <p>{request.body}</p>
    {request.notes.length > 0 && <div className="work-decision-options">{request.notes.map((option) =>
      <Button key={option} size="compact-xs" variant="default" type="button" onClick={() => setResolution(option)}>{option}</Button>)}</div>}
    <Textarea aria-label={`Decision for ${request.from}`} placeholder="Your decision; the agent continues with it"
      value={resolution} maxLength={2000} minRows={2} onChange={(event) => setResolution(event.currentTarget.value)} />
    {error && <p className="work-unit-failure" role="alert">{error}</p>}
    <Button type="submit" size="xs" color="violet" loading={sending} disabled={!source.resolve || !resolution.trim()}
      title={source.readOnlyReason || undefined}>Resolve decision</Button>
  </form>;
}

/** Typed messages of a graph, oldest first: who said what to whom about which commit. */
export function GraphMessages({ messages, pullRequestURL }: { messages: GraphMessage[]; pullRequestURL?: string }) {
  if (!messages.length) return <p className="work-empty">No handoffs, findings, or decisions yet.</p>;
  return <ol className="work-messages" aria-label="Handoffs, findings, and decisions">{messages.map((message) =>
    <li key={message.id} className={message.type}>
      <span className="work-message-head"><b>{messageLabels[message.type]}</b>
        <span>{message.type === 'decision_resolution' ? `by ${message.by}` : message.from.startsWith('github:')
          ? message.from.slice('github:'.length) : message.from}
          {message.to.length > 0 && ` → ${message.to.join(', ')}`}</span>
        {message.type === 'finding' && message.from.startsWith('github:') && <>
          <Badge size="xs" variant="light">External review</Badge>
          {pullRequestURL && <a href={pullRequestURL} target="_blank" rel="noreferrer">Pull request ↗</a>}
          {message.review_comment_withdrawn ? <em>Withdrawn</em>
            : (message.review_comment_revision ?? 0) > 1 && <em>Edited</em>}
        </>}
        {message.classification === 'external-assumption'
          && <Badge size="xs" variant="light" color="yellow">External assumption · not revalidated</Badge>}
        {message.commit && <code>{shortCommit(message.commit)}</code>}
        {message.severity && <em>{message.severity}</em>}</span>
      {message.title && <b>{message.title}{message.file && <small> {message.file}{message.line ? `:${message.line}` : ''}</small>}</b>}
      {message.body && <p>{message.type === 'finding' && message.from.startsWith('github:')
        ? externalReviewText(message.body) : message.body}</p>}
      {message.contract_source && <p className="work-message-assumption">Contract source: {message.contract_source}</p>}
      {message.consequence && <p className="work-message-assumption">If the contract is false: {message.consequence}</p>}
      {message.notes.length > 0 && message.type !== 'decision_request' && <ul>{message.notes.map((note) => <li key={note}>{note}</li>)}</ul>}
    </li>)}</ol>;
}

function externalReviewText(body: string) {
  const start = body.indexOf('<<<GitHub review\n');
  if (start < 0) return body;
  const textStart = start + '<<<GitHub review\n'.length;
  const end = body.lastIndexOf('\n>>>');
  return end < textStart ? body.slice(textStart) : body.slice(textStart, end);
}

/** One work graph: status, every unit with its state and waiting reason, open decisions, and the messages. */
export function WorkGraphView({ graph, source, showRunLinks = false }: {
  graph: WorkGraph; source: OrchestrationSource; showRunLinks?: boolean;
}) {
  const [error, setError] = useState('');
  const requestedPublication = new URLSearchParams(window.location.search).get('publication_graph') === graph.id;
  useEffect(() => {
    if (requestedPublication) document.getElementById(`authorize-publication-${graph.id}`)?.focus();
  }, [graph.id, requestedPublication]);
  const finished = graph.status === 'completed' || graph.status === 'cancelled';
  const done = graph.units.filter((unit) => unit.state === 'completed').length;
  // #618: on phones the graph is a dedicated detail with sections instead of one long page; every section is
  // derived from this graph record and offers only the actions the desktop view offers.
  const compact = useMediaQuery('(max-width: 600px)');
  // A deep link from Action Required opens the section that holds its target: the decision or the publication.
  const [section, setSection] = useState<GraphSection>(() => {
    const query = new URLSearchParams(window.location.search);
    if (query.get('decision') && query.get('graph_id') === graph.id) return 'decisions';
    return query.get('publication_graph') === graph.id ? 'units' : 'overview';
  });
  const decisions = openDecisions(graph);
  if (compact) {
    return <section className="work-graph work-graph-compact" aria-label={`Work graph for ${graph.objective_title}`}>
      <div className="work-graph-head"><StateBadge state={graph.status} />
        <span>{done} of {graph.units.length} units done</span></div>
      <GraphSectionTabs graphID={graph.id} section={section} onSection={setSection} openDecisions={decisions.length} />
      <div role="tabpanel" id={`work-graph-${graph.id}-${section}`} aria-labelledby={`work-graph-${graph.id}-tab-${section}`}>
        {section === 'overview' && <>
          <p className="work-graph-summary">Plan revision {graph.plan_revision} · {graph.project_name} · up to {graph.max_parallel} in parallel</p>
          <ul className="work-graph-states" aria-label="Units by state">{graphStates(graph).map(([state, count]) =>
            <li key={state}><StateBadge state={state} /> {count}</li>)}</ul>
          {!finished && <Button size="compact-xs" variant="default" disabled={!source.cancel} title={source.readOnlyReason || undefined}
            onClick={() => { setError(''); source.cancel?.(graph.id).catch((cause: Error) => setError(cause.message)); }}>
            Cancel work</Button>}
          {error && <p className="work-unit-failure" role="alert">{error}</p>}
        </>}
        {section === 'units' && <ul className="work-units" aria-label="Work units">
          {graph.units.map((unit) => <Unit key={unit.key} graph={graph} unit={unit} source={source} showRunLinks={showRunLinks} />)}
        </ul>}
        {section === 'decisions' && (decisions.length
          ? decisions.map((request) => <Decision key={request.id} graph={graph} request={request} source={source} />)
          : <p>No decision waits for a person.</p>)}
        {section === 'activity' && <GraphMessages messages={graph.messages} pullRequestURL={graphPullRequestURL(graph)} />}
      </div>
    </section>;
  }
  return <section className="work-graph" aria-label={`Work graph for ${graph.objective_title}`}>
    <div className="work-graph-head">
      <StateBadge state={graph.status} />
      <span>{done} of {graph.units.length} units done · plan revision {graph.plan_revision} · {graph.project_name} ·
        up to {graph.max_parallel} in parallel</span>
      {!finished && <Button size="compact-xs" variant="default" disabled={!source.cancel} title={source.readOnlyReason || undefined}
        onClick={() => { setError(''); source.cancel?.(graph.id).catch((cause: Error) => setError(cause.message)); }}>
        Cancel work</Button>}
    </div>
    {error && <p className="work-unit-failure" role="alert">{error}</p>}
    {openDecisions(graph).map((request) => <Decision key={request.id} graph={graph} request={request} source={source} />)}
    <ul className="work-units" aria-label="Work units">
      {graph.units.map((unit) => <Unit key={unit.key} graph={graph} unit={unit} source={source}
        showRunLinks={showRunLinks} />)}
    </ul>
    <GraphMessages messages={graph.messages} pullRequestURL={graphPullRequestURL(graph)} />
  </section>;
}

export function graphPullRequestURL(graph: WorkGraph) {
  return graph.units.find((unit) => unit.kind === 'integrate')?.pull_request_url;
}

type GraphSection = 'overview' | 'units' | 'decisions' | 'activity';
const graphSections: [GraphSection, string][] = [['overview', 'Overview'], ['units', 'Units'], ['decisions', 'Decisions'], ['activity', 'Activity']];

/** Units counted by state, in a stable order. */
function graphStates(graph: WorkGraph): [string, number][] {
  const counts = new Map<string, number>();
  for (const unit of graph.units) counts.set(unit.state, (counts.get(unit.state) ?? 0) + 1);
  return [...counts.entries()].sort(([a], [b]) => a.localeCompare(b));
}

/** Section tabs of the phone WorkGraph detail, following the WAI-ARIA tabs pattern. */
function GraphSectionTabs({ graphID, section, onSection, openDecisions: open }: {
  graphID: string; section: GraphSection; onSection: (section: GraphSection) => void; openDecisions: number;
}) {
  function onKeyDown(event: React.KeyboardEvent<HTMLButtonElement>) {
    const index = graphSections.findIndex(([id]) => id === section);
    const next = event.key === 'ArrowRight' ? (index + 1) % graphSections.length
      : event.key === 'ArrowLeft' ? (index + graphSections.length - 1) % graphSections.length
        : event.key === 'Home' ? 0 : event.key === 'End' ? graphSections.length - 1 : -1;
    if (next < 0) return;
    event.preventDefault();
    onSection(graphSections[next][0]);
    document.getElementById(`work-graph-${graphID}-tab-${graphSections[next][0]}`)?.focus();
  }
  return <div className="work-graph-sections" role="tablist" aria-label="Work graph sections">
    {graphSections.map(([id, label]) => <button key={id} type="button" role="tab" id={`work-graph-${graphID}-tab-${id}`}
      aria-selected={section === id} aria-controls={`work-graph-${graphID}-${id}`} tabIndex={section === id ? 0 : -1}
      className={section === id ? 'active' : ''} onKeyDown={onKeyDown} onClick={() => onSection(id)}>
      {label}{id === 'decisions' && open > 0 && ` (${open})`}</button>)}
  </div>;
}
