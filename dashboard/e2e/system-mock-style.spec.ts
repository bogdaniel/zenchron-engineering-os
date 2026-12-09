import { expect, test } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;

test('Settings mock draws statuses and header actions with the theme controls', async ({ page }) => {
  await page.route('**/api/v1/**', (route) => route.fulfill({ status: 401, body: 'mock-only test' }));
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto(`http://127.0.0.1:${dashboardPort}/#settings`);
  await expect(page.locator('.system-preview-status', { hasText: 'Healthy' })).toHaveAttribute('data-tone', 'success');
  await expect(page.locator('.system-quiet-button').first()).toHaveAttribute('data-variant', 'surface');
  await expect(page.locator('.system-preview-budget-progress-section')).toHaveCSS('background-image', /linear-gradient/);
  await expect(page.locator('.system-preview-controller-input').first()).toHaveCSS('height', '22px');
  // The Mock/Live switch keeps its look through its own class names on every page.
  await expect(page.locator('.mode-switch-indicator').first()).toHaveCSS('background-color', 'rgb(59, 42, 92)');
});
