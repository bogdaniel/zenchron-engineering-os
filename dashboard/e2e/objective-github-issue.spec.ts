import { expect, test } from '@playwright/test';

const json = (body: unknown, status = 200) => ({ status, contentType: 'application/json', body: JSON.stringify(body) });
const task = {
  id: 'b'.repeat(32), title: 'Couriers', description: 'Quote rates.', owner: '', product: 'Shop', product_id: 'p'.repeat(32),
  status: 'in_progress', progress: 0, due_date: '', created_at: '2026-11-01T00:00:00Z', updated_at: '2026-11-01T00:00:00Z',
  kind: 'task', parent_id: '', revision: 1, depends_on: [],
};

// The API is intercepted: this checks the dialog's request and how the stored link is shown, not GitHub itself.
test('Live GitHub issue dialog creates an issue and the Structure card shows the link', async ({ page }, testInfo) => {
  let linked = false;
  const posted: unknown[] = [];
  await page.route('**/api/v1/**', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill(json({ authenticated: true, local: true, login: 'Local workspace' })));
  await page.route('**/api/v1/products', (route) => route.fulfill(json([{ id: task.product_id, name: 'Shop', description: '',
    repository_ids: ['r'.repeat(32)], created_at: task.created_at, updated_at: task.updated_at }])));
  await page.route('**/api/v1/projects', (route) => route.fulfill(json([{ id: 'r'.repeat(32), name: 'shop', branch: 'main',
    git_remote: 'github.com/acme/shop', worker_id: 'w'.repeat(32), worker_name: 'local', last_seen: task.created_at,
    worker_status: 'online' }])));
  await page.route('**/api/v1/objectives', (route) => route.fulfill(json([linked ? { ...task, github_issue: {
    repository: 'acme/shop', number: 101, url: 'https://github.com/acme/shop/issues/101', title: 'Couriers', state: 'open',
    synced_at: '2026-12-05T10:00:00Z', created_by_zenchron: true } } : task])));
  await page.route(`**/api/v1/objectives/${task.id}/github-issue`, async (route) => {
    posted.push(route.request().postDataJSON());
    linked = true;
    await route.fulfill(json(task));
  });
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto(`http://zenchron.test:${Number((globalThis as { process?: { env?: Record<string, string> } }).process?.env
    ?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173}/?objective=${task.id}#objectives`);

  await page.getByRole('button', { name: 'More objective actions' }).click();
  await page.getByRole('menuitem', { name: 'GitHub issue…' }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toContainText('Story conversations, requirements and attachments are never');
  await dialog.getByRole('combobox', { name: 'Product repository' }).click();
  await page.getByRole('option', { name: 'github.com/acme/shop' }).click();
  await page.screenshot({ path: testInfo.outputPath('github-issue-dialog.png') });
  await dialog.getByRole('button', { name: 'Create GitHub issue' }).click();
  expect(posted).toEqual([{ project_id: 'r'.repeat(32), create: true }]);
  await page.getByRole('tab', { name: 'Structure', exact: true }).click();
  const structure = page.getByRole('region', { name: 'Structure' });
  await expect(structure.getByRole('link', { name: 'acme/shop#101' })).toHaveAttribute('href', 'https://github.com/acme/shop/issues/101');
  await expect(structure.getByRole('button', { name: 'Refresh GitHub issue acme/shop#101' })).toBeVisible();
  await structure.screenshot({ path: testInfo.outputPath('github-issue-structure.png') });
});
