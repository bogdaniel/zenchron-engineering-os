import { expect, test } from '@playwright/test';
import type { Page } from '@playwright/test';

const ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();
const json = (body: unknown) => ({ status: 200, contentType: 'application/json', body: JSON.stringify(body) });

async function useLiveSession(page: Page) {
  await page.route('**/api/v1/**', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill(json({ authenticated: true, local: true, login: '' })));
  await page.route('**/healthz', (route) => route.fulfill(json({ status: 'ok' })));
}

test('Live Overview lists pending plan approvals from Action Required and links to the exact revision', async ({ page }) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.clock.install({ time: new Date('2026-12-05T12:00:00Z') });
  await useLiveSession(page);
  const consoleErrors: string[] = [];
  page.on('console', (message) => { if (message.type() === 'error') consoleErrors.push(message.text()); });
  let actionReads = 0;
  await page.route('**/api/v1/action-required', async (route) => {
    actionReads++;
    await route.fulfill(json([
      { id: 'plan:objective-1:4', kind: 'plan_approval', objective_id: 'objective-1',
        objective_title: 'Review checkout flow', plan_revision: 4, stage: 'Plan approval',
        subject: 'Add checkout validation', reason: 'Approval is needed.', options: [], can_act: true },
      { id: 'decision-1', kind: 'work_graph_decision', objective_id: 'objective-1',
        objective_title: 'Review checkout flow', plan_revision: 4, graph_id: 'graph-1', stage: 'review',
        subject: 'Choose the next test', reason: 'A decision is needed.', options: ['Add unit tests'], can_act: true },
    ]));
  });
  await page.goto('/?mode=live#overview');

  const approvals = page.locator('.preview-approval-list > div');
  await expect(approvals).toHaveCount(1);
  await expect(approvals.first().getByRole('link')).toHaveText('Review checkout flow');
  await expect(approvals.first().locator('small')).toHaveText('Plan revision 4');
  await expect(approvals.nth(0).getByRole('link')).toHaveAttribute('href',
    '/?objective=objective-1&tab=plan&plan_revision=4&mode=live#objectives');
  await expect(approvals.first().getByText('Pending')).toBeVisible();
  expect(actionReads).toBe(1);
  await expect(page.locator('.plan-panel')).toHaveScreenshot('overview-live-pending-approval-panel.png', {
    animations: 'disabled',
  });
});

test('Live Overview keeps duplicate approval titles as separate rows', async ({ page }) => {
  await page.clock.install({ time: new Date('2026-12-05T12:00:00Z') });
  await useLiveSession(page);
  const consoleErrors: string[] = [];
  page.on('console', (message) => { if (message.type() === 'error') consoleErrors.push(message.text()); });
  await page.route('**/api/v1/action-required', (route) => route.fulfill(json([
    { id: 'plan:objective-1:4', kind: 'plan_approval', objective_id: 'objective-1',
      objective_title: 'Review checkout flow', plan_revision: 4, stage: 'Plan approval',
      subject: 'Add checkout validation', reason: 'Approval is needed.', options: [], can_act: true },
    { id: 'plan:objective-2:4', kind: 'plan_approval', objective_id: 'objective-2',
      objective_title: 'Review checkout flow', plan_revision: 4, stage: 'Plan approval',
      subject: 'Add checkout validation', reason: 'Approval is needed.', options: [], can_act: true },
  ])));
  await page.goto('/?mode=live#overview');
  const approvals = page.locator('.preview-approval-list > div');
  await expect(approvals).toHaveCount(2);
  await expect(approvals.nth(0).getByRole('link')).toHaveAttribute('href',
    '/?objective=objective-1&tab=plan&plan_revision=4&mode=live#objectives');
  await expect(approvals.nth(1).getByRole('link')).toHaveAttribute('href',
    '/?objective=objective-2&tab=plan&plan_revision=4&mode=live#objectives');
  expect(consoleErrors.some((message) => message.includes('same key'))).toBe(false);
});

