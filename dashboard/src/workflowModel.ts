import { MarkerType } from '@xyflow/react';
import type { Edge, Node } from '@xyflow/react';
import ELK from 'elkjs/lib/elk.bundled.js';
import { z } from 'zod';
import {
  IconBolt, IconChartBar, IconChecklist, IconCode, IconFileText, IconFlask, IconGitBranch, IconGitMerge, IconHierarchy,
  IconMessage2, IconPlayerPlayFilled, IconRepeat, IconRobot, IconRoute, IconStack2, IconTestPipe, IconUserCheck,
} from '@tabler/icons-react';

export const nodeTypes = [
  'trigger', 'planner', 'agent-router', 'agent-task', 'code-reviewer', 'test-generator', 'integrate',
  'coverage-analyzer', 'human-approval', 'merge-gate', 'publish-report', 'condition', 'loop',
] as const;
export const nodeDataSchema = z.object({ label: z.string(), description: z.string(), agent_id: z.string().optional(),
  persona_id: z.string().optional(), acceptance: z.array(z.string()).optional(),
  owns: z.array(z.string()).optional() });
export const nodeSchema = z.object({
  id: z.string(), type: z.enum(nodeTypes),
  position: z.object({ x: z.number(), y: z.number() }), data: nodeDataSchema,
});
export const edgeSchema = z.object({ id: z.string(), source: z.string(), target: z.string(), label: z.string() });
export const workflowSchema = z.object({
  id: z.string(), name: z.string(), description: z.string(), status: z.enum(['draft', 'active']), version: z.number(),
  nodes: z.array(nodeSchema), edges: z.array(edgeSchema), updated_at: z.string(),
  // Purpose (#625): an empty scope from older records is engineering.
  scope: z.enum(['', 'engineering', 'discovery', 'decomposition', 'acceptance']).default(''),
});
export const workflowScopes = [
  { value: 'engineering', label: 'Engineering: compiles into plans and WorkGraphs' },
  { value: 'discovery', label: 'Discovery: guides requirement discovery' },
  { value: 'decomposition', label: 'Decomposition: guides Objective decomposition' },
  { value: 'acceptance', label: 'Acceptance: guides acceptance checks' },
];
export const workflowsSchema = z.array(workflowSchema);
export type WorkflowData = z.infer<typeof nodeDataSchema>;
export type WorkflowNode = Node<WorkflowData & { kind: ComponentType; previewIcon?: typeof IconRoute }>;
export type Workflow = z.infer<typeof workflowSchema>;
const fullNodeSize = { width: 190, height: 110 };
const compactNodeSizes: Partial<Record<ComponentType, { width: number; height: number }>> = {
  'code-reviewer': { width: 128, height: 53 }, 'test-generator': { width: 128, height: 53 },
  'coverage-analyzer': { width: 128, height: 68 }, condition: { width: 126, height: 48 }, loop: { width: 154, height: 53 },
};
/** The card sizes workflows.css draws: compact cards from 1051px up, full cards on narrower canvases. */
export function workflowNodeSize(kind: ComponentType, compact: boolean) {
  if (!compact) return fullNodeSize;
  return compactNodeSizes[kind] ?? { width: 89, height: 94 };
}
export const designPreviewPositions: Record<string, { x: number; y: number }> = {
  trigger: { x: 10, y: 72 }, plan: { x: 252, y: 72 }, build: { x: 461, y: 72 },
  test: { x: 666, y: 24 }, review: { x: 666, y: 112 }, merge: { x: 911, y: 72 },
};
export const mobileOverviewStages: {
  id: string; label: string; description: string; kind: ComponentType; types: ComponentType[];
  position: { x: number; y: number }; previewIcon?: typeof IconRoute;
}[] = [
  {
    id: 'trigger', label: 'Trigger', description: 'PR or objective update', kind: 'trigger', types: ['trigger'],
    position: { x: 0, y: 36 }, previewIcon: IconPlayerPlayFilled,
  },
  { id: 'plan', label: 'Plan', description: 'Generate plan', kind: 'planner', types: ['planner'],
    position: { x: 54, y: 36 }, previewIcon: IconStack2 },
  {
    id: 'build', label: 'Build', description: 'Run agents', kind: 'agent-router', types: ['agent-router', 'agent-task'],
    position: { x: 108, y: 36 }, previewIcon: IconCode,
  },
  {
    id: 'test', label: 'Test', description: 'Run test suite', kind: 'test-generator',
    types: ['test-generator', 'coverage-analyzer', 'condition', 'loop'], position: { x: 162, y: 10 },
    previewIcon: IconFlask,
  },
  {
    id: 'review', label: 'Review', description: 'AI + human review', kind: 'code-reviewer', types: ['code-reviewer'],
    position: { x: 162, y: 62 }, previewIcon: IconMessage2,
  },
  {
    id: 'merge', label: 'Integration', description: 'Review and publish', kind: 'integrate',
    types: ['integrate', 'human-approval', 'merge-gate', 'publish-report'], position: { x: 216, y: 36 },
    previewIcon: IconGitBranch,
  },
];
export const designPreviewWorkflow: Workflow = {
  id: 'overview-design-preview', name: 'PR Review & Release Orchestration',
  description: 'Automate code review, test generation, coverage analysis, approval, and release reporting.',
  status: 'active', version: 1, scope: 'engineering',
  updated_at: '',
  nodes: [
    ['trigger', 'trigger', 'Trigger', 'PR opened / updated'],
    ['plan', 'planner', 'Planner', 'Generate plan & context'],
    ['build', 'agent-router', 'Agent Router', 'Route to specialized agents'],
    ['retry', 'loop', 'Retry (max 2)', 'On failure'],
    ['review', 'code-reviewer', 'Code Reviewer', 'Analyze changes & provide review'],
    ['tests', 'test-generator', 'Test Generator', 'Generate & update tests'],
    ['coverage', 'coverage-analyzer', 'Coverage Analyzer', 'Compute test coverage'],
    ['condition', 'condition', 'Condition', 'Coverage ≥ 80% and tests pass'],
    ['approval', 'human-approval', 'Human Approval', 'Review results & approve'],
    ['merge', 'merge-gate', 'Merge Gate', 'Apply policies & merge'],
    ['publish', 'publish-report', 'Publish Report', 'Generate & publish release report'],
  ].map(([id, type, label, description]) => ({
    id, type: type as ComponentType, position: { x: 0, y: 0 }, data: { label, description },
  })),
  edges: [
    ['trigger', 'plan'], ['plan', 'build'], ['build', 'review'], ['build', 'tests'], ['build', 'coverage'],
    ['review', 'approval'], ['tests', 'condition'], ['coverage', 'condition'], ['condition', 'approval'],
    ['review', 'retry'], ['tests', 'retry'], ['coverage', 'retry'], ['retry', 'build'],
    ['approval', 'merge'], ['merge', 'publish'],
  ].map(([source, target]) => ({ id: `${source}-${target}`, source, target, label: '' })),
};

