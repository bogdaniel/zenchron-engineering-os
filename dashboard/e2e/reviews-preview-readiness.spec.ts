import { expect, test } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;
test.use({ baseURL: `http://127.0.0.1:${dashboardPort}` });

test('Mock Reviews keeps readiness, checks and merge actions scoped to each pull request', async ({ page }) => {
  const apiRequests: { method: string; path: string }[] = [];
  await page.route('**/api/v1/**', async (route) => {
    apiRequests.push({ method: route.request().method(), path: new URL(route.request().url()).pathname });
    await route.fulfill({ status: 401, contentType: 'application/json', body: '{"error":"preview fixture expected"}' });
  });
  await page.goto('/#reviews');

  const pipeline = page.locator('.reviews-stage-row');
  const merge = page.locator('.reviews-merge-button');
  const checks = page.locator('.reviews-checks-heading span');
  await expect(page.locator('.reviews-context-panels')).toContainText('2/3');
  await expect(page.locator('.reviews-context-panels')).toContainText('Awaiting required approval');
  await expect(page.locator('.reviews-context-panels')).not.toContainText('All governance checks passed');
  await expect(pipeline).toContainText('Awaiting approval');
  await expect(merge).toBeDisabled();
  const detailTabs = page.locator('.reviews-detail-tabs');
  await detailTabs.getByRole('button', { name: /Approvals/ }).click();
  await expect(page.locator('.reviews-detail-tab-panel')).toContainText('Approvals · 2/3');
  await expect(page.locator('.reviews-detail-tab-panel')).toContainText('Casey Morgan · Pending');
  await detailTabs.getByRole('button', { name: /Code changes/i }).click();

  await page.locator('.reviews-provider-card').filter({ hasText: '#4812' }).click();
  await expect(pipeline).toContainText('Blocked');
  await expect(pipeline.locator('.reviews-stage').nth(2)).toContainText('Unavailable');
  await expect(pipeline.locator('.reviews-stage').nth(3)).toContainText('Failed');
  await expect(checks).toHaveText('Unavailable');
  await expect(page.locator('.reviews-preview-checks')).toHaveCount(0);
  await expect(page.locator('.reviews-context-panels')).toHaveCount(0);
  await expect(merge).toBeDisabled();
  await expect(merge).toHaveAttribute('title', 'Resolve the failed checks before merging.');

  await page.locator('.reviews-provider-card').filter({ hasText: '#4819' }).click();
  await expect(pipeline).toContainText('Changes Requested');
  await expect(pipeline).not.toContainText('Ready');
  await expect(checks).toHaveText('Unavailable');
  await expect(merge).toBeDisabled();

  await page.locator('.reviews-provider-card').filter({ hasText: '#4816' }).click();
  await expect(pipeline).toContainText('Approved');
  await expect(pipeline).toContainText('Diff unavailable');
  await expect(pipeline).not.toContainText('Ready');
  await expect(checks).toHaveText('Unavailable');
  await expect(merge).toBeDisabled();

  await page.locator('.reviews-provider-card').filter({ hasText: '#4827' }).click();
  await expect(page.locator('.reviews-context-panels')).toContainText('Casey Morgan’s approval is still pending.');
  await expect(pipeline).toContainText('Awaiting approval');
  await expect(pipeline.locator('.reviews-stage').nth(2)).toContainText('5/5');
  await expect(pipeline.locator('.reviews-stage').nth(3)).toContainText('8/8 passed');
  await expect(merge).toBeDisabled();
  await page.getByRole('button', { name: 'Approve', exact: true }).click();
  await expect(page.locator('.reviews-context-panels')).toContainText('3/3');
  await detailTabs.getByRole('button', { name: /Approvals/ }).click();
  await expect(page.locator('.reviews-detail-tab-panel')).toContainText('Approvals · 3/3');
  await expect(page.locator('.reviews-detail-tab-panel')).toContainText('Casey Morgan · Approved');
  expect(apiRequests.filter(({ method }) => method !== 'GET')).toEqual([]);
});