test('Live Overview shows the pending plan approval load before the response arrives', async ({ page }) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  await useLiveSession(page);
  let releaseResponse: (() => void) | undefined;
  await page.route('**/api/v1/action-required', async (route) => {
    await new Promise<void>((resolve) => { releaseResponse = resolve; });
    await route.fulfill(json([]));
  });
  try {
    await page.goto('/?mode=live#overview');
    await expect(page.locator('.plan-panel')).toContainText('Loading plan approvals…');
    expect(releaseResponse).toBeDefined();
    await expect(page.locator('.plan-panel')).toHaveScreenshot(
      'overview-live-plan-approval-loading.png',
      { animations: 'disabled' },
    );
    releaseResponse?.();
    await expect(page.locator('.plan-panel')).toContainText('No pending plan approvals');
  } finally {
    releaseResponse?.();
  }
});

test('Live notifications explain that notification data is unavailable', async ({ page }) => {
  await useLiveSession(page);
  await page.goto('/?mode=live#overview');
  const writes: string[] = [];
  page.on('request', (request) => { if (request.method() !== 'GET') writes.push(request.method()); });
  await page.getByRole('button', { name: 'Notifications' }).click();
  await expect(page.getByText('Notifications are not available in this workspace.')).toBeVisible();
  await expect(page.getByText('No new notifications.')).toHaveCount(0);
  expect(writes).toEqual([]);
});

