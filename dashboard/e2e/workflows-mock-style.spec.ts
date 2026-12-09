import { expect, test } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;

test.beforeEach(async ({ page }) => {
  await page.route('**/api/v1/**', (route) => route.fulfill({ status: 401, body: 'mock-only test' }));
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto(`http://127.0.0.1:${dashboardPort}/#workflows`);
});

test('Workflow Builder toolbar uses the theme actions from the reference', async ({ page }) => {
  const toolbar = page.locator('.workflow-toolbar');
  await expect(toolbar.getByRole('button', { name: 'Run', exact: true })).toHaveAttribute('data-variant', 'success');
  await expect(toolbar.getByRole('button', { name: 'Save', exact: true })).toHaveAttribute('data-variant', 'surface');
  const publish = toolbar.getByRole('button', { name: 'Publish', exact: true });
  await expect(publish).toHaveCSS('background-image', /linear-gradient/);
  await expect(publish.locator('svg')).toHaveCount(1);
  await expect(page.getByRole('button', { name: 'Component options' })).toHaveCSS('width', '24px');
});

test('Workflow sections tint change kinds and roles with status tones', async ({ page }) => {
  await page.locator('.workflow-section-tabs button', { hasText: 'Versions' }).click();
  for (const [kind, tone] of [['ADDED', 'success'], ['UPDATED', 'violet'], ['ROUTED', 'info']]) {
    await expect(page.locator('.workflow-change-kind', { hasText: kind })).toHaveAttribute('data-tone', tone);
  }
  await page.locator('.workflow-section-tabs button', { hasText: 'Permissions' }).click();
  await expect(page.locator('.workflow-collaborator .workflow-section-badge', { hasText: 'Operator' })).toHaveAttribute('data-tone', 'info');
  await expect(page.locator('.workflow-collaborator .workflow-section-badge', { hasText: 'Viewer' })).toHaveAttribute('data-tone', 'success');
  await expect(page.getByRole('button', { name: 'Save Permissions' })).toHaveCSS('background-image', /linear-gradient/);
});
