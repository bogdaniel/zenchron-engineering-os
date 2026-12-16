import { expect, test, type Page } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;

async function useTestShell(page: Page) {
  await page.route('**/api/v1/**', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: '[]' }));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: JSON.stringify({ authenticated: true, local: true, login: 'E2E' }),
  }));
  await page.route('**/healthz', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: '{"status":"ok"}' }));
}
test('Reviews matches the supplied desktop workspace frame', async ({ page }) => {
  await page.setViewportSize({ width: 1672, height: 874 });
  await page.goto(`http://127.0.0.1:${dashboardPort}/#reviews`);
  await expect(page.locator('.reviews-metrics')).toBeVisible();
  const layout = await page.evaluate(() => {
    const bounds = (selector: string) => document.querySelector(selector)?.getBoundingClientRect().toJSON();
    return {
      sidebar: bounds('.sidebar'), metrics: bounds('.reviews-metrics'), title: bounds('.reviews-title-copy h2'),
      titleIcon: bounds('.reviews-title-icon'), tabs: bounds('.reviews-tabs'), workspace: bounds('.reviews-workspace'),
      metricIconGap: (() => {
        const icon = document.querySelector('.reviews-metric .metric-top > svg')!.getBoundingClientRect();
        const label = document.querySelector('.reviews-metric .metric-top > span')!.getBoundingClientRect();
        return label.left - icon.right;
      })(),
    };
  });
  expect(layout.sidebar?.width).toBe(247);
  expect(layout.metrics?.x).toBe(263);
  expect(layout.metrics?.y).toBe(92);
  expect(layout.metricIconGap).toBeCloseTo(6, 0);
  expect(layout.titleIcon?.x).toBe(263);
  expect(layout.title?.x).toBe(291);
  expect(layout.tabs?.y).toBeCloseTo(205, 0);
  expect(layout.workspace?.y).toBeCloseTo(238, 0);
  expect(layout.workspace?.height).toBe(584);
});

test('overview lists only agent runs with captured local diffs', async ({ page }) => {
  await useTestShell(page);
  const now = new Date().toISOString();
  await page.route('**/api/v1/agent-runs', (route) => route.fulfill({
    status: 200,
    contentType: 'application/json',
    body: JSON.stringify([
      {
        id: '0123456789abcdef0123456789abcdef', agent_id: 'abcdefabcdefabcdefabcdefabcdefab',
        agent_name: 'Code Reviewer', project_id: 'fedcbafedcbafedcbafedcbafedcbafe', project_name: 'Nova Platform',
        worker_id: 'abcdefabcdefabcdefabcdefabcdefab', worker_name: 'Mac', branch: 'zenchron/agent-run/reviewable',
        prompt: 'Update the README', status: 'succeeded', attempts: 1, created_at: now, updated_at: now,
        diff_attempt: 1, diff_available: true, can_request_changes: true,
        review_comments: [{ body: 'Explain the API behavior.', request_changes: false, created_at: now }],
      },
      {
        id: 'fedcbafedcbafedcbafedcbafedcbafe', agent_id: 'abcdefabcdefabcdefabcdefabcdefab',
        agent_name: 'Test Generator', project_id: 'fedcbafedcbafedcbafedcbafedcbafe', project_name: 'Nova Platform',
        worker_id: 'abcdefabcdefabcdefabcdefabcdefab', worker_name: 'Mac', branch: 'zenchron/agent-run/no-diff',
        prompt: 'Inspect tests', status: 'succeeded', attempts: 1, created_at: now, updated_at: now,
        diff_available: false, review_comments: [],
      },
    ]),
  }));
  await page.route('**/api/v1/agent-runs/0123456789abcdef0123456789abcdef/diff', (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: JSON.stringify({
      run_id: '0123456789abcdef0123456789abcdef', truncated: false,
      diff: 'diff --git a/README.md b/README.md\n--- a/README.md\n+++ b/README.md\n@@ -40,3 +40,4 @@\n context\n-old line\n+new line\n+added line\n tail\n',
    }),
  }));
  await page.goto('/');
  const review = page.locator('.preview-review-panel');
  await expect(review.locator('.preview-review-meta')).toHaveText(/Local diff\s*Comments 1\s*Diffs 1\s*Succeeded/);
  await expect(review.locator('h4')).toHaveText('Code Reviewer · Update the README');
  await expect(review.locator('.preview-branches')).toContainText('zenchron/agent-run/reviewable');
  await expect(review.locator('.preview-branches b')).toHaveText('+2 −1');
  await expect(review.locator('.preview-diff')).toHaveText('- old line\n41  + new line\n42  + added line\n43    tail');
  await expect(review.getByRole('link', { name: 'Open in Reviews' })).toHaveAttribute('href', '#reviews');
  await expect(review).not.toContainText('zenchron/agent-run/no-diff');
  await expect(page.locator('.agents-panel .preview-agent-list > div')).toHaveText([
    /Code Reviewer\s*Nova Platform\s*Succeeded\s*just now/, /Test Generator\s*Nova Platform\s*Succeeded\s*just now/,
  ]);
});

