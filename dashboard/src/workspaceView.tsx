import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { monthlyBudgetMetric } from './productBudget';
import { z } from 'zod';
import { loadAgents, loadPersonas } from './agentsData';
import type { AgentRun } from './agentsData';
import { profileReadiness } from './agentReadiness';
import { livePageHref } from './livePageHref';
import type { RunWorker } from './agentRunQueue';
import type { Objective } from './objectives';
import { loadProducts, productSchema } from './productEditor';
import type { Product, ProductInput } from './productEditor';
import type { Project } from './projects';
import { loadWorkflows } from './workflowModel';

/** Shown in place of a card's rows: an empty state, a loading line, or (with `alert`) a failed request. */
export type WorkspaceNote = { text: string; alert?: boolean };
export type WorkspaceProduct = { id: string; name: string; summary: string; state: string; healthy: boolean; icon: string };
export type WorkspaceRoadmapRow = {
  name: string; status: string; tone: string; detail?: string; bar?: { left: string; width: string };
};
export type WorkspaceObjectiveRow = { title: string; detail?: string; progress: number; done: boolean; href?: string };
export type WorkspaceRepositoryRow = { name: string; detail?: string; branch: string };
export type WorkspaceStatusRow = { name: string; state: string; detail?: string; href?: string; note?: string };
export type WorkspaceHistoryRow = { id: string; title: string; state: string; detail: string; href: string };
export type WorkspaceConfigurationRow = {
  revision: number; name: string; description: string; repositories: string; workflow: string;
  changedBy: string; changedAt: string; current: boolean; redacted: boolean;
};
export type WorkspaceKnowledgeRow = {
  id: string; revision: number; scope: 'product' | 'organization'; content: string; objectiveID?: string;
  graphID?: string; planHash?: string; messageID?: string; runID?: string; unit?: string; candidate?: string;
  createdBy?: string; createdAt: string;
  promotedBy?: string; sourceUnavailable: boolean;
  // #824, #838: a withdrawn entry stays recorded; kind absent on older withdrawals means correction.
  withdrawal?: { reason: string; kind: 'correction' | 'security'; by: string; at: string };
};

/** Display values for the selected product, in the same shape for Mock and Live. */
export type WorkspaceView = {
  name: string;
  description: string;
  status: { label: string; healthy: boolean };
  facts: string[];
  metrics: {
    health: { value: string; badge: string; healthy: boolean; trend?: string };
    initiatives: { label: string; value: string; delta?: string; caption?: string; trend?: string };
    delivery: { value: string; caption: string; delta?: string; bars?: number[] };
    decisions: { value: string; detail: string };
  };
  roadmap: {
    quarters: string[];
    labels: { text: string; today?: boolean }[];
    /** Horizontal position of today on the track; absent when today is outside the quarters shown. */
    todayAt?: string;
    rows: WorkspaceRoadmapRow[];
    note?: WorkspaceNote;
  };
  objectives: {
    title: string; rows: WorkspaceObjectiveRow[]; note?: WorkspaceNote;
    allTitle: string; allRows: WorkspaceObjectiveRow[]; allNote?: WorkspaceNote;
  };
  repositories: {
    title: string; rows: WorkspaceRepositoryRow[]; more?: string; allRows: WorkspaceRepositoryRow[]; note?: WorkspaceNote;
  };
  workflows: {
    title: string; rows: WorkspaceStatusRow[]; note?: WorkspaceNote;
    templatesTitle: string; templateRows: WorkspaceStatusRow[]; templatesNote?: WorkspaceNote;
  };
  files: { rows: [name: string, count: string][]; note?: WorkspaceNote;
    /** Live design references at exact commits (#558). */
    references?: { id: string; title: string; detail: string; href: string; available: boolean }[] };
  stakeholders: {
    title: string; rows: { name: string; role: string; avatar?: string }[]; more?: string; manageNote: string;
    note?: WorkspaceNote;
  };
  releases: { rows: { name: string; state: string; version: string; progress: number; tone: string }[]; note?: WorkspaceNote };
  decisions: { rows: { name: string; state: string; time?: string; href?: string }[]; note?: WorkspaceNote };
  history: { rows: WorkspaceHistoryRow[]; note?: WorkspaceNote; warning?: WorkspaceNote };
  configurationHistory: { rows: WorkspaceConfigurationRow[]; complete: boolean; note?: WorkspaceNote };
  knowledge: { rows: WorkspaceKnowledgeRow[]; productRevision: number; organizationRevision: number; note?: WorkspaceNote };
  delivery: {
    ranges: string[];
    metrics: (range: string) => [label: string, value: string, delta: string][];
    chart?: { label: string; points: [x: number, y: number][]; dates: string[] };
    note?: WorkspaceNote;
  };
};