test('Live header search and menus preserve the selected mode', async ({ page }) => {
  await page.setViewportSize({ width: 1490, height: 829 });
  await useLiveSession(page);
  await page.goto('/?mode=live#overview');
  const writes: string[] = [];
  page.on('request', (request) => { if (request.method() !== 'GET') writes.push(request.method()); });
  await expect(page.getByRole('button', { name: 'Search pages' })).toBeVisible();
  await page.keyboard.press('Control+k');
  const search = page.getByRole('textbox', { name: 'Search pages' });
  await expect(search).toBeFocused();
  await search.fill('no matching page');
  await expect(page.getByText('No pages match your search.')).toBeVisible();
  await page.keyboard.press('Enter');
  await expect(page).toHaveURL(/\?mode=live#overview$/);
  await page.keyboard.press('Escape');
  await expect(search).toHaveCount(0);
  await page.getByRole('button', { name: 'Search pages' }).click();
  await expect(search).toBeFocused();
  await search.fill('workflows');
  await expect(page.getByRole('button', { name: 'Workflows' })).toBeVisible();
  await page.keyboard.press('Enter');
  await expect(page).toHaveURL(/\?mode=live#workflows$/);
  await page.getByRole('button', { name: 'Choose workspace' }).click();
  await page.getByRole('menuitem', { name: 'Open Product Workspace' }).click();
  await expect(page).toHaveURL(/\?mode=live#workspace$/);
  await page.getByRole('button', { name: 'User profile menu' }).click();
  await page.getByRole('menuitem', { name: 'Open Settings' }).click();
  await expect(page).toHaveURL(/\?mode=live#settings$/);
  await expect(page.getByRole('navigation', { name: 'Main navigation' }).getByRole('link', { name: 'Settings' }))
    .toHaveClass(/active/);
  expect(writes).toEqual([]);
});

test('Live Overview shortcuts reach Objectives and Recent Activity on mobile', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await useLiveSession(page);
  await page.goto('/?mode=live#overview');
  const writes: string[] = [];
  page.on('request', (request) => { if (request.method() !== 'GET') writes.push(request.method()); });
  const shortcuts = page.getByRole('navigation', { name: 'Overview shortcuts' });
  await expect(shortcuts.getByRole('link')).toHaveText(['Overview', 'My Work', 'Alerts']);
  await shortcuts.getByRole('link', { name: 'My Work' }).click();
  await expect(page).toHaveURL(/\?mode=live#objectives$/);
  await expect(page.getByRole('heading', { name: 'Objectives' })).toBeVisible();

  await page.goto('/?mode=live#overview');
  await page.getByRole('navigation', { name: 'Overview shortcuts' }).getByRole('link', { name: 'Alerts' }).click();
  await expect(page).toHaveURL(/\?mode=live#activity$/);
  await expect(page.locator('.activity-panel')).toBeInViewport();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  expect(writes).toEqual([]);
});

test('dashboard displays the connected control plane and local worker', async ({ page }) => {
  await page.setViewportSize({ width: 1490, height: 829 });
  await page.route((url) => url.hostname === 'zenchron.test'
    && (url.pathname === '/healthz' || url.pathname.startsWith('/api/v1/')),
  async (route) => {
    const upstream = new URL(route.request().url());
    upstream.hostname = '127.0.0.1';
    upstream.port = '8083';
    const response = await page.request.get(upstream.toString());
    await route.fulfill({ response });
  });
  await page.route('**/api/v1/agent-runs', (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: '[]',
  }));
  // Other spec files share this control plane and may hold a proposed plan while this test runs; the empty approvals
  // state is asserted from an empty list, as agent runs are above.
  // They also save workflows that sort before the built-in one this test inspects, so keep only the built-in workflow
  // from the real list.
  await page.route('**/api/v1/workflows', async (route) => {
    const response = await page.request.get('http://127.0.0.1:8083/api/v1/workflows');
    const workflows = await response.json() as { id: string }[];
    await route.fulfill({ status: 200, contentType: 'application/json',
      body: JSON.stringify(workflows.filter((workflow) => workflow.id === 'pr-review-release')) });
  });
  await page.route('**/api/v1/action-required', (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: '[]',
  }));
  await page.goto('/');
  await expect(page.locator('.search-box')).toBeVisible();
  const overviewIconsLeadLabels = await page.locator('.metric-card .metric-top').evaluateAll((headers) =>
    headers.every((header) => {
      const icon = header.querySelector('svg')?.getBoundingClientRect();
      const label = header.querySelector('span')?.getBoundingClientRect();
      return icon !== undefined && label !== undefined && icon.right <= label.left;
    }),
  );
  expect(overviewIconsLeadLabels, 'Overview KPI icons sit before their labels').toBe(true);
  const headerRegions = await page.evaluate(() => {
    const rect = (selector: string) => document.querySelector(selector)!.getBoundingClientRect();
    return { greetingRight: rect('.greeting').right, search: rect('.search-box'), actionsLeft: rect('.top-actions').left };
  });
  expect(headerRegions.search.left).toBeGreaterThanOrEqual(headerRegions.greetingRight);
  expect(headerRegions.search.right).toBeLessThanOrEqual(headerRegions.actionsLeft);
  await page.setViewportSize({ width: 1360, height: 829 });
  await expect(page.locator('.search-box')).toBeHidden();
  await page.setViewportSize({ width: 1490, height: 829 });
  await expect(page.getByRole('heading', { name: /Good morning/ })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Search pages' })).toHaveText('Search Zenchron…');
  await expect(page.getByRole('heading', { name: 'Workflow Orchestration' })).toBeVisible();
  await expect(page.locator('.plan-panel .panel-actions')).toHaveCount(0);
  await expect(page.locator('.workflow-overview-canvas .workflow-node')).toHaveCount(6);
  await expect(page.locator('.workflow-overview-canvas .react-flow__edge')).toHaveCount(6);
  await expect(page.locator('.workflow-overview-canvas .react-flow__attribution')).toBeHidden();
  await expect(page.locator('.workflow-overview-canvas.stages-complete')).toHaveCount(0);
  await expect(page.locator('.workflow-node.trigger .workflow-node-icon svg')).toHaveCSS('width', '16px');
  await expect(page.locator('.workflow-overview-canvas .react-flow__edge-path').first()).toHaveAttribute('marker-end', /url/);
  const workflowSummary = page.locator('.workflow-overview-canvas');
  await expect(workflowSummary).toHaveAttribute('aria-label', /6 stages summarize 9 components/);
  await expect(workflowSummary).toContainText('Run agents');
  await expect(workflowSummary).toContainText('Run test suite');
  await expect(workflowSummary).toContainText('AI + human review');
  await expect(workflowSummary).toContainText('Design-only');
  await expect(workflowSummary).toContainText('Unsupported workflow nodes cannot execute.');
  await expect(page.locator('.workflow-overview-actions .muted-tag')).toHaveText('Use in Objective plan');
  await expect(page.locator('.workflow-overview-actions .preview-running-badge')).toHaveCount(0);
  await expect(page.locator('.workflow-panel .shared-panel-heading p')).toHaveText(/ · (draft|active)$/);
  await expect(page.getByRole('link', { name: 'Open Objectives' })).toHaveAttribute('href', '#objectives');
  await page.getByRole('button', { name: 'Workflow options' }).click();
  await expect(page.getByRole('menu')).toContainText(/9 components · \d+ connections · run through an Objective WorkGraph/);
  await expect(page.getByRole('menuitem', { name: 'Open workflow editor' })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.locator('.app-shell')).toHaveClass(/sample-data/);
  await expect(page.locator('.overview-design-preview')).toBeVisible();
  await expect(page.locator('.metric-grid .mock-trend circle')).toHaveCount(0);
  await expect(page.locator('.pr-queue-metric .mock-bars')).toHaveCount(0);
  await expect(page.locator('.mock-budget-summary')).toHaveText('Not configured');
  await expect(page.locator('.timeline-panel .shared-panel-heading p')).toHaveText('No sprint schedule connected');
  await expect(page.locator('.timeline-empty')).toContainText('Sprint schedule unavailable');
  await expect(page.locator('.preview-timeline')).toHaveCount(0);
  await expect(page.locator('.evidence-health-list')).toContainText('Branch protection is not connected');
  await expect(page.locator('.evidence-health-list .muted-tag')).toHaveText(['Unavailable', 'Unavailable']);
  await expect(page.locator('.main-content')).not.toContainText('PR #41827');
  await expect(page.locator('.activity-list')).toContainText('Control plane is responding');
  await expect(page.getByText('Running Agents', { exact: true })).toBeVisible();
  await expect(page.getByText('No pending plan approvals', { exact: true })).toBeVisible();
  await expect(page.locator('.evidence-health-list')).toContainText('Trusted-main');
  await expect(page.locator('.evidence-health-list')).toContainText('Evidence');
  await expect(page.locator('.evidence-health-list .muted-tag .health-status-dot').first()).toHaveCSS('background-color', 'rgb(170, 160, 192)');
  await expect(page.getByText('Approval data unavailable', { exact: true })).toHaveCount(0);
  await expect(page.getByText('No runs', { exact: true })).toHaveCount(0);
  await expect(page.getByText(/Worker “.+” is online/)).toBeVisible();
  await expect(page.locator('.activity-list')).toContainText('zenchron-engineering-os');
  await expect(page.locator('.metric-unavailable')).toHaveCount(3);
  await expect(page.getByRole('heading', { name: 'Code Review' })).toBeVisible();
  await expect(page.getByText('No local branch diffs yet', { exact: true })).toBeVisible();
  await expect(page.getByText('No pull requests yet', { exact: true })).toHaveCount(0);
  await expect(page.locator('.page-footer')).toBeHidden();
  await page.getByRole('link', { name: 'Product Workspace' }).click();
  await page.getByRole('button', { name: 'Product actions' }).click();
  await page.getByRole('menuitem', { name: 'Open repository inventory' }).click();
  await expect(page.getByRole('heading', { name: 'Projects' })).toBeVisible();
});

test('Overview PR queue and CI health use complete GitHub history', async ({ page }) => {
  const projectID = 'a'.repeat(32);
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: JSON.stringify({ authenticated: true, local: true, login: '' }),
  }));
  await page.route('**/api/v1/projects', (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: JSON.stringify([{
      id: projectID, name: 'Platform', branch: 'main', git_remote: 'github.com/acme/platform',
      worker_id: 'b'.repeat(32), worker_name: 'Mac', worker_status: 'online', last_seen: ago(0),
    }]),
  }));
  await page.route('**/api/v1/projects/*/pull-request-history*', (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: JSON.stringify({ complete: true, items: [
      { created_at: ago(120), closed_at: null, merged_at: null },
      { created_at: ago(60), closed_at: null, merged_at: null },
      { created_at: ago(180), closed_at: ago(30), merged_at: ago(30) },
    ] }),
  }));
  await page.route('**/api/v1/projects/*/workflow-run-history*', (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: JSON.stringify({ complete: true, items: [
      { created_at: ago(60), status: 'completed', conclusion: 'success', run_started_at: ago(12), updated_at: ago(2) },
      { created_at: ago(60), status: 'completed', conclusion: 'failure', run_started_at: ago(12), updated_at: ago(2) },
      { created_at: ago(60), status: 'completed', conclusion: 'success', run_started_at: ago(12), updated_at: ago(2) },
    ] }),
  }));

  await page.goto('/');
  const queue = page.locator('.metric-card.pr-queue-metric');
  await expect(queue.locator('strong')).toHaveText('2');
  await expect(queue.locator('small')).toHaveText('2 open GitHub pull requests');
  const ci = page.locator('.metric-card.green');
  await expect(ci.locator('strong')).toHaveText('67%');
  await expect(ci.locator('small')).toHaveText('2 of 3 completed runs passed');
  await expect(page.getByRole('img', { name: 'Merged pull requests by period' })).toBeVisible();
  await expect(page.locator('.preview-analytics-summary > span')).toHaveText('PRs Merged (all history)');
  await expect(page.locator('.preview-analytics-summary strong')).toHaveText('1');
  await page.getByRole('button', { name: 'Choose analytics metric' }).click();
  await expect(page.getByRole('menuitem', { name: 'Open Reports' })).toHaveAttribute('href', '#reports');
  await page.getByRole('menuitem', { name: 'Cycle Time' }).click();
  await expect(page.locator('.preview-analytics-summary strong')).toHaveText('2.5h');
  await expect(page.getByRole('img', { name: 'Pull-request cycle time by period' })).toBeVisible();
  await page.getByRole('button', { name: 'Choose analytics metric' }).click();
  await page.getByRole('menuitem', { name: 'CI Duration' }).click();
  await expect(page.locator('.preview-analytics-summary strong')).toHaveText('10m');
  await expect(page.getByRole('img', { name: 'CI duration by period' })).toBeVisible();
});

