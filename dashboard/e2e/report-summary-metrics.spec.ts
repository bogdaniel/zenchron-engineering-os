import { expect, test } from '@playwright/test';

test('product and workspace summaries use scoped GitHub PR and Actions evidence', async ({ page }) => {
  const now = new Date('2026-12-03T09:00:00Z').getTime();
  await page.clock.install({ time: new Date(now) });
  const ago = (minutes: number) => new Date(now - minutes * 60_000).toISOString();
  const firstProject = 'a'.repeat(32);
  const secondProject = 'b'.repeat(32);
  const worker = 'c'.repeat(32);
  const product = (id: string, name: string, projectID: string) => ({
    id, name, description: '', repository_ids: [projectID], created_at: ago(2000), updated_at: ago(20),
  });
  const project = (id: string, name: string, remote: string) => ({
    id, name, branch: 'main', git_remote: remote, worker_id: worker, worker_name: 'Mac',
    worker_status: 'online', last_seen: new Date(now).toISOString(),
  });
  const json = (body: unknown) => ({ status: 200, contentType: 'application/json', body: JSON.stringify(body) });
  await page.route('**/healthz', (route) => route.fulfill(json({ status: 'ok' })));
  await page.route('**/api/v1/objectives', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/projects', (route) => route.fulfill(json([
    project(firstProject, 'alpha', 'github.com/acme/alpha'),
    project(secondProject, 'beta', 'github.com/acme/beta'),
  ])));
  await page.route('**/api/v1/workers', (route) => route.fulfill(json([{
    id: worker, name: 'Mac', status: 'online', last_seen: new Date(now).toISOString(),
  }])));
  await page.route('**/api/v1/workflows', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/agents', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/agent-runs', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/products', (route) => route.fulfill(json([
    product('d'.repeat(32), 'Alpha', firstProject),
    product('e'.repeat(32), 'Beta', secondProject),
  ])));
  await page.route('**/api/v1/projects/*/pull-request-history*', (route) => {
    const isAlpha = route.request().url().includes(firstProject);
    return route.fulfill(json({ complete: true, items: isAlpha ? [
      { created_at: ago(2880), closed_at: ago(1440), merged_at: ago(1440) },
      { created_at: ago(2880), closed_at: ago(1200), merged_at: null },
    ] : [{ created_at: ago(60), closed_at: null, merged_at: null }] }));
  });
  await page.route('**/api/v1/projects/*/workflow-run-history*', (route) => {
    const isAlpha = route.request().url().includes(firstProject);
    const minutes = isAlpha ? 4 : 8;
    return route.fulfill(json({ complete: true, items: [{
      created_at: ago(60), status: 'completed', run_started_at: ago(minutes + 1), updated_at: ago(1),
    }] }));
  });

  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/#reports');
  const productRows = page.locator('.product-summary-panel .report-summary-table tbody tr');
  await expect(productRows).toHaveCount(2);
  await expect(productRows.nth(0).locator('td')).toHaveText([
    'Alpha', '0.2 / wk', '24 h', '4 min', '50%', 'N/A',
  ]);
  await expect(productRows.nth(1).locator('td')).toHaveText([
    'Beta', '0 / wk', 'N/A', '8 min', 'N/A', 'N/A',
  ]);
  await expect(productRows.nth(0).locator('td abbr')).toHaveAttribute('aria-label', 'Unavailable');
  await expect(page.locator('.inventory-panel .report-summary-table tbody tr td')).toHaveText([
    'Local workspace', '0', '0.2 / wk', '24 h', '50%', 'N/A',
  ]);
  await expect(page).toHaveScreenshot('reports-populated-live-desktop.png', {
    fullPage: true, animations: 'disabled',
  });

  await page.setViewportSize({ width: 390, height: 844 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  await expect(page).toHaveScreenshot('reports-populated-live-mobile.png', {
    fullPage: true, animations: 'disabled',
  });
});