export const components = [
  ['Core', 'trigger', 'Trigger'], ['Core', 'planner', 'Planner'],
  ['Core', 'agent-router', 'Agent Router'], ['Core', 'agent-task', 'Agent Task'],
  ['Quality & Validation', 'code-reviewer', 'Code Reviewer'],
  ['Quality & Validation', 'test-generator', 'Test Generator'],
  ['Quality & Validation', 'coverage-analyzer', 'Coverage Analyzer'],
  ['Control & Human-in-the-loop', 'human-approval', 'Human Approval'],
  ['Control & Human-in-the-loop', 'merge-gate', 'Merge Gate'],
  ['Integrations', 'integrate', 'Integrate and publish'],
  ['Control & Human-in-the-loop', 'condition', 'Condition'],
  ['Control & Human-in-the-loop', 'loop', 'Loop'],
  ['Integrations', 'publish-report', 'Publish Report'],
] as const;
export type ComponentType = typeof components[number][1];
export const workflowNodeIcons: Record<ComponentType, typeof IconRoute> = {
  trigger: IconBolt,
  planner: IconChecklist,
  'agent-router': IconHierarchy,
  'agent-task': IconRobot,
  'code-reviewer': IconCode,
  'test-generator': IconTestPipe,
  'coverage-analyzer': IconChartBar,
  'human-approval': IconUserCheck,
  'merge-gate': IconGitMerge,
  integrate: IconGitMerge,
  'publish-report': IconFileText,
  condition: IconGitBranch,
  loop: IconRepeat,
};
export const componentGroups = [...new Set(components.map(([group]) => group))];
export const defaultDescriptions: Record<ComponentType, string> = {
  trigger: 'Start on a pull request or event', planner: 'Create an execution plan',
  'agent-router': 'Route work to specialized agents', 'agent-task': 'Run a configured agent',
  'code-reviewer': 'Review changes and report findings', 'test-generator': 'Generate and run focused tests',
  'coverage-analyzer': 'Analyze test coverage', 'human-approval': 'Request reviewer approval',
  'merge-gate': 'Design-only: policy gates are not executable', integrate: 'Integrate reviewed candidates and publish a pull request', condition: 'Design-only: conditions are not executable',
  loop: 'Repeat for each item', 'publish-report': 'Publish a release report',
};

export async function loadWorkflows(): Promise<Workflow[]> {
  const response = await fetch('/api/v1/workflows');
  if (!response.ok) throw new Error(`Workflow list failed: ${response.status}`);
  return workflowsSchema.parse(await response.json());
}

