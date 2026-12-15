import { Fragment, useState } from 'react';
import { ArchivedProducts } from './ArchivedProducts';
import { RepositoryRequests } from './RepositoryRequests';
import type { CSSProperties, ReactNode } from 'react';
import { ActionIcon, Badge, Button, Menu, Modal, Progress, Text, TextInput } from '@mantine/core';
import {
  IconActivity, IconAffiliate, IconApps, IconBook, IconBrandFigma, IconBrandGithub, IconCalendarTime, IconChartBar,
  IconChevronDown, IconChevronRight, IconCode, IconCube, IconDots, IconFileText, IconFilter, IconFolder,
  IconGitBranch, IconHierarchy, IconHistory, IconHome, IconLink, IconMap2, IconMessages,
  IconPlayerPlay, IconPlus, IconRocket, IconSearch, IconShare, IconStack2, IconStar, IconTarget, IconUsers,
} from '@tabler/icons-react';
import { MetricCard } from './MetricCard';
import { PanelCard } from './PanelCard';
import { PanelHeading } from './PanelHeading';
import { ProductEditor } from './productEditor';
import type { ProductInput } from './productEditor';
import { useMockWorkspace } from './workspace-preview-data';
import { useLiveWorkspace } from './workspaceView';
import { WorkspaceExecution } from './WorkspaceExecution';
import { RepositoryIntelligence } from './RepositoryIntelligence';
import { EngineeringKnowledge } from './EngineeringKnowledge';
import { WorkspacePlanningLessons } from './WorkspacePlanningLessons';
import { planningLessonsPreview } from './workspace-preview-data';
import { WorkspaceProductKnowledge } from './WorkspaceProductKnowledge';
import { WorkspaceStories } from './WorkspaceStories';
import { storyPreview } from './story-preview';
import { ProductDelegation } from './ProductDelegation';
import { ProductAuthority } from './ProductAuthority';
import { DesignReferenceForm } from './DesignReferenceForm';
import { WorkspaceObjectiveStart } from './WorkspaceObjectiveStart';
import type { WorkspaceFacts, WorkspaceNote, WorkspaceObjectiveRow, WorkspaceStatusRow } from './workspaceView';
import './workspace-preview.css';

interface WorkspacePageProps extends WorkspaceFacts {
  designPreview?: boolean;
}

const tabs = ['Overview', 'Stories', 'Objectives', 'Repos', 'Files', 'Decisions', 'History', 'Knowledge', 'Configuration', 'Templates'] as const;
type WorkspaceTab = typeof tabs[number];
const workspaceFoci = {
  'All sections': {
    tabs,
    overview: ['roadmap', 'objectives', 'repositories', 'linked-workflows', 'files', 'people', 'release', 'decisions', 'analytics', 'configuration-history'],
  },
  'Product owner': { tabs: ['Overview', 'Stories', 'Objectives', 'Decisions', 'Knowledge', 'Configuration'], overview: ['roadmap', 'objectives', 'decisions', 'analytics', 'configuration-history'] },
  Engineer: { tabs: ['Overview', 'Objectives', 'Repos', 'Knowledge', 'Configuration', 'Templates'], overview: ['roadmap', 'objectives', 'repositories', 'linked-workflows', 'configuration-history'] },
  Designer: { tabs: ['Overview', 'Objectives', 'Files', 'Knowledge', 'Configuration'], overview: ['roadmap', 'objectives', 'files', 'configuration-history'] },
  'Security reviewer': { tabs: ['Objectives', 'Decisions', 'Knowledge', 'Configuration'], overview: ['objectives', 'decisions', 'configuration-history'] },
  'Platform operator': {
    tabs: ['Overview', 'Repos', 'Templates', 'Decisions', 'Knowledge', 'Configuration'], overview: ['repositories', 'linked-workflows', 'decisions', 'analytics', 'configuration-history'],
  },
} as const;
type WorkspaceFocus = keyof typeof workspaceFoci;
const noFavoritesReason = 'Favorites are not stored by the control plane';
const stateKey = (state: string) => state.toLowerCase().replaceAll(' ', '-');
const waitingStates = new Set(['scheduled', 'pending', 'draft', 'loading', 'unavailable', 'no-online-worker',
  'persona-unavailable', 'persona-data-unavailable', 'profile-disabled', 'cannot-run', 'codex-cli-not-ready',
  'claude-code-not-ready', 'checking-worker', 'checking-persona']);
const activeStates = new Set(['in-progress', 'agent-profile']);
const stateTone = (state: string) => {
  const key = stateKey(state);
  if (waitingStates.has(key)) return 'warning';
  if (key === 'planned') return 'neutral';
  return activeStates.has(key) ? 'info' : 'success';
};

function StateBadge({ state, title }: { state: string; title?: string }) {
  return <Badge className="workspace-mock-state" variant="status" data-tone={stateTone(state)} title={title}>{state}</Badge>;
}