test('objectives can be created and updated from the dashboard', async ({ page }) => {
  const title = `Review workflow ${Date.now()}`;
  const persisted: Array<Record<string, any>> = [];
  const now = new Date().toISOString();
  await useTestShell(page);
  await page.route('**/api/v1/products', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: '[]' }));
  await page.route('**/api/v1/objectives', async (route) => {
    if (route.request().method() === 'POST') {
      const item = {
        ...route.request().postDataJSON(), id: 'a'.repeat(32), product: 'Unassigned', status: 'in_progress', progress: 0,
        created_at: now, updated_at: now,
      };
      persisted.push(item);
      await route.fulfill({ status: 201, contentType: 'application/json', body: JSON.stringify(item) });
      return;
    }
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(persisted) });
  });
  await page.route('**/api/v1/objectives/*', async (route) => {
    const item = persisted[0];
    Object.assign(item, route.request().postDataJSON(), { updated_at: new Date().toISOString() });
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(item) });
  });
  await page.goto('/');
  await page.getByRole('link', { name: 'Objectives', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Objectives' })).toBeVisible();
  await page.getByRole('button', { name: 'New Objective' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByLabel('Objective title').fill(title);
  await dialog.getByLabel('Description').fill('Make objective progress visible to the team.');
  // A fresh local workspace has no suggested owners. Creating without an owner remains supported.
  await expect(dialog.getByRole('combobox', { name: 'Owner', exact: true })).toHaveValue('');
  await dialog.getByRole('button', { name: 'Create objective', exact: true }).click();
  await expect(page.getByRole('heading', { name: title })).toBeVisible();
  await expect(page.locator('.objective-detail-head h3')).toHaveCSS('font-size', '18px');
  await expect(page.locator('.objective-detail-head h3')).toHaveCSS('font-weight', '650');
  await expect(page.locator('.objective-overview-grid')).toContainText('Acceptance Criteria');
  await expect(page.getByLabel('Progress')).toHaveCount(0);
  await page.getByRole('button', { name: 'More objective actions' }).click();
  await page.getByRole('menuitem', { name: 'Edit objective' }).click();
  await page.getByLabel('Progress').fill('30');
  await page.getByRole('button', { name: 'Cancel edit' }).click();
  await expect(page.getByText('0% complete')).toBeVisible();
  await page.getByRole('button', { name: 'More objective actions' }).click();
  await page.getByRole('menuitem', { name: 'Edit objective' }).click();
  await page.getByLabel('Progress').fill('45');
  await page.getByRole('button', { name: 'Save updates' }).click();
  await expect(page.getByText('45% complete')).toBeVisible();
});

test('Objectives dashboard matches the planning mock at the reference viewport', async ({ page }) => {
  const productID = 'f'.repeat(32);
  const now = new Date();
  const createdAt = now.toISOString();
  const quarterStart = new Date(now.getFullYear(), Math.floor(now.getMonth() / 3) * 3, 1);
  const dueDate = (offset: number) => new Date(quarterStart.getFullYear(), quarterStart.getMonth(), offset + 8)
    .toISOString().slice(0, 10);
  await useTestShell(page);
  await page.route('**/api/v1/objectives', (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: JSON.stringify([
      ['Launch AI code review v2', 'Alex Chen', 'on_track', 78],
      ['Improve review velocity', 'Priya Shah', 'on_track', 62],
      ['Reduce CI cycle time', 'Marco Rossi', 'at_risk', 34],
      ['Expand test coverage', 'Elena Rossi', 'on_track', 71],
      ['Ship agent orchestration', 'Ravi Kumar', 'in_progress', 46],
      ['Migrate to unified pipeline', 'Dana Lee', 'blocked', 19],
    ].map(([title, owner, status, progress], index) => ({
      id: String(index + 1).repeat(32), title, description: `${title} delivery plan`, owner,
      product: 'Core Product', product_id: productID, status, progress, due_date: dueDate(index),
      created_at: createdAt, updated_at: createdAt,
    }))),
  }));
  await page.route('**/api/v1/products', (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: JSON.stringify([{
      id: productID, name: 'Core Product', description: '', repository_ids: [],
      created_at: createdAt, updated_at: createdAt,
    }]),
  }));
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/#objectives');
  await expect(page.getByRole('heading', { name: 'Objectives' })).toBeVisible();
  const objectiveRows = page.locator('[role="row"]:has([role="gridcell"])');
  await expect(objectiveRows).toHaveCount(6);
  await expect(objectiveRows.first()).toContainText('Launch AI code review v2');
  await expect(objectiveRows.last()).toContainText('Migrate to unified pipeline');
  await expect(objectiveRows.first().locator('.ag-cell[col-id="due_date"]')).toHaveText(/^[A-Z][a-z]{2} \d{1,2}, 2026$/);
  const linkedProductCell = objectiveRows.first().locator('.ag-cell[col-id="product"]');
  await expect(linkedProductCell).toHaveText('Core Product');
  expect(await linkedProductCell.evaluate((cell) => cell.scrollWidth <= cell.clientWidth)).toBe(true);
  await expect(page.locator('.objective-detail-head h3')).toHaveText('Launch AI code review v211111111');
  await expect(page.locator('.detail-meta-grid')).toContainText('Alex Chen');
  await expect(page.locator('.detail-meta-grid')).toContainText('Core Product');
  expect(await page.locator('.detail-meta-grid').evaluate((grid) => getComputedStyle(grid).gridTemplateColumns.split(' ').length)).toBe(4);
  await expect(page.locator('.detail-summary')).toContainText('78% complete');
  await expect(page.locator('.objective-overview-grid')).toContainText('Related PRs');
  await expect(page.getByLabel('Progress')).toHaveCount(0);
  const milestonesTab = page.getByRole('tab', { name: 'Milestones' });
  await milestonesTab.click();
  await expect(milestonesTab).toHaveAttribute('aria-selected', 'true');
  await expect(page.getByRole('tabpanel')).toContainText('None recorded: the control plane has no milestone records for objectives.');
  await page.getByRole('tab', { name: 'Overview' }).click();
  const capacityNote = page.locator('.objective-capacity .objective-capacity-chart');
  await expect(capacityNote).toBeVisible();
  await expect(page.locator('.objective-capacity')).toContainText('Created');
  await expect(page.getByRole('region', { name: 'Objective metrics' }).locator('.objective-metric')).toHaveCount(6);
  const capacityBounds = await Promise.all([
    capacityNote.boundingBox(),
    page.locator('.objective-capacity').boundingBox(),
  ]);
  expect(capacityBounds[0]!.y + capacityBounds[0]!.height).toBeLessThanOrEqual(capacityBounds[1]!.y + capacityBounds[1]!.height - 6);
  const objectiveMetric = page.locator('.objective-metric').first();
  const [metricIcon, metricLabel] = await Promise.all([
    objectiveMetric.locator('.metric-top > svg').boundingBox(),
    objectiveMetric.locator('.metric-top > span').boundingBox(),
  ]);
  expect(metricIcon && metricLabel).toBeTruthy();
  expect(metricIcon!.x + metricIcon!.width).toBeLessThan(metricLabel!.x);
  const layout = await page.evaluate(() => {
    const bounds = (selector: string) => document.querySelector(selector)?.getBoundingClientRect().toJSON();
    return {
      metrics: bounds('.objective-metrics'), content: bounds('.objective-content-grid'),
      table: bounds('.objective-table-panel'), detail: bounds('.objective-detail-panel'), capacity: bounds('.objective-capacity'),
    };
  });
  expect(layout.metrics?.x).toBe(263);
  expect(layout.metrics?.y).toBeCloseTo(157.5, 0);
  expect(layout.content?.y).toBeCloseTo(251.5, 0);
  expect(layout.content?.height).toBe(615);
  await expect(page.locator('.objective-grid-wrap .ag-header-cell').last()).toBeVisible();
  await expect(page.locator('.objective-grid-wrap .ag-header-cell[col-id="workflow_count"] .ag-header-cell-text')).toHaveText('Workflows');
  expect((layout.table?.width ?? 0) / (layout.detail?.width ?? 1)).toBeGreaterThan(0.94);
  expect((layout.table?.width ?? 0) / (layout.detail?.width ?? 1)).toBeLessThan(0.98);
  expect(layout.capacity?.bottom).toBeLessThanOrEqual(867);
});