export type WorkspaceEditable = Pick<Product, 'id' | 'name' | 'description' | 'repository_ids' | 'default_workflow_id'
  | 'monthly_budget_cents' | 'workflow_history'>;

/** Everything the Product Workspace layout needs. Operations a mode cannot perform are absent. */
export type WorkspaceSource = {
  products: WorkspaceProduct[];
  /** Why the directory has no product rows. */
  directoryNote?: WorkspaceNote;
  statuses: string[];
  view: (productID: string | undefined, quarter: string | undefined) => WorkspaceView;
  favorites: string[];
  toggleFavorite?: (productID: string) => void;
  editable: (productID: string) => WorkspaceEditable | undefined;
  /** Repositories the editor can link; absent where links cannot be stored, with `editorNote` as the reason. */
  repositories?: Project[];
  editorNote?: string;
  saveProduct: (input: ProductInput, productID?: string) => Promise<{ id: string }>;
  saving: boolean;
  /** Removes a product from the catalog by archiving it; absent where products are not stored (Mock). */
  removeProduct?: (productID: string) => Promise<void>;
  shareNote: string;
};

export interface WorkspaceFacts {
  projects: Project[] | undefined;
  objectives: Objective[] | undefined;
  projectsLoading: boolean;
  projectsError: boolean;
  objectivesLoading: boolean;
  objectivesError: boolean;
  workers?: RunWorker[];
  workersLoading?: boolean;
  agentRuns?: AgentRun[];
  agentRunsLoading?: boolean;
  agentRunsError?: boolean;
}

const unavailable = 'Unavailable';
// Short enough to sit beside a product name in the 250px directory.
const noRepositories = 'No repos';
const roadmapQuarterCount = 5;
const overviewRowLimit = 4;
const openObjectiveLimit = 5;
const statusTones: Record<Objective['status'], string> = {
  on_track: 'green', in_progress: 'purple', at_risk: 'amber', blocked: 'red', completed: 'teal',
};
const missing = (what: string): WorkspaceNote => ({ text: `${unavailable}: ${what}` });
const failed = (text: string): WorkspaceNote => ({ text, alert: true });
const environmentSchema = z.object({
  product_id: z.string(),
  configuration_revision: z.number().int().nonnegative().optional(),
  configuration_history_complete: z.boolean().optional(),
  configuration_history: z.array(z.object({ revision: z.number().int().positive(), name: z.string(), description: z.string(),
    repository_ids: z.array(z.string()), default_workflow_id: z.string().optional(),
    monthly_budget_cents: z.number().int().nonnegative().optional(), changed_by: z.string().optional(),
    changed_at: z.string().datetime(), repositories_redacted: z.boolean().optional() })).optional(),
  knowledge_revision: z.number().int().nonnegative().optional(),
  organization_knowledge_revision: z.number().int().nonnegative().optional(),
  knowledge: z.array(z.object({ id: z.string(), revision: z.number().int().positive(),
    scope: z.enum(['product', 'organization']), content: z.string(), objective_id: z.string().optional(),
    graph_id: z.string().optional(), plan_hash: z.string().optional(), message_id: z.string().optional(),
    run_id: z.string().optional(), unit: z.string().optional(), candidate: z.string().optional(),
    created_by: z.string().optional(), created_at: z.string().datetime(),
    promoted_by: z.string().optional(), source_unavailable: z.boolean().optional(),
    withdrawal: z.object({ reason: z.string(), kind: z.enum(['correction', 'security']).optional(), by: z.string(),
      at: z.string() }).optional() })).optional(),
  objectives: z.array(z.object({ graph_id: z.string().optional(), graph_status: z.string().optional(),
    findings: z.number().int().nonnegative().optional(), handoffs: z.number().int().nonnegative().optional(),
    pull_request_url: z.string().optional() })),
  decisions: z.array(z.object({ graph_id: z.string().optional(), graph_status: z.string().optional(), message_id: z.string().optional(),
    objective_id: z.string(), question: z.string(), resolved_by: z.string().optional() })),
  history: z.array(z.object({ id: z.string(), objective_id: z.string(), plan_revision: z.number().int().nonnegative(),
    plan_hash: z.string(), product_configuration_revision: z.number().int().nonnegative().optional(),
    workflow_id: z.string().optional(), workflow_version: z.number().int().nonnegative().optional(),
    workflow_mode: z.string().optional(), assignments: z.array(z.object({ unit: z.string(), agent_id: z.string(),
      profile_version: z.number().int().nonnegative(), persona_id: z.string().optional(),
      persona_version: z.number().int().nonnegative().optional() })), revision: z.number().int().nonnegative(), status: z.string(),
    created_at: z.string().datetime(), updated_at: z.string().datetime(), run_ids: z.array(z.string()),
    handoffs: z.number().int().nonnegative(), findings: z.number().int().nonnegative(),
    approved_by: z.string().optional(), auto_approved_by: z.string().optional() })),
  history_warning: z.string().optional(),
});
type WorkspaceEnvironment = z.infer<typeof environmentSchema>;