const progressClasses = { root: 'workspace-progress' };
const searchClasses = { input: 'workspace-search-input', section: 'workspace-search-section' };

function Card({ title, description, icon, action, onAction, hidden, className, children }: {
  title: string; description?: string; icon: ReactNode; action?: ReactNode; onAction?: () => void;
  hidden?: boolean; className?: string; children: ReactNode;
}) {
  return <PanelCard className={`workspace-mock-card${className ? ` ${className}` : ''}${hidden ? ' is-hidden' : ''}`} withBorder>
    <PanelHeading title={title} description={description} icon={<span className="workspace-mock-card-icon">{icon}</span>}
      actions={action && (typeof action === 'string' && onAction
        ? <button className="workspace-mock-card-action" onClick={onAction} type="button">{action} →</button>
        : <span className="workspace-mock-card-action">{action}</span>)} />
    {children}
  </PanelCard>;
}

function Note({ note }: { note: WorkspaceNote }) {
  return <p className="workspace-mock-empty" role={note.alert ? 'alert' : undefined}>{note.text}</p>;
}

/** A row title with the secondary facts Live adds after it; the fixtures have none. */
function RowTitle({ title, detail }: { title: string; detail?: string }) {
  if (!detail) return <b>{title}</b>;
  return <b title={`${title} · ${detail}`}><span>{title}</span><span className="workspace-mock-row-detail"> · {detail}</span></b>;
}

function ObjectiveRows({ rows }: { rows: WorkspaceObjectiveRow[] }) {
  return <div className="workspace-mock-objectives">{rows.map((row) => <div key={row.title}>
    <span className={`workspace-mock-objective-status${row.done ? ' done' : ''}`} role="img"
      aria-label={row.done ? 'Completed objective' : 'Open objective'}>{row.done ? '✓' : ''}</span>
    {row.href ? <a href={row.href}><RowTitle title={row.title} detail={row.detail} /></a>
      : <RowTitle title={row.title} detail={row.detail} />}
    <Progress classNames={progressClasses} value={row.progress} color="#20ce91" /><small>{`${row.progress}%`}</small>
  </div>)}</div>;
}

function StatusRows({ rows }: { rows: WorkspaceStatusRow[] }) {
  return <div className="workspace-mock-list status-list">{rows.map(({ name, state, detail, href, note }) => <div key={`${name}-${href ?? state}`}>
    <span className="workspace-mock-run"><IconPlayerPlay size={12} fill="currentColor" /></span>
    <b>{href ? <a href={href}>{name}</a> : name}{detail && <small>{detail}</small>}</b>
    <StateBadge state={state} title={note} />
  </div>)}</div>;
}