test('Live Overview fills the approved panels with control-plane records and sends no writes', async ({ page }) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  const referenceTime = new Date('2026-12-03T12:00:00Z');
  const timestampAt = (minutesAgo: number) => new Date(referenceTime.getTime() - minutesAgo * 60_000).toISOString();
  await page.clock.install({ time: referenceTime });
  const writes: string[] = [];
  page.on('request', (request) => {
    if (request.method() !== 'GET') writes.push(`${request.method()} ${request.url()}`);
  });
  await useLiveSession(page);
  const objective = (id: string, title: string, status: string, progress: number) => ({
    id, title, description: '', owner: 'E2E', product: 'Core', status, progress, due_date: '2030-01-01',
    created_at: timestampAt(600), updated_at: timestampAt(30),
  });
  await page.route('**/api/v1/objectives', (route) => route.fulfill(json([
    objective('1'.repeat(32), 'Ship the unified dashboard with a deliberately long objective title that must truncate', 'on_track', 40),
    objective('2'.repeat(32), 'Stabilise CI', 'blocked', 15),
    objective('3'.repeat(32), 'Already delivered', 'completed', 100),
  ])));
  const run = (id: string, agent: string, status: string, minutes: number) => ({
    id, agent_id: 'a'.repeat(32), agent_name: agent, project_id: 'b'.repeat(32), project_name: 'Nova Platform',
    worker_id: 'c'.repeat(32), worker_name: 'Mac', branch: `zenchron/agent-run/${id.slice(0, 4)}`, prompt: 'Do the work',
    status, attempts: 1, created_at: timestampAt(minutes + 5), updated_at: timestampAt(minutes), review_comments: [],
  });
  await page.route('**/api/v1/agent-runs', (route) => route.fulfill(json([
    run('d'.repeat(32), 'Planner', 'running', 3), run('e'.repeat(32), 'Fixer', 'failed', 125),
  ])));
  await page.route('**/api/v1/workflows', (route) => route.fulfill(json([{
    id: 'f'.repeat(32), name: 'Dashboard verification workflow', description: 'Validate the supported Live overview.',
    status: 'active', version: 2, updated_at: timestampAt(10),
    nodes: [
      ['trigger', 'trigger', 'Trigger', 'Objective updated'], ['plan', 'planner', 'Plan', 'Generate plan'],
      ['build', 'agent-router', 'Build', 'Run agents'], ['test', 'test-generator', 'Test', 'Run test suite'],
      ['review', 'code-reviewer', 'Review', 'AI and human review'], ['merge', 'merge-gate', 'Merge', 'Approved integration'],
    ].map(([id, type, label, description]) => ({ id, type, position: { x: 0, y: 0 }, data: { label, description } })),
    edges: [['trigger', 'plan'], ['plan', 'build'], ['build', 'test'], ['build', 'review'], ['test', 'merge'], ['review', 'merge']]
      .map(([source, target]) => ({ id: `${source}-${target}`, source, target, label: '' })),
  }])));
  await page.goto('/');

  const cards = page.locator('.metric-grid .metric-card');
  await expect(cards).toHaveCount(5);
  await expect(cards.nth(0).locator('strong')).toHaveText('2');
  await expect(cards.nth(0).locator('.mantine-Badge-root')).toHaveText('2 open');
  await expect(cards.nth(1).locator('strong')).toHaveText('1');
  await expect(cards.nth(1).locator('.mantine-Badge-root')).toHaveText('0 workers');
  await expect(cards.nth(4).locator('strong')).toHaveText('Unavailable');

  const objectives = page.locator('.preview-objective-list > div');
  await expect(objectives).toHaveCount(2);
  await expect(objectives.nth(0).locator('small')).toHaveText('On Track');
  await expect(objectives.nth(0).locator('b')).toHaveText('40%');
  expect(await objectives.nth(0).locator('small').evaluate((element) => element.scrollWidth <= element.clientWidth),
    'Objective status remains readable beside a long title').toBe(true);
  await expect(objectives.nth(1).locator('small[data-risk="true"]')).toHaveText('Blocked');
  await expect(objectives.nth(1).locator('.mantine-Progress-section')).toHaveCSS('background-image', /rgb\(232, 167, 25\)/);
  await expect(objectives.nth(0).locator('.mantine-Progress-section')).toHaveCSS('background-image', /rgb\(8, 197, 138\)/);
  const objectivePanel = await page.locator('.objective-panel').boundingBox();
  const longTitle = await objectives.nth(0).boundingBox();
  expect(longTitle!.x + longTitle!.width).toBeLessThanOrEqual(objectivePanel!.x + objectivePanel!.width);

  const runs = page.locator('.agents-panel .preview-agent-list > div');
  await expect(runs).toHaveText([/Planner\s*Nova Platform\s*Running\s*3m ago/, /Fixer\s*Nova Platform\s*Failed\s*2h ago/]);
  await expect(runs.nth(1).locator('.mantine-Badge-root')).toHaveCSS('color', 'rgb(241, 199, 95)');
  const agentsPanel = await page.locator('.agents-panel').boundingBox();
  const lastRun = await runs.last().boundingBox();
  expect(lastRun!.y + lastRun!.height).toBeLessThanOrEqual(agentsPanel!.y + agentsPanel!.height);

  await expect(page.locator('.activity-panel .activity-list > div')).toHaveText([
    /Control plane is responding\s*Live/, /Agent “Planner” running\s*3m ago/, /Agent “Fixer” failed\s*2h ago/,
  ]);
  await expect(page.locator('.activity-panel .activity-list > div').first().locator('svg')).toHaveCSS('border-radius', '50%');
  await page.getByRole('button', { name: 'All Activity' }).click();
  const activityDialog = page.getByRole('dialog', { name: 'All Activity' });
  await expect(activityDialog.locator('.activity-list > div')).toHaveCount(3);
  await page.keyboard.press('Escape');
  await expect(activityDialog).toBeHidden();

  await expect(page.getByText('No pending plan approvals', { exact: true })).toBeVisible();
  await expect(page.getByText('No local branch diffs yet', { exact: true })).toBeVisible();
  await expect(page.locator('.chart-empty')).toContainText('No delivery data yet');
  await expect(page.locator('.preview-analytics-summary strong')).toHaveText('—');
  const middlePanels = await page.locator('.overview-middle-grid > .panel').evaluateAll((panels) =>
    panels.map((panel) => panel.getBoundingClientRect().width));
  expect(middlePanels).toEqual([342, 312, 328, 371]);
  expect(writes).toEqual([]);
  await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
  await expect(page.getByRole('button', { name: 'All Activity' })).not.toBeFocused();
  await page.mouse.move(5, 5);
  await expect(page).toHaveScreenshot('overview-live-populated-desktop.png', { animations: 'disabled' });
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page).toHaveScreenshot('overview-live-populated-mobile.png', { animations: 'disabled' });
});