async function loadEnvironment(productID: string): Promise<WorkspaceEnvironment> {
  const response = await fetch(`/api/v1/products/${encodeURIComponent(productID)}/environment`);
  if (!response.ok) throw new Error(`Could not load product execution (${response.status})`);
  const environment = environmentSchema.parse(await response.json());
  if (environment.product_id !== productID) throw new Error('Product execution response does not match the selected product');
  return environment;
}

const productTeamSchema = z.object({ available: z.boolean(), reason: z.string().default(''), note: z.string(),
  members: z.array(z.object({ login: z.string(), repositories: z.array(z.string()), administrator: z.boolean() })) });
type ProductTeam = z.infer<typeof productTeamSchema>;
const designReferencesSchema = z.array(z.object({ id: z.string(), title: z.string(), repository: z.string(), path: z.string(),
  commit: z.string(), available: z.boolean(), decision_entry_id: z.string().optional() }));
type DesignReference = z.infer<typeof designReferencesSchema>[number];

/** WorkGraphs started per week over the last 8 weeks, as the delivery chart; undefined when none started in that window. */
export function weeklyStartsChart(createdAt: string[], now: Date): { chart?: { label: string; points: [number, number][]; dates: string[] }; total: number } {
  const week = 7 * 24 * 60 * 60 * 1000;
  const end = now.getTime();
  const counts = Array.from({ length: 8 }, () => 0);
  for (const value of createdAt) {
    const age = end - new Date(value).getTime();
    const bucket = 7 - Math.floor(age / week);
    if (age >= 0 && bucket >= 0 && bucket < 8) counts[bucket] += 1;
  }
  const total = counts.reduce((sum, count) => sum + count, 0);
  if (!total) return { total };
  const max = Math.max(...counts);
  const format = new Intl.DateTimeFormat('en-US', { month: 'short', day: 'numeric' });
  return { total, chart: { label: `WorkGraphs started per week, last 8 weeks: ${counts.join(', ')}`,
    points: counts.map((count, index) => [Math.round(1 + index * 148 / 7), Math.round(72 - count / max * 62)] as [number, number]),
    dates: counts.map((_, index) => format.format(new Date(end - (7 - index) * week))) } };
}

function statusLabel(status: string) {
  const text = status.replace('_', ' ');
  return text.charAt(0).toUpperCase() + text.slice(1);
}

function objectiveDate(value: string) {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(value)) return null;
  const date = new Date(`${value}T00:00:00Z`);
  return Number.isFinite(date.getTime()) && date.toISOString().slice(0, 10) === value ? date : null;
}

// Quarters are numbered year * 4 + quarter so that consecutive quarters are consecutive integers.
const quarterOf = (date: Date) => date.getUTCFullYear() * 4 + Math.floor(date.getUTCMonth() / 3);
const quarterStart = (quarter: number) => Date.UTC(Math.floor(quarter / 4), (quarter % 4) * 3, 1);
const quarterLabel = (quarter: number) => `Q${(quarter % 4) + 1} ’${String(Math.floor(quarter / 4)).slice(-2)}`;
const percent = (value: number) => `${Math.round(value * 1000) / 10}%`;

