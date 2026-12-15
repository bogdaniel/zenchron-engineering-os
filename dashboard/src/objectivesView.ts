import { useQuery, useQueryClient } from '@tanstack/react-query';
import { z } from 'zod';
import { gitHubActorSchema } from './gitHubIdentity';
import { loadProducts, workflowHistorySchema } from './productEditor';
import { loadWorkflows } from './workflowModel';

const statusSchema = z.enum(['on_track', 'at_risk', 'blocked', 'in_progress', 'completed']);
export const workItemKinds = ['objective', 'task', 'subtask'] as const;
const kindSchema = z.enum(workItemKinds);
const objectiveSchema = z.object({
  id: z.string(),
  title: z.string(),
  description: z.string(),
  owner: z.string(),
  product: z.string(),
  product_id: z.string().default(''),
  status: statusSchema,
  progress: z.number().int().min(0).max(100),
  due_date: z.string(),
  created_at: z.string(),
  updated_at: z.string(),
  approval: z.string().optional(),
  workflow_count: z.number().int().nonnegative().optional(),
  // Objective v2 (#620): legacy records without these fields read as top-level objectives.
  kind: kindSchema.default('objective'),
  parent_id: z.string().default(''),
  revision: z.number().int().positive().default(1),
  depends_on: z.array(z.string()).default([]),
  // Derived by the server on each read: dependencies that are not completed (#624).
  blocked_by: z.array(z.string()).default([]),
  related: z.array(z.string()).default([]),
  workflow_id: z.string().default(''),
  // Append-only, oldest first (#626).
  workflow_history: workflowHistorySchema,
  decompositions: z.array(z.object({
    run_id: z.string(), agent_name: z.string(), created_at: z.string(),
    // proposed passes wait for a person's batch approval and become approved once every Task is; admitted ones
    // predate approval and created every Task. waiting_for_decision passes wait for a person's answer and become
    // decided when a resumed pass starts.
    status: z.enum(['running', 'proposed', 'approved', 'admitted', 'failed', 'waiting_for_decision', 'decided']),
    created: z.array(z.string()).default([]),
    problems: z.array(z.string()).default([]), revision: z.number().int().default(0),
    decision: z.object({
      question: z.string(), options: z.array(z.string()), answer: z.string().default(''), answered_by: z.string().default(''),
    }).optional(),
    tasks: z.array(z.object({ id: z.string().default(''), key: z.string().default(''), title: z.string(),
      rationale: z.string().default(''), existing_issue: z.number().int().positive().optional(),
      risk: z.enum(['low', 'medium', 'high']).optional(), effort: z.enum(['xs', 's', 'm', 'l', 'xl']).optional(),
      approved_by: z.string().default(''), approved_at: z.string().optional() })).default([]),
  })).default([]),
  decomposed_by_run: z.string().default(''),
  acceptance_checks: z.array(z.object({
    run_id: z.string(), agent_name: z.string(), created_at: z.string(), objective_revision: z.number(),
    status: z.enum(['running', 'admitted', 'failed']), problems: z.array(z.string()).default([]),
    verdicts: z.array(z.object({ criterion: z.string(), met: z.boolean(), evidence: z.string() })).default([]),
  })).default([]),
  delivery: z.object({ run_id: z.string(), graph_id: z.string(), pull_request_url: z.string(), merge_commit: z.string(),
    merged_by: z.string(), merged_as: gitHubActorSchema.optional(), merged_at: z.string(), recorded_at: z.string() }).optional(),
  acceptance: z.object({ accepted_by: z.string(), accepted_at: z.string(), revision: z.number(), evidence: z.string(),
    basis: z.enum(['work_graphs', 'attestation']).default('attestation'),
    graph_ids: z.array(z.string()).default([]) }).optional(),
  github_issue: z.object({
    repository: z.string(), number: z.number().int(), url: z.string(), title: z.string(), state: z.string(),
    synced_at: z.string(), created_by_zenchron: z.boolean(), pending: z.boolean().default(false), sent: z.boolean().default(false),
    parent_issue: z.number().default(0), sub_issue_problem: z.string().default(''),
    sync_state: z.enum(['', 'in_sync', 'conflict', 'unknown']).default(''), conflict_at: z.string().default(''),
    github_title: z.string().default(''), github_body: z.string().default(''),
  }).optional(),
  requirement_refs: z.array(z.object({ story_id: z.string(), requirement_id: z.string(), revision: z.number().int() }))
    .default([]),
});
export const objectivesSchema = z.array(objectiveSchema);
const objectiveFieldsSchema = z.object({
  title: z.string().trim().min(1, 'Add an objective title').max(200),
  description: z.string().max(5000),
  owner: z.string().max(128),
  product_id: z.string().max(32),
  due_date: z.string().max(10),
  kind: kindSchema,
  parent_id: z.string().max(32),
  depends_on: z.array(z.string()).max(50),
  workflow_id: z.string().max(100),
});
export const objectiveInputSchema = objectiveFieldsSchema.refine((input) => input.kind !== 'subtask' || input.parent_id !== '', {
  message: 'A subtask needs a parent task', path: ['parent_id'],
});
export const objectiveEditSchema = objectiveFieldsSchema.omit({ kind: true }).extend({
  status: statusSchema,
  progress: z.number().int().min(0, 'Progress is between 0 and 100').max(100, 'Progress is between 0 and 100'),
});
export type Objective = z.infer<typeof objectiveSchema>;
export type ObjectiveInput = z.infer<typeof objectiveInputSchema>;
export type ObjectiveEdit = z.infer<typeof objectiveEditSchema>;

