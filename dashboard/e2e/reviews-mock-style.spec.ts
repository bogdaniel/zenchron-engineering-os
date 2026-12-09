import { expect, test } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;

test('Reviews mock draws its summary actions as in the reference', async ({ page }) => {
  await page.route('**/api/v1/**', (route) => route.fulfill({ status: 401, body: 'mock-only test' }));
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto(`http://127.0.0.1:${dashboardPort}/#reviews`);
  const actions = page.locator('.reviews-summary-actions');
  for (const name of ['Approve', 'Request changes', 'Export evidence']) {
    await expect(actions.getByRole('button', { name }).locator('svg')).toHaveCount(1);
  }
  await expect(actions.getByRole('button', { name: 'Approve' })).toHaveCSS('background-image', /linear-gradient/);
  await expect(page.getByRole('button', { name: 'More review filters' })).toHaveCSS('border-top-width', '1px');
});

for (const width of [900, 1024]) {
  test(`Reviews stacks its panels without collapsing or overflowing at ${width}px`, async ({ page }) => {
    await page.route('**/api/v1/**', (route) => route.fulfill({ status: 401, body: 'mock-only test' }));
    await page.setViewportSize({ width, height: 900 });
    await page.goto(`http://127.0.0.1:${dashboardPort}/#reviews`);
    for (const panel of ['.reviews-queue', '.reviews-detail', '.reviews-summary']) {
      expect((await page.locator(panel).boundingBox())?.height ?? 0, panel).toBeGreaterThan(200);
    }
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
  });
}