function productHealth(product: Product, projects: Project[] | undefined) {
  const linked = projects?.filter((project) => product.repository_ids.includes(project.id)) ?? [];
  const online = linked.filter((project) => project.worker_status === 'online').length;
  const label = product.repository_ids.length === 0 ? noRepositories
    : online ? 'Healthy' : linked.length ? 'Offline' : unavailable;
  return { label, online, total: product.repository_ids.length, healthy: online > 0 };
}

function liveRoadmap(objectives: Objective[], quarter: string | undefined, now: number): Pick<WorkspaceView['roadmap'],
  'quarters' | 'labels' | 'todayAt' | 'rows'> {
  const dated = objectives
    .map((objective) => ({ objective, due: objectiveDate(objective.due_date) }))
    .filter((item): item is { objective: Objective; due: Date } => item.due !== null)
    .sort((a, b) => a.due.getTime() - b.due.getTime());
  if (!dated.length) return { quarters: [], labels: [], rows: [] };

  const firstQuarter = quarterOf(dated[0].due);
  const quarterIDs = Array.from({ length: quarterOf(dated.at(-1)!.due) - firstQuarter + 1 }, (_, index) => firstQuarter + index);
  const from = quarterIDs.find((id) => quarterLabel(id) === quarter) ?? firstQuarter;
  const start = quarterStart(from);
  const end = quarterStart(from + roadmapQuarterCount);
  const position = (time: number) => (Math.min(Math.max(time, start), end) - start) / (end - start);
  return {
    quarters: quarterIDs.map(quarterLabel),
    labels: Array.from({ length: roadmapQuarterCount }, (_, index) => ({ text: quarterLabel(from + index) })),
    todayAt: now >= start && now < end ? percent(position(now)) : undefined,
    rows: dated.filter(({ due }) => due.getTime() >= start).slice(0, overviewRowLimit).map(({ objective, due }) => {
      // The bar runs from when the objective was recorded to its due date; no start estimate is implied.
      const created = Date.parse(objective.created_at);
      const right = position(due.getTime());
      const left = Math.min(Number.isFinite(created) ? position(created) : right, right);
      const dueText = due.toLocaleDateString(undefined, { month: 'short', day: 'numeric', year: 'numeric', timeZone: 'UTC' });
      return {
        name: objective.title,
        status: statusLabel(objective.status),
        tone: statusTones[objective.status],
        detail: `Due ${dueText} · ${objective.progress}%`,
        // ponytail: bars under 3% of the track are widened to stay visible; drop when rows get their own scale
        bar: { left: percent(Math.min(left, 0.97)), width: percent(Math.max(right - left, 0.03)) },
      };
    }),
  };
}

