import { useEffect, useMemo, useRef, useState } from 'react';
import type { ReactNode } from 'react';
import { ActionIcon, Badge, Button, Menu, Modal, Select, Text, TextInput, Textarea } from '@mantine/core';
import { DndContext, useDroppable } from '@dnd-kit/core';
import type { DragEndEvent } from '@dnd-kit/core';
import { Group, Panel, Separator } from 'react-resizable-panels';
import { useQuery } from '@tanstack/react-query';
import { addEdge, Background, Handle, MiniMap, Position, ReactFlow, useEdgesState, useNodesState } from '@xyflow/react';
import type { Connection, Edge, NodeProps, ReactFlowInstance } from '@xyflow/react';
import {
  IconArrowLeft, IconCheck, IconChevronDown, IconChevronRight, IconDeviceFloppy, IconDots, IconUpload, IconHierarchy, IconInfoCircle,
  IconMaximize, IconPlayerPlay, IconX,
} from '@tabler/icons-react';
import '@xyflow/react/dist/style.css';
import { PageHeading } from './PageHeading';
import { PanelHeading } from './PanelHeading';
import { PanelCard } from './PanelCard';
import './workflows.css';
import { nodeSettingsTabs, WorkflowNodeSettings } from './WorkflowNodeSettings';
import type { NodeSettingsTab } from './WorkflowNodeSettings';
import { customBlock, WorkflowPalette } from './WorkflowPalette';
import { WorkflowPhoneRunCards, WorkflowRunPreview } from './WorkflowRun';
import { WorkflowSectionTabs, WorkflowSectionView } from './WorkflowSections';
import { navigateTabList } from './tabKeyboardNavigation';
import type { WorkflowSection } from './WorkflowSections';
import { useMockWorkflows } from './workflow-preview-data';
import { loadAgents, loadPersonas } from './agentsData';
import type { Agent, AgentPersona } from './agentsData';
import {
  components, defaultDescriptions, designPreviewWorkflow, layoutNodes, loadWorkflows, mobileWorkflowGraph, workflowEdgeClass,
  workflowGraph, workflowNodeIcons, workflowNodeSize, workflowScopes } from './workflowModel';
import type { ComponentType, WorkflowData, WorkflowNode } from './workflowModel';
import { runPreviewViews, useLiveWorkflows, workflowStatusLabels } from './workflowsView';
import type { RunPreviewView, WorkflowDraft } from './workflowsView';
import { executableProvider, isNativeProvider } from './executionProviders';

function WorkflowBlock({ data }: NodeProps<WorkflowNode>) {
  const Icon = data.previewIcon ?? workflowNodeIcons[data.kind];
  return <div className={`workflow-node ${data.kind}`}>
    <Handle type="target" position={Position.Left} />
    <span className="workflow-node-icon"><Icon size={17} /></span>
    <b>{data.label}</b><small>{data.description}</small>
    <Handle type="source" position={Position.Right} />
  </div>;
}

function WorkflowDropCanvas({ children }: { children: ReactNode }) {
  const { setNodeRef, isOver } = useDroppable({ id: 'workflow-canvas' });
  return <div ref={setNodeRef} className={`workflow-canvas${isOver ? ' drop-active' : ''}`}>
    {children}
  </div>;
}

const flowNodeTypes = { workflow: WorkflowBlock };
const canvasFitOptions = { padding: 0, maxZoom: 1 };

