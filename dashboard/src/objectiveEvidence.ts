import { useQuery } from '@tanstack/react-query';
import type { z } from 'zod';
import { reportSchema } from './ObjectiveDeliveryReport';
import { plansSchema, workGraphSchema } from './orchestration';
import type { GraphMessage, ObjectivePlan, WorkGraph } from './orchestration';
import { storySchema } from './storiesData';
import type { Story } from './storiesData';
import { gitHubActorLabel } from './gitHubIdentity';
import type { ObjectiveDetails, Objective, RequirementEvidence } from './objectivesView';

// ponytail: newest 50 events only; page through the WorkGraph reports when an Objective outgrows this.
const activityLimit = 50;
const finishedGraphStates = new Set(['completed', 'failed', 'cancelled']);
const requestLimit = 4;

/** One read: the record, or why there is none. Forbidden (403) and missing (404) are told apart. */
type Read<T> = { status: 'ok'; data: T } | { status: 'forbidden' } | { status: 'missing' };
type Report = z.infer<typeof reportSchema>;
type LoadedEvidence = {
  plans: Map<string, Read<ObjectivePlan[]>>;
  graphs: Map<string, Read<WorkGraph>>;
  reports: Map<string, Read<Report>>;
  stories: Map<string, Read<Story>>;
};

/** The item and every descendant, parents before children. */
export function objectiveSubtree(item: Objective, items: Objective[]) {
  const subtree = [item];
  for (let index = 0; index < subtree.length; index++) {
    subtree.push(...items.filter((other) => other.parent_id === subtree[index].id && !subtree.includes(other)));
  }
  return subtree;
}

const path = (...parts: string[]) => parts.map(encodeURIComponent).join('/');

async function read<T>(url: string, schema: z.ZodType<T>): Promise<Read<T>> {
  const response = await fetch(url);
  if (response.status === 403) return { status: 'forbidden' };
  if (response.status === 404) return { status: 'missing' };
  if (!response.ok) throw new Error((await response.text()).trim() || `Request failed (${response.status})`);
  const parsed = schema.safeParse(await response.json());
  if (!parsed.success) {
    throw new Error(`the control plane answered ${new URL(url, location.origin).pathname} with an unexpected shape`);
  }
  return { status: 'ok', data: parsed.data };
}

/** Reads every key, at most requestLimit at a time. */
async function readAll<T>(keys: string[], url: (key: string) => string, schema: z.ZodType<T>) {
  const results = new Map<string, Read<T>>();
  let next = 0;
  const worker = async () => {
    for (let index = next++; index < keys.length; index = next++) {
      results.set(keys[index], await read(url(keys[index]), schema));
    }
  };
  await Promise.all(Array.from({ length: Math.min(requestLimit, keys.length) }, worker));
  return results;
}

function readable<T>(reads: Map<string, Read<T>>) {
  return [...reads.values()].flatMap((outcome) => outcome.status === 'ok' ? [outcome.data] : []);
}

const count = (reads: Map<string, Read<unknown>>, status: 'forbidden' | 'missing') =>
  [...reads.values()].filter((outcome) => outcome.status === status).length;

// ponytail: up to 4 requests at a time, one per item, WorkGraph, report and Story of the subtree; add a server-side
// aggregate endpoint when Objectives routinely hold hundreds of Tasks.
async function loadEvidence(subtree: Objective[]): Promise<LoadedEvidence> {
  const plans = await readAll(subtree.map((item) => item.id), (id) => `/api/v1/objectives/${path(id)}/plans`,
    plansSchema);
  // Nothing of the subtree is readable: that is a failure of the whole panel, not an empty record.
  if (!readable(plans).length) throw new Error('None of these items\' plans could be read.');
  const graphIDs = [...new Set(readable(plans).flat().map((plan) => plan.graph_id ?? '').filter(Boolean))];
  const graphs = await readAll(graphIDs, (id) => `/api/v1/work-graphs/${path(id)}`, workGraphSchema);
  const readGraphIDs = readable(graphs).map((graph) => graph.id);
  const reports = await readAll(readGraphIDs, (id) => `/api/v1/work-graphs/${path(id)}/report`, reportSchema);
  const storyIDs = [...new Set(subtree.flatMap((item) => item.requirement_refs.map((ref) => ref.story_id)))];
  const stories = await readAll(storyIDs, (id) => `/api/v1/stories/${path(id)}`, storySchema);
  return { plans, graphs, reports, stories };
}

