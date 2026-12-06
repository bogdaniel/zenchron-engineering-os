import { expect, test } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;
test.use({ baseURL: `http://127.0.0.1:${dashboardPort}`, locale: 'en-US', timezoneId: 'UTC' });

const productID = 'd'.repeat(32);
const graph = (id: string, created: string) => ({ id: id.repeat(32), objective_id: 'e'.repeat(32), plan_revision: 1,
  plan_hash: 'h', assignments: [], revision: 1, status: 'completed', created_at: created, updated_at: created, run_ids: [],
  handoffs: 0, findings: 0 });

// #277: the delivery trend comes only from recorded WorkGraph start times, bucketed by week.
test('Live delivery metrics chart WorkGraphs started per week from recorded history', async ({ page }) => {
  await page.clock.install({ time: new Date('2026-03-01T12:00:00Z') });
  await page.route('**/api/v1/**', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: '[]' }));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({ status: 200, contentType: 'application/json',
    body: JSON.stringify({ authenticated: true, local: true, login: 'E2E' }) }));
  await page.route('**/api/v1/products', (route) => route.fulfill({ status: 200, contentType: 'application/json',
    body: JSON.stringify([{ id: productID, name: 'Shop', description: '', repository_ids: [], created_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-01T00:00:00Z' }]) }));
  await page.route('**/api/v1/products/*/environment', (route) => route.fulfill({ status: 200, contentType: 'application/json',
    body: JSON.stringify({ product_id: productID, configuration_revision: 1, objectives: [], decisions: [],
      history: [graph('1', '2026-02-28T10:00:00Z'), graph('2', '2026-02-27T10:00:00Z'), graph('3', '2026-02-10T10:00:00Z'),
        graph('4', '2025-10-01T10:00:00Z')] }) }));
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto(`/?mode=live&product=${productID}#workspace`);
  // Two this week, one 19 days (two whole weeks) ago; the October graph is outside the window.
  await expect(page.getByRole('img', { name: 'WorkGraphs started per week, last 8 weeks: 0, 0, 0, 0, 0, 1, 0, 2' })).toBeVisible();
});