/** Field errors for a Mantine form, from the schema that also guards the request. */
export function objectiveFormErrors(schema: z.ZodType, values: unknown) {
  const result = schema.safeParse(values);
  if (result.success) return {};
  return Object.fromEntries(result.error.issues.map((issue) => [String(issue.path[0]), issue.message]));
}

const objectiveDateFormat = new Intl.DateTimeFormat('en-US', { month: 'short', day: 'numeric', year: 'numeric' });
export function formatObjectiveDate(value: string) {
  const date = new Date(value.length === 10 ? `${value}T00:00:00` : value);
  return Number.isNaN(date.getTime()) ? value : objectiveDateFormat.format(date);
}

export type RequirementEvidence = {
  key: string; story: string; revision: number; statement: string; criteria: string[];
  /** False when the Story answered 403: nothing about the requirement is shown. */
  visible: boolean;
  /** The revision in force; undefined when it was not read. */
  current: number | undefined;
  items: { title: string; accepted: boolean; inherited: boolean }[];
};

/** The parts of the detail panel that only some data sources hold. An absent part is shown as Unavailable. */
export type ObjectiveDetails = {
  blocker?: string;
  acceptanceCriteria?: string[];
  relatedPullRequests?: { id: string; title: string; status: string; url?: string; detail?: string }[];
  planSummary?: string[];
  activity?: { text: string; time: string; at?: string }[];
  /** Requirement revisions pinned by the item and its descendants, with their acceptance criteria. */
  requirements?: RequirementEvidence[];
  /** One line per item of the subtree: its latest plan and WorkGraph. */
  taskPlans?: string[];
  /** Direct child items, shown where no milestones are recorded. */
  childProgress?: { title: string; progress: number; status: string; date: string }[];
  childProgressSummary?: string;
  /** Live evidence still loading or failed; absent where the source holds everything synchronously. */
  pending?: { loading: boolean; error: string; retry: () => void };
  /** Plans, WorkGraphs and reports the reader may not see (403), left out of every evidence section. */
  hiddenRecords?: number;
  /** WorkGraphs and reports that no longer exist (404), left out of every evidence section. */
  missingRecords?: number;
  /** WorkGraphs left out of the child Tasks' finish dates: forbidden, and no longer existing. */
  finishDatesHidden?: number;
  finishDatesMissing?: number;
  milestones?: { title: string; progress: number; status: string; date: string }[];
  /** The headline beside Milestone Progress. */
  milestoneSummary?: string;
};