export function WorkflowOverview({ mobile = false, workflowID, designPreview = false }: {
  mobile?: boolean;
  workflowID?: string;
  designPreview?: boolean;
}) {
  const query = useQuery({ queryKey: ['workflows'], queryFn: loadWorkflows, enabled: !designPreview });
  const workflow = designPreview ? designPreviewWorkflow : workflowID
    ? query.data?.find((item) => item.id === workflowID)
    : query.data?.[0];
  const { nodes, edges } = useMemo(
    () => workflow ? mobileWorkflowGraph(workflow, designPreview, mobile) : { nodes: [], edges: [] },
    [workflow, designPreview, mobile],
  );
  // No workflow runner is connected, so only the fixture has a run to report.
  const execution = designPreview
    ? { badge: '● Running', badgeClass: 'preview-running-badge', stagesComplete: true }
    : { badge: 'Use in Objective plan', badgeClass: 'muted-tag', stagesComplete: false,
      note: workflow && `${workflow.nodes.length} components · ${workflow.edges.length} connections · run through an Objective WorkGraph` };

  return <PanelCard className="panel workflow-panel" id="workflow" withBorder>
    <PanelHeading className="panel-heading" icon={<span className="section-icon purple-icon"><IconHierarchy size={22} /></span>}
      title={<span className="overview-heading-with-info">Workflow Orchestration<IconInfoCircle className="overview-heading-info" size={14} aria-hidden="true" /></span>}
      description={designPreview ? 'Objective: Ship AI code review v2'
        : workflow ? `${workflow.name} · ${workflow.status}` : 'Saved workflow definition'}
      actions={<div className="panel-actions workflow-overview-actions">
        <Badge className={execution.badgeClass} variant="light">{execution.badge}</Badge>
        <a className="subtle-button" href="#objectives">Open Objectives</a>
        <a className="workflow-icon-link" href="#workflows" aria-label="Open workflow editor"><IconMaximize size={14} /></a>
        <Menu position="bottom-end" withinPortal>
          <Menu.Target><button className="workflow-icon-link" aria-label="Workflow options"><IconDots size={16} /></button></Menu.Target>
          <Menu.Dropdown>
            {execution.note && <Menu.Label>{execution.note}</Menu.Label>}
            <Menu.Item component="a" href="#workflows">Open workflow editor</Menu.Item>
            <Menu.Item component="a" href="#agents">View agent runs</Menu.Item>
          </Menu.Dropdown>
        </Menu>
      </div>} />
    {!designPreview && query.isLoading ? <div className="workflow-overview-message">Loading saved workflow…</div>
      : !workflow || (!designPreview && query.isError) ? <div className="workflow-overview-message" role="status">Workflow definition unavailable</div>
        : <div className={`workflow-overview-canvas${execution.stagesComplete ? ' stages-complete' : ''}`} role="img"
          aria-label={
            `Key workflow stages for ${workflow.name}; ${nodes.length} stages summarize ` +
            `${workflow.nodes.length} components`
          }>
          <ReactFlow
            nodes={nodes} edges={edges} nodeTypes={flowNodeTypes} fitView={!mobile} minZoom={mobile ? 0.9 : 0.15}
            maxZoom={0.9} defaultViewport={mobile ? { x: 18, y: 8, zoom: 0.9 } : undefined}
            // React Flow 13 uses pixels for numeric padding; preserve the v12 fractional inset.
            fitViewOptions={{ padding: '0.739%' }}
            nodesDraggable={false} nodesConnectable={false} elementsSelectable={false} panOnDrag={false}
            zoomOnScroll={false} zoomOnPinch={false} attributionPosition="bottom-left"
          >
            <Background color="#504665" gap={12} size={1.2} />
          </ReactFlow>
        </div>}
  </PanelCard>;
}

const mobileSections = [
  ['Overview', 'workflow-mobile-overview'], ['Runs', 'workflow-mobile-run-summary'],
  ['Tasks', 'workflow-mobile-run-tasks'], ['Approvals', 'workflow-mobile-run-approvals'],
];
const fieldClasses = { label: 'workflow-field-label', input: 'workflow-field-input' };
const runnerOffline = 'Choose this workflow in Objectives → Plan to execute it through WorkGraph';
/** workflows.css draws compact cards from this width up. */
const hasCompactCards = () => window.matchMedia('(min-width: 1051px)').matches;
const errorMessage = (error: unknown, fallback: string) => error instanceof Error ? error.message : fallback;
function profileIneligibility(agent: Agent | undefined, kind: ComponentType, personas: AgentPersona[]) {
  if (!agent) return 'Choose a profile';
  if (agent.status !== 'active') return 'Disabled';
  if (!executableProvider(agent.provider)) return 'No execution adapter';
  if (kind === 'code-reviewer' && agent.tools.includes('code.write')) return 'Reviewer must be read-only';
  // A review runs Git and checks, which a native endpoint cannot; routing never makes it a reviewer (#256 K6).
  if (kind === 'code-reviewer' && isNativeProvider(agent.provider)) return 'A local endpoint runs no commands';
  if (kind !== 'code-reviewer' && !agent.tools.includes('code.write')) return 'Needs code.write';
  if (agent.persona_id && personas.find((persona) => persona.id === agent.persona_id)?.status !== 'active') return 'Linked persona unavailable';
  return '';
}

