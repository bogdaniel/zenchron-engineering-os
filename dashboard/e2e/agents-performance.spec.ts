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
      updated_at: new Date().toISOString(),
    }]),
  }));
  page.on('request', (request) => { if (request.method() !== 'GET') writes.push(request.method()); });
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#agents');

  const trend = page.locator('.agents-preview-trend');
  await expect(trend).toContainText('No runs recorded for this profile in the last 30 days.');
  await page.getByRole('button', { name: 'Performance trend range' }).click();
  await page.getByRole('menuitem', { name: 'Last 7 Days' }).click();
  await expect(trend).toContainText('No runs recorded for this profile in the last 7 days.');
  await expect(page).toHaveURL(/\?mode=live#agents$/);
  expect(writes).toEqual([]);
});