function liveView(product: Product | undefined, quarter: string | undefined, facts: WorkspaceFacts, definitions: {
  workflows: WorkspaceStatusRow[]; workflowsNote?: WorkspaceNote; agents: WorkspaceStatusRow[];
  team?: ProductTeam; teamNote?: WorkspaceNote;
  designReferences?: DesignReference[]; designNote?: WorkspaceNote;
}, environment: WorkspaceEnvironment | undefined, environmentNote: WorkspaceNote | undefined): WorkspaceView {
  const { projects, objectives, projectsLoading, projectsError, objectivesLoading, objectivesError } = facts;
  const health = product ? productHealth(product, projects) : { label: unavailable, online: 0, total: 0, healthy: false };
  const productObjectives = objectives?.filter((objective) => objective.product_id === product?.id) ?? [];
  const openObjectives = productObjectives.filter((objective) => objective.status !== 'completed');
  const objectiveRow = (objective: Objective): WorkspaceObjectiveRow => ({
    title: objective.title,
    href: livePageHref('objectives', { objective: objective.id, tab: 'plan' }),
    detail: `${statusLabel(objective.status)} · ${objective.owner || 'No owner'}`,
    progress: objective.progress,
    done: objective.status === 'completed',
  });
  const objectivesPending = objectivesError ? failed('Objective data unavailable.')
    : objectivesLoading ? { text: 'Loading objectives…' } : undefined;
  const roadmap = liveRoadmap(productObjectives, quarter, Date.now());
  const repositoryRows = product?.repository_ids.map((id): WorkspaceRepositoryRow => {
    const project = projects?.find((item) => item.id === id);
    if (!project) {
      return { name: `Unavailable repository · ${id.slice(0, 8)}`, detail: 'Worker has not reported this checkout', branch: 'unavailable' };
    }
    return { name: project.name, detail: `${project.worker_name} · ${project.worker_status}`, branch: project.branch || 'Unknown branch' };
  }) ?? [];
  const hiddenRepositories = repositoryRows.length - overviewRowLimit;
  const templateRows = [...definitions.workflows, ...definitions.agents];
  const graphCount = environment?.objectives.filter((item) => item.graph_id).length ?? 0;
  const pullRequestCount = environment?.objectives.filter((item) => item.pull_request_url).length ?? 0;
  const pendingDecisions = environment?.decisions.filter((item) => !item.resolved_by && item.graph_status !== 'cancelled').length ?? 0;
  const findingCount = environment?.objectives.reduce((count, item) => count + (item.findings ?? 0), 0) ?? 0;
  const handoffCount = environment?.objectives.reduce((count, item) => count + (item.handoffs ?? 0), 0) ?? 0;

  const { chart: startsChart } = weeklyStartsChart(environment?.history.map((item) => item.created_at) ?? [], new Date());
  return {
    name: product?.name ?? 'No product selected',
    description: product?.description || 'Group repositories and view current engineering work.',
    status: { label: health.label, healthy: health.healthy },
    facts: product ? ['Product', `${health.online} of ${health.total} repositories online`,
      `Updated ${new Date(product.updated_at).toLocaleDateString(undefined, { month: 'short', day: 'numeric', year: 'numeric' })}`]
      : ['Product'],
    metrics: {
      health: { value: product ? `${health.online} of ${health.total}` : unavailable,
        badge: health.healthy ? '✓ Healthy' : product ? health.label : 'No product selected', healthy: health.healthy },
      initiatives: { label: 'Open Objectives', caption: 'Assigned to this product',
        value: objectivesLoading ? 'Loading' : objectivesError ? unavailable : String(openObjectives.length) },
      delivery: { value: environment ? String(pullRequestCount) : unavailable, caption: 'Observed feature PR links' },
      decisions: { value: environment ? String(pendingDecisions) : unavailable, detail: 'Pending in current WorkGraphs' },
    },
    roadmap: { ...roadmap,
      note: objectivesError ? failed('Objective roadmap unavailable.')
        : objectivesLoading ? { text: 'Loading objective roadmap…' }
        : !product ? { text: 'Add a product and link dated objectives to see a roadmap.' }
        : roadmap.quarters.length ? undefined : { text: 'Add due dates to product objectives to see them on the roadmap.' } },
    objectives: {
      title: objectivesPending ? 'Open Objectives' : `Open Objectives (${openObjectives.length})`,
      rows: openObjectives.slice(0, openObjectiveLimit).map(objectiveRow),
      note: objectivesPending ?? (openObjectives.length ? undefined : { text: 'No open workspace objectives.' }),
      allTitle: objectivesPending ? 'Objectives' : `Objectives (${productObjectives.length})`,
      allRows: productObjectives.map(objectiveRow),
      allNote: objectivesPending ?? (productObjectives.length ? undefined : { text: 'No workspace objectives.' }),
    },
    repositories: {
      title: product ? `Repositories (${repositoryRows.length})` : 'Repositories',
      rows: repositoryRows.slice(0, overviewRowLimit),
      more: hiddenRepositories > 0 ? `+ ${hiddenRepositories} more ${hiddenRepositories === 1 ? 'repository' : 'repositories'}` : undefined,
      allRows: repositoryRows,
      note: !product ? { text: 'Add a product to link repositories.' }
        : projectsError ? failed('Repository inventory unavailable.')
        : projectsLoading ? { text: 'Loading repository inventory…' }
        : repositoryRows.length ? undefined : { text: 'No repositories linked yet.' },
    },
    workflows: {
      // Workflow definitions and agent profiles are workspace-wide; the control plane does not link them to a product.
      title: definitions.workflowsNote ? 'Available Workflows' : `Available Workflows (${definitions.workflows.length})`,
      rows: definitions.workflows.slice(0, overviewRowLimit),
      note: definitions.workflowsNote ?? (definitions.workflows.length ? undefined : { text: 'No workflow definitions saved.' }),
      templatesTitle: `Workflows and Agent Profiles (${templateRows.length})`,
      templateRows,
      templatesNote: definitions.workflowsNote ?? (templateRows.length ? undefined : { text: 'No definitions saved.' }),
    },
    // #558: design documents committed to the product's repositories at exact commits; no previews are invented.
    files: { rows: [], references: definitions.designReferences?.map((reference) => ({ id: reference.id, title: reference.title,
        detail: `${reference.path} @ ${reference.commit.slice(0, 7)}${reference.available ? '' : ' · unavailable'}` +
          (reference.decision_entry_id ? ' · linked to a recorded decision' : ''),
        href: `https://${reference.repository}/blob/${reference.commit}/${reference.path}`, available: reference.available })),
      note: !product ? { text: 'Add a product to see its design references.' } : definitions.designNote
        ?? (definitions.designReferences?.length ? undefined
          : { text: 'No design references yet. Reference a document committed to a product repository at an exact commit.' }) },
    // #560: references to identities the access policy grants product repositories; never action authority.
    stakeholders: { title: definitions.team?.available ? `Stakeholders (${definitions.team.members.length})` : 'Stakeholders',
      rows: definitions.team?.members.map((member) => ({ name: member.login,
        role: member.administrator ? 'Policy administrator' : `Repository access · ${member.repositories.length}` })) ?? [],
      note: !product ? { text: 'Add a product to see who has access to it.' } : definitions.teamNote ?? (definitions.team && !definitions.team.available
        ? { text: definitions.team.reason || 'No verified identities.' }
        : definitions.team && !definitions.team.members.length ? { text: 'No verified identity has access to this product.' } : undefined),
      manageNote: `Team references come from the access policy and change only through access administration. ${definitions.team?.note ?? ''}` },
    releases: { rows: [], note: missing('release streams are not recorded by the control plane.') },
    decisions: { rows: environment?.decisions.map((item) => ({ name: item.question,
      state: item.resolved_by ? 'Resolved' : item.graph_status === 'cancelled' ? 'Cancelled' : 'Pending',
      href: item.graph_status === 'cancelled' ? undefined : livePageHref('objectives', { objective: item.objective_id, tab: 'plan',
        ...(item.graph_id ? { graph_id: item.graph_id } : {}), ...(item.message_id ? { decision: item.message_id } : {}) }) })) ?? [],
      note: environmentNote ?? (environment?.decisions.length ? undefined : { text: 'No decisions recorded in current WorkGraphs.' }) },
    history: { rows: environment?.history.map((item) => {
      const assignments = item.assignments.map((assignment) =>
        `${assignment.unit}: ${assignment.agent_id} profile v${assignment.profile_version}` +
        (assignment.persona_id ? ` · persona v${assignment.persona_version ?? 'unknown'}` : '')).join('; ');
      const workflow = item.workflow_id ? `${item.workflow_id}${item.workflow_version ? ` v${item.workflow_version}` : ''}${item.workflow_mode ? ` · ${item.workflow_mode}` : ''}` : 'No workflow';
      const title = facts.objectives?.find((objective) => objective.id === item.objective_id)?.title ?? item.objective_id;
      return { id: item.id, title, state: statusLabel(item.status),
        detail: `Plan r${item.plan_revision} · ${item.plan_hash.slice(0, 8)} · Approved by ${item.auto_approved_by
          ? `${item.auto_approved_by}'s delegation` : item.approved_by ?? 'unrecorded'} · Product config r${item.product_configuration_revision ?? 'unknown'}` +
          ` · Graph r${item.revision} · ${workflow}` +
          ` · Runs: ${item.run_ids.join(', ') || 'none'} · Handoffs ${item.handoffs} · Findings ${item.findings}` +
          (assignments ? ` · ${assignments}` : ''),
        href: livePageHref('objectives', { objective: item.objective_id, tab: 'plan', graph_id: item.id }) };
    }) ?? [], warning: !environmentNote && environment?.history_warning ? failed(environment.history_warning) : undefined,
    note: environmentNote ?? (environment?.history.length || environment?.history_warning ? undefined
      : { text: 'No WorkGraph history is recorded for this product.' }) },
    configurationHistory: {
      rows: environment?.configuration_history?.map((item) => ({ revision: item.revision, name: item.name,
        description: item.description, repositories: item.repositories_redacted ? `${item.repository_ids.length} visible; others hidden`
          : `${item.repository_ids.length} linked`, workflow: item.default_workflow_id || 'No default workflow',
        changedBy: item.changed_by || 'Actor unrecorded',
        changedAt: new Date(item.changed_at).toLocaleString(), current: item.revision === environment.configuration_revision,
        redacted: item.repositories_redacted ?? false })) ?? [],
      complete: environment?.configuration_history_complete ?? false,
      note: environmentNote ?? (environment?.configuration_history === undefined
        ? { text: 'Configuration revision history is not available from this runtime.' }
        : !environment.configuration_history.length ? { text: 'No product configuration history is recorded.' }
          : environment.configuration_history_complete ? undefined : { text: 'Earlier configuration revisions were not recorded.' }),
    },
    knowledge: {
      rows: environment?.knowledge?.map((item) => ({ id: item.id, revision: item.revision, scope: item.scope,
        content: item.content, objectiveID: item.objective_id, graphID: item.graph_id, messageID: item.message_id,
        planHash: item.plan_hash, runID: item.run_id, unit: item.unit, candidate: item.candidate,
        createdBy: item.created_by, createdAt: item.created_at,
        promotedBy: item.promoted_by, sourceUnavailable: item.source_unavailable ?? false,
        withdrawal: item.withdrawal && { ...item.withdrawal, kind: item.withdrawal.kind ?? 'correction' } })) ?? [],
      productRevision: environment?.knowledge_revision ?? 0,
      organizationRevision: environment?.organization_knowledge_revision ?? 0,
      note: environmentNote ?? (environment?.knowledge === undefined
        ? { text: 'Product knowledge is not available from this runtime.' }
        : environment.knowledge.length ? undefined : { text: 'No product or promoted organization knowledge is recorded.' }),
    },
    // #277: a trend only from recorded WorkGraph start times; completions are not charted because no completion time
    // is recorded, and a guessed one would be fabricated.
    delivery: { ranges: startsChart ? ['Last 8 weeks'] : [], chart: startsChart, metrics: () => [      ['WorkGraphs', String(graphCount), 'current'], ['PR links', String(pullRequestCount), 'observed'],
      ['Findings', String(findingCount), 'recorded'], ['Handoffs', String(handoffCount), 'recorded'],
      monthlyBudgetMetric(product?.monthly_budget_cents,
        environment ? new Set(environment.history.flatMap((item) => item.run_ids)) : undefined,
        facts.agentRunsError || facts.agentRunsLoading ? undefined : facts.agentRuns, new Date()),
    ], note: environmentNote },
  };
}

