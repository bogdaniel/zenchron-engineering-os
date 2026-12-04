import { expect, test } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & { process?: { env?: Record<string, string | undefined> } })
  .process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;
test.use({ baseURL: `http://127.0.0.1:${dashboardPort}` });

test('Mock Agents performance range changes the illustrative chart without API reads', async ({ page }) => {
  const reads: string[] = [];
  for (const endpoint of ['agents', 'agent-runs']) await page.route(`**/api/v1/${endpoint}`, (route) => {
    reads.push(endpoint);
    return route.fulfill({ status: 401, body: 'authentication required' });
  });
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({ status: 401, body: 'authentication required' }));
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=mock#agents');

  const range = page.getByRole('button', { name: 'Performance trend range' });
  const trendDots = page.locator('.agents-preview-trend .recharts-dot');
  await expect(range).toContainText('Last 30 Days');
  const thirtyDayDots = await trendDots.count();
  expect(thirtyDayDots).toBeGreaterThan(0);
  await range.click();
  await page.getByRole('menuitem', { name: 'Last 7 Days' }).click();
  await expect(range).toContainText('Last 7 Days');
  expect(await trendDots.count()).toBeLessThan(thirtyDayDots);
  await range.click();
  await page.getByRole('menuitem', { name: 'Last 30 Days' }).click();
  await expect(trendDots).toHaveCount(thirtyDayDots);
  expect(reads).toEqual([]);
});

test('Live Agents performance range updates the empty state without writes', async ({ page }) => {
  const writes: string[] = [];
  await page.clock.install({ time: new Date('2026-12-04T12:00:00Z') });
  await page.route('**/api/v1/**', (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: '[]',
  }));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({
    status: 200, contentType: 'application/json',
    body: JSON.stringify({ authenticated: true, local: true, login: 'E2E' }),
  }));
  await page.route('**/api/v1/agents', (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: JSON.stringify([{
      id: '01'.repeat(16), name: 'Performance profile', description: '', provider: 'custom', model: 'default',
      status: 'active', system_prompt: 'System prompt.', goal_prompt: 'Goal prompt.', tools: [], version: 1,
      updated_at: '2026-12-04T11:00:00Z',
    }]),
  }));
  page.on('request', (request) => { if (request.method() !== 'GET') writes.push(request.method()); });
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#agents');

  const trend = page.locator('.agents-preview-trend');
  await expect(trend).toContainText('No runs recorded for this profile in the last 30 days.');
  await expect(page).toHaveScreenshot('agents-live-populated-desktop.png', { animations: 'disabled' });
  await page.setViewportSize({ width: 390, height: 844 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  await expect(page).toHaveScreenshot('agents-live-populated-mobile.png', { animations: 'disabled' });
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.getByRole('button', { name: 'Performance trend range' }).click();
  await page.getByRole('menuitem', { name: 'Last 7 Days' }).click();
  await expect(trend).toContainText('No runs recorded for this profile in the last 7 days.');
  await expect(page).toHaveURL(/\?mode=live#agents$/);
  expect(writes).toEqual([]);
});

test('Agents overview shortcuts open their target tabs in Mock and Live without writes', async ({ page }) => {
  let mode: 'mock' | 'live' = 'mock';
  const reads: string[] = [];
  const writes: string[] = [];
  await page.route('**/api/v1/**', async (route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname;
    if (request.method() !== 'GET') writes.push(`${request.method()} ${path}`);
    if (mode === 'mock') {
      reads.push(path);
      return route.fulfill({ status: 401, body: 'preview should not read Live data' });
    }
    if (path === '/api/v1/auth/session') return route.fulfill({ status: 200, contentType: 'application/json',
      body: JSON.stringify({ authenticated: true, local: true, login: 'E2E' }) });
    if (path === '/api/v1/agents') return route.fulfill({ status: 200, contentType: 'application/json',
      body: JSON.stringify([{
        id: '01'.repeat(16), name: 'Shortcut profile', description: '', provider: 'custom', model: 'default',
        status: 'active', system_prompt: 'System prompt.', goal_prompt: 'Goal prompt.', tools: [], version: 1,
        updated_at: new Date().toISOString(),
      }]) });
    return route.fulfill({ status: 200, contentType: 'application/json', body: '[]' });
  });
  await page.setViewportSize({ width: 1672, height: 941 });

  const shortcuts: [string, RegExp, string][] = [
    ['Performance (30d)', /View Details/, 'Run History'],
    ['Run History (Recent)', /View All Runs/, 'Run History'],
    ['Variables & Templates', /Manage/, 'Variables & Templates'],
    ['Tool Permissions', /^Edit/, 'Tools & Permissions'],
    ['Safety & Governance', /^Edit/, 'Safety & Governance'],
  ];
  for (const nextMode of ['mock', 'live'] as const) {
    mode = nextMode;
    await page.goto(`/?mode=${mode}#agents`);
    await expect(page.getByRole('tab', { name: 'Overview', exact: true })).toBeVisible();
    if (mode === 'mock') expect(reads).toEqual(['/api/v1/auth/session']);
    for (const [cardTitle, actionName, targetTab] of shortcuts) {
      await page.getByRole('tab', { name: 'Overview', exact: true }).click();
      const card = page.locator('.agents-overview-card').filter({ hasText: cardTitle });
      await card.getByRole('button', { name: actionName }).click();
      await expect(page.getByRole('tab', { name: targetTab, exact: true })).toHaveAttribute('aria-selected', 'true');
      await expect(page).toHaveURL(new RegExp(`\\?mode=${mode}#agents$`));
    }
  }
  expect(writes).toEqual([]);
});