test('Reports suppress partial GitHub metrics when one repository history request fails', async ({ page }) => {
  const projectIDs = ['a'.repeat(32), 'b'.repeat(32)];
  const json = (body: unknown) => ({ status: 200, contentType: 'application/json', body: JSON.stringify(body) });
  await page.route('**/api/v1/auth/session', (route) => route.fulfill(json({
    authenticated: true, local: true, login: 'Reports E2E',
  })));
  await page.route('**/healthz', (route) => route.fulfill(json({ status: 'ok' })));
  for (const resource of ['objectives', 'workers', 'workflows', 'agents', 'agent-runs', 'products']) {
    await page.route(`**/api/v1/${resource}`, (route) => route.fulfill(json([])));
  }
  const projects = projectIDs.map((id, index) => ({
    id, name: `Repository ${index + 1}`, branch: 'main', git_remote: `github.com/acme/repo-${index + 1}`,
    worker_id: 'c'.repeat(32), worker_name: 'Mac', worker_status: 'online', last_seen: new Date().toISOString(),
  }));
  await page.route('**/api/v1/projects', (route) => route.fulfill(json(projects)));
  for (const path of ['pull-request-history', 'workflow-run-history']) {
    await page.route(`**/api/v1/projects/*/${path}*`, (route) => {
      const failedRepository = route.request().url().includes(projectIDs[1]);
      if (failedRepository) return route.fulfill({ status: 502, body: `${path} unavailable` });
      const items = path === 'pull-request-history' ? [{
        created_at: new Date(Date.now() - 60 * 60 * 1000).toISOString(),
        closed_at: new Date().toISOString(), merged_at: new Date().toISOString(),
      }] : [{
        created_at: new Date(Date.now() - 60 * 60 * 1000).toISOString(), status: 'completed',
        conclusion: 'success', run_started_at: new Date(Date.now() - 5 * 60 * 1000).toISOString(),
        updated_at: new Date().toISOString(),
      }];
      return route.fulfill(json({ complete: true, items }));
    });
  }

  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#reports');
  await expect(page.locator('.reports-metric').filter({ hasText: /Delivery Velocity/i }).locator('strong'))
    .toHaveText('Unavailable');
  await expect(page.locator('.reports-metric').filter({ hasText: /Cycle Time/i }).locator('strong'))
    .toHaveText('Unavailable');
  await expect(page.locator('.reports-metric').filter({ hasText: /CI Duration/i }).locator('strong'))
    .toHaveText('Unavailable');
  await expect(page.locator('.delivery-velocity-panel .reports-empty-chart'))
    .toContainText('GitHub pull-request history is unavailable.', { timeout: 15_000 });
  await expect(page.locator('.ci-distribution-panel .reports-empty-chart'))
    .toContainText('GitHub Actions run history is unavailable.', { timeout: 15_000 });
  await expect(page.locator('.reports-metric .metric-sparkline')).toHaveCount(0);
});