const layoutSpacing = '20';
export async function layoutNodes(nodes: WorkflowNode[], edges: Edge[], compact: boolean): Promise<WorkflowNode[]> {
  const elk = new ELK();
  const graph = await elk.layout({
    id: 'workflow',
    layoutOptions: {
      'elk.algorithm': 'layered', 'elk.direction': 'RIGHT', 'elk.spacing.nodeNode': layoutSpacing,
      'elk.layered.spacing.nodeNodeBetweenLayers': layoutSpacing,
      'elk.layered.considerModelOrder.strategy': 'NODES_AND_EDGES',
    },
    children: nodes.map((node) => ({ id: node.id, ...workflowNodeSize(node.data.kind, compact) })),
    edges: edges.map((edge) => ({ id: edge.id, sources: [edge.source], targets: [edge.target] })),
  });
  return nodes.map((node) => {
    const position = graph.children?.find((child) => child.id === node.id);
    return position ? { ...node, position: { x: position.x ?? 0, y: position.y ?? 0 } } : node;
  });
}

export function mobileWorkflowGraph(workflow: Workflow, designPreview = false, mobile = false) {
  const stageByType = new Map<ComponentType, string>();
  for (const stage of mobileOverviewStages) {
    for (const type of stage.types) stageByType.set(type, stage.id);
  }
  const stageByNode = new Map<string, string>();
  const loopNodeIDs = designPreview
    ? new Set(workflow.nodes.filter((node) => node.type === 'loop').map((node) => node.id)) : new Set<string>();
  for (const node of workflow.nodes) {
    const stage = stageByType.get(node.type);
    if (!stage) continue;
    stageByNode.set(node.id, stage);
  }
  const configuredStages = new Set(stageByNode.values());
  const hasIntegrate = workflow.nodes.some((node) => node.type === 'integrate');
  const hasUnsupportedNodes = workflow.nodes.some((node) => !['trigger', 'agent-task', 'test-generator', 'code-reviewer', 'integrate'].includes(node.type));
  const stages = mobileOverviewStages.filter(({ id }) => configuredStages.has(id)).map((stage) => {
    if (designPreview || stage.id !== 'merge') return stage;
    if (hasIntegrate && hasUnsupportedNodes) return { ...stage, label: 'Needs validation', description: 'Unsupported workflow nodes cannot execute.' };
    if (hasIntegrate) return stage;
    return { ...stage, label: 'Design-only', description: 'Unsupported workflow nodes cannot execute.', kind: 'merge-gate' as const };
  });
  const nodes: WorkflowNode[] = stages.map(({ id, label, description, kind, previewIcon, position }) => ({
    id, type: 'workflow', position: mobile ? position : designPreviewPositions[id] ?? position,
    data: {
      previewIcon,
      kind: designPreview && id === 'merge' ? 'merge-gate' : kind,
      label: designPreview && id === 'merge' ? 'Merge' : label,
      description: designPreview && id === 'trigger' ? 'Objective updated'
        : designPreview && id === 'merge' ? 'To trusted-main' : description,
    },
  }));
  const stageIDs = new Set(stages.map(({ id }) => id));
  const edgeIDs = new Set<string>();
  const edges = workflow.edges.flatMap((edge) => {
    if (loopNodeIDs.has(edge.source) || loopNodeIDs.has(edge.target)) return [];
    const source = stageByNode.get(edge.source);
    const target = stageByNode.get(edge.target);
    if (!source || !target || source === target || !stageIDs.has(source) || !stageIDs.has(target)) return [];
    const id = `${source}-${target}`;
    if (edgeIDs.has(id)) return [];
    edgeIDs.add(id);
    return [{ id, source, target, type: 'smoothstep' as const, animated: false,
      markerEnd: { type: MarkerType.ArrowClosed, color: '#c4d8ff' } }];
  });
  return { nodes, edges };
}

/** Connectors are dashed around a loop and otherwise take the colour of the component they lead to. */
export function workflowEdgeClass(source: ComponentType | undefined, target: ComponentType | undefined) {
  if (source === 'loop' || target === 'loop') return 'workflow-loop-edge';
  return target ? `workflow-preview-edge workflow-preview-edge-${target}` : undefined;
}

export function workflowGraph(workflow: Workflow) {
  const kinds = new Map(workflow.nodes.map((node) => [node.id, node.type]));
  return {
    nodes: workflow.nodes.map((node) => ({
      ...node, type: 'workflow', ariaLabel: node.data.label, data: { ...node.data, kind: node.type },
    })),
    edges: workflow.edges.map((edge) => ({
      ...edge, type: 'smoothstep', animated: false,
      className: workflowEdgeClass(kinds.get(edge.source), kinds.get(edge.target)),
    })),
  };
}