/**
 * The Live source: products, workflow definitions, and agent profiles from the API, joined with the shell's project
 * and objective queries. Queries are disabled in Mock so the fixtures never touch the control plane.
 */
export function useLiveWorkspace(enabled: boolean, facts: WorkspaceFacts, selectedProductID: string): WorkspaceSource {
  const queryClient = useQueryClient();
  const products = useQuery({ queryKey: ['products'], queryFn: loadProducts, enabled });
  const environmentID = products.data?.find((item) => item.id === selectedProductID)?.id ?? products.data?.[0]?.id;
  const environment = useQuery({ queryKey: ['product-environment', environmentID],
    queryFn: () => loadEnvironment(environmentID!), enabled: enabled && Boolean(environmentID) });
  const workflows = useQuery({ queryKey: ['workflows'], queryFn: loadWorkflows, enabled });
  const agents = useQuery({ queryKey: ['agents'], queryFn: loadAgents, enabled });
  const personas = useQuery({ queryKey: ['personas'], queryFn: loadPersonas, enabled });
  const design = useQuery({ queryKey: ['design-references', environmentID], enabled: enabled && Boolean(environmentID), retry: false,
    queryFn: async () => {
      const response = await fetch(`/api/v1/products/${encodeURIComponent(environmentID!)}/design-references`);
      if (!response.ok) throw new Error(`Could not load design references (${response.status})`);
      return designReferencesSchema.parse(await response.json());
    } });
  const team = useQuery({ queryKey: ['product-team', environmentID], enabled: enabled && Boolean(environmentID), retry: false,
    queryFn: async () => {
      const response = await fetch(`/api/v1/products/${encodeURIComponent(environmentID!)}/team`);
      if (!response.ok) throw new Error(`Could not load the product team (${response.status})`);
      return productTeamSchema.parse(await response.json());
    } });
  const save = useMutation({
    mutationFn: async ({ input, productID }: { input: ProductInput; productID?: string }) => {
      const response = await fetch(productID ? `/api/v1/products/${productID}` : '/api/v1/products', {
        method: productID ? 'PUT' : 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(input),
      });
      if (!response.ok) {
        if (response.status === 409) void queryClient.invalidateQueries({ queryKey: ['products'] });
        throw new Error((await response.text()).trim() || `Could not save product (${response.status})`);
      }
      return productSchema.parse(await response.json());
    },
    onSuccess: async (_product, { productID }) => {
      await queryClient.invalidateQueries({ queryKey: ['products'] });
      if (productID) await queryClient.invalidateQueries({ queryKey: ['product-environment', productID] });
    },
  });
  const definitions = {
    workflows: workflows.data?.map((workflow) => ({ name: workflow.name, state: workflow.status,
      detail: `Workflow v${workflow.version}`, href: livePageHref('workflows', { workflow: workflow.id }) })) ?? [],
    workflowsNote: workflows.isError ? failed('Workflow definitions unavailable.')
      : workflows.isLoading ? { text: 'Loading workflow definitions…' } : undefined,
    agents: agents.isError ? [{ name: 'Agent profiles', state: unavailable }]
      : agents.isLoading ? [{ name: 'Agent profiles', state: 'Loading' }]
      : agents.data?.map((agent) => {
        const persona = personas.data?.find((item) => item.id === agent.persona_id);
        const readiness = personas.isError && agent.persona_id
          ? { label: 'Persona data unavailable', note: 'Could not check the linked persona.' }
          : profileReadiness(agent, facts.workers ?? [], persona, personas.isLoading, false, facts.workersLoading);
        return { name: agent.name, state: readiness.label, note: readiness.note,
          detail: `${persona?.name ?? (agent.persona_id ? 'Persona unavailable' : 'No persona')} · ${agent.provider} · ${agent.model}`,
          href: livePageHref('agents', { profile: agent.id }) };
      }) ?? [],
    team: team.data,
    designReferences: design.data,
    designNote: design.isError ? failed('Design references unavailable.') : design.isLoading ? { text: 'Loading design references…' } : undefined,
    teamNote: team.isError ? failed('Team references unavailable.') : team.isLoading ? { text: 'Loading team references…' } : undefined,
  };

  return {
    products: products.data?.map((product) => {
      const health = productHealth(product, facts.projects);
      return { id: product.id, name: product.name, summary: `${product.repository_ids.length} linked repositories`,
        state: health.label, healthy: health.healthy, icon: 'layers' };
    }) ?? [],
    directoryNote: products.isError ? failed('Product list unavailable.')
      : facts.projectsLoading ? { text: 'Loading worker inventory…' }
      : products.isLoading ? { text: 'Loading products…' }
      : products.data?.length ? undefined : { text: 'No products yet. Add a product to group repositories.' },
    statuses: ['All', 'Healthy', 'Offline', noRepositories, unavailable],
    view: (productID, quarter) => {
      const product = products.data?.find((item) => item.id === productID);
      const selectedEnvironment = !environment.isError && environment.data?.product_id === product?.id
        ? environment.data : undefined;
      const environmentNote = !product ? { text: 'Add a product to see execution evidence.' }
        : environment.isError ? failed('Product execution evidence unavailable.')
        : selectedEnvironment ? undefined : { text: 'Loading product execution evidence…' };
      return liveView(product, quarter, facts, definitions, selectedEnvironment, environmentNote);
    },
    favorites: [],
    editable: (productID) => products.data?.find((product) => product.id === productID),
    repositories: facts.projects ?? [],
    saveProduct: (input, productID) => save.mutateAsync({ input, productID }),
    saving: save.isPending,
    removeProduct: async (productID) => {
      const response = await fetch(`/api/v1/products/${productID}/archive`, { method: 'POST' });
      if (!response.ok) throw new Error((await response.text()).trim() || `Could not remove the product (${response.status})`);
      await queryClient.invalidateQueries({ queryKey: ['products'] });
    },
    shareNote: 'Invitations are not sent from the control plane. Share the page URL with a signed-in teammate to open this workspace.',
  };
}