/** Objectives, display values, and operations for the Objectives page. Mock and Live each provide one. */
export type ObjectivesSource = {
  items: Objective[];
  loading: boolean;
  failed: boolean;
  /** The control plane refused the list (403): retrying cannot help. */
  denied: boolean;
  /** Reloads the list. Absent where loading cannot fail. */
  retry?: () => void;
  products: { value: string; label: string }[];
  productsLoading: boolean;
  productsFailed: boolean;
  view: {
    /** The date "This Quarter" is measured from. */
    today: Date;
    /**
     * Mock reproduces the approved 1672×941 frame, which has no room for the search row above the table.
     * Live keeps search, the count, and retry visible at every size.
     */
    referenceFrame: boolean;
    /** `change`, `bars`, and `points` are history; a source without history leaves them out. */
    throughput: { value: string | number; detail: string; change?: string; bars?: number[] };
    successRate: { value: string | number; change?: string; points?: number[] };
    /** Cumulative planned and completed objectives per week. Absent where delivery dates are not recorded. */
    capacity?: { week: string; planned: number; completed: number }[];
    /** What the capacity series count, where that differs from the reference. */
    capacityNote?: string;
    details: (item: Objective) => ObjectiveDetails;
  };
  create: (input: ObjectiveInput) => Promise<Objective>;
  update: (id: string, input: ObjectiveEdit) => Promise<Objective>;
  /** Saved workflows an item may bind. Absent where workflows are not loaded (Mock), which hides the binding. */
  workflows?: { value: string; label: string }[];
  /** Starred objectives. Absent where nothing stores them. */
  favorites?: { ids: string[]; toggle: (id: string) => void };
  /** Appended to confirmations so a local-only change is never presented as saved. */
  savedSuffix: string;
};

const weekMs = 7 * 24 * 60 * 60 * 1000;
const weekLabel = new Intl.DateTimeFormat('en-US', { month: 'short', day: 'numeric' });

/** When an item's completion was recorded: its acceptance, else its governed merge. Status changes carry no time. */
function completionTime(item: Objective) {
  return item.acceptance?.accepted_at ?? item.delivery?.merged_at;
}

/** Cumulative items created and completed per week of the current quarter, from the times the control plane records. */
export function liveCapacity(items: Objective[], today: Date) {
  const quarterStart = new Date(today.getFullYear(), Math.floor(today.getMonth() / 3) * 3, 1).getTime();
  const inQuarter = (value: string | undefined) => value !== undefined && Date.parse(value) >= quarterStart;
  const created = items.filter((item) => inQuarter(item.created_at)).map((item) => Date.parse(item.created_at));
  const completed = items.map(completionTime).filter(inQuarter).map((value) => Date.parse(value!));
  const capacity = [];
  for (let start = quarterStart; start <= today.getTime(); start += weekMs) {
    const end = start + weekMs;
    capacity.push({ week: weekLabel.format(start), planned: created.filter((time) => time < end).length,
      completed: completed.filter((time) => time < end).length });
  }
  const undated = items.filter((item) => item.status === 'completed' && !completionTime(item)).length;
  const undatedNote = undated
    ? ` ${undated} completed item${undated === 1 ? ' has' : 's have'} no recorded acceptance or `
    + `merge time and ${undated === 1 ? 'is' : 'are'} not counted.` : '';
  return { capacity, capacityNote: 'Created counts work items created this quarter (plan times are not read here); '
    + `completed counts items accepted or merged through a governed merge this quarter.${undatedNote}` };
}

async function loadObjectives(): Promise<Objective[]> {
  const response = await fetch('/api/v1/objectives');
  if (!response.ok) throw Object.assign(new Error(`Could not load objectives (${response.status})`), { status: response.status });
  return objectivesSchema.parse(await response.json());
}

