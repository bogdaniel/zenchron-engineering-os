import { useQuery } from '@tanstack/react-query';
import type { z } from 'zod';
import { reportSchema } from './ObjectiveDeliveryReport';
import { plansSchema, workGraphSchema } from './orchestration';
import type { GraphMessage, ObjectivePlan, WorkGraph } from './orchestration';
import { storySchema } from './storiesData';
import type { Story } from './storiesData';
import type { ObjectiveDetails, Objective, RequirementEvidence } from './objectivesView';

// ponytail: newest 50 events only; page through the WorkGraph reports when an Objective outgrows this.
const activityLimit = 50;
const finishedGraphStates = new Set(['completed', 'failed', 'cancelled']);

type LoadedEvidence = { plans: ObjectivePlan[]; graphs: WorkGraph[]; stories: Story[];
  reports: { graphID: string; report: z.infer<typeof reportSchema> }[] };

/** The item and every descendant, parents before children. */
export function objectiveSubtree(item: Objective, items: Objective[]) {
  const subtree = [item];
  for (let index = 0; index < subtree.length; index++) {
    subtree.push(...items.filter((other) => other.parent_id === subtree[index].id && !subtree.includes(other)));
  }
  return subtree;
}

const path = (...parts: string[]) => parts.map(encodeURIComponent).join('/');
const requestLimit = 4;

/** A record the reader may not see (403) or that no longer exists (404) is treated as absent. */
async function read<T>(url: string, schema: z.ZodType<T>): Promise<T | undefined> {
  const response = await fetch(url);
  if (response.status === 403 || response.status === 404) return undefined;
  if (!response.ok) throw new Error((await response.text()).trim() || `Request failed (${response.status})`);
  const parsed = schema.safeParse(await response.json());
  if (!parsed.success) throw new Error(`the control plane answered ${new URL(url, location.origin).pathname} with an unexpected shape`);
  return parsed.data;
}

/** Runs fn over items, at most requestLimit at a time, keeping input order. */
async function mapLimited<T, R>(items: T[], fn: (item: T) => Promise<R>): Promise<R[]> {
  const results: R[] = new Array(items.length);
  let next = 0;
  const worker = async () => {
    for (let index = next++; index < items.length; index = next++) results[index] = await fn(items[index]);
  };
  await Promise.all(Array.from({ length: Math.min(requestLimit, items.length) }, worker));
  return results;
}

const present = <T>(values: (T | undefined)[]) => values.filter((value): value is T => value !== undefined);

// ponytail: up to 4 requests at a time, one per item, WorkGraph, report and Story of the subtree; add a server-side
// aggregate endpoint when Objectives routinely hold hundreds of Tasks.
async function loadEvidence(subtree: Objective[]): Promise<LoadedEvidence> {
  const plans = present(await mapLimited(subtree, (item) => read(`/api/v1/objectives/${path(item.id)}/plans`, plansSchema)));
  // Nothing of the subtree is readable: that is a failure of the whole panel, not an empty record.
  if (!plans.length && subtree.length) throw new Error('None of these items\' plans could be read.');
  const graphIDs = [...new Set(plans.flat().map((plan) => plan.graph_id ?? '').filter(Boolean))];
  const storyIDs = [...new Set(subtree.flatMap((item) => item.requirement_refs.map((ref) => ref.story_id)))];
  const graphs = present(await mapLimited(graphIDs, (id) => read(`/api/v1/work-graphs/${path(id)}`, workGraphSchema)));
  const reports = present(await mapLimited(graphs, async (graph) => {
    const report = await read(`/api/v1/work-graphs/${path(graph.id)}/report`, reportSchema);
    return report && { graphID: graph.id, report };
  }));
  const stories = present(await mapLimited(storyIDs, (id) => read(`/api/v1/stories/${path(id)}`, storySchema)));
  return { plans: plans.flat(), graphs, reports, stories };
}