test('Objectives grid keeps product names while the catalog loads', async ({ page }) => {
  const productID = 'a'.repeat(32);
  const createdAt = new Date().toISOString();
  await useTestShell(page);
  await page.route('**/api/v1/products', async (route) => {
    await new Promise((resolve) => setTimeout(resolve, 300));
    await route.fulfill({
      status: 200, contentType: 'application/json', body: JSON.stringify([{
        id: productID, name: 'Nova Platform', description: 'Developer platform', repository_ids: [],
        created_at: createdAt, updated_at: createdAt,
      }]),
    });
  });
  await page.route('**/api/v1/objectives', (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: JSON.stringify([{
      id: 'b'.repeat(32), title: 'Ship Platform v3.0', description: '', owner: 'Alex Chen',
      product: 'Nova Platform', product_id: productID, status: 'on_track', progress: 78,
      due_date: '2026-12-15', created_at: createdAt, updated_at: createdAt,
    }]),
  }));
  await page.setViewportSize({ width: 1522, height: 856 });
  await page.goto('/#objectives');
  const objectiveRows = page.locator('[role="row"]:has([role="gridcell"])');
  const productCell = objectiveRows.first().locator('.ag-cell[col-id="product"]');
  await expect(productCell).toHaveText('Nova Platform');
  await page.getByRole('textbox', { name: 'Search objectives' }).fill('Nova Platform');
  await expect(objectiveRows).toHaveCount(1);
});

test('Projects page shows the live local worker inventory', async ({ page }) => {
  await page.goto('/');
  await page.getByRole('link', { name: 'Product Workspace' }).click();
  await page.getByRole('button', { name: 'Product actions' }).click();
  await page.getByRole('menuitem', { name: 'Open repository inventory' }).click();
  await expect(page.getByRole('heading', { name: 'Projects' })).toBeVisible();
  await expect(page.locator('.project-detail-heading h3')).toHaveCSS('font-size', '18px');
  await expect(page.locator('.project-detail-heading h3')).toHaveCSS('font-weight', '650');
  await expect(
    page.locator('.projects-grid-wrap').getByText('zenchron-engineering-os', { exact: true }),
  ).toBeVisible();
  await expect(page.locator('.project-detail-fields')).toContainText('example.invalid/zenchron/zenchron-engineering-os');
  await expect(page.locator('.project-detail-fields')).not.toContainText('secret');
  await expect(page.locator('.project-detail-fields')).not.toContainText('hidden');
  const branch = page.locator('.project-detail-fields > div').filter({ hasText: 'Current branch' }).locator('b');
  await expect(branch).toHaveText(/\S+/);
  await expect(branch).not.toHaveText('Unknown');
  await expect(page.locator('.project-detail-fields > div').filter({ hasText: 'Worker' }).locator('b')).toHaveText(/\S+/);
  await expect(page.locator('.project-detail-note')).toContainText('remote credentials stay here');
});