export function WorkspacePage({ designPreview = false, ...facts }: WorkspacePageProps) {
  const [selectedID, setSelectedID] = useState(() => new URLSearchParams(window.location.search).get('product') ?? '');
  const mock = useMockWorkspace();
  const live = useLiveWorkspace(!designPreview, facts, selectedID);
  const source = designPreview ? mock : live;
  const [search, setSearch] = useState('');
  const [statusFilter, setStatusFilter] = useState('All');
  const [activeTab, setActiveTab] = useState<WorkspaceTab>('Overview');
  const [removing, setRemoving] = useState<{ id: string; name: string } | null>(null);
  const [removeError, setRemoveError] = useState('');
  const [showArchived, setShowArchived] = useState(false);
  const [showRepositoryRequests, setShowRepositoryRequests] = useState(false);
  const [removePending, setRemovePending] = useState(false);
  const [focus, setFocus] = useState<WorkspaceFocus>('All sections');
  const [roadmapView, setRoadmapView] = useState<'Roadmap' | 'Timeline'>('Roadmap');
  const [roadmapQuarter, setRoadmapQuarter] = useState<string>();
  const [deliveryRange, setDeliveryRange] = useState('Last 8 weeks');
  const [editor, setEditor] = useState<{ productID?: string } | null>(null);
  const [saveError, setSaveError] = useState('');
  const [shareOpen, setShareOpen] = useState(false);
  const [stakeholdersOpen, setStakeholdersOpen] = useState(false);
  const { products } = source;
  const selected = products.find((product) => product.id === selectedID) ?? products[0];
  const shareURL = new URL(window.location.href);
  if (selected) shareURL.searchParams.set('product', selected.id);
  const view = source.view(selected?.id, roadmapQuarter);
  const { metrics, roadmap, objectives, repositories, workflows, files, stakeholders, releases, decisions, history,
    configurationHistory, knowledge, delivery } = view;
  const visibleTabs = (workspaceFoci[focus].tabs as readonly WorkspaceTab[])
    .filter((tab) => !designPreview || tab !== 'History' && tab !== 'Configuration');
  const visibleProducts = products.filter((product) => product.name.toLowerCase().includes(search.trim().toLowerCase())
    && (statusFilter === 'All' || product.state === statusFilter));
  const isFavorite = Boolean(selected && source.favorites.includes(selected.id));
  const showAll = activeTab !== 'Overview';
  const objectiveList = activeTab === 'Objectives'
    ? { title: objectives.allTitle, rows: objectives.allRows, note: objectives.allNote } : objectives;
  const workflowList = activeTab === 'Templates'
    ? { title: workflows.templatesTitle, rows: workflows.templateRows, note: workflows.templatesNote } : workflows;
  const chartLine = delivery.chart && `M${delivery.chart.points.map((point) => point.join(' ')).join(' ')}`;

  function selectProduct(productID: string) {
    setSelectedID(productID);
    setActiveTab('Overview');
  }

  function selectFocus(value: WorkspaceFocus) {
    setFocus(value);
    if (!(workspaceFoci[value].tabs as readonly string[]).includes(activeTab)) setActiveTab(workspaceFoci[value].tabs[0]);
  }

  function cardIsHidden(card: string, availableTabs: readonly WorkspaceTab[]) {
    if (!availableTabs.includes(activeTab)) return true;
    if (focus === 'Security reviewer' && card === 'people') return true;
    return activeTab === 'Overview' && !(workspaceFoci[focus].overview as readonly string[]).includes(card);
  }

  function openEditor(productID?: string) {
    setSaveError('');
    setEditor({ productID });
  }

  function saveProduct(input: ProductInput) {
    source.saveProduct(input, editor?.productID).then((product) => {
      selectProduct(product.id);
      setEditor(null);
    }, (error: Error) => setSaveError(error.message));
  }

  return <section className="workspace-mock" aria-label="Product Workspace">
    <aside className="workspace-mock-directory" aria-label="Product workspaces">
      <PanelHeading title="Product Workspace" description="Organize engineering work by product, roadmap, and delivery." />
      <Button className="workspace-mock-new" variant="glow" fullWidth leftSection={<IconPlus size={13} aria-hidden="true" />}
        onClick={() => openEditor()}>New Workspace</Button>
      <div className="workspace-mock-search-row">
        <TextInput classNames={searchClasses} aria-label="Search products" placeholder="Search products…" leftSection={<IconSearch size={14} />}
          value={search} onChange={(event) => setSearch(event.currentTarget.value)} />
        <Menu position="bottom-end" withinPortal>
          <Menu.Target><ActionIcon className="workspace-mock-filter" variant="surface"
            aria-label={`Filter products: ${statusFilter}`}><IconFilter size={13} aria-hidden="true" /></ActionIcon></Menu.Target>
          <Menu.Dropdown>{source.statuses.map((filter) => <Menu.Item key={filter}
            onClick={() => setStatusFilter(filter)}>{filter}</Menu.Item>)}</Menu.Dropdown>
        </Menu>
      </div>
      <div className="workspace-mock-products">
        {!source.directoryNote && visibleProducts.map((product) => <button key={product.id} type="button" onClick={() => selectProduct(product.id)}
          aria-pressed={selected?.id === product.id} className={`workspace-mock-product${selected?.id === product.id ? ' selected' : ''}`}>
          <span className={`workspace-mock-product-icon ${product.icon}`}>{product.icon === 'chart' ? <IconChartBar size={17} />
            : product.icon === 'agents' ? <IconAffiliate size={17} /> : product.icon === 'workspace' ? <IconHierarchy size={17} />
              : product.icon === 'link' ? <IconLink size={17} /> : <IconStack2 size={17} />}</span>
          <span className="workspace-mock-product-copy"><b>{product.name}</b><small>{product.summary}</small></span>
          <Badge className="workspace-mock-product-state" variant="status" data-tone={product.healthy ? 'success' : 'warning'}>{product.state}</Badge>
          <IconChevronRight className="workspace-mock-chevron" size={13} />
        </button>)}
        {source.directoryNote ? <Note note={source.directoryNote} />
          : !visibleProducts.length && <p className="workspace-mock-empty">No products match your search.</p>}
        <button className="workspace-mock-all" onClick={() => { setSearch(''); setStatusFilter('All'); }} type="button"><IconApps size={15} /> All Products ({products.length}) <IconChevronRight size={13} /></button>
      </div>
    </aside>

    <div className="workspace-mock-detail">
      <header className="workspace-mock-heading">
        <span className="workspace-mock-product-icon large"><IconStack2 size={25} /></span>
        <div><div className="workspace-mock-name-row"><h1>{view.name}</h1><button className="workspace-mock-favorite" type="button"
          aria-label={`${isFavorite ? 'Remove' : 'Add'} ${view.name} ${isFavorite ? 'from' : 'to'} favorites`}
          aria-pressed={isFavorite} disabled={!source.toggleFavorite || !selected}
          title={source.toggleFavorite ? undefined : noFavoritesReason}
          onClick={() => selected && source.toggleFavorite?.(selected.id)}>
          <IconStar size={17} fill={isFavorite ? 'currentColor' : 'none'} /></button></div>
          <p>{view.description}</p>
          <span className="workspace-mock-meta"><b className={view.status.healthy ? undefined : 'attention'}>● {view.status.label}</b>
            {view.facts.map((fact) => <Fragment key={fact}><i /> {fact} </Fragment>)}</span></div>
        <Button className="workspace-mock-header-action" variant="surface" leftSection={<IconShare size={13} aria-hidden="true" />}
          onClick={() => setShareOpen(true)}>Share</Button>
        <Menu position="bottom-end" withinPortal>
          <Menu.Target><ActionIcon className="workspace-mock-menu" variant="surface" aria-label="Product actions">
            <IconDots size={16} aria-hidden="true" /></ActionIcon></Menu.Target>
          <Menu.Dropdown><Menu.Item onClick={() => setActiveTab('Overview')}>Open overview</Menu.Item>
            <Menu.Item disabled={!selected} onClick={() => openEditor(selected?.id)}>Edit product</Menu.Item>
            <Menu.Item onClick={() => openEditor()}>Add another product</Menu.Item>
            <Menu.Item color="red" disabled={!selected || !source.removeProduct}
              title={source.removeProduct ? undefined : 'Products are not stored in this preview.'}
              onClick={() => { if (!selected) return; setRemoveError(''); setRemoving({ id: selected.id, name: selected.name }); }}>Remove product…</Menu.Item>
            <Menu.Item disabled={!source.removeProduct} onClick={() => setShowArchived(true)}>Archived products…</Menu.Item>
            <Menu.Item disabled={!source.removeProduct} onClick={() => setShowRepositoryRequests(true)}>New repository…</Menu.Item>
            <Menu.Item component="a" href="#projects">Open repository inventory</Menu.Item>
            {/* The directory is hidden on narrow screens; this keeps product switching reachable there. */}
            {products.length > 0 && <Menu.Label>Switch product</Menu.Label>}
            {products.map((product) => <Menu.Item key={product.id} onClick={() => selectProduct(product.id)}>{product.name}</Menu.Item>)}
          </Menu.Dropdown>
        </Menu>
        <Button className="workspace-mock-add" variant="glow" leftSection={<IconPlus size={13} aria-hidden="true" />}
          onClick={() => openEditor()}>Add Product</Button>
      </header>

      <div className="workspace-mock-metrics">
        <MetricCard className="workspace-mock-metric health" label="Product Health" value={metrics.health.value} icon={<IconActivity size={14} />}
          detail={<span className={`workspace-mock-health${metrics.health.healthy ? '' : ' attention'}`}><b>{metrics.health.badge}</b>
            {metrics.health.trend && <svg viewBox="0 0 64 22" aria-hidden="true"><path d={metrics.health.trend} /></svg>}</span>} />
        <MetricCard className="workspace-mock-metric initiatives" label={metrics.initiatives.label} value={metrics.initiatives.value} icon={<IconStack2 size={14} />}
          trend={<span className="workspace-mock-initiative-trend">{metrics.initiatives.delta && <b>{metrics.initiatives.delta}</b>}
            {metrics.initiatives.caption && <small>{metrics.initiatives.caption}</small>}
            {metrics.initiatives.trend && <svg viewBox="0 0 64 26" role="img" aria-label="Active initiative trend">
              <path d={metrics.initiatives.trend} /></svg>}</span>} />
        <MetricCard className="workspace-mock-metric delivery" label="Delivery Metrics" value={metrics.delivery.value} icon={<IconChartBar size={14} />}
          trend={<span className="workspace-mock-delivery-trend"><span>{metrics.delivery.caption}{metrics.delivery.delta && <b>{metrics.delivery.delta}</b>}</span>
            {metrics.delivery.bars && <svg className="workspace-mock-delivery-bars" viewBox="0 0 58 30" role="img" aria-label="Delivery metrics trend">
              {metrics.delivery.bars.map((height, index) => <rect key={index} x={index * 9} y={30 - height} width="5" height={height} />)}
            </svg>}</span>} />
        <MetricCard className="workspace-mock-metric decisions" label={designPreview ? 'Recent Decisions' : 'Pending Decisions'}
          value={metrics.decisions.value} icon={<IconHistory size={14} />}
          trend={<IconStack2 className="workspace-mock-decisions-mark" size={34} aria-hidden="true" />}
          detail={metrics.decisions.detail} />
      </div>

      <nav className={`workspace-mock-tabs${designPreview ? '' : ' workspace-live-tabs'}`} aria-label="Product sections">
        {visibleTabs.map((tab) => <button key={tab} type="button" aria-current={activeTab === tab ? 'page' : undefined}
          onClick={() => setActiveTab(tab)} className={activeTab === tab ? 'active' : ''}>
          {tab === 'Overview' ? <IconHome size={13} /> : tab === 'Objectives' ? <IconTarget size={13} />
              : tab === 'Repos' ? <IconCode size={13} /> : tab === 'Files' ? <IconFolder size={13} />
              : tab === 'Decisions' ? <IconGitBranch size={13} /> : tab === 'History' ? <IconHistory size={13} />
                : tab === 'Configuration' ? <IconStack2 size={13} /> : tab === 'Stories' ? <IconMessages size={13} />
                : <IconStack2 size={13} />}{tab}
        </button>)}
        <label className="workspace-mock-focus"><span>Workspace focus</span>
          <select aria-label="Workspace focus" value={focus} onChange={(event) => selectFocus(event.currentTarget.value as WorkspaceFocus)}>
            {Object.keys(workspaceFoci).map((value) => <option key={value}>{value}</option>)}
          </select>
        </label>
      </nav>

      <div className={`workspace-mock-grid ${activeTab.toLowerCase()}`
        + `${activeTab === 'Decisions' || activeTab === 'Stories' || activeTab === 'Configuration' ? ' no-primary-cards' : ''}${designPreview ? '' : ' workspace-live-grid'}`}>
        <Card className="roadmap" title="Product Roadmap" description="Strategic delivery plan and key milestones" icon={<IconMap2 size={15} />}
          hidden={cardIsHidden('roadmap', ['Overview', 'Objectives'])}
          action={<span className="workspace-mock-roadmap-tabs">
            {(['Roadmap', 'Timeline'] as const).map((option) => <button key={option} type="button"
              aria-pressed={roadmapView === option} className={roadmapView === option ? 'selected' : ''}
              onClick={() => setRoadmapView(option)}>{option === 'Timeline' && <IconCalendarTime size={11} />}{option}</button>)}
            <Menu position="bottom-end" withinPortal>
              <Menu.Target><button type="button" aria-label="Choose roadmap quarter" disabled={!roadmap.quarters.length}
                title={roadmap.quarters.length ? undefined : 'No dated objectives to place on the roadmap'}>Quarterly<IconChevronDown size={10} /></button></Menu.Target>
              <Menu.Dropdown>{roadmap.quarters.map((quarter) => <Menu.Item key={quarter} onClick={() => setRoadmapQuarter(quarter)}>{quarter}</Menu.Item>)}</Menu.Dropdown>
            </Menu>
          </span>}>
          {roadmap.note ? <Note note={roadmap.note} /> : roadmapView === 'Roadmap' ? <div className="workspace-mock-roadmap"
            data-today={roadmap.todayAt ? '' : undefined} style={{ '--workspace-today': roadmap.todayAt } as CSSProperties}>
            <div className="workspace-mock-quarter-labels"><span />{roadmap.labels.map((label, index) => <span
              key={`${label.text}-${index}`} className={label.today ? 'today' : undefined}>{label.text}</span>)}</div>
            {roadmap.rows.map((row) => <div className="workspace-mock-roadmap-row" key={row.name}>
              <span className={`workspace-mock-dot ${row.tone}`} /> <b title={row.detail}>{row.name}</b><div className="workspace-mock-track">
                {row.bar && <span className={row.tone} style={row.bar} role="img"
                  aria-label={`${row.status}${row.detail ? ` · ${row.detail}` : ''}`}
                  title={`${row.status}${row.detail ? ` · ${row.detail}` : ''}`}><span>{row.status}</span></span>}</div>
            </div>)}
          </div> : <div className="workspace-mock-timeline">{roadmap.rows.map((row) => <div className="workspace-mock-timeline-row" key={row.name}>
            <span className={`workspace-mock-dot ${row.tone}`} /><b>{row.name}</b><small>{row.detail ? `${row.status} · ${row.detail}` : row.status}</small></div>)}</div>}
        </Card>
        <Card className="objectives" title={objectiveList.title} icon={<IconTarget size={15} />} action="View All"
          onAction={() => setActiveTab('Objectives')}
          hidden={cardIsHidden('objectives', ['Overview', 'Objectives'])}>
          {objectiveList.note ? <Note note={objectiveList.note} /> : <ObjectiveRows rows={objectiveList.rows} />}
          {!designPreview && selected && <WorkspaceObjectiveStart key={selected.id} productID={selected.id}
            productName={selected.name} defaultWorkflowID={source.editable(selected.id)?.default_workflow_id}
            projects={(source.repositories ?? []).filter((project) =>
              source.editable(selected.id)?.repository_ids.includes(project.id))} />}
          {/* The Objectives tab also shows how each objective is being executed: units, handoffs, findings, decisions, PR. */}
        {activeTab === 'Objectives' && <WorkspaceExecution sampleData={designPreview} productID={selected?.id} objectiveIDs={facts.objectives
            ?.filter((objective) => objective.product_id === selected?.id).map((objective) => objective.id)}
            objectivesLoading={facts.objectivesLoading} objectivesError={facts.objectivesError}
            agentRuns={facts.agentRuns} agentRunsLoading={facts.agentRunsLoading} agentRunsError={facts.agentRunsError} />}
        </Card>

        <Card className="repositories" title={repositories.title} icon={<IconCode size={15} />} action="View All"
          onAction={() => setActiveTab('Repos')}
          hidden={cardIsHidden('repositories', ['Overview', 'Repos'])}>
          {repositories.note ? <Note note={repositories.note} /> : <div className="workspace-mock-list">
            {(showAll ? repositories.allRows : repositories.rows).map((repository) => <div key={repository.name}>
              <IconBrandGithub className="workspace-mock-git-icon" size={13} aria-hidden="true" />
              <RowTitle title={repository.name} detail={repository.detail} /><span className="workspace-mock-repo-branch">{repository.branch}</span></div>)}
            {repositories.more && (!showAll || repositories.allRows.length === repositories.rows.length) && <small>{repositories.more}</small>}</div>}
        </Card>
        {selected && (!designPreview || !cardIsHidden('repository-intelligence', ['Repos'])) && <Card
          className="repository-intelligence" title="Repository Intelligence"
          description="Repository model, availability, freshness, and linked sources" icon={<IconCode size={15} />}
          hidden={cardIsHidden('repository-intelligence', ['Repos'])}>
          <RepositoryIntelligence productID={selected.id} mock={designPreview} />
        </Card>}
        <Card className="linked-workflows" title={workflowList.title}
          icon={<IconHierarchy size={15} />} action="View All" onAction={() => setActiveTab('Templates')}
          hidden={cardIsHidden('linked-workflows', ['Overview', 'Repos', 'Templates'])}>
          {workflowList.note && <Note note={workflowList.note} />}
          {workflowList.rows.length > 0 && <StatusRows rows={workflowList.rows} />}
        </Card>
        <Card className="files" title="Design / Docs / Files" icon={<IconFileText size={15} />} action="View All"
          onAction={() => setActiveTab('Files')}
          hidden={cardIsHidden('files', ['Overview', 'Files'])}>
          {files.note ? <Note note={files.note} /> : files.references ? <ul className="workspace-mock-list files" aria-label="Design references">
            {files.references.map((reference) => <li key={reference.id}><span><IconFileText size={14} aria-hidden="true" /></span>
              <b><a href={reference.href} target="_blank" rel="noreferrer">{reference.title}</a></b><em>{reference.detail}</em></li>)}</ul>
            : <div className="workspace-mock-list files">{files.rows.map(([name, count], i) => <div key={name}>
            <span>{i === 0 ? <IconBrandFigma size={14} /> : i === 1 ? <IconBook size={14} /> : i === 2 ? <IconFileText size={14} /> : <IconFolder size={14} />}</span><b>{name}</b><em>{count}</em></div>)}</div>}
        </Card>
        <Card className="people" title={stakeholders.title} icon={<IconUsers size={15} />} action="Manage"
          onAction={() => setStakeholdersOpen(true)}
          hidden={cardIsHidden('people', ['Overview', 'Decisions'])}>
          {stakeholders.note ? <Note note={stakeholders.note} /> : <div className="workspace-mock-list people">{stakeholders.rows.map(({ name, role, avatar }) => <div key={name}>
            <span>{avatar ? <img src={avatar} alt="" /> : name.slice(0, 1)}</span><b>{name}</b><small>{role}</small></div>)}
            {stakeholders.more && <small>{stakeholders.more}</small>}</div>}
        </Card>
      </div>
    </div>

    <div className={`workspace-mock-bottom ${activeTab.toLowerCase()}${delivery.chart ? '' : ' chartless-metrics'}`}>
      <Card className="release" title="Release Streams" description="Coordinated release trains and environments" icon={<IconRocket size={15} />} action="View All"
        onAction={() => setActiveTab('Templates')}
        hidden={cardIsHidden('release', ['Overview', 'Templates'])}>
        {releases.note ? <Note note={releases.note} /> : <div className="workspace-mock-list release-list">{releases.rows.map(({ name, state, version, progress, tone }) => <div key={name}>
          <IconCube className={`workspace-mock-release-icon ${tone}`} size={16} /><b>{name}</b><StateBadge state={state} /><small>{version}</small>
          <Progress classNames={progressClasses} value={progress} color={tone === 'green' ? '#2ecb92' : tone === 'blue' ? 'blue.5' : 'violet.5'} /><small className="release-progress-label">{`${progress}%`}</small></div>)}</div>}
      </Card>
        <Card className="decisions" title={designPreview ? 'Recent Decisions' : 'Objective Decisions'} icon={<IconHistory size={15} />} action="View All"
        onAction={() => setActiveTab('Decisions')}
        hidden={cardIsHidden('decisions', ['Overview', 'Decisions'])}>
        {decisions.note ? <Note note={decisions.note} /> : <div className="workspace-mock-list decision-list">{decisions.rows.map(({ name, state, time, href }) => <div key={name}>
          <IconFileText size={13} /><b>{href ? <a href={href}>{name}</a> : name}</b>
          <StateBadge state={state} />{time && <small>{time}</small>}</div>)}</div>}
      </Card>
      {!designPreview && <Card className="history" title={`WorkGraph History (${history.rows.length})`} icon={<IconHistory size={15} />} action="View All"
        onAction={() => setActiveTab('History')} hidden={activeTab !== 'Overview' && activeTab !== 'History'}>
        {history.warning && <Note note={history.warning} />}
        {history.note ? <Note note={history.note} /> : <div className="workspace-mock-list status-list history-list">
          {(showAll ? history.rows : history.rows.slice(0, 5)).map((item) => <div key={item.id}>
            <IconHistory size={13} aria-hidden="true" />
            <b><a href={item.href}>{item.title}</a><small>{item.id}</small><small>{item.detail}</small></b>
            <StateBadge state={item.state} />
          </div>)}
        </div>}
      </Card>}
      {!designPreview && <Card className="configuration-history" title={`Configuration History (${configurationHistory.rows.length})`}
        icon={<IconStack2 size={15} />} action="View All" onAction={() => setActiveTab('Configuration')}
        hidden={cardIsHidden('configuration-history', ['Overview', 'Configuration'])}>
        {configurationHistory.note && <Note note={configurationHistory.note} />}
        {configurationHistory.rows.length > 0 && <div className="workspace-mock-list configuration-history-list">
          {configurationHistory.rows.map((item) => <div key={item.revision}>
            <IconHistory size={13} aria-hidden="true" />
            <b>Revision {item.revision}<small>{item.name} · {item.description || 'No description'}</small>
              <small>{item.repositories} repositories · {item.workflow}</small>
              <small>Changed {item.changedAt} · {item.changedBy}</small></b>
            <StateBadge state={item.current ? 'Current' : 'Recorded'} />
          </div>)}
        </div>}
      </Card>}
      {!designPreview && activeTab === 'Files' && selected && <Card className="design-reference" title="Add a design reference"
        description="Documents committed to product repositories, pinned to a commit" icon={<IconFileText size={15} />}>
        <DesignReferenceForm productID={selected.id} />
      </Card>}
      {!designPreview && activeTab === 'Configuration' && selected && <Card className="delegation" title="Plan approval delegation"
        description="Manual approval unless a person delegates it within explicit limits" icon={<IconStack2 size={15} />}>
        <ProductDelegation productID={selected.id} />
      </Card>}
      {!designPreview && activeTab === 'Configuration' && selected && <Card className="authority" title="Review policy and delivery authority"
        description="Read-only: what this product's plans must contain and who may deliver for it" icon={<IconStack2 size={15} />}>
        <ProductAuthority productID={selected.id} />
      </Card>}
      {activeTab === 'Stories' && (designPreview || selected) && <Card className="stories" title="Stories"
        description="Client conversations, questions, answers and decisions, kept as recorded" icon={<IconMessages size={15} />}>
        <WorkspaceStories productID={selected?.id ?? ''} sample={designPreview ? storyPreview : undefined} />
      </Card>}
      {(!designPreview || activeTab === 'Knowledge') && <Card className="knowledge" title={`Product Knowledge (${knowledge.rows.length})`}
        icon={<IconBook size={15} />} hidden={cardIsHidden('knowledge', ['Overview', 'Knowledge'])}>
        {designPreview ? knowledge.note && <Note note={knowledge.note} />
          : knowledge.note ? <Note note={knowledge.note} /> : selected && <WorkspaceProductKnowledge productID={selected.id}
          rows={showAll ? knowledge.rows : knowledge.rows.slice(0, 5)} productRevision={knowledge.productRevision}
          organizationRevision={knowledge.organizationRevision} />}
      </Card>}
      {selected && (!designPreview || !cardIsHidden('engineering-knowledge', ['Knowledge'])) && <Card
        className="engineering-knowledge" title="Engineering Knowledge"
        description="Recorded findings, decisions, and regression obligations" icon={<IconBook size={15} />}
        hidden={cardIsHidden('engineering-knowledge', ['Knowledge'])}>
        <EngineeringKnowledge productID={selected.id} mock={designPreview} />
      </Card>}
      {activeTab === 'Knowledge' && (designPreview || selected) && <Card className="planning-lessons" title="Planning Lessons"
        description="Advisory lessons from recorded failures and reviews; they change no rule or gate" icon={<IconBook size={15} />}
        hidden={cardIsHidden('planning-lessons', ['Knowledge'])}>
        <WorkspacePlanningLessons sample={designPreview ? planningLessonsPreview : undefined}
          repositories={(source.repositories ?? []).filter((project) => selected
            && source.editable(selected.id)?.repository_ids.includes(project.id) && project.git_remote)
            .map((project) => project.git_remote)} />
      </Card>}
      <Card className="analytics" title="Delivery Metrics" icon={<IconChartBar size={15} />}
        hidden={cardIsHidden('analytics', ['Overview'])}
        action={<Menu position="bottom-end" withinPortal>
          <Menu.Target><button className="workspace-mock-range" type="button" aria-label="Choose delivery metrics time range"
            disabled={!delivery.ranges.length} title={delivery.ranges.length ? undefined
              : delivery.note?.text ?? 'No time-series delivery data is recorded.'}>
            {delivery.ranges.length ? deliveryRange : 'No time trend'}<IconChevronDown size={11} /></button></Menu.Target>
          <Menu.Dropdown>{delivery.ranges.map((range) => <Menu.Item key={range} onClick={() => setDeliveryRange(range)}>{range}</Menu.Item>)}</Menu.Dropdown>
        </Menu>}>
        {delivery.note ? <Note note={delivery.note} /> : <div className={`workspace-mock-analytics${delivery.chart && chartLine ? ' with-chart' : ''}`}>
          {delivery.metrics(deliveryRange).map(([label, value, delta]) => <div key={label}><span>{label}</span><b>{value} <small>{delta}</small></b></div>)}
          {delivery.chart && chartLine && <svg viewBox="0 0 150 90" preserveAspectRatio="none" role="img" aria-label={delivery.chart.label}>
            <defs><linearGradient id="workspace-mock-chart-fill" x1="0" x2="0" y1="0" y2="1"><stop stopColor="#c878ff" stopOpacity=".3" /><stop offset="1" stopColor="#c878ff" stopOpacity="0" /></linearGradient></defs>
            <g className="workspace-mock-grid">{[10, 27, 44, 61].map((y) => <path key={y} d={`M0 ${y}H150`} />)}</g>
            <path className="workspace-mock-area" d={`${chartLine}V72H1Z`} />
            <path className="workspace-mock-line" d={chartLine} />
            <g className="workspace-mock-points">{delivery.chart.points.map(([x, y]) => <circle key={`${x}-${y}`} cx={x} cy={y} r="1.5" />)}</g>
            <g className="workspace-mock-axis">{delivery.chart.dates.map((date, index, dates) => (dates.length - 1 - index) % 2 === 0 &&
              <text key={date} x={index * 150 / Math.max(dates.length - 1, 1)} y="86"
                textAnchor={index === dates.length - 1 ? 'end' : 'middle'}>{date}</text>)}</g>
          </svg>}</div>}
      </Card>
    </div>
    <Modal opened={Boolean(removing)} onClose={() => { if (!removePending) setRemoving(null); }}
      closeOnEscape={!removePending} closeOnClickOutside={!removePending} withCloseButton={!removePending}
      title="Remove product" centered>
      <Text size="sm">Remove <b>{removing?.name}</b> from the product list?</Text>
      <Text size="sm" mt="xs">The product is archived: its objectives, work graph history, configuration history and knowledge
        are kept. Linked local checkouts and GitHub repositories are not touched or deleted.</Text>
      {removeError && <Text className="form-error" role="alert" mt="xs">{removeError}</Text>}
      <div className="workspace-form-actions">
        <Button variant="subtle" disabled={removePending} onClick={() => setRemoving(null)}>Cancel</Button>
        <Button color="red" loading={removePending} onClick={() => {
          if (!removing || !source.removeProduct || removePending) return;
          const productID = removing.id;
          setRemovePending(true);
          source.removeProduct(productID).then(() => {
            setRemoving(null);
            setSelectedID((current) => current === productID ? '' : current);
            setActiveTab('Overview');
          }).catch((cause: unknown) => setRemoveError(
            cause instanceof Error ? cause.message : 'Could not remove the product.'
          )).finally(() => setRemovePending(false));
        }}>Remove product</Button>
      </div>
    </Modal>
    {source.removeProduct && <RepositoryRequests opened={showRepositoryRequests} onClose={() => setShowRepositoryRequests(false)}
      onOpenProduct={(productID) => { setShowRepositoryRequests(false); selectProduct(productID); }} />}
    {source.removeProduct && <ArchivedProducts opened={showArchived} onClose={() => setShowArchived(false)}
      onRestored={(productID) => { setShowArchived(false); selectProduct(productID); }} />}
    <ProductEditor opened={editor !== null} live={!designPreview}
      product={editor?.productID ? source.editable(editor.productID) : undefined}
      projects={source.repositories} repositoryNote={source.editorNote} onClose={() => setEditor(null)}
      onSave={saveProduct} isSaving={source.saving} error={saveError} />
    <Modal opened={shareOpen} onClose={() => setShareOpen(false)} title="Share Product Workspace" centered>
      <p>{source.shareNote}</p>
      <TextInput aria-label="Workspace link" value={shareURL.toString()} readOnly />
    </Modal>
    <Modal opened={stakeholdersOpen} onClose={() => setStakeholdersOpen(false)} title="Stakeholders" centered>
      <p>{stakeholders.manageNote}</p>
    </Modal>
  </section>;
}
