import { expect, test } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;

test('Objectives mock draws the view tabs and milestone pills as in the reference', async ({ page }) => {
  await page.route('**/api/v1/**', (route) => route.fulfill({ status: 401, body: 'mock-only test' }));
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto(`http://127.0.0.1:${dashboardPort}/#objectives`);
  // Sections and views are two separate boxed groups, each tab with its icon.
  for (const group of ['.objective-section-tabs', '.objective-view-buttons']) {
    await expect(page.locator(group)).toHaveCSS('border-top-width', '1px');
    for (const tab of await page.locator(`${group} button`).all()) await expect(tab.locator('svg')).toHaveCount(1);
  }
  // Milestone pills keep the label's case and use the shared status tones.
  const complete = page.locator('.objective-milestone-status', { hasText: 'Complete' }).first();
  await expect(complete).toHaveCSS('text-transform', 'none');
  await expect(complete).toHaveCSS('color', 'rgb(84, 224, 169)');
  await expect(page.locator('.objective-milestone-status', { hasText: 'In Progress' })).toHaveCSS('color', 'rgb(143, 195, 255)');
  await expect(page.locator('.objective-milestones-summary')).toHaveCSS('font-size', '12px');
});