test('Live Overview reports failed requests instead of sample values', async ({ page }) => {
  await useLiveSession(page);
  for (const path of ['projects', 'objectives', 'agent-runs', 'workflows', 'action-required']) {
    await page.route(`**/api/v1/${path}`, (route) => route.fulfill({ status: 500, body: 'boom' }));
  }
  await page.goto('/');
  // The shell's queries retry with backoff before they report an error.
  await expect(page.getByText('Objectives unavailable', { exact: true })).toBeVisible({ timeout: 30_000 });
  await expect(page.getByText('Agent runs unavailable', { exact: true })).toBeVisible({ timeout: 30_000 });
  await expect(page.getByText('Plan approvals unavailable', { exact: true })).toBeVisible();
  await expect(page.locator('.plan-panel')).toContainText('Human actions unavailable (500)');
  await expect(page.locator('.plan-panel')).toHaveScreenshot(
    'overview-live-plan-approval-error.png',
    { animations: 'disabled' },
  );
  await expect(page.getByText('Review runs unavailable', { exact: true })).toBeVisible();
  await expect(page.getByText('Workflow definition unavailable', { exact: true })).toBeVisible({ timeout: 30_000 });
  await expect(page.locator('.metric-grid .metric-card strong')).toHaveText(
    ['Unavailable', 'Unavailable', 'Unavailable', 'Unavailable', 'Unavailable'], { timeout: 30_000 });
  await expect(page.locator('.metric-grid .metric-card').first().locator('.mantine-Badge-root')).toHaveText('Unavailable');
  await expect(page.locator('.pr-queue-metric small')).toHaveText('Repository inventory unavailable');
  await expect(page.locator('.chart-empty')).toContainText('GitHub history unavailable.');
  await expect(page.locator('.main-content')).not.toContainText('PR #41827');
  await expect(page.locator('.main-content')).not.toContainText('Ship AI code review v2');
});