const when = (value: string) => new Date(value).toLocaleString('en-US', { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' });
const day = (value: string) => new Date(value).toLocaleDateString('en-US', { month: 'short', day: 'numeric', year: 'numeric' });
const clip = (text: string) => text.length > 140 ? `${text.slice(0, 139)}…` : text;

function pullRequestLabel(url: string) {
  const number = /\/pull\/(\d+)/.exec(url)?.[1];
  return number ? `#${number}` : url;
}

function messageText(message: GraphMessage, title: string) {
  const subject = clip(message.title || message.body || '');
  switch (message.type) {
    case 'handoff': return `${message.from} handed off on ${title}${subject && `: ${subject}`}`;
    case 'finding': return `${message.from} raised a${message.severity ? ` ${message.severity}` : ''} finding on ${title}${subject && `: ${subject}`}`;
    case 'decision_request': return `${message.from} asked for a decision on ${title}${subject && `: ${subject}`}`;
    case 'decision_resolution': return `${message.by || message.from} decided on ${title}${subject && `: ${subject}`}`;
    case 'collaboration_request': return `${message.from} asked for collaboration on ${title}${subject && `: ${subject}`}`;
    default: return `${message.from} updated ${title}${subject && `: ${subject}`}`;
  }
}

function pullRequests(subtree: Objective[], loaded: LoadedEvidence): NonNullable<ObjectiveDetails['relatedPullRequests']> {
  const titles = new Map(subtree.map((item) => [item.id, item.title]));
  const found = new Map<string, string>();
  for (const graph of loaded.graphs) {
    for (const unit of graph.units) if (unit.pull_request_url) found.set(unit.pull_request_url, titles.get(graph.objective_id) ?? graph.objective_title);
  }
  for (const { report } of loaded.reports) if (report.pull_request_url) found.set(report.pull_request_url, titles.get(report.objective_id) ?? report.objective_title);
  for (const item of subtree) if (item.delivery?.pull_request_url) found.set(item.delivery.pull_request_url, item.title);
  return [...found].map(([url, title]) => {
    const governed = subtree.find((item) => item.delivery?.pull_request_url === url)?.delivery;
    const observed = loaded.reports.find(({ report }) => report.pull_request_url === url)?.report.pull_request_external_state;
    if (governed) return { id: pullRequestLabel(url), title, url, status: 'Merged',
      detail: `merged by ${governed.merged_by} on ${day(governed.merged_at)}` };
    if (!observed) return { id: pullRequestLabel(url), title, url, status: 'Published', detail: 'GitHub state not observed' };
    const status = observed.merged ? 'Merged' : observed.state === 'closed' ? 'Closed' : observed.draft ? 'Draft' : 'Open';
    return { id: pullRequestLabel(url), title, url, status, detail: `observed on GitHub ${when(observed.observed_at)}` };
  });
}

function activity(subtree: Objective[], loaded: LoadedEvidence): NonNullable<ObjectiveDetails['activity']> {
  const titles = new Map(subtree.map((item) => [item.id, item.title]));
  const title = (id: string) => titles.get(id) ?? id.slice(0, 8);
  const events: { at: string; text: string }[] = [];
  for (const plan of loaded.plans) {
    events.push({ at: plan.created_at, text: `${plan.created_by || 'Zenchron'} proposed plan revision ${plan.revision} for ${title(plan.objective_id)}` });
    const approver = plan.approved_by || plan.auto_approved_by;
    if (plan.approved_at) events.push({ at: plan.approved_at, text: `${approver || 'Zenchron'} approved plan revision ${plan.revision} for ${title(plan.objective_id)}` });
  }
  for (const graph of loaded.graphs) {
    events.push({ at: graph.created_at, text: `${graph.created_by || 'Zenchron'} started a WorkGraph for ${title(graph.objective_id)}` });
    if (finishedGraphStates.has(graph.status)) events.push({ at: graph.updated_at, text: `WorkGraph for ${title(graph.objective_id)} ${graph.status}` });
    for (const message of graph.messages) events.push({ at: message.created_at, text: messageText(message, title(graph.objective_id)) });
  }
  for (const { report } of loaded.reports) {
    const authority = report.publication_authority;
    if (authority) events.push({ at: authority.at, text: `${authority.by} authorized publication for ${title(report.objective_id)}` });
  }
  for (const item of subtree) {
    if (item.delivery) events.push({ at: item.delivery.merged_at, text: `${item.delivery.merged_by} merged ${pullRequestLabel(item.delivery.pull_request_url)} for ${item.title}` });
    if (item.acceptance) events.push({ at: item.acceptance.accepted_at, text: `${item.acceptance.accepted_by} accepted ${item.title}` });
  }
  return events.filter((event) => !Number.isNaN(Date.parse(event.at))).sort((a, b) => Date.parse(b.at) - Date.parse(a.at))
    .slice(0, activityLimit).map((event) => ({ text: event.text, time: when(event.at), at: event.at }));
}

function planLines(subtree: Objective[], loaded: LoadedEvidence) {
  return subtree.flatMap((item) => {
    const plan = loaded.plans.filter((candidate) => candidate.objective_id === item.id)
      .reduce<ObjectivePlan | undefined>((latest, candidate) => !latest || candidate.revision > latest.revision ? candidate : latest, undefined);
    if (!plan) return item.id === subtree[0].id && subtree.length > 1 ? [] : [`${item.title}: no plan proposed`];
    const graph = loaded.graphs.find((candidate) => candidate.id === plan.graph_id);
    const approval = plan.approved_by || plan.auto_approved_by;
    return [`${item.title}: plan revision ${plan.revision} ${plan.status}${approval ? ` by ${approval}` : ''}${graph
      ? ` · WorkGraph ${graph.status} · started ${day(graph.created_at)}${finishedGraphStates.has(graph.status) ? ` · finished ${day(graph.updated_at)}` : ''}`
      : ''}`];
  });
}

function requirements(subtree: Objective[], stories: Story[]): RequirementEvidence[] {
  const rows = new Map<string, RequirementEvidence>();
  for (const item of subtree) {
    for (const ref of item.requirement_refs) {
      const story = stories.find((candidate) => candidate.id === ref.story_id);
      const requirement = story?.requirements.find((candidate) => candidate.id === ref.requirement_id);
      const pinned = requirement?.revisions.find((revision) => revision.revision === ref.revision);
      const key = `${ref.story_id}/${ref.requirement_id}/${ref.revision}`;
      const row = rows.get(key) ?? { key, story: story?.title ?? ref.story_id.slice(0, 8), revision: ref.revision,
        current: requirement?.effective_revision ?? 0, statement: pinned?.statement ?? 'Revision no longer recorded in the story',
        criteria: pinned?.acceptance_criteria ?? [], items: [] };
      row.items.push({ title: item.title, accepted: Boolean(item.acceptance), inherited: item.id !== subtree[0].id });
      rows.set(key, row);
    }
  }
  return [...rows.values()];
}

function childProgress(item: Objective, items: Objective[], loaded: LoadedEvidence | undefined) {
  const children = items.filter((other) => other.parent_id === item.id);
  if (!children.length) return {};
  const finished = (child: Objective) => loaded?.graphs.filter((graph) => graph.objective_id === child.id && graph.status === 'completed')
    .map((graph) => graph.updated_at).sort().at(-1);
  return {
    childProgressSummary: `${children.filter((child) => child.status === 'completed').length} of ${children.length} Tasks completed`,
    childProgress: children.map((child) => {
      const completedAt = finished(child);
      return { title: child.title, progress: child.progress, status: child.status.replace('_', ' '),
        date: completedAt ? `Finished ${day(completedAt)}` : child.due_date ? `Due ${day(child.due_date)}` : 'No due date' };
    }),
  };
}

/**
 * What the control plane records about an item and its descendants, read through existing endpoints (#630): plans,
 * WorkGraphs, their delivery reports and the pinned story requirements. Live only; Mock never calls the API.
 */
export function useObjectiveEvidence(item: Objective | undefined, items: Objective[], enabled: boolean): Partial<ObjectiveDetails> {
  const subtree = item ? objectiveSubtree(item, items) : [];
  const query = useQuery({ queryKey: ['objective-evidence', subtree.map((other) => `${other.id}:${other.revision}`).join()],
    enabled: enabled && Boolean(item), retry: false, queryFn: () => loadEvidence(subtree) });
  if (!enabled || !item) return {};
  const pending = { loading: query.isLoading, error: query.isError ? query.error.message : '', retry: () => void query.refetch() };
  if (!query.data) return { pending, ...childProgress(item, items, undefined) };
  return {
    pending,
    relatedPullRequests: pullRequests(subtree, query.data),
    activity: activity(subtree, query.data),
    taskPlans: planLines(subtree, query.data),
    requirements: requirements(subtree, query.data.stories),
    ...childProgress(item, items, query.data),
  };
}