test('Projects search keeps checkout details aligned and explains no matches', async ({ page }) => {
  await useTestShell(page);
  const project = (id: string, name: string) => ({
    id, name, branch: 'main', git_remote: '', worker_id: 'c'.repeat(32), worker_name: 'Local worker',
    worker_status: 'online', last_seen: new Date().toISOString(),
  });
  await page.route('**/api/v1/projects', (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: JSON.stringify([
      project('a'.repeat(32), 'alpha-repo'), project('b'.repeat(32), 'beta-repo'),
    ]),
  }));

  await page.goto('/?mode=live#projects');
  await expect(page.locator('.project-detail-heading h3')).toHaveText('alpha-repo');
  const search = page.getByRole('textbox', { name: 'Search repositories' });
  await search.fill('beta-repo');
  await expect(page.getByRole('row', { name: /beta-repo/ })).toBeVisible();
  await expect(page.locator('.project-detail-heading h3')).toHaveText('beta-repo');

  await search.clear();
  await expect(page.locator('.projects-panel-heading')).toContainText('2 repositories');
  await expect(page.locator('.project-detail-heading h3')).toHaveText('alpha-repo');

  await search.fill('missing-repo');
  await expect(page.locator('.projects-grid-wrap')).toContainText('No repositories match your search.');
  await expect(page.locator('.projects-empty-detail')).toContainText('No repositories match your search.');
});

test('Projects does not show cached Live inventory after switching to Mock', async ({ page }) => {
  await useTestShell(page);
  let projectRequests = 0;
  let runRequests = 0;
  await page.route('**/api/v1/projects', (route) => {
    projectRequests++;
    return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify([{
      id: 'a'.repeat(32), name: 'live-checkout-secret', branch: 'main', git_remote: 'github.com/acme/private',
      worker_id: 'b'.repeat(32), worker_name: 'Live worker', worker_status: 'online',
      last_seen: new Date().toISOString(),
    }]) });
  });
  await page.route('**/api/v1/agent-runs', (route) => {
    runRequests++;
    return route.fulfill({ status: 200, contentType: 'application/json', body: '[]' });
  });

  await page.goto(`http://127.0.0.1:${dashboardPort}/?mode=live#projects`);
  await expect(page.locator('.project-detail-heading h3')).toHaveText('live-checkout-secret');
  const liveProjectRequests = projectRequests;
  const liveRunRequests = runRequests;

  await page.getByRole('radiogroup', { name: 'Data mode' }).getByText('Mock', { exact: true }).click();
  await expect(page).toHaveURL(/\?mode=mock#projects$/);
  await expect(page.locator('.projects-live-badge')).toHaveText('No sample data');
  await expect(page.getByText('live-checkout-secret', { exact: true })).toHaveCount(0);
  await expect(page.getByText('Live worker', { exact: true })).toHaveCount(0);
  expect(projectRequests).toBe(liveProjectRequests);
  expect(runRequests).toBe(liveRunRequests);
});

