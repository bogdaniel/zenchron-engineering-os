import { expect, test } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;

test('Reports mock draws its scope and download actions with the theme controls', async ({ page }) => {
  await page.route('**/api/v1/**', (route) => route.fulfill({ status: 401, body: 'mock-only test' }));
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto(`http://127.0.0.1:${dashboardPort}/#reports`);
  const apply = page.getByRole('button', { name: 'Apply Filters' });
  await expect(apply).toHaveCSS('background-image', /linear-gradient/);
  await expect(apply.locator('svg')).toHaveCount(1);
  await expect(page.getByRole('button', { name: 'Reset' })).toHaveCSS('color', 'rgb(170, 165, 185)');
  const download = page.locator('.downloadable-report-button').first();
  await expect(download).toHaveAttribute('data-variant', 'accent');
  await expect(download).toHaveCSS('width', '24px');
  await expect(download).toHaveCSS('height', '24px');
});
