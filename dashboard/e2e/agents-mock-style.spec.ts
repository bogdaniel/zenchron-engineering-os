import { expect, test } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;

test('Agents mock draws its tabs, links and status pills as in the reference', async ({ page }) => {
  await page.route('**/api/v1/**', (route) => route.fulfill({ status: 401, body: 'mock-only test' }));
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto(`http://127.0.0.1:${dashboardPort}/#agents`);
  // Every detail tab carries its icon.
  const tabs = page.getByRole('tablist', { name: 'Agent profile sections' }).getByRole('tab');
  await expect(tabs).toHaveCount(7);
  for (const tab of await tabs.all()) await expect(tab.locator('svg')).toHaveCount(1);
  // Panel links are small accent links with an arrow icon, not body-size text.
  for (const name of ['View Details', 'Manage', 'View All Runs']) {
    const link = page.getByRole('button', { name, exact: true });
    await expect(link).toHaveCSS('font-size', '10px');
    await expect(link.locator('svg')).toHaveCount(1);
  }
  // Status pills keep their label's case and use the shared status tones.
  const enabled = page.locator('.agents-safety-badge', { hasText: 'Enabled' }).first();
  await expect(enabled).toHaveCSS('text-transform', 'none');
  await expect(enabled).toHaveAttribute('data-tone', 'success');
  await expect(page.locator('.agents-safety-badge', { hasText: 'Restricted' })).toHaveAttribute('data-tone', 'warning');
  await expect(page.locator('.agents-run-status').first()).toHaveAttribute('data-tone', 'success');
  await expect(page.locator('.agent-row .agent-status').first()).toHaveCSS('color', 'rgb(84, 224, 169)');
});

test('Agents header actions wrap below the heading instead of clipping their labels', async ({ page }) => {
  await page.route('**/api/v1/**', (route) => route.fulfill({ status: 401, body: 'mock-only test' }));
  await page.setViewportSize({ width: 1024, height: 768 });
  await page.goto(`http://127.0.0.1:${dashboardPort}/#agents`);
  const labels = page.locator('.agents-preview-actions .mantine-Button-label');
  await expect(labels.first()).toBeVisible();
  expect(await labels.evaluateAll((items) => items.filter((item) => item.scrollWidth > item.clientWidth)
    .map((item) => item.textContent))).toEqual([]);
});
