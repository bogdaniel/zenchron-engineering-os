import React, { useCallback, useEffect, useRef, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { MantineProvider, Menu, SegmentedControl, Text, TextInput } from '@mantine/core';
import { useMediaQuery } from '@mantine/hooks';
import { QueryClient, QueryClientProvider, useQuery } from '@tanstack/react-query';
import { z } from 'zod';
import {
  IconActivity,
  IconBell,
  IconBrandGithub,
  IconChartBar,
  IconChevronDown,
  IconLogout,
  IconSearch,
  IconStack2,
} from '@tabler/icons-react';
import '@mantine/core/styles.css';
import '@mantine/charts/styles.css';
import { objectivesSchema, ObjectivesPage } from './objectives';
import { projectsSchema, ProjectsPage } from './projects';
import { WorkflowsPage } from './workflows';
import { ReviewsPage } from './reviews';
import { AgentsPage } from './agents';
import { loadAgentRuns } from './agentsData';
import { SystemPage } from './system';
import { ReportsPage } from './reports';
import { WorkspacePage } from './workspace';
import { OverviewPage } from './OverviewPage';
import { Sidebar } from './Sidebar';
import { PageHeading } from './PageHeading';
import { PanelCard } from './PanelCard';
import { PageErrorBoundary } from './PageErrorBoundary';
import { describeProvider, workerProvidersSchema } from './agentRunQueue';
import './style.css';
import './overview.css';
import './monaco.css';

const pageIDs = [
  'overview', 'objectives', 'workflows', 'agents', 'projects', 'workspace', 'reviews', 'integrations', 'reports',
  'settings', 'login',
];
const searchablePages = [
  ['Overview', 'overview'], ['Objectives', 'objectives'], ['Workflows', 'workflows'], ['Agents', 'agents'],
  ['Projects', 'projects'], ['Product Workspace', 'workspace'], ['Reviews', 'reviews'], ['Integrations', 'integrations'],
  ['Reports', 'reports'], ['Settings', 'settings'],
] as const;
type DashboardMode = 'mock' | 'live';
const localDevelopment = window.location.hostname === '127.0.0.1' || window.location.hostname === 'localhost';
/**
 * Mock exists for local development only: a local address starts in Mock and honours `?mode=mock|live`.
 * Any other host is always Live, so a deployed dashboard can never show sample data.
 */
function modeFromLocation(): DashboardMode {
  if (!localDevelopment) return 'live';
  return new URLSearchParams(window.location.search).get('mode') === 'live' ? 'live' : 'mock';
}
function pageFromHash() {
  const page = window.location.hash.slice(1);
  return pageIDs.includes(page) ? page : 'overview';
}
function isSystemRoute(page: string) {
  return page === 'settings' || page === 'integrations';
}
function dashboardOAuthReturnPath(location: URL): string {
  const selection = new URLSearchParams();
  const encoder = new TextEncoder();
  const fragment = pageIDs.includes(location.hash.slice(1)) ? location.hash : '';
  const path = () => `/${selection.size ? `?${selection.toString()}` : ''}${fragment}`;
  for (const key of ['mode', 'objective', 'tab', 'graph_id', 'decision']) {
    const value = location.searchParams.get(key);
    if (value === null || encoder.encode(value).length > 256 || /[\0\r\n]/.test(value)) continue;
    selection.set(key, value);
    if (encoder.encode(path()).length > 2048) selection.delete(key);
  }
  return path();
}

const queryClient = new QueryClient();
const dashboardHistoryPositionKey = 'zenchronDashboardHistoryPosition';
let authSessionGeneration = 0;
async function clearProtectedQueryData(updateSessionCache = true) {
  authSessionGeneration += 1;
  queryClient.setQueryData(['auth-session-generation'], authSessionGeneration);
  const cachedSession = queryClient.getQueryData<{ sessionGeneration?: number }>(['auth-session']);
  if (updateSessionCache && cachedSession?.sessionGeneration !== undefined) {
    queryClient.setQueryData(['auth-session'], { ...cachedSession, sessionGeneration: authSessionGeneration });
  }
  await queryClient.cancelQueries({ predicate: (query) =>
    query.queryKey[0] !== 'auth-session' && query.queryKey[0] !== 'control-plane-health' });
  queryClient.removeQueries({ predicate: ({ queryKey }) =>
    queryKey[0] !== 'auth-session' && queryKey[0] !== 'control-plane-health' });
}
async function clearAuthenticatedQueryData() {
  queryClient.setQueryData(['auth-session'], { authenticated: false, local: false, login: '' });
  await clearProtectedQueryData();
  queryClient.setQueryData(['auth-session'], { authenticated: false, local: false, login: '' });
}
const healthResponse = z.object({ status: z.literal('ok') });
const authResponse = z.object({ authenticated: z.boolean(), local: z.boolean(), login: z.string(),
  avatar_url: z.string().optional(), github_write_configured: z.boolean().optional() });
type AuthSession = z.infer<typeof authResponse> & { sessionGeneration: number };
const workersResponse = z.array(
  z.object({
    id: z.string(),
    name: z.string(),
    status: z.enum(['online', 'offline']),
    last_seen: z.string(),
    providers: workerProvidersSchema,
  }),
);
function App() {
  const [activePage, setActivePage] = useState(pageFromHash);
  const activePageRef = useRef(activePage);
  activePageRef.current = activePage;
  const [mode, setMode] = useState(modeFromLocation);
  const modeRef = useRef(mode);
  modeRef.current = mode;
  const activeRelease = useQuery({
    queryKey: ['managed-release'],
    enabled: localDevelopment && mode === 'live' && queryClient.getQueryState(['auth-session'])?.status === 'success' &&
      queryClient.getQueryData<AuthSession>(['auth-session'])?.authenticated === true,
    queryFn: async ({ signal }) => {
      const response = await fetch('/api/v1/system/update', { signal });
      if (!response.ok) throw new Error(`Managed release check failed: ${response.status}`);
      return z.object({ running_revision: z.string(), state: z.string() }).parse(await response.json());
    },
    retry: 20,
    retryDelay: 1000,
    refetchInterval: (query) => ['checking', 'building', 'verifying', 'waiting_for_runs', 'activating']
      .includes(query.state.data?.state ?? '') ? 2000 : 30_000,
  });
  const [searchTerm, setSearchTerm] = useState('');
  const [searchOpen, setSearchOpen] = useState(false);
  // Matches the compact header breakpoint in style.css, where the search is too narrow for the mock's insets.
  const isCompactHeader = useMediaQuery('(max-width: 1150px)');
  const [logoutError, setLogoutError] = useState<string | null>(null);
  const [settingsHasPendingChanges, setSettingsHasPendingChanges] = useState(false);
  const settingsPendingRef = useRef(settingsHasPendingChanges);
  settingsPendingRef.current = settingsHasPendingChanges;
  const [settingsSaveInProgress, setSettingsSaveInProgress] = useState(false);
  const settingsSavePendingRef = useRef(settingsSaveInProgress);
  settingsSavePendingRef.current = settingsSaveInProgress;
  const activeAuthSessionGeneration = useRef<number | null>(null);
  const [currentAuthSessionGeneration, setCurrentAuthSessionGeneration] = useState(authSessionGeneration);
  const historyPositionRef = useRef(0);
  const popstateLocationRef = useRef('');
  const updateSettingsPending = useCallback((pending: boolean, saving: boolean, sessionGeneration?: number) => {
    const currentSession = queryClient.getQueryData<AuthSession>(['auth-session']);
    if (sessionGeneration !== undefined && currentSession?.sessionGeneration !== sessionGeneration) return;
    settingsPendingRef.current = pending;
    setSettingsHasPendingChanges(pending);
    settingsSavePendingRef.current = saving;
    setSettingsSaveInProgress(saving);
  }, []);
  const searchInput = useRef<HTMLInputElement>(null);
  const loginRoute = activePage === 'login';
  const signInReturnTo = loginRoute ? undefined : dashboardOAuthReturnPath(new URL(window.location.href));
  const signInHref = signInReturnTo ? `/auth/github?return=${encodeURIComponent(signInReturnTo)}` : '/auth/github';
  const pushDashboardHistory = (url: string) => {
    const state = window.history.state && typeof window.history.state === 'object' ? window.history.state : {};
    const position = historyPositionRef.current + 1;
    window.history.pushState({ ...state, [dashboardHistoryPositionKey]: position }, '', url);
    historyPositionRef.current = position;
  };
  useEffect(() => {
    const state = window.history.state && typeof window.history.state === 'object' ? window.history.state : {};
    const storedPosition = (state as Record<string, unknown>)[dashboardHistoryPositionKey];
    const initialPosition = typeof storedPosition === 'number' && Number.isSafeInteger(storedPosition) ? storedPosition : 0;
    if (initialPosition !== storedPosition) {
      window.history.replaceState({ ...state, [dashboardHistoryPositionKey]: initialPosition }, '');
    }
    historyPositionRef.current = initialPosition;
    const syncPage = (event: Event) => {
      const location = window.location.href;
      let historyDirection = 0;
      let isDirectNavigation = false;
      if (event.type === 'popstate') {
        const currentPosition = historyPositionRef.current;
        const poppedState = (event as PopStateEvent).state;
        const poppedPosition = poppedState && typeof poppedState === 'object'
          ? (poppedState as Record<string, unknown>)[dashboardHistoryPositionKey] : undefined;
        const nextURL = new URL(location);
        const changedHashWithoutPosition = !Number.isSafeInteger(poppedPosition) &&
          nextURL.hash.slice(1) !== activePageRef.current;
        if (changedHashWithoutPosition || poppedPosition === currentPosition) {
          isDirectNavigation = true;
          const position = currentPosition + 1;
          window.history.replaceState({ ...poppedState, [dashboardHistoryPositionKey]: position }, '', location);
          historyPositionRef.current = position;
        } else {
          const nextPosition = typeof poppedPosition === 'number' && Number.isSafeInteger(poppedPosition)
            ? poppedPosition : currentPosition - 1;
          historyDirection = Math.sign(nextPosition - currentPosition) || -1;
          historyPositionRef.current = nextPosition;
        }
        popstateLocationRef.current = location;
      }
      if (event.type === 'hashchange') {
        if (popstateLocationRef.current === location) {
          popstateLocationRef.current = '';
          return;
        }
        popstateLocationRef.current = '';
        const state = window.history.state && typeof window.history.state === 'object' ? window.history.state : {};
        const position = historyPositionRef.current + 1;
        window.history.replaceState({ ...state, [dashboardHistoryPositionKey]: position }, '', location);
        historyPositionRef.current = position;
        historyDirection = 1;
        isDirectNavigation = true;
      }
      const page = pageFromHash();
      const nextMode = modeFromLocation();
      const leavingSettings = isSystemRoute(activePageRef.current) &&
        (!isSystemRoute(page) || nextMode !== modeRef.current);
      const restoreNavigation = () => {
        if (isDirectNavigation) {
          const previousURL = new URL(window.location.href);
          previousURL.hash = activePageRef.current;
          previousURL.searchParams.set('mode', modeRef.current);
          window.history.replaceState(window.history.state, '', previousURL);
          return;
        }
        window.history.go(-historyDirection);
      };
      if (leavingSettings && settingsSavePendingRef.current) {
        window.alert('Settings are saving. Wait for the save to finish before navigating.');
        restoreNavigation();
        return;
      }
      if (leavingSettings && settingsPendingRef.current && !window.confirm('Discard unsaved Settings changes?')) {
        restoreNavigation();
        return;
      }
      if (leavingSettings && settingsPendingRef.current) updateSettingsPending(false, false);
      setActivePage(page);
      setMode(nextMode);
    };
    window.addEventListener('popstate', syncPage);
    window.addEventListener('hashchange', syncPage);
    return () => {
      window.removeEventListener('popstate', syncPage);
      window.removeEventListener('hashchange', syncPage);
    };
  }, [updateSettingsPending]);
  useEffect(() => {
    const revision = activeRelease.data?.running_revision;
    if (!revision) return;
    const storageKey = 'zenchron-managed-release';
    const previous = window.sessionStorage.getItem(storageKey);
    window.sessionStorage.setItem(storageKey, revision);
    if (previous && previous !== revision) window.location.reload();
  }, [activeRelease.data?.running_revision]);
  useEffect(() => {
    const focusSearch = (event: KeyboardEvent) => {
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'k') {
        event.preventDefault();
        searchInput.current?.focus();
      }
    };
    window.addEventListener('keydown', focusSearch);
    return () => window.removeEventListener('keydown', focusSearch);
  }, []);
  const auth = useQuery({
    queryKey: ['auth-session'],
    queryFn: async ({ signal }) => {
      const generation = authSessionGeneration;
      const response = await fetch('/api/v1/auth/session', { signal });
      if (!response.ok) throw Object.assign(new Error(`Session check failed: ${response.status}`), { status: response.status });
      const session = authResponse.parse(await response.json());
      if (generation !== authSessionGeneration) return { authenticated: false, local: false, login: '',
        sessionGeneration: authSessionGeneration };
      const previousSession = queryClient.getQueryData<AuthSession>(['auth-session']);
      if (previousSession?.authenticated && session.authenticated &&
        (previousSession.login !== session.login || previousSession.local !== session.local)) {
        await clearProtectedQueryData();
      }
      return { ...session, sessionGeneration: authSessionGeneration };
    },
    retry: false,
  });
  useEffect(() => queryClient.getQueryCache().subscribe((event) => {
    if (event.query.queryKey[0] === 'auth-session' && event.type === 'updated' && event.action.type === 'success') {
      window.dispatchEvent(new Event('zenchron:auth-session-applied'));
    }
  }), []);
  const unauthorized = (auth.error as (Error & { status?: number }) | null)?.status === 401;
  const endAuthenticatedSession = useCallback(async () => {
    const cachedSession = queryClient.getQueryData<AuthSession>(['auth-session']);
    if (activeAuthSessionGeneration.current === null && cachedSession?.authenticated !== true) return;
    activeAuthSessionGeneration.current = null;
    updateSettingsPending(false, false);
    await clearAuthenticatedQueryData();
  }, [updateSettingsPending]);
  useEffect(() => {
    if (auth.data?.authenticated === true && !unauthorized && !auth.isError && auth.data.sessionGeneration !== undefined) {
      const previousGeneration = activeAuthSessionGeneration.current;
      if (previousGeneration !== null && previousGeneration !== auth.data.sessionGeneration) {
        updateSettingsPending(false, false);
      }
      activeAuthSessionGeneration.current = auth.data.sessionGeneration;
      setCurrentAuthSessionGeneration(auth.data.sessionGeneration);
      return;
    }
    if (unauthorized || auth.data?.authenticated === false) {
      void endAuthenticatedSession();
      return;
    }
    if (auth.isError && activeAuthSessionGeneration.current !== null) {
      activeAuthSessionGeneration.current = null;
      updateSettingsPending(false, false);
      void clearProtectedQueryData(false).then(() => setCurrentAuthSessionGeneration(authSessionGeneration));
    }
  }, [auth.data?.authenticated, auth.data?.sessionGeneration, auth.isError, endAuthenticatedSession,
    unauthorized, updateSettingsPending]);
  // Mock shows the approved fixtures and never calls a mutation endpoint; Live uses the control plane and
  // requires a session. Both render the same pages. Hash-only navigation keeps `?mode=` in the address.
  const previewPage = mode === 'mock' && !loginRoute;
  const chooseMode = (next: DashboardMode) => {
    if (settingsSaveInProgress) {
      window.alert('Settings are saving. Wait for the save to finish before switching modes.');
      return;
    }
    if (settingsHasPendingChanges && !window.confirm('Discard unsaved Settings changes?')) return;
    if (settingsHasPendingChanges) updateSettingsPending(false, false);
    const url = new URL(window.location.href);
    url.searchParams.set('mode', next);
    pushDashboardHistory(url.href);
    setMode(next);
  };
  // Rendered twice: in the sidebar, and in the header on phones where the sidebar becomes the bottom bar.
  const modeSwitch = (className: string) => localDevelopment && <SegmentedControl className={className} size="xs" aria-label="Data mode"
    value={mode} data={[{ value: 'mock', label: 'Mock' }, { value: 'live', label: 'Live' }]}
    onChange={(value) => chooseMode(value === 'live' ? 'live' : 'mock')} />;
  const goToPage = (href: string) => {
    const page = href.slice(1);
    if (!pageIDs.includes(page)) return;
    const leavingSettings = isSystemRoute(activePage) && !isSystemRoute(page);
    if (leavingSettings && settingsSaveInProgress) {
      window.alert('Settings are saving. Wait for the save to finish before navigating.');
      return;
    }
    if (leavingSettings && settingsHasPendingChanges && !window.confirm('Discard unsaved Settings changes?')) return;
    if (leavingSettings && settingsHasPendingChanges) updateSettingsPending(false, false);
    const oneShotParams: Record<string, string[]> = {
      objectives: ['create', 'product_id', 'objective', 'tab', 'workflow', 'project', 'graph_id', 'decision', 'publication_graph'],
      agents: ['profile'],
      reviews: ['run'],
      workflows: ['workflow'],
    };
    const currentURL = new URL(window.location.href);
    let changed = false;
    for (const key of oneShotParams[activePage] ?? []) {
      if (!currentURL.searchParams.has(key)) continue;
      currentURL.searchParams.delete(key);
      changed = true;
    }
    if (changed) window.history.replaceState(window.history.state, '', currentURL);
    pushDashboardHistory(href);
    window.scrollTo(0, 0);
    setActivePage(page);
    setSearchTerm('');
    setSearchOpen(false);
  };
  const navigatePage = (event: React.MouseEvent<HTMLAnchorElement>, href: string) => {
    if (!pageIDs.includes(href.slice(1))) return;
    event.preventDefault();
    goToPage(href);
  };
  const searchResults = searchablePages.filter(([label]) => label.toLowerCase().includes(searchTerm.trim().toLowerCase()));
  const health = useQuery({
    queryKey: ['control-plane-health'],
    enabled: !previewPage,
    queryFn: async () => {
      const response = await fetch('/healthz');
      if (!response.ok) throw new Error(`Health check failed: ${response.status}`);
      return healthResponse.parse(await response.json());
    },
    refetchInterval: 5_000,
  });
  const workers = useQuery({
    queryKey: ['local-workers'],
    queryFn: async () => {
      const response = await fetch('/api/v1/workers');
      if (!response.ok) throw new Error(`Worker list failed: ${response.status}`);
      return workersResponse.parse(await response.json());
    },
    refetchInterval: 5_000,
    enabled: auth.data?.authenticated === true && !previewPage,
  });
  const projects = useQuery({
    queryKey: ['projects'],
    queryFn: async () => {
      const response = await fetch('/api/v1/projects');
      if (!response.ok) throw new Error(`Project list failed: ${response.status}`);
      return projectsSchema.parse(await response.json());
    },
    refetchInterval: 5_000,
    enabled: auth.data?.authenticated === true && !previewPage,
  });
  const agentRuns = useQuery({ queryKey: ['agent-runs'], queryFn: loadAgentRuns, refetchInterval: 3_000,
    enabled: auth.data?.authenticated === true && !previewPage });
  const objectives = useQuery({
    queryKey: ['objectives'],
    queryFn: async () => {
      const response = await fetch('/api/v1/objectives');
      if (!response.ok) throw new Error(`Objective list failed: ${response.status}`);
      return objectivesSchema.parse(await response.json());
    },
    enabled: auth.data?.authenticated === true && !previewPage,
  });
  const liveWorkers = previewPage ? [] : workers.data ?? [];
  const liveProjects = previewPage ? [] : projects.data ?? [];
  const liveObjectives = previewPage ? undefined : objectives.data;
  const liveAgentRuns = previewPage ? undefined : agentRuns.data;
  const onlineWorkers = liveWorkers.filter((worker) => worker.status === 'online');
  const sessionUnavailable = auth.isError && !unauthorized;
  // Who the header shows: the sample person in Mock, the signed-in account in Live. The header itself is the same.
  const identity = previewPage
    ? { greeting: 'Alex', name: 'Alex Chen', role: 'Engineering Lead', avatar: '/alex-chen-avatar.jpg', initial: 'A',
      workspace: 'Core Product', hasNotifications: true,
      notificationMessage: 'Notification data is not included in this preview.' }
    : { greeting: auth.data?.login ?? '', name: auth.data?.local ? 'Local workspace' : auth.data?.login ?? 'Session unavailable',
      role: auth.data?.local ? 'Local workspace' : auth.data?.login ? 'GitHub account' : 'Signed out',
      avatar: auth.data?.avatar_url, initial: auth.data?.local ? 'Z' : auth.data?.login?.slice(0, 1).toUpperCase() ?? '?',
      workspace: 'Workspace', hasNotifications: false,
      notificationMessage: 'Notifications are not available in this workspace.' };
  if (auth.isLoading && !previewPage) return <div className="auth-screen"><span className="brand-mark" /><p>Checking your Zenchron session…</p></div>;
  if (!previewPage && ((auth.isError && unauthorized) || auth.data?.authenticated === false || loginRoute)) return <div className="auth-screen">
    <div className="auth-card">
      <span className="brand-mark" aria-hidden="true" />
      <div><h1>Zenchron Engineering</h1><p>Sign in to access your engineering control plane.</p></div>
      {auth.data?.local
        ? <><p role="status">You are using the Local workspace. GitHub sign-in is optional and is not configured for this installation.</p>
          <p>To enable it, create a <a href="https://github.com/settings/developers" target="_blank" rel="noreferrer">GitHub OAuth App</a> with callback URL <code>http://127.0.0.1:8080/auth/github/callback</code>, then run this command in Terminal:</p>
          <p><code>zenchron-engineering auth setup</code></p>
          <p>Your local workspace remains available without GitHub sign-in.</p></>
        : <a className="github-login-button" href={signInHref}><IconBrandGithub size={19} /> Continue with GitHub</a>}
      <a className="auth-preview-link" href="/#overview">Back to dashboard</a>
    </div>
  </div>;
  return (
    <MantineProvider defaultColorScheme="dark" theme={{ primaryColor: 'violet', fontFamily: 'var(--font-family)' }}>
      <div className={`app-shell ${activePage}-shell${activePage === 'overview' ? ' overview-layout' : ''}${loginRoute ? '' : ' sample-data'}`} id="overview">
        <Sidebar activePage={activePage} showSignIn={mode === 'mock'} modeSwitch={modeSwitch('mode-switch')} onNavigate={navigatePage} />

        <main className="main-content">
          <header className="topbar">
            {activePage === 'reports' ? <div className="greeting reports-greeting">
                <IconChartBar size={22} aria-hidden="true" />
                <PageHeading className="reports-heading-copy" titleClassName="reports-heading-title" titleLevel={1} titleTabIndex={-1}
                  title="Reports" titleAdornment={<span>Engineering Operations Analytics</span>}
                  description="Executive analytics for delivery, quality, productivity, and agent operations across products and workspaces." />
              </div> : <PageHeading className="greeting" titleLevel={1}
                title={<>Good morning{identity.greeting ? `, ${identity.greeting}` : ''} <span aria-hidden="true">👋</span></>}
                description={['integrations', 'settings'].includes(activePage)
                  ? 'Configure your organization, connect integrations, and control how Zenchron runs.'
                  : activePage === 'workflows' ? 'You’re building and orchestrating intelligent engineering workflows.'
                  : activePage === 'overview' ? <>
                  <span className="greeting-desktop-copy">Your AI-native engineering operating system for objectives, agents, code, and delivery.</span>
                  <span className="greeting-mobile-copy">Your engineering mission at a glance.</span>
                </> : 'Your engineering control center for objectives, agents, code, and delivery.'} />}
            <Menu opened={searchOpen && Boolean(searchTerm.trim())} onChange={setSearchOpen} position="bottom-start" withinPortal>
              <Menu.Target><TextInput ref={searchInput} className="search-box"
                leftSection={<IconSearch size={17} aria-hidden="true" />} leftSectionWidth={isCompactHeader ? undefined : 46}
                placeholder="Search Zenchron…" value={searchTerm} onChange={(event) => {
                  setSearchTerm(event.currentTarget.value);
                  setSearchOpen(true);
                }} onKeyDown={(event) => {
                  if (event.key === 'Enter' && searchResults[0]) goToPage(`#${searchResults[0][1]}`);
                  if (event.key === 'Escape') setSearchOpen(false);
                }} rightSection={isCompactHeader ? undefined : <kbd>⌘ K</kbd>} rightSectionWidth={64}
                aria-label="Search pages" /></Menu.Target>
              <Menu.Dropdown>{searchResults.length ? searchResults.map(([label, page]) => <Menu.Item key={page}
                onClick={() => goToPage(`#${page}`)}>{label}</Menu.Item>) : <Menu.Item disabled>No pages match your search.</Menu.Item>}</Menu.Dropdown>
            </Menu>
            <div className="top-actions">
              {modeSwitch('mode-switch mode-switch-phone')}
              <Menu position="bottom-end" withinPortal>
                <Menu.Target><button className="icon-button notification-button" aria-label="Notifications" type="button"><IconBell size={19} />
                  {identity.hasNotifications && <span className="notification-indicator" aria-hidden="true" />}</button></Menu.Target>
                <Menu.Dropdown><Menu.Label>Notifications</Menu.Label>
                  <Menu.Item disabled>{identity.notificationMessage}</Menu.Item>
                </Menu.Dropdown>
              </Menu>
              {!previewPage && auth.data?.authenticated && auth.data.local === false && <button className="icon-button" aria-label="Sign out" title="Sign out" onClick={async () => {
                setLogoutError(null);
                try {
                  const response = await fetch('/api/v1/auth/logout', { method: 'POST' });
                  if (!response.ok) throw new Error(`Sign-out failed: ${response.status}`);
                  await endAuthenticatedSession();
                } catch {
                  setLogoutError('Sign-out could not be confirmed. Please try again.');
                }
              }}><IconLogout size={17} /></button>}
              <Menu position="bottom-end" withinPortal>
                <Menu.Target><button className="workspace-button" type="button" aria-label="Choose workspace">
                  <span className="workspace-glyph"><IconStack2 size={15} /></span>
                  {identity.workspace} <IconChevronDown size={15} />
                </button></Menu.Target>
                <Menu.Dropdown><Menu.Label>{identity.workspace}</Menu.Label>
                  <Menu.Item onClick={() => goToPage('#workspace')}>Open Product Workspace</Menu.Item></Menu.Dropdown>
              </Menu>
              <Menu position="bottom-end" withinPortal>
                <Menu.Target><button className="user-chip" type="button" aria-label="User profile menu">
                  {identity.avatar ? <img className="avatar avatar-image" src={identity.avatar} alt="" />
                    : <span className="avatar">{identity.initial}</span>}
                  <span>{identity.name}<small>{identity.role}</small></span>
                  <IconChevronDown className="user-profile-chevron" size={15} aria-hidden="true" />
                </button></Menu.Target>
                <Menu.Dropdown><Menu.Label>{identity.name}</Menu.Label>
                  <Menu.Item onClick={() => goToPage('#settings')}>Open Settings</Menu.Item></Menu.Dropdown>
              </Menu>
            </div>
          </header>

          {logoutError && !previewPage && <Text c="red.4" role="alert" mt="xs">{logoutError}</Text>}

          {activePage === 'overview' && <nav className="overview-mobile-tabs" aria-label="Overview shortcuts">
            <a href="#overview" aria-current="page" onClick={(event) => navigatePage(event, '#overview')}>Overview</a>
            <a href="#objectives" onClick={(event) => navigatePage(event, '#objectives')}>My Work</a>
            <a href="#activity">Alerts</a>
          </nav>}

          <PageErrorBoundary key={`${isSystemRoute(activePage) ? 'system' : activePage}-${previewPage ? 'mock' : 'live'}-${sessionUnavailable}`}
            onRetry={() => document.querySelector<HTMLElement>('.reports-greeting h1')?.focus()}>
          {sessionUnavailable && !previewPage ? <section className="session-preview-region" aria-labelledby="session-preview-title"><PanelCard className="session-preview-card" withBorder>
            <IconActivity size={24} aria-hidden="true" />
            <h2 id="session-preview-title">Session check unavailable</h2>
            <p>The dashboard shell is available, but page data stays hidden until your session can be verified.</p>
            <button className="github-login-button" onClick={() => void auth.refetch()}>Retry session check</button>
          </PanelCard></section> : activePage === 'overview' ? <OverviewPage sampleData={previewPage}
            projects={liveProjects} projectsLoading={!previewPage && projects.isLoading} projectsError={!previewPage && projects.isError}
            objectives={liveObjectives} objectivesLoading={!previewPage && objectives.isLoading} objectivesError={!previewPage && objectives.isError}
            agentRuns={liveAgentRuns} agentRunsLoading={!previewPage && agentRuns.isLoading} agentRunsError={!previewPage && agentRuns.isError}
            onlineWorkers={onlineWorkers.length} onlineWorkerNames={onlineWorkers.map((worker) => worker.name)}
          controlPlaneOnline={!previewPage && health.isSuccess} /> : activePage === 'agents' ? <AgentsPage projects={liveProjects} workers={liveWorkers} designPreview={previewPage} onNavigate={goToPage} /> : activePage === 'reviews' ? <ReviewsPage runs={liveAgentRuns ?? []} runsLoading={!previewPage && agentRuns.isLoading} runsFailed={!previewPage && agentRuns.isError} projects={liveProjects} designPreview={previewPage} /> : activePage === 'workflows' ? <WorkflowsPage designPreview={previewPage} /> : activePage === 'projects' ? (
            <ProjectsPage items={liveProjects} isLoading={!previewPage && projects.isLoading} isError={!previewPage && projects.isError} sampleData={previewPage} />
          ) : activePage === 'workspace' ? (
            <WorkspacePage
              designPreview={previewPage}
              projects={previewPage ? undefined : projects.data}
              objectives={liveObjectives}
              projectsLoading={!previewPage && projects.isLoading}
              projectsError={!previewPage && projects.isError}
              objectivesLoading={!previewPage && objectives.isLoading}
              objectivesError={!previewPage && objectives.isError}
              workers={previewPage ? undefined : workers.data}
              workersLoading={!previewPage && workers.isLoading}
              agentRuns={liveAgentRuns}
              agentRunsLoading={!previewPage && agentRuns.isLoading}
              agentRunsError={!previewPage && agentRuns.isError}
            />
          ) : activePage === 'objectives' ? <ObjectivesPage sampleData={previewPage} operator={auth.data?.local === false ? auth.data.login : ''} /> : ['integrations', 'settings'].includes(activePage) ? (
            <SystemPage
              key={mode}
              section={activePage === 'settings' ? 'settings' : 'integrations'}
              designPreview={previewPage}
              authSessionGeneration={currentAuthSessionGeneration}
              canManageUpdates={localDevelopment}
              onPendingChangesChange={updateSettingsPending}
              apiOnline={!previewPage && health.isSuccess}
              githubLogin={auth.data?.local === false}
              githubWriteConfigured={auth.data?.github_write_configured}
              workerCount={liveWorkers.length}
              onlineWorkerCount={onlineWorkers.length}
              projectCount={liveProjects.length}
              gitHubProjectCount={liveProjects.filter((project) => project.git_remote.startsWith('github.com/')).length}
              cliReadyWorkers={Object.fromEntries(['codex-cli', 'claude-code'].map((id) => [id,
                onlineWorkers.filter((worker) => worker.providers?.some((item) => item.id === id && item.ready)).length]))}
              workerCLIs={onlineWorkers.map((worker): [string, string] => [worker.name,
                worker.providers?.map(describeProvider).join(' · ') || 'None installed'])}
            />
          ) : activePage === 'reports' ? (
            <ReportsPage designPreview={previewPage}
              apiOnline={!previewPage && health.isSuccess}
              objectives={liveObjectives}
              projects={previewPage ? undefined : projects.data}
              workers={previewPage ? undefined : workers.data}
            />
          ) : null}
          </PageErrorBoundary>
        </main>
      </div>
    </MantineProvider>
  );
}

createRoot(document.getElementById('root')!).render(
  <QueryClientProvider client={queryClient}><App /></QueryClientProvider>,
);