test('Live Overview keeps the phone summary without horizontal overflow', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await useLiveSession(page);
  await page.goto('/');
  await expect(page.locator('.metric-grid .metric-card:visible')).toHaveCount(4);
  await expect(page.locator('.mock-budget-summary small')).toHaveText('Not configured');
  expect(await page.locator('.metric-grid .metric-card:visible').evaluateAll((cards) =>
    cards.every((card) => card.scrollWidth <= card.clientWidth))).toBe(true);
  await expect(page.locator('.activity-panel')).toContainText('Control plane is responding');
  for (const selector of ['.workflow-panel', '.objective-panel', '.review-panel', '.timeline-panel', '.analytics-panel']) {
    await expect(page.locator(selector)).toBeHidden();
  }
  expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBe(0);
});

test('Live Overview health details end in an ellipsis and keep their full text in a title', async ({ page }) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  await useLiveSession(page);
  await page.goto('/?mode=live#overview');
  const details = page.locator('.evidence-health-list small');
  await expect(details).toHaveCount(2);
  await expect(details.first()).toHaveText('Branch protection is not connected');
  await expect(details.first()).toHaveAttribute('title', 'Branch protection is not connected');
  for (const detail of await details.all()) await expect(detail).toHaveCSS('text-overflow', 'ellipsis');
});

