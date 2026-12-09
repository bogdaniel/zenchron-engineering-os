import { expect, test } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;

test.beforeEach(async ({ page }) => {
  await page.route('**/api/v1/**', (route) => route.fulfill({ status: 401, body: 'mock-only test' }));
});

test('Workspace mock draws its actions and states with the theme controls', async ({ page }) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto(`http://127.0.0.1:${dashboardPort}/#workspace`);
  for (const name of ['New Workspace', 'Add Product']) {
    const action = page.getByRole('button', { name, exact: true });
    await expect(action.locator('svg')).toHaveCount(1);
    await expect(action).toHaveCSS('background-image', /linear-gradient/);
  }
  await expect(page.getByRole('button', { name: 'Share' })).toHaveCSS('border-top-color', 'rgb(48, 45, 73)');
  await expect(page.getByRole('button', { name: /^Filter products/ })).toHaveCSS('border-top-width', '1px');

  const release = page.locator('.release-list');
  await expect(release.locator('.workspace-mock-state', { hasText: 'In Progress' })).toHaveAttribute('data-tone', 'info');
  await expect(release.locator('.workspace-mock-state', { hasText: 'Planned' })).toHaveAttribute('data-tone', 'neutral');
  await expect(page.locator('.decision-list .workspace-mock-state', { hasText: 'Approved' }).first()).toHaveAttribute('data-tone', 'success');
  // Each release stream keeps its own colour, as in the reference: green, blue, violet.
  const sections = release.getByRole('progressbar');
  await expect(sections.nth(0)).toHaveCSS('background-color', 'rgb(46, 203, 146)');
  await expect(sections.nth(1)).not.toHaveCSS('background-color', 'rgb(46, 203, 146)');
});

test('Workspace keeps Share and the product menu on phones', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(`http://127.0.0.1:${dashboardPort}/#workspace`);
  await expect(page.getByRole('button', { name: 'Share' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Product actions' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Add Product', exact: true })).toBeHidden();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
});