async function sendObjective(method: 'POST' | 'PATCH', path: string,
  body: ObjectiveInput | (ObjectiveEdit & { expected_revision: number })) {
  const response = await fetch(path, {
    method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body),
  });
  if (!response.ok) throw new Error(await response.text() || `Could not save objective (${response.status})`);
  return objectiveSchema.parse(await response.json());
}

/** Objectives from the control plane. Fields the API does not hold are left out so the page says Unavailable. */
export function useLiveObjectives(enabled: boolean): ObjectivesSource {
  const queryClient = useQueryClient();
  // While a decomposition pass runs, reread so its backlog appears without a manual reload.
  const objectives = useQuery({ queryKey: ['objectives'], queryFn: loadObjectives, enabled, retry: false,
    refetchInterval: (query) => query.state.data?.some((item) => item.decompositions.some((pass) => pass.status === 'running')
      || item.acceptance_checks.some((check) => check.status === 'running'))
      ? 3_000 : false });
  const products = useQuery({ queryKey: ['products'], queryFn: loadProducts, enabled, retry: false });
  const workflows = useQuery({ queryKey: ['workflows'], queryFn: loadWorkflows, enabled, retry: false });
  const items = objectives.data ?? [];
  const loading = objectives.isLoading && !objectives.data;
  const completed = items.filter((item) => item.status === 'completed').length;
  const figure = (value: string | number) => loading ? '…' : objectives.isError ? '—' : value;
  // The saved record replaces the cached one before the list is read again, so a list request that was already
  // in flight cannot put the old record back.
  const store = async (item: Objective) => {
    await queryClient.cancelQueries({ queryKey: ['objectives'] });
    queryClient.setQueryData<Objective[]>(['objectives'], (current = []) =>
      current.some((objective) => objective.id === item.id)
        ? current.map((objective) => objective.id === item.id ? item : objective)
        : [...current, item]);
    await queryClient.invalidateQueries({ queryKey: ['objectives'] });
    return item;
  };
  return {
    items,
    loading,
    failed: objectives.isError,
    denied: (objectives.error as { status?: number } | null)?.status === 403,
    retry: () => void objectives.refetch(),
    products: products.data?.map((product) => ({ value: product.id, label: product.name })) ?? [],
    productsLoading: products.isLoading,
    productsFailed: products.isError,
    workflows: workflows.data?.map((workflow) => ({ value: workflow.id, label: `${workflow.name} · v${workflow.version}` })),
    view: {
      today: new Date(),
      referenceFrame: false,
      throughput: { value: figure(completed), detail: 'Completed objectives' },
      successRate: { value: figure(items.length ? `${Math.round(completed / items.length * 100)}%` : '—') },
      // The chart is drawn only from a loaded list; every other list state says what happened instead of
      // plotting zeros.
      ...(loading ? { capacityNote: 'Loading objectives…' }
        : objectives.isError ? { capacityNote: (objectives.error as { status?: number } | null)?.status === 403
          ? "Unavailable: you don't have access to these objectives." : 'Unavailable: objectives could not be loaded.' }
          : !items.length ? { capacityNote: 'No objectives yet, so there is nothing to plot.' }
            : liveCapacity(items, new Date())),
      details: (item) => ({
        planSummary: [
          item.due_date ? `Target date: ${formatObjectiveDate(item.due_date)}` : 'Target date: not set',
          `Created: ${formatObjectiveDate(item.created_at)}`,
          `Last updated: ${formatObjectiveDate(item.updated_at)}`,
        ],
      }),
    },
    create: async (input) => store(await sendObjective('POST', '/api/v1/objectives', input)),
    // The revision the editor started from makes the server reject an edit made over someone else's change.
    update: async (id, input) => store(await sendObjective('PATCH', `/api/v1/objectives/${id}`,
      { ...input, expected_revision: items.find((item) => item.id === id)?.revision ?? 1 })),
    savedSuffix: '',
  };
}