test('Projects Mock remains empty without Live inventory requests', async ({ page }) => {
  await useTestShell(page);
  const liveReads: string[] = [];
  page.on('request', (request) => {
    if (/\/api\/v1\/(projects|agent-runs)(?:\?|$)/.test(request.url())) liveReads.push(request.url());
  });

  await page.goto(`http://127.0.0.1:${dashboardPort}/?mode=mock#projects`);
  await expect(page).toHaveURL(/\?mode=mock#projects$/);
  await expect(page.getByRole('heading', { name: 'Projects' })).toBeVisible();
  await expect(page.getByRole('combobox', { name: 'Page Size' })).toHaveText('8');
  await expect(page.locator('.projects-empty-detail')).toContainText('Worker checkouts are never mocked.');
  expect(liveReads).toEqual([]);
});

test('Projects loading and failure states explain why details are empty', async ({ page }) => {
  await useTestShell(page);
  let releaseFirstRequest: (() => void) | undefined;
  let signalFirstRequest: (() => void) | undefined;
  let projectRequestCount = 0;
  let failProjects = false;
  const firstRequestStarted = new Promise<void>((resolve) => { signalFirstRequest = resolve; });
  await page.route('**/api/v1/projects', async (route) => {
    projectRequestCount++;
    if (projectRequestCount === 1) {
      signalFirstRequest?.();
      await new Promise<void>((resolve) => { releaseFirstRequest = resolve; });
    }
    await route.fulfill({
      status: failProjects ? 500 : 200, contentType: 'application/json', body: '[]',
    });
  });

  try {
    await page.goto('/?mode=live#projects');
    await firstRequestStarted;
    await expect(page.locator('.projects-grid-wrap')).toContainText('Loading worker inventory…');
    await expect(page.locator('.projects-empty-detail')).toContainText('Loading worker inventory…');
  } finally {
    releaseFirstRequest?.();
  }
  await expect(page.locator('.projects-empty-detail')).toContainText('No repositories found');
  await expect(page.locator('.projects-empty-detail')).toContainText(/Start the local worker with ZENCHRON_PROJECTS_ROOT/);

  failProjects = true;
  await page.reload();
  await expect(page.locator('.projects-grid-wrap').getByRole('alert'))
    .toHaveText('Could not load repository inventory.', { timeout: 15_000 });
  await expect(page.locator('.projects-empty-detail'))
    .toContainText('Could not load repository inventory.', { timeout: 15_000 });
});

for (const viewport of [{ name: 'desktop', width: 1672, height: 941 }, { name: 'mobile', width: 390, height: 844 }]) {
  test(`Projects page lists a checkout's agent run branches (${viewport.name})`, async ({ page }, testInfo) => {
    await page.setViewportSize(viewport);
    let runs: object[] = [];
    let status = 200;
    await page.route('**/api/v1/agent-runs', (route) => route.fulfill({
      status, contentType: 'application/json', body: JSON.stringify(runs),
    }));
    await page.goto('/#projects');
    const panel = page.locator('.project-worktrees');
    await expect(panel.locator('.project-worktrees-heading')).toHaveText('Agent run branches0');
    await expect(panel).toContainText('No agent runs for this project yet.');
    // Worktrees are created only by runs, so the page offers no way to prepare one by hand.
    await expect(page.getByRole('button', { name: 'Prepare isolated branch' })).toHaveCount(0);

    const project = await page.evaluate(async () => {
      const projects = await fetch('/api/v1/projects').then((response) => response.json());
      return projects[0] as { id: string; worker_id: string };
    });
    const now = new Date().toISOString();
    const run = (index: number, fields: object) => ({
      id: String(index).repeat(32), agent_id: 'a'.repeat(32), agent_name: 'Engineer', project_id: project.id,
      project_name: 'zenchron-engineering-os', worker_id: project.worker_id, worker_name: 'playwright-worker',
      branch: `zenchron/agent-run/${String(index).repeat(32)}`, base_branch: 'main', prompt: 'Resolve the issue.',
      status: 'succeeded', attempts: 1, created_at: now, updated_at: now, ...fields,
    });
    runs = [
      run(1, {}), run(2, { status: 'running', agent_name: 'Reviewer with a very long agent profile name that must truncate' }),
      run(3, { status: 'failed', error: 'Verification failed; the changes are committed on the isolated branch.' }),
      run(4, { status: 'cancelled' }), run(5, { status: 'queued' }),
      run(6, { project_id: 'f'.repeat(32), project_name: 'another-checkout' }),
    ];
    await page.reload();
    const rows = panel.locator('.project-worktree-row');
    await expect(panel.locator('.project-worktrees-heading')).toHaveText('Agent run branches5');
    await expect(rows).toHaveCount(4);
    await expect(rows.nth(0)).toContainText(`zenchron/agent-run/${'1'.repeat(32)}`);
    await expect(rows.nth(0)).toContainText('Engineer · Base: main');
    await expect(rows.nth(0).locator('.worktree-status')).toHaveText('succeeded');
    await expect(rows.nth(1).locator('.worktree-status')).toHaveText('running');
    await expect(rows.nth(2)).toContainText('Verification failed; the changes are committed on the isolated branch.');
    await expect(rows.nth(2).locator('.worktree-status')).toHaveText('failed');
    await expect(panel).not.toContainText('6'.repeat(32));
    await expect(page.locator('.project-detail-fields > div').first().locator('b')).toHaveText('main');
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth),
      'no horizontal page scroll').toBe(true);
    const panelBox = await panel.boundingBox();
    for (const row of await rows.all()) {
      const box = await row.boundingBox();
      expect(box!.x + box!.width, 'rows stay inside the panel').toBeLessThanOrEqual(panelBox!.x + panelBox!.width);
    }
    await panel.scrollIntoViewIfNeeded();
    await page.screenshot({ path: testInfo.outputPath(`projects-run-branches-${viewport.name}.png`) });

    status = 500;
    await page.reload();
    await expect(panel.getByRole('alert')).toHaveText('Could not load agent runs.', { timeout: 15_000 });
    await expect(panel.locator('.project-worktrees-heading')).toHaveText('Agent run branchesUnavailable');
  });
}