test('Reports keeps twelve-month chart labels and tooltips usable on mobile', async ({ page }) => {
  const now = new Date('2026-12-05T12:00:00Z').getTime();
  await page.clock.install({ time: new Date(now) });
  const projectID = 'a'.repeat(32);
  const workerID = 'b'.repeat(32);
  const json = (body: unknown) => ({ status: 200, contentType: 'application/json', body: JSON.stringify(body) });
  const yearMilliseconds = 365 * 24 * 60 * 60 * 1000;
  const bucketMilliseconds = yearMilliseconds / 12;
  const history = Array.from({ length: 12 }, (_, index) => {
    const merged = new Date(now - yearMilliseconds + (index + 0.5) * bucketMilliseconds).toISOString();
    return {
      created_at: new Date(Date.parse(merged) - 12 * 60 * 60 * 1000).toISOString(),
      closed_at: merged,
      merged_at: merged,
    };
  });
  const runs = history.map((pullRequest, index) => ({
    id: `${index}`.padStart(32, 'c'), agent_id: 'd'.repeat(32), agent_name: 'Reviewer', project_id: projectID,
    project_name: 'Platform', worker_id: workerID, worker_name: 'Mac', branch: `agent/${index}`,
    prompt: 'Review changes.', status: 'succeeded', attempts: 1, created_at: pullRequest.merged_at,
    updated_at: pullRequest.merged_at, usage: { input_tokens: 10, output_tokens: 5, cost_usd: 0.25 },
  }));
  await page.route('**/healthz', (route) => route.fulfill(json({ status: 'ok' })));
  await page.route('**/api/v1/objectives', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/workers', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/workflows', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/agents', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/agent-runs', (route) => route.fulfill(json(runs)));
  await page.route('**/api/v1/products', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/projects', (route) => route.fulfill(json([{
    id: projectID, name: 'Platform', branch: 'main', git_remote: 'github.com/acme/platform',
    worker_id: workerID, worker_name: 'Mac', worker_status: 'online', last_seen: new Date(now).toISOString(),
  }])));
  await page.route('**/api/v1/projects/*/pull-request-history*', (route) =>
    route.fulfill(json({ complete: true, items: history })));
  await page.route('**/api/v1/projects/*/workflow-run-history*', (route) =>
    route.fulfill(json({ complete: true, items: [] })));

  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto('/?mode=live#reports');
  await page.getByRole('combobox', { name: 'Time Range' }).click();
  await page.getByRole('option', { name: 'Last 12 Months' }).click();
  await page.getByRole('button', { name: 'Apply Filters' }).click();

  const chart = page.locator('.delivery-velocity-panel .reports-pull-request-chart');
  await chart.scrollIntoViewIfNeeded();
  await expect(page.locator('.agent-spend-panel .reports-spend-chart .recharts-bar-rectangle')).toHaveCount(12);
  const tickBounds = await chart.locator('text').evaluateAll((ticks) => ticks.flatMap((tick) => {
    if (!/^[A-Z][a-z]{2} \d{1,2}$/.test(tick.textContent?.trim() ?? '')) return [];
    const { left, right } = tick.getBoundingClientRect();
    return [{ left, right }];
  }));
  expect(tickBounds.length).toBeGreaterThan(1);
  for (let index = 1; index < tickBounds.length; index++) {
    expect(tickBounds[index - 1]!.right).toBeLessThanOrEqual(tickBounds[index]!.left + 1);
  }
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  const chartBounds = await chart.locator('.recharts-surface').boundingBox();
  expect(chartBounds).toBeTruthy();
  await page.mouse.move(chartBounds!.x + chartBounds!.width / 2, chartBounds!.y + chartBounds!.height / 2);
  const tooltip = chart.locator('.recharts-tooltip-wrapper');
  await expect(tooltip).toBeVisible({ timeout: 3_000 });
  await expect(tooltip).toHaveText(/\S/, { timeout: 3_000 });
  const tooltipBounds = await tooltip.boundingBox();
  const panelBounds = await page.locator('.delivery-velocity-panel').boundingBox();
  expect(tooltipBounds && panelBounds).toBeTruthy();
  expect(tooltipBounds!.x).toBeGreaterThanOrEqual(panelBounds!.x);
  expect(tooltipBounds!.y).toBeGreaterThanOrEqual(panelBounds!.y);
  expect(tooltipBounds!.x + tooltipBounds!.width).toBeLessThanOrEqual(panelBounds!.x + panelBounds!.width);
  expect(tooltipBounds!.y + tooltipBounds!.height).toBeLessThanOrEqual(panelBounds!.y + panelBounds!.height);
  await page.mouse.move(10, 10);
  await expect(page.locator('.delivery-velocity-panel')).toHaveScreenshot('reports-twelve-month-trend-mobile.png', {
    animations: 'disabled',
  });
});