export function WorkflowsPage({ designPreview = false }: { designPreview?: boolean }) {
  const mock = useMockWorkflows();
  const live = useLiveWorkflows(!designPreview);
  const agentQuery = useQuery({ queryKey: ['agents'], queryFn: loadAgents, enabled: !designPreview });
  const personaQuery = useQuery({ queryKey: ['personas'], queryFn: loadPersonas, enabled: !designPreview });
  const agents = agentQuery.data ?? [];
  const personas = personaQuery.data ?? [];
  const source = designPreview ? mock : live;
  const [section, setSection] = useState<WorkflowSection>('Builder');
  const [notice, setNotice] = useState({ text: '', isError: false });
  const report = (text: string, isError = false) => setNotice({ text, isError });
  const [mobileSection, setMobileSection] = useState('Overview');
  const selectSection = (next: WorkflowSection) => { setSection(next); report(''); };
  const navigateMobileSection = (name: string, target: string) => {
    setMobileSection(name);
    document.getElementById(target)?.scrollIntoView({ behavior: 'smooth', block: 'start' });
  };
  const [selectedWorkflowId, setSelectedWorkflowId] = useState(() => new URLSearchParams(window.location.search).get('workflow') ?? '');
  const [selectedId, setSelectedId] = useState('');
  const [inspectorOpen, setInspectorOpen] = useState(true);
  const loadedWorkflowId = useRef('');
  const flow = useRef<ReactFlowInstance<WorkflowNode, Edge> | null>(null);
  const [nodes, setNodes, onNodesChange] = useNodesState<WorkflowNode>([]);
  const [edges, setEdges, onEdgesChange] = useEdgesState<Edge>([]);
  const [layoutRevision, setLayoutRevision] = useState(0);
  const [runPreviewView, setRunPreviewView] = useState<RunPreviewView>('Execution Graph');
  const [simulateRun, setSimulateRun] = useState(true);
  const [settingsTab, setSettingsTab] = useState<NodeSettingsTab>('Properties');
  const [definition, setDefinition] = useState<Pick<WorkflowDraft, 'name' | 'description' | 'status'>>(
    { name: '', description: '', status: 'draft' });
  const [draftBaseVersion, setDraftBaseVersion] = useState<number | null>(null);
  const [saveConflict, setSaveConflict] = useState(false);
  const [reloadCount, setReloadCount] = useState(0);
  const [createOpen, setCreateOpen] = useState(false);
  const [createName, setCreateName] = useState('');
  const [createDescription, setCreateDescription] = useState('');
  const [createScope, setCreateScope] = useState('engineering');
  const [createError, setCreateError] = useState('');
  const [canvasMode, setCanvasMode] = useState<'select' | 'pan'>('select');
  const [canvasZoom, setCanvasZoom] = useState(1);
  const [miniMapVisible, setMiniMapVisible] = useState(true);
  const canvasRef = useRef<HTMLDivElement>(null);
  const selected = nodes.find((node) => node.id === selectedId);
  const InspectorIcon = workflowNodeIcons[selected?.data.kind ?? 'agent-router'];
  const selectedType = selected
    ? components.find(([, type]) => type === selected.data.kind)?.[2] ?? selected.data.kind
    : '';
  const activeWorkflow = source.workflows.find((workflow) => workflow.id === selectedWorkflowId) ?? source.workflows[0];
  const kindOf = (id: string | null) => nodes.find((node) => node.id === id)?.data.kind;
  const openWorkflow = (id: string) => {
    setSelectedWorkflowId(id);
    setSelectedId('');
    setSettingsTab('Properties');
  };
  const serializeGraph = () => ({
    nodes: nodes.map(({ id, position, data }) => ({
      id, type: data.kind, position, data: {
        label: data.label, description: data.description,
        agent_id: data.agent_id ?? '', persona_id: data.persona_id ?? '',
        acceptance: (data.acceptance ?? []).filter(Boolean),
        ...(data.owns?.length ? { owns: data.owns } : {}),
      },
    })),
    edges: edges.map(({ id, source: from, target, label }) => ({
      id, source: from, target, label: typeof label === 'string' ? label : '',
    })),
  });
  const save = async () => {
    if (!activeWorkflow) return;
    try {
      const saved = await source.save(activeWorkflow.id, {
        ...definition,
        ...serializeGraph(),
        ...(draftBaseVersion !== null ? { expected_version: draftBaseVersion } : {}),
      });
      setDraftBaseVersion(saved.version);
      setSaveConflict(false);
      report(saved.notice);
    } catch (error) {
      if ((error as { status?: number } | null)?.status === 409) {
        setSaveConflict(true);
        source.refresh?.();
      }
      report(errorMessage(error, 'Save failed'), true);
    }
  };
  const reloadLatest = () => {
    loadedWorkflowId.current = '';
    setSaveConflict(false);
    setReloadCount((count) => count + 1);
    report('Reloaded latest workflow version');
  };
  const createWorkflow = async () => {
    setCreateError('');
    try {
      const created = await source.create(createName, createDescription, createScope);
      openWorkflow(created.workflow.id);
      setCreateOpen(false);
      setCreateName('');
      setCreateDescription('');
      report(created.notice);
    } catch (error) {
      setCreateError(errorMessage(error, 'Create failed'));
    }
  };
  const createDialog = <Modal opened={createOpen} onClose={() => setCreateOpen(false)} title="New Workflow">
    <TextInput
      label="Workflow name" value={createName} onChange={(event) => setCreateName(event.currentTarget.value)}
      maxLength={200} required
    />
    <Textarea
      label="Description" value={createDescription}
      onChange={(event) => setCreateDescription(event.currentTarget.value)} maxLength={1000} autosize minRows={2}
    />
    <Select label="Purpose" data={workflowScopes} value={createScope} allowDeselect={false}
      description="Fixed after creation. Only engineering workflows compile into plans."
      onChange={(value) => setCreateScope(value ?? 'engineering')} />
    {createError && <p className="form-error" role="alert">{createError}</p>}
    <Button
      className="workflow-create-button"
      loading={source.creating}
      disabled={!createName.trim()}
      onClick={createWorkflow}
    >Create workflow</Button>
  </Modal>;
  useEffect(() => {
    if (!activeWorkflow) return;
    const current = activeWorkflow;
    if (current.id === loadedWorkflowId.current) return;
    let isCurrent = true;
    loadedWorkflowId.current = current.id;
    setDraftBaseVersion(current.version);
    setSaveConflict(false);
    setDefinition({ name: current.name, description: current.description, status: current.status });
    const { nodes: workflowNodes, edges: workflowEdges } = workflowGraph(current);
    const { positions } = source.describe(current);
    const selectedNode = designPreview ? workflowNodes.find((node) => node.data.kind === 'agent-router') :
      workflowNodes.find((node) => node.data.kind === 'agent-task') ??
      workflowNodes.find((node) => node.data.kind === 'test-generator') ??
      workflowNodes.find((node) => node.data.kind === 'code-reviewer') ??
      workflowNodes.find((node) => node.data.kind === 'agent-router');
    const selectedNodes = workflowNodes.map((node) => ({ ...node,
      ...(positions?.[node.id] ? { position: positions[node.id] } : {}),
      ...(node.data.kind === 'loop' ? { style: { width: workflowNodeSize('loop', true).width } } : {}),
      selected: node.id === selectedNode?.id,
    }));
    setSelectedId(selectedNode?.id ?? '');
    setInspectorOpen(true);
    setNodes(selectedNodes);
    setEdges(workflowEdges);
    void (positions ? Promise.resolve(selectedNodes) : layoutNodes(selectedNodes, workflowEdges, hasCompactCards())).then((laidOut) => {
      if (!isCurrent) return;
      const laidOutPositions = new Map(laidOut.map((node) => [node.id, node.position]));
      setNodes((currentNodes) => currentNodes.map((node) => {
        const position = laidOutPositions.get(node.id);
        return position ? { ...node, position } : node;
      }));
      setLayoutRevision((revision) => revision + 1);
    }).catch(() => {
      if (isCurrent) report('Auto layout unavailable; arrange nodes manually', true);
    });
    return () => { isCurrent = false; };
  }, [activeWorkflow, reloadCount, setEdges, setNodes]);
  const onConnect = (connection: Connection) => setEdges((current) => addEdge({
    ...connection, id: crypto.randomUUID(), type: 'smoothstep',
    className: workflowEdgeClass(kindOf(connection.source), kindOf(connection.target)),
  }, current));
  const addComponent = (type: ComponentType, label: string, position?: { x: number; y: number }) => {
    const id = crypto.randomUUID();
    setNodes((current) => [...current, {
      id, type: 'workflow', position: position ?? { x: 80 + current.length * 25, y: 100 + current.length * 20 },
      data: { label, description: defaultDescriptions[type], kind: type },
    }]);
    setSelectedId(id);
    setSettingsTab('Properties');
    setInspectorOpen(true);
    report(source.blockAddedNotice);
  };
  const handleDragEnd = (event: DragEndEvent) => {
    if (event.over?.id !== 'workflow-canvas') return;
    const component = event.active.data.current as { type?: ComponentType; label?: string } | undefined;
    if (!component?.type || !component.label) return;
    const pointer = event.activatorEvent as PointerEvent;
    const dropPoint = Number.isFinite(pointer.clientX) && Number.isFinite(pointer.clientY)
      ? flow.current?.screenToFlowPosition({
          x: pointer.clientX + event.delta.x, y: pointer.clientY + event.delta.y,
        })
      : undefined;
    const size = workflowNodeSize(component.type, hasCompactCards());
    const position = dropPoint && { x: dropPoint.x - size.width / 2, y: dropPoint.y - size.height / 2 };
    addComponent(component.type, component.label, position);
  };
  const autoLayout = async () => {
    try {
      setNodes(await layoutNodes(nodes, edges, hasCompactCards()));
      setLayoutRevision((revision) => revision + 1);
      report('Layout updated');
    } catch (error) {
      report(`Could not arrange workflow nodes: ${errorMessage(error, 'layout failed')}`, true);
    }
  };
  const updateSelected = (key: keyof WorkflowData, value: string) => setNodes((current) => current.map((node) => (
    node.id === selectedId ? { ...node, data: { ...node.data, [key]: value } } : node
  )));
  const updateAcceptance = (value: string) => setNodes((current) => current.map((node) => (
    node.id === selectedId ? { ...node, data: { ...node.data, acceptance: value.split('\n') } } : node
  )));
  const validate = async () => {
    if (designPreview) {
      const ids = new Set(nodes.map((node) => node.id));
      const valid = nodes.some((node) => node.data.kind === 'trigger') &&
        edges.every((edge) => ids.has(edge.source) && ids.has(edge.target));
      report(valid ? 'Graph is valid for preview · execution is unavailable in Mock mode'
        : 'Add a Trigger and connect every edge to an existing node', !valid);
      return;
    }
    if (!activeWorkflow || !source.validate) {
      report('Workflow validation is unavailable', true);
      return;
    }
    try {
      const result = await source.validate(activeWorkflow.id, serializeGraph());
      report(result.problems.length ? result.problems.join(' · ')
        : `Executable workflow configuration validated · saved identity v${result.workflow_version}`,
      result.problems.length > 0);
    } catch (error) { report(errorMessage(error, 'Workflow validation failed'), true); }
  };
  const deleteSelected = () => {
    setNodes((current) => current.filter((node) => node.id !== selectedId));
    setEdges((current) => current.filter((edge) => edge.source !== selectedId && edge.target !== selectedId));
    setSelectedId('');
  };
  if (source.loading) return <div className="workflow-page"><p role="status">Loading workflows…</p></div>;
  if (source.error) return <div className="workflow-page"><p role="alert">{source.error}</p></div>;
  if (!activeWorkflow) {
    return <section className="workflow-page">
      {createDialog}
      <PageHeading eyebrow="Workflows" title="Workflow Builder"
        description="Create a workflow before selecting it for an objective." />
      <PanelCard className="workflow-empty-state" withBorder>
        <h3>No workflows available</h3>
        <p role="status">Create the first workflow to define reusable delivery steps.</p>
        <Button onClick={() => { setCreateError(''); setCreateOpen(true); }}>Create first workflow</Button>
      </PanelCard>
    </section>;
  }
  const view = source.describe(activeWorkflow);
  const selectedNodeSettings = selected?.data.kind === 'agent-router' ? view.nodeSettings : undefined;
  const { acknowledge, publish } = source;
  const isBuilder = section === 'Builder';
  const layoutClasses = [
    'workflow-builder-layout', 'workflow-design-preview', !isBuilder && 'workflow-section-view',
    !inspectorOpen && 'workflow-inspector-closed', designPreview && view.positions && 'workflow-arranged',
    view.timeline && 'workflow-steps-passed',
  ].filter(Boolean).join(' ');
  return <section className={`workflow-page${isBuilder ? ' workflow-run-mock' : ''}`}>
    <header className="workflow-mobile-header" aria-label="Workflow navigation">
      <a href="#overview" aria-label="Back to Overview"><IconArrowLeft size={20} /></a>
      <div className="workflow-mobile-brand"><span className="brand-mark" aria-hidden="true" />Zenchron Engineering</div>
      <Menu position="bottom-end" withinPortal>
        <Menu.Target><ActionIcon className="workflow-mobile-menu-trigger" variant="surface" aria-label="More workflow actions">
          <IconDots size={19} aria-hidden="true" /></ActionIcon></Menu.Target>
        <Menu.Dropdown>
          <Menu.Item onClick={() => navigateMobileSection('Runs', 'workflow-mobile-run-summary')}>Show run status</Menu.Item>
          <Menu.Item onClick={() => navigateMobileSection('Approvals', 'workflow-mobile-run-approvals')}>Show approvals</Menu.Item>
        </Menu.Dropdown>
      </Menu>
    </header>
    {createDialog}
    <div className={layoutClasses}>
      <div className={`workflow-page-heading${isBuilder ? '' : ' workflow-section-heading'}`}>
        <PageHeading
          eyebrow={<>
            <span className="workflow-desktop-eyebrow">Workflows <IconChevronRight size={10} /> Workflow Builder</span>
            <span className="workflow-mobile-eyebrow">{view.phone.eyebrow}</span>
          </>}
          title={<>
            <span className="workflow-desktop-title">Workflow Builder — {activeWorkflow.name}</span>
            <span className="workflow-mobile-title">Workflow Orchestration</span>
          </>}
          titleAdornment={<Badge className="workflow-status-badge" color={definition.status === 'active' ? 'green' : 'gray'}>
            <span className="workflow-desktop-status">{workflowStatusLabels[definition.status]}</span>
            <span className="workflow-mobile-status">{view.phone.status ?? workflowStatusLabels[definition.status]}</span>
          </Badge>}
          titleClassName="workflow-title-line"
          description={<>
            <span className="workflow-desktop-description">{activeWorkflow.description}</span>
            <span className="workflow-mobile-description">{view.phone.description}</span>
          </>}
        />
        {isBuilder ? <div className="workflow-toolbar">
          <Menu position="bottom-start" withinPortal>
            <Menu.Target><button className="workflow-version-trigger" type="button" aria-label="Workflow menu">
              <Badge className="workflow-version" color="gray">{view.versionLabel} <IconChevronDown size={12} /></Badge>
            </button></Menu.Target>
            {/* ponytail: plain list, fine below ~50 workflows; add a filter field if lists grow */}
            <Menu.Dropdown className="workflow-menu">
              <Menu.Label>Workflows</Menu.Label>
              {source.workflows.map(({ id, name }) => <Menu.Item key={id} onClick={() => openWorkflow(id)}
                aria-current={id === activeWorkflow.id ? 'true' : undefined}
                rightSection={id === activeWorkflow.id && <IconCheck size={13} aria-hidden="true" />}>{name}</Menu.Item>)}
              <Menu.Item onClick={() => setCreateOpen(true)}>New workflow…</Menu.Item>
              <Menu.Divider />
              <Menu.Item onClick={() => selectSection('Versions')}>Open version history</Menu.Item>
              <Menu.Item onClick={autoLayout}>Auto layout</Menu.Item>
            </Menu.Dropdown>
          </Menu>
          <Button className="workflow-validate workflow-toolbar-action" variant="surface" leftSection={<IconCheck size={15} />} onClick={() => void validate()}>Validate</Button>
          <Button className="workflow-run workflow-toolbar-action" variant="success" leftSection={<IconPlayerPlay size={15} />}
            disabled={!view.timeline} title={view.timeline ? undefined : runnerOffline}
            onClick={() => { setRunPreviewView('Execution Graph'); setSimulateRun(true); report('Simulated run shown · workflow was not executed'); }}>
            Run
          </Button>
          <Button className="workflow-save workflow-toolbar-action" variant="surface" leftSection={<IconDeviceFloppy size={15} />} loading={source.saving}
            disabled={source.saving} onClick={save}>
            Save
          </Button>
          {saveConflict && draftBaseVersion !== null && activeWorkflow.version > draftBaseVersion && (
            <Button className="workflow-toolbar-action" variant="light" type="button" onClick={reloadLatest}>
              Reload latest (v{activeWorkflow.version})
            </Button>
          )}
          <Button className="workflow-publish workflow-toolbar-action" variant="glow" leftSection={<IconUpload size={15} />} disabled={!publish}
            title={publish ? undefined : 'Workflow publishing is not connected'}
            onClick={() => publish && report(publish())}>Publish</Button>
        </div> : <div className="workflow-toolbar workflow-section-meta" aria-label="Workflow summary">
          {view.sectionBadges.map((badge) => <Badge className="workflow-section-meta-badge" key={badge}>{badge}</Badge>)}
          <span className={`workflow-section-concept${notice.isError ? ' workflow-status-error' : ''}`} role="status">
            {notice.text || view.sectionNote}
          </span>
        </div>}
      </div>
      <WorkflowSectionTabs section={section} onSelect={selectSection} />
      {isBuilder ? <>
      <nav className="workflow-mobile-tabs" aria-label="Workflow mobile sections">
        {mobileSections.map(([name, target]) => <button key={name} type="button" className={mobileSection === name ? 'selected' : ''}
          aria-current={mobileSection === name ? 'page' : undefined}
          onClick={() => navigateMobileSection(name, target)}>{name}</button>)}
      </nav>
      <div className="workflow-mobile-overview" id="workflow-mobile-overview">
        <WorkflowOverview mobile workflowID={activeWorkflow.id} designPreview={designPreview} />
      </div>
      <WorkflowPhoneRunCards run={view.phone.run}
        onAction={acknowledge && ((action) => report(acknowledge(action, 'no approval was recorded')))} />
      <DndContext onDragEnd={handleDragEnd}>
      <div className="workflow-editor">
      <WorkflowPalette onAdd={addComponent} />
      <Group
        className="workflow-center-group"
        orientation="vertical"
        defaultLayout={{ canvas: 63.15, preview: 36.85 }}
      >
        <Panel id="canvas" className="workflow-center-panel" minSize="40%">
      <div className="workflow-canvas-wrap" ref={canvasRef}>
        <div className="workflow-canvas-tools">
          <div className="workflow-preview-toolset" role="group" aria-label="Canvas tools">
            <button className={canvasMode === 'select' ? 'selected' : ''} type="button" aria-label="Select nodes"
              aria-pressed={canvasMode === 'select'} onClick={() => setCanvasMode('select')}>↖</button>
            <button className={canvasMode === 'pan' ? 'selected' : ''} type="button" aria-label="Pan canvas"
              aria-pressed={canvasMode === 'pan'} onClick={() => setCanvasMode('pan')}>✋</button>
            <button type="button" aria-label="Add custom block" onClick={() => addComponent(customBlock.type, customBlock.label)}>＋</button>
            <button type="button" aria-label="Fit graph to canvas" onClick={() => flow.current?.fitView({ ...canvasFitOptions,
              duration: 200 })}>□</button>
            <button type="button" aria-label="Toggle canvas fullscreen" onClick={() => {
              const canvas = canvasRef.current;
              if (!canvas) return;
              const action = document.fullscreenElement === canvas
                ? document.exitFullscreen() : canvas.requestFullscreen();
              void action.catch(() => report('Canvas fullscreen is unavailable', true));
            }}>⤢</button>
          </div>
          <div className="workflow-preview-zoom" role="group" aria-label="Canvas zoom">
            <button type="button" aria-label="Zoom out" onClick={() => flow.current?.zoomOut({ duration: 120 })}>−</button>
            <button className="workflow-zoom-level" type="button" aria-label="Reset canvas zoom"
              onClick={() => flow.current?.zoomTo(1, { duration: 120 })}>{Math.round(canvasZoom * 100)}%</button>
            <button type="button" aria-label="Zoom in" onClick={() => flow.current?.zoomIn({ duration: 120 })}>＋</button>
            <button type="button" aria-label="Toggle minimap" aria-pressed={miniMapVisible}
              onClick={() => setMiniMapVisible((visible) => !visible)}>▦</button>
          </div>
        </div>
        <WorkflowDropCanvas>
          <ReactFlow
            key={layoutRevision} nodes={nodes} edges={edges} nodeTypes={flowNodeTypes}
            onNodesChange={onNodesChange} onEdgesChange={onEdgesChange} onConnect={onConnect}
            onInit={(instance) => { flow.current = instance; setCanvasZoom(instance.getZoom()); }}
            onMoveEnd={(_, viewport) => setCanvasZoom(viewport.zoom)}
            nodesDraggable={canvasMode === 'select'} panOnDrag={canvasMode === 'pan'}
            // Preserve v12 stacking: edges should stay behind nodes, even when a node is selected.
            elevateEdgesOnSelect={false}
            onNodeClick={(_, node) => {
              setSelectedId(node.id);
              if (node.data.kind !== 'agent-router') setSettingsTab('Properties');
              setInspectorOpen(true);
            }} fitView fitViewOptions={canvasFitOptions} minZoom={0.2} attributionPosition="bottom-left"
          >
            {miniMapVisible && <MiniMap style={{ width: 128, height: 54 }} nodeColor="#8e52db" maskColor="#0b0b14bb" />}
          </ReactFlow>
        </WorkflowDropCanvas>
        <div className={`workflow-status workflow-preview-execution-flow${notice.isError ? ' workflow-status-error' : ''}`} aria-live="polite">
          <IconPlayerPlay size={16} />
          <div><b>{view.execution.title}</b><span>{notice.text || view.execution.idle}</span></div>
        </div>
      </div>
        </Panel>
        <Separator id="canvas-preview" className="workflow-resize-handle" />
        <Panel id="preview" className="workflow-center-panel" minSize="25%">
          <div className="workflow-run-preview" aria-label="Workflow execution preview">
            <div className="workflow-preview-heading">
              <div className="workflow-preview-tabs"><b>Run Preview</b><div role="tablist" aria-label="Run preview views">
                {runPreviewViews.map((name) => <button
                  key={name} type="button" role="tab" aria-selected={runPreviewView === name}
                  className={runPreviewView === name ? 'selected' : ''} disabled={!view.timeline || !simulateRun}
                  tabIndex={view.timeline && simulateRun && runPreviewView === name ? 0 : -1}
                  title={view.timeline ? undefined : 'Run a workflow to view execution details'}
                  onKeyDown={(event) => navigateTabList(event, runPreviewViews, setRunPreviewView)}
                  onClick={() => setRunPreviewView(name)}>{name}</button>)}
              </div></div>
              <label className="workflow-simulate-control">Simulate Run
                <button type="button" role="switch" aria-label="Simulate Run" aria-checked={Boolean(view.timeline) && simulateRun}
                  className="workflow-preview-toggle" disabled={!view.timeline} title={view.timeline ? undefined : runnerOffline}
                  onClick={() => setSimulateRun((enabled) => !enabled)} />
              </label>
            </div>
            {view.timeline && simulateRun ? <WorkflowRunPreview run={view.timeline} view={runPreviewView} />
              : <div className="workflow-preview-paused" role="status">{view.timeline ? <>
                <b>Simulation paused</b><span>Turn on Simulate Run to view execution details.</span>
              </> : <>
                <b>Execution preview unavailable</b>
                <span>The canvas does not run workflows directly. This graph has {nodes.length} components and {edges.length} connections
                  and has no recorded run. Choose it in Objectives → Plan to execute through WorkGraph.</span>
              </>}</div>}
          </div>
        </Panel>
      </Group>
      </div>
      </DndContext>
      <aside className="workflow-properties" hidden={!inspectorOpen}>
        <PanelHeading className="workflow-subheading" title={selected?.data.label ?? 'Selected component'}
          icon={selected && <span className="workflow-inspector-icon" aria-hidden="true"><InspectorIcon size={18} /></span>}
          actions={<div className="workflow-inspector-actions">
            <Menu position="bottom-end" withinPortal>
              <Menu.Target><ActionIcon className="workflow-inspector-action" variant="surface" aria-label="Component options">
                <IconDots size={16} aria-hidden="true" /></ActionIcon></Menu.Target>
              <Menu.Dropdown>
                <Menu.Item onClick={() => setSelectedId(nodes.find(({ data }) => data.kind === 'agent-router')?.id ?? '')}>Reset selection</Menu.Item>
                <Menu.Item color="red" disabled={!selected} onClick={deleteSelected}>Delete component</Menu.Item>
              </Menu.Dropdown>
            </Menu>
            <ActionIcon className="workflow-inspector-action" variant="surface" aria-label="Close component settings"
              onClick={() => setInspectorOpen(false)}><IconX size={16} aria-hidden="true" /></ActionIcon>
          </div>} />
        <div className="workflow-inspector-tabs" role="tablist" aria-label="Component settings">
          {nodeSettingsTabs.map((tab) => <button key={tab}
            type="button" role="tab" aria-selected={settingsTab === tab} aria-controls="router-settings-panel"
            tabIndex={tab === settingsTab && !(tab !== 'Properties' && !selectedNodeSettings) ? 0 : -1}
            className={settingsTab === tab ? 'selected' : ''} disabled={tab !== 'Properties' && !selectedNodeSettings}
            title={tab !== 'Properties' && !selectedNodeSettings
              ? designPreview ? 'Unavailable · this preview has no advanced settings for this component'
                : 'Unavailable · prompts, variables, and advanced settings are not stored by the control plane' : undefined}
            onKeyDown={(event) => navigateTabList(event, nodeSettingsTabs, setSettingsTab)}
            onClick={() => setSettingsTab(tab)}>{tab}</button>)}
        </div>
        {selected ? <>
          {settingsTab === 'Properties' && <section className="workflow-basic-configuration" aria-label="Basic configuration">
            <h4>Basic Configuration</h4>
            <div className="workflow-basic-fields">
              <TextInput classNames={fieldClasses}
                label="Node Name" value={selected.data.label}
                onChange={(event) => updateSelected('label', event.currentTarget.value)} maxLength={100}
                readOnly={Boolean(view.inspectorDescriptions)}
              />
              <TextInput classNames={fieldClasses} label="Type" value={selectedType} readOnly />
              <Textarea className="workflow-field-wide" classNames={fieldClasses}
                label="Description" value={view.inspectorDescriptions?.[selected.id] ?? selected.data.description}
                onChange={(event) => updateSelected('description', event.currentTarget.value)}
                maxLength={500} autosize minRows={2} readOnly={Boolean(view.inspectorDescriptions)}
              />
              {['agent-task', 'test-generator', 'code-reviewer'].includes(selected.data.kind) && <>
                <Select classNames={fieldClasses} label="Assigned CLI agent profile" placeholder="Choose an eligible profile"
                  data={agents.map((agent) => {
                    const personaMismatch = selected.data.persona_id && agent.persona_id !== selected.data.persona_id;
                    const reason = personaMismatch ? 'Profile is not bound to selected persona'
                      : profileIneligibility(agent, selected.data.kind, personas);
                    return { value: agent.id, label: `${agent.name} · ${agent.provider} · ${agent.model}${reason ? ` · ${reason}` : ''}`,
                      disabled: Boolean(reason) };
                  })} value={selected.data.agent_id || null} onChange={(value) => updateSelected('agent_id', value ?? '')}
                  searchable clearable />
                <Select classNames={fieldClasses} label="Required persona" placeholder="Use the profile's linked persona"
                  data={personas.filter((persona) => persona.status === 'active')
                    .map((persona) => ({ value: persona.id, label: `${persona.name} · v${persona.version}` }))}
                  value={selected.data.persona_id || null} onChange={(value) => updateSelected('persona_id', value ?? '')} clearable />
                {selected.data.agent_id && (() => {
                  const profile = agents.find((item) => item.id === selected.data.agent_id);
                  const reason = selected.data.persona_id && profile?.persona_id !== selected.data.persona_id
                    ? 'Selected profile is not bound to the required persona.'
                    : profileIneligibility(profile, selected.data.kind, personas);
                  return reason ? <Text size="xs" c="red" role="alert">{reason}</Text> : null;
                })()}
                {agentQuery.isError && <Text size="xs" role="alert">Could not load agent profiles: {errorMessage(agentQuery.error, 'request failed')}</Text>}
                {personaQuery.isError && <Text size="xs" role="alert">Could not load personas: {errorMessage(personaQuery.error, 'request failed')}</Text>}
                <Textarea className="workflow-field-wide" classNames={fieldClasses} label="Acceptance criteria (one per line)" value={(selected.data.acceptance ?? []).join('\n')}
                  onChange={(event) => updateAcceptance(event.currentTarget.value)} maxLength={2400} autosize minRows={2} />
              </>}
              {!designPreview && !['trigger', 'agent-task', 'test-generator', 'code-reviewer', 'integrate'].includes(selected.data.kind) &&
                <Text size="xs" role="status">Design-only node · this node is not supported by WorkGraph execution.</Text>}
              {!designPreview && selected.data.kind === 'trigger' && <Text size="xs" role="status">Executable structural node · starts the configured WorkGraph steps.</Text>}
              {!designPreview && selected.data.kind === 'integrate' && <Text size="xs" role="status">Zenchron integrates reviewed candidates and publishes the pull request.</Text>}
            </div>
          </section>}
          <WorkflowNodeSettings settings={selectedNodeSettings} tab={settingsTab} />
        </> : <p className="workflow-hint">Select a node on the canvas to edit it.</p>}
      </aside>
      </> : <WorkflowSectionView section={section} data={view.sections}
        onAction={acknowledge && ((action) => report(acknowledge(action, 'no workflow changes were saved')))}
        definition={definition} isSaving={source.saving} onSave={save}
        onDefinitionChange={(change) => setDefinition((current) => ({ ...current, ...change }))} />}
    </div>
  </section>;
}