test('Reviews page shows unavailable provider data without invented pull requests', async ({ page }) => {
  await page.route('**/api/v1/agent-runs', (route) => route.fulfill({ json: [] }));
  await page.goto('/');
  await page.getByRole('link', { name: 'Reviews', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Reviews' })).toBeVisible();
  const repository = page.getByRole('button', { name: 'Review repository' });
  await expect(repository).toHaveText('GitHub not connected');
  await expect(repository).toBeDisabled();
  await expect(page.locator('.reviews-grid-wrap')).toHaveText('Connect a local GitHub checkout to see issues and pull requests.');
  await expect(page.locator('.reviews-detail-heading')).toContainText('No open pull requests');
  await expect(page.locator('.reviews-change-empty')).toContainText('Connect a GitHub repository to see its open items.');
  await expect(page.getByRole('button', { name: 'New PR' })).toBeDisabled();
  await expect(page.getByRole('button', { name: 'Review date range' })).toBeDisabled();
  await expect(page.getByRole('button', { name: 'Local branches' })).toBeVisible();
  await page.getByRole('button', { name: 'Local branches' }).click();
  await expect(page.locator('.reviews-change-empty')).toContainText('Choose a completed agent run');
  // GitHub counts and delivery metrics have no source here; the review queue counts real agent-run branches.
  const metrics = page.locator('.reviews-metric');
  await expect(metrics.locator('.metric-top')).toHaveText([
    'Pull Requests', 'In Review', 'Review Queue', 'Avg. Review Time', 'Merge Success Rate', 'Policy Gate Pass']);
  await expect(metrics.locator('strong')).toHaveText(['Unavailable', 'Unavailable', '0', 'Unavailable', 'Unavailable', 'Unavailable']);
  await expect(page.locator('.reviews-metric strong.metric-unavailable')).toHaveCount(5);
  await expect(page.locator('.reviews-preview-metric-trend, .reviews-preview-metric-change')).toHaveCount(0);
  await expect(page.locator('.reviews-stage small')).toHaveText(Array(5).fill('Unavailable'));
  await expect(page.locator('.reviews-summary-stats b')).toHaveText(Array(6).fill('Unavailable'));
  await expect(page.locator('.reviews-checks-heading')).toContainText('Unavailable');
  await expect(page.getByRole('switch', { name: 'Auto-merge when ready' })).toBeDisabled();
  await expect(page.locator('.reviews-metric strong.metric-unavailable').first()).toHaveCSS('font-size', '14px');
  await expect(page.getByRole('button', { name: 'Approve' })).toBeDisabled();
  await expect(page.getByRole('button', { name: 'Request changes' })).toBeDisabled();
  await expect(page.getByRole('button', { name: 'Merge to protected branch' })).toBeDisabled();
  await expect(page.getByText('No pull requests yet', { exact: true })).toHaveCount(0);
  const queue = page.locator('#queue');
  const separator = page.getByRole('separator', { name: 'Resize pull request queue and review detail' });
  const initialWidth = (await queue.boundingBox())?.width ?? 0;
  await separator.focus();
  await separator.press('ArrowRight');
  await expect.poll(async () => (await queue.boundingBox())?.width ?? 0).toBeGreaterThan(initialWidth);
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page.locator('.reviews-workspace')).toHaveCSS('flex-direction', 'column');
  await expect(separator).toHaveAttribute('aria-orientation', 'horizontal');
});

test('Reviews page shows an isolated local branch diff and publication failure accurately', async ({ page }) => {
  const runID = '0123456789abcdef0123456789abcdef';
  let status = 'succeeded';
  let publicationError: string | undefined;
  const comments: { body: string; request_changes: boolean; created_at: string }[] = [];
  await page.route('**/api/v1/agent-runs', (route) => route.fulfill({
    status: 200,
    contentType: 'application/json',
    body: JSON.stringify([{
      id: runID, agent_id: 'abcdefabcdefabcdefabcdefabcdefab', agent_name: 'Code Reviewer',
      project_id: 'fedcbafedcbafedcbafedcbafedcbafe', project_name: 'Nova Platform',
      worker_id: 'abcdefabcdefabcdefabcdefabcdefab', worker_name: 'Mac',
      branch: 'zenchron/agent-run/0123456789abcdef0123456789abcdef', base_branch: 'main',
      pull_request_enabled: true, pull_request_number: 4827,
      pull_request_url: publicationError ? undefined : 'https://github.com/zenchron/nova-platform/pull/4827',
      pull_request_error: publicationError,
      prompt: 'Update the README', status, attempts: 1,
      created_at: new Date().toISOString(), updated_at: new Date().toISOString(),
      commit_sha: '0123456789abcdef0123456789abcdef01234567', diff_attempt: 1, diff_available: true, diff_truncated: false,
      can_request_changes: status === 'succeeded', review_comments: comments,
    }]),
  }));
  for (const action of ['comments', 'request-changes']) {
    await page.route(`**/api/v1/agent-runs/*/${action}`, async (route) => {
      const body = route.request().postDataJSON() as { comment: string };
      comments.push({ body: body.comment, request_changes: action === 'request-changes', created_at: new Date().toISOString() });
      if (action === 'request-changes') status = 'queued';
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ ok: true }) });
    });
  }
  await page.route('**/api/v1/agent-runs/*/diff', (route) => route.fulfill({
    status: 200,
    contentType: 'application/json',
    body: JSON.stringify({
      run_id: runID,
      diff: 'diff --git a/README.md b/README.md\n--- a/README.md\n+++ b/README.md\n@@ -1 +1 @@\n-Old line\n+Local change\n',
      truncated: false, commit_sha: '0123456789abcdef0123456789abcdef01234567', diff_attempt: 1,
    }),
  }));
  await page.goto('/');
  await page.getByRole('link', { name: 'Reviews', exact: true }).click();
  await page.getByRole('button', { name: 'Local branches' }).click();
  await expect(page.getByRole('heading', { name: 'zenchron/agent-run/0123456789abcdef0123456789abcdef' })).toBeVisible();
  await expect(page.locator('.reviews-code-editor[aria-label="Local branch diff"]')).toBeVisible();
  await expect(page.locator('.reviews-code-editor .view-lines')).toContainText('+Local change');
  await expect(page.getByRole('link', { name: 'Open pull request #4827' }))
    .toHaveAttribute('href', 'https://github.com/zenchron/nova-platform/pull/4827');
  await expect(page.locator('.reviews-summary-stats > div')).toHaveText([
    'Files Changed1', 'Lines Added+1', 'CommitsUnavailable', 'Lines Removed−1', 'Risk ScoreUnavailable',
    'Evidence CompletenessUnavailable']);
  await expect(page.locator('.reviews-governance-row').filter({ hasText: 'Target branch' }).locator('b')).toHaveText('main');
  await expect(page.getByRole('button', { name: 'Review repository' })).toHaveText('GitHub not connected');
  await expect(page.getByRole('button', { name: 'Approve' })).toBeDisabled();
  await page.getByRole('textbox', { name: 'Review comment' }).fill('Please explain the new API behavior.');
  await page.getByRole('button', { name: 'Add comment' }).click();
  await expect(page.getByLabel('Review comments')).toContainText('Please explain the new API behavior.');
  await page.getByRole('textbox', { name: 'Review comment' }).fill('Update the response to address the review.');
  await page.getByRole('button', { name: 'Request changes' }).click();
  await expect(page.locator('.reviews-detail-heading .reviews-required')).toHaveText('queued');
  await expect(page.getByLabel('Review comments')).toContainText('Changes requested');
  await expect(page.getByRole('button', { name: 'Merge to protected branch' })).toBeDisabled();

  publicationError = 'The candidate branch and GitHub base share no history. ' +
    'Check that the product folder is a clone of the configured repository.';
  status = 'succeeded';
  await page.reload();
  await page.getByRole('button', { name: 'Local branches' }).click();
  await expect(page.locator('.reviews-action-error')).toHaveText(publicationError);
  await expect(page.getByRole('link', { name: 'Open pull request #4827' })).toHaveCount(0);
});