test('Live Code Review and Sprint Timeline headings share a line and the PR title stays whole on short screens', async ({ page }) => {
  // 841-899px tall laptops get the 220px bottom row, where a long diff used to squeeze the PR title.
  await page.setViewportSize({ width: 1536, height: 864 });
  await useLiveSession(page);
  const runID = 'd'.repeat(32);
  await page.route('**/api/v1/agent-runs', (route) => route.fulfill(json([{
    id: runID, agent_id: 'a'.repeat(32), agent_name: 'Zenchron integrator', project_id: 'b'.repeat(32), project_name: 'Nova',
    worker_id: 'c'.repeat(32), worker_name: 'Mac', branch: `zenchron/agent-run/${runID}`, base_branch: 'main',
    prompt: 'Product Workspace Engineering Intelligence with a title long enough to truncate', status: 'succeeded',
    pull_request_number: 795, attempts: 1, created_at: ago(5), updated_at: ago(1), review_comments: [], diff_available: true,
  }])));
  const added = Array.from({ length: 40 }, (_, index) => `+const line${index} = ${index};`).join('\n');
  await page.route(`**/api/v1/agent-runs/${runID}/diff`, (route) => route.fulfill(json({
    run_id: runID, diff: `diff --git a/x.ts b/x.ts\n--- a/x.ts\n+++ b/x.ts\n@@ -1,0 +1,40 @@\n${added}\n`, truncated: false,
  })));
  await page.goto('/');

  const title = page.locator('.review-panel h4');
  await expect(title).toHaveText(/^Zenchron integrator · Product Workspace/);
  const clipping = await title.evaluate((element) => element.scrollHeight - element.clientHeight);
  expect(clipping, 'the PR title keeps its full line height').toBeLessThanOrEqual(0);

  const top = (selector: string) => page.locator(selector).evaluate((element) => element.getBoundingClientRect().top);
  const reviewIcon = await top('.review-panel .shared-panel-heading .section-icon');
  expect(await top('.timeline-panel .shared-panel-heading .section-icon')).toBeCloseTo(reviewIcon, 0);
  const reviewTitle = await top('.review-panel .shared-panel-heading h3');
  expect(await top('.timeline-panel .shared-panel-heading h3')).toBeCloseTo(reviewTitle, 0);
  expect(await top('.timeline-panel .shared-panel-heading .text-link')).toBeCloseTo(reviewTitle, 0);
});