const when = (value: string) =>
  new Date(value).toLocaleString('en-US', { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' });
const day = (value: string) =>
  new Date(value).toLocaleDateString('en-US', { month: 'short', day: 'numeric', year: 'numeric' });
const clip = (text: string) => text.length > 140 ? `${text.slice(0, 139)}…` : text;

function pullRequestLabel(url: string) {
  const number = /\/pull\/(\d+)/.exec(url)?.[1];
  return number ? `#${number}` : url;
}

function messageText(message: GraphMessage, title: string) {
  const subject = clip(message.title || message.body || '');
  const suffix = subject && `: ${subject}`;
  switch (message.type) {
    case 'handoff': return `${message.from} handed off on ${title}${suffix}`;
    case 'finding': {
      const severity = message.severity ? ` ${message.severity}` : '';
      return `${message.from} raised a${severity} finding on ${title}${suffix}`;
    }
    case 'decision_request': return `${message.from} asked for a decision on ${title}${suffix}`;
    case 'decision_resolution': return `${message.by || message.from} decided on ${title}${suffix}`;
    case 'collaboration_request': return `${message.from} asked for collaboration on ${title}${suffix}`;
    default: return `${message.from} updated ${title}${suffix}`;
  }
}

type PullRequestRows = NonNullable<ObjectiveDetails['relatedPullRequests']>;

function pullRequests(subtree: Objective[], loaded: LoadedEvidence): PullRequestRows {
  const titles = new Map(subtree.map((item) => [item.id, item.title]));
  const titleOf = (id: string, fallback: string) => titles.get(id) ?? fallback;
  const reports = readable(loaded.reports);
  const found = new Map<string, string>();
  for (const graph of readable(loaded.graphs)) {
    for (const unit of graph.units) {
      if (unit.pull_request_url) found.set(unit.pull_request_url, titleOf(graph.objective_id, graph.objective_title));
    }
  }
  for (const report of reports) {
    if (!report.pull_request_url) continue;
    found.set(report.pull_request_url, titleOf(report.objective_id, report.objective_title));
  }
  for (const item of subtree) {
    if (item.delivery?.pull_request_url) found.set(item.delivery.pull_request_url, item.title);
  }
  return [...found].map(([url, title]) => {
    const row = { id: pullRequestLabel(url), title, url };
    const governed = subtree.find((item) => item.delivery?.pull_request_url === url)?.delivery;
    const observed = reports.find((report) => report.pull_request_url === url)?.pull_request_external_state;
    if (governed) {
      const as = governed.merged_as ? ` as ${gitHubActorLabel(governed.merged_as)}` : '';
      return { ...row, status: 'Merged', detail: `merged by ${governed.merged_by}${as} on ${day(governed.merged_at)}` };
    }
    if (!observed) return { ...row, status: 'Published', detail: 'GitHub state not observed' };
    const status = observed.merged ? 'Merged'
      : observed.state === 'closed' ? 'Closed' : observed.draft ? 'Draft' : 'Open';
    return { ...row, status, detail: `observed on GitHub ${when(observed.observed_at)}` };
  });
}

function activity(subtree: Objective[], loaded: LoadedEvidence): NonNullable<ObjectiveDetails['activity']> {
  const titles = new Map(subtree.map((item) => [item.id, item.title]));
  const title = (id: string) => titles.get(id) ?? id.slice(0, 8);
  const events: { at: string; text: string }[] = [];
  for (const plan of readable(loaded.plans).flat()) {
    const subject = `plan revision ${plan.revision} for ${title(plan.objective_id)}`;
    events.push({ at: plan.created_at, text: `${plan.created_by || 'Zenchron'} proposed ${subject}` });
    const approver = plan.approved_by || plan.auto_approved_by;
    if (plan.approved_at) events.push({ at: plan.approved_at, text: `${approver || 'Zenchron'} approved ${subject}` });
  }
  for (const graph of readable(loaded.graphs)) {
    const subject = title(graph.objective_id);
    events.push({ at: graph.created_at, text: `${graph.created_by || 'Zenchron'} started a WorkGraph for ${subject}` });
    if (finishedGraphStates.has(graph.status)) {
      events.push({ at: graph.updated_at, text: `WorkGraph for ${subject} ${graph.status}` });
    }
    for (const message of graph.messages) events.push({ at: message.created_at, text: messageText(message, subject) });
  }
  for (const report of readable(loaded.reports)) {
    const authority = report.publication_authority;
    if (!authority) continue;
    events.push({ at: authority.at, text: `${authority.by} authorized publication for ${title(report.objective_id)}` });
  }
  for (const item of subtree) {
    if (item.delivery) {
      const label = pullRequestLabel(item.delivery.pull_request_url);
      const text = `${item.delivery.merged_by} merged ${label} for ${item.title}`;
      events.push({ at: item.delivery.merged_at, text });
    }
    if (!item.acceptance) continue;
    events.push({ at: item.acceptance.accepted_at, text: `${item.acceptance.accepted_by} accepted ${item.title}` });
  }
  return events.filter((event) => !Number.isNaN(Date.parse(event.at)))
    .sort((a, b) => Date.parse(b.at) - Date.parse(a.at))
    .slice(0, activityLimit).map((event) => ({ text: event.text, time: when(event.at), at: event.at }));
}

function graphLine(outcome: Read<WorkGraph> | undefined) {
  if (outcome?.status === 'forbidden') return ' · WorkGraph not visible to you';
  if (outcome?.status === 'missing') return ' · WorkGraph no longer exists';
  if (outcome?.status !== 'ok') return '';
  const graph = outcome.data;
  const finished = finishedGraphStates.has(graph.status) ? ` · finished ${day(graph.updated_at)}` : '';
  return ` · WorkGraph ${graph.status} · started ${day(graph.created_at)}${finished}`;
}

function planLines(subtree: Objective[], loaded: LoadedEvidence) {
  return subtree.flatMap((item) => {
    const outcome = loaded.plans.get(item.id);
    if (outcome?.status === 'forbidden') return [`${item.title}: plan not visible to you`];
    const plans = outcome?.status === 'ok' ? outcome.data : [];
    const plan = plans.reduce<ObjectivePlan | undefined>(
      (latest, candidate) => !latest || candidate.revision > latest.revision ? candidate : latest, undefined);
    // A parent Objective is delivered through its Tasks' plans; its own empty plan list is not news.
    if (!plan) return item.id === subtree[0].id && subtree.length > 1 ? [] : [`${item.title}: no plan proposed`];
    const approval = plan.approved_by || plan.auto_approved_by;
    const graph = plan.graph_id ? loaded.graphs.get(plan.graph_id) : undefined;
    const approved = approval ? ` by ${approval}` : '';
    return [`${item.title}: plan revision ${plan.revision} ${plan.status}${approved}${graphLine(graph)}`];
  });
}

function requirementRow(ref: Objective['requirement_refs'][number], story: Read<Story> | undefined) {
  const base = { key: `${ref.story_id}/${ref.requirement_id}/${ref.revision}`, revision: ref.revision, items: [] };
  if (story?.status === 'forbidden') {
    return { ...base, story: ref.story_id.slice(0, 8), visible: false, current: undefined,
      statement: 'Story not visible to you', criteria: [] };
  }
  if (story?.status !== 'ok') {
    return { ...base, story: ref.story_id.slice(0, 8), visible: true, current: undefined,
      statement: 'Story no longer exists', criteria: [] };
  }
  const requirement = story.data.requirements.find((candidate) => candidate.id === ref.requirement_id);
  const pinned = requirement?.revisions.find((revision) => revision.revision === ref.revision);
  return { ...base, story: story.data.title, visible: true, current: requirement?.effective_revision,
    statement: pinned?.statement ?? 'Revision no longer recorded in the story',
    criteria: pinned?.acceptance_criteria ?? [] };
}

function requirements(subtree: Objective[], stories: LoadedEvidence['stories']): RequirementEvidence[] {
  const rows = new Map<string, RequirementEvidence>();
  for (const item of subtree) {
    for (const ref of item.requirement_refs) {
      const key = `${ref.story_id}/${ref.requirement_id}/${ref.revision}`;
      const row = rows.get(key) ?? requirementRow(ref, stories.get(ref.story_id));
      row.items.push({ title: item.title, accepted: Boolean(item.acceptance), inherited: item.id !== subtree[0].id });
      rows.set(key, row);
    }
  }
  return [...rows.values()];
}

function childProgress(item: Objective, items: Objective[], loaded: LoadedEvidence | undefined) {
  const children = items.filter((other) => other.parent_id === item.id);
  if (!children.length) return {};
  const graphs = loaded ? readable(loaded.graphs) : [];
  const finished = (child: Objective) => graphs
    .filter((graph) => graph.objective_id === child.id && graph.status === 'completed')
    .map((graph) => graph.updated_at).sort().at(-1);
  const completed = children.filter((child) => child.status === 'completed').length;
  return {
    childProgressSummary: `${completed} of ${children.length} Tasks completed`,
    childProgress: children.map((child) => {
      const completedAt = finished(child);
      const due = child.due_date ? `Due ${day(child.due_date)}` : 'No due date';
      return { title: child.title, progress: child.progress, status: child.status.replace('_', ' '),
        date: completedAt ? `Finished ${day(completedAt)}` : due };
    }),
  };
}

/**
 * What the control plane records about an item and its descendants, read through existing endpoints (#630): plans,
 * WorkGraphs, their delivery reports and the pinned story requirements. Live only; Mock never calls the API.
 */
export function useObjectiveEvidence(item: Objective | undefined, items: Objective[], enabled: boolean):
  Partial<ObjectiveDetails> {
  const subtree = item ? objectiveSubtree(item, items) : [];
  const key = subtree.map((other) => `${other.id}:${other.revision}`).join();
  const query = useQuery({ queryKey: ['objective-evidence', key],
    enabled: enabled && Boolean(item), retry: false, queryFn: () => loadEvidence(subtree) });
  if (!enabled || !item) return {};
  const pending = { loading: query.isLoading, error: query.isError ? query.error.message : '',
    retry: () => void query.refetch() };
  if (!query.data) return { pending, ...childProgress(item, items, undefined) };
  const loaded = query.data;
  return {
    pending,
    // Records the reader may not see: plans, WorkGraphs and reports answered 403.
    hiddenRecords: count(loaded.plans, 'forbidden') + count(loaded.graphs, 'forbidden')
      + count(loaded.reports, 'forbidden'),
    // A plan list answered 404 is an item with no plans and is said on its own line. A report is read only for a
    // WorkGraph that was just read, and the server builds it from that graph, so its 404 means the graph went away:
    // counted like a missing WorkGraph.
    missingRecords: count(loaded.graphs, 'missing') + count(loaded.reports, 'missing'),
    // Only WorkGraphs give finish dates.
    finishDatesHidden: count(loaded.graphs, 'forbidden'),
    finishDatesMissing: count(loaded.graphs, 'missing'),
    relatedPullRequests: pullRequests(subtree, loaded),
    activity: activity(subtree, loaded),
    taskPlans: planLines(subtree, loaded),
    requirements: requirements(subtree, loaded.stories),
    ...childProgress(item, items, loaded),
  };
}