test('Reports summarizes live objectives and run records without inventing delivery data', async ({ page }) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/#reports');
  const objective = await page.evaluate(async () => {
    const response = await fetch('/api/v1/objectives', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ title: 'Report chart objective', owner: 'Platform' }),
    });
    return response.status;
  });
  expect(objective).toBe(201);
  const objectiveCounts = await page.evaluate(async () => {
    const response = await fetch('/api/v1/objectives');
    if (!response.ok) throw new Error(`Objective list failed: ${response.status}`);
    const objectives = await response.json();
    return { list: objectives, total: objectives.length,
      completed: objectives.filter((item: { status: string }) => item.status === 'completed').length };
  });
  const run = await page.evaluate(async () => {
    const agentResponse = await fetch('/api/v1/agents', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name: 'Report agent', provider: 'codex-cli', model: 'default', tools: [] }),
    });
    const agent = await agentResponse.json();
    const projects = await fetch('/api/v1/projects').then((response) => response.json());
    const project = projects.find((item: { worker_status: string }) => item.worker_status === 'online');
    if (!agentResponse.ok || !project) return { status: 0, id: '' };
    const response = await fetch('/api/v1/agent-runs', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ agent_id: agent.id, project_id: project.id, prompt: 'Create a report record.' }),
    });
    return { status: response.status, id: (await response.json()).id };
  });
  expect(run.status).toBe(202);
  await expect.poll(() => page.evaluate(async (runID) => {
    const response = await fetch('/api/v1/agent-runs');
    const runs = await response.json();
    return runs.find((item: { id: string }) => item.id === runID)?.status;
  }, run.id), { timeout: 15_000 }).toBe('succeeded');
  const runCounts = await page.evaluate(async () => {
    const response = await fetch('/api/v1/agent-runs');
    if (!response.ok) throw new Error(`Agent run list failed: ${response.status}`);
    const runs = await response.json();
    const succeeded = runs.filter((item: { status: string }) => item.status === 'succeeded').length;
    const failed = runs.filter((item: { status: string }) => item.status === 'failed').length;
    return { list: runs, total: runs.length, succeeded, terminal: succeeded + failed };
  });
  // Other spec files share this control plane and change objectives and runs concurrently; serve the page the same
  // real snapshot the expected counts were computed from.
  await page.route('**/api/v1/objectives', (route) => route.fulfill({ status: 200, contentType: 'application/json',
    body: JSON.stringify(objectiveCounts.list) }));
  await page.route('**/api/v1/agent-runs', (route) => route.fulfill({ status: 200, contentType: 'application/json',
    body: JSON.stringify(runCounts.list) }));
  await page.reload();
  await expect(page.getByRole('heading', { name: 'Reports', exact: true })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Insights & narrative' })).toBeVisible();
  await expect(page.locator('.reports-insights')).toContainText(
    `${objectiveCounts.completed} of ${objectiveCounts.total} completed in this scope.`,
  );
  const agentActivity = page.locator('.reports-insight').filter({ hasText: 'Agent activity' });
  await expect(agentActivity).toContainText(
    `${runCounts.total} recorded ${runCounts.total === 1 ? 'run' : 'runs'} in this period`,
  );
  const terminalSuccess = runCounts.terminal
    ? `${Math.round(runCounts.succeeded / runCounts.terminal * 100)}% terminal success`
    : 'no terminal run outcomes';
  await expect(agentActivity).toContainText(terminalSuccess);
  await expect(page.getByRole('heading', { name: 'Work outcomes' })).toBeVisible();
  const pullRequestOutcomeChart = page.locator('.reports-outcomes-layout [role="application"]');
  if (await pullRequestOutcomeChart.count()) {
    await expect(pullRequestOutcomeChart).toHaveAttribute('aria-label', /Pull request outcomes/);
  } else {
    await expect(page.locator('.work-outcomes-panel .reports-empty')).toContainText(/pull-request|repository|history/i);
  }
  await expect(page.getByRole('heading', { name: 'Workspace summary' })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Delivery Velocity & Cycle Time' })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'CI Duration Distribution' })).toBeVisible();
  await expect(page.locator('.reports-metric').filter({ hasText: /Delivery Velocity/i })).toContainText('Unavailable');
  await expect(page.getByRole('button', { name: 'Download Executive Summary CSV' })).toBeVisible();
});

test('Product Workspace groups live repositories into persisted products', async ({ page }, testInfo) => {
  let productID = '';
  // Keep the first-use view independent of products created by concurrent real-backend specs.
  await page.route('**/api/v1/products', async (route) => {
    const proxyURL = new URL(route.request().url());
    const pageHost = proxyURL.host;
    proxyURL.hostname = '127.0.0.1';
    const response = await route.fetch({
      url: proxyURL.toString(),
      headers: { ...route.request().headers(), host: pageHost },
    });
    if (route.request().method() === 'POST') {
      const created: { id: string } = await response.json();
      productID = created.id;
      await route.fulfill({ response });
      return;
    }
    const products: { id: string }[] = await response.json();
    await route.fulfill({ response, json: products.filter((product) => product.id === productID) });
  });
  const objectiveTitle = `Product objective ${Date.now()}`;
  await page.goto('/');
  await page.getByRole('link', { name: 'Product Workspace' }).click();
  await expect(page.locator('.workspace-mock-directory h3')).toHaveText('Product Workspace');
  await expect(page.getByText('No products yet. Add a product to group repositories.')).toBeVisible();
  await page.getByRole('button', { name: 'Add Product' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByLabel('Product name').fill('Core Product');
  await dialog.getByLabel('Description').fill('Shared platform and APIs');
  await dialog.getByLabel('Repositories').click();
  await page.getByRole('option', { name: /zenchron-engineering-os/ }).click();
  await dialog.getByLabel('Repositories').press('Escape');
  await dialog.getByRole('button', { name: 'Save product' }).click();
  await expect(page.getByRole('heading', { name: 'Core Product' })).toBeVisible();
  await expect(page.locator('.workspace-mock-product').filter({ hasText: 'Core Product' }))
    .toContainText('1 linked repositories');
  await expect(page.locator('.workspace-mock-heading')).toContainText('Shared platform and APIs');

  await page.getByRole('combobox', { name: 'Objective repository' }).click();
  await page.getByRole('option', { name: /zenchron-engineering-os/ }).click();
  await page.getByRole('combobox', { name: 'Objective workflow' }).click();
  await page.getByRole('option', { name: /PR Review & Release Orchestration/ }).click();
  for (const viewport of [{ width: 1672, height: 941 }, { width: 390, height: 844 }]) {
    await page.setViewportSize(viewport);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await page.screenshot({ path: testInfo.outputPath(`product-start-${viewport.width}.png`), fullPage: true });
  }
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.getByRole('link', { name: 'Create objective for Core Product' }).click();
  const objectiveDialog = page.getByRole('dialog');
  await objectiveDialog.getByLabel('Objective title').fill(objectiveTitle);
  await expect(objectiveDialog.getByRole('combobox', { name: 'Product' })).toHaveValue('Core Product');
  await objectiveDialog.getByRole('button', { name: 'Create objective' }).click();
  await expect(page.getByRole('tab', { name: 'Plan', exact: true })).toHaveAttribute('aria-selected', 'true');
  await expect(page.getByRole('combobox', { name: 'Repository checkout' })).toHaveValue(/zenchron-engineering-os/);
  await expect(page.getByRole('combobox', { name: 'Executable workflow' })).toHaveValue(/PR Review & Release Orchestration/);
  await expect(page.getByRole('button', { name: 'Propose plan', exact: true })).toBeEnabled();
  await page.reload();
  await expect(page.locator('.objective-detail-head h3')).toContainText(objectiveTitle);
  await expect(page.getByRole('tab', { name: 'Plan', exact: true })).toHaveAttribute('aria-selected', 'true');
  await expect(page.getByRole('combobox', { name: 'Executable workflow' })).toHaveValue(/PR Review & Release Orchestration/);
  await page.getByRole('tab', { name: 'Overview', exact: true }).click();
  await expect(page.locator('.detail-meta-grid').getByText('Core Product', { exact: true })).toBeVisible();

  await page.getByRole('link', { name: 'Product Workspace' }).click();
  await expect(page.getByText(objectiveTitle, { exact: true })).toBeVisible();
  await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Objectives' }).click();
  await expect(page.getByText(objectiveTitle, { exact: true })).toBeVisible();

  await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Repos' }).click();
  await expect(page.getByText('zenchron-engineering-os', { exact: true })).toBeVisible();
  await page.reload();
  await expect(page.getByRole('heading', { name: 'Core Product' })).toBeVisible();
  await expect(page.locator('.workspace-mock-product').filter({ hasText: 'Core Product' }))
    .toContainText('1 linked repositories');

  await expect(page.getByRole('heading', { name: /^Open Objectives \(\d+\)$/ })).toBeVisible();
  await expect(page.locator('.workspace-mock-metric').filter({ hasText: 'Open Objectives' })
    .getByText('Assigned to this product', { exact: true })).toBeVisible();

  await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Files' }).click();
  await expect(page.getByRole('heading', { name: 'Design / Docs / Files' })).toBeVisible();
  await expect(page.getByText(/No design references yet/)).toBeVisible();
});
