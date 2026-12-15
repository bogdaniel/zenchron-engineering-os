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

test('Live Structure card shows a GitHub edit conflict with both versions and resolves it', async ({ page }, testInfo) => {
  const resolved: unknown[] = [];
  const conflicted = { ...task, kind: 'task', github_issue: { repository: 'acme/shop', number: 101,
    url: 'https://github.com/acme/shop/issues/101', title: 'Couriers (edited)', state: 'open', synced_at: '2026-12-05T10:00:00Z',
    created_by_zenchron: true, sync_state: 'conflict', conflict_at: '2026-12-05T10:00:00Z', github_title: 'Couriers (edited)',
    github_body: 'Rates by zone.\n\n<!-- zenchron:work-item ' + task.id + ' -->' } };
  await page.route('**/api/v1/**', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill(json({ authenticated: true, local: true, login: 'Local workspace' })));
  await page.route('**/api/v1/objectives', (route) => route.fulfill(json([conflicted])));
  await page.route(`**/api/v1/objectives/${task.id}/github-issue/resolve`, async (route) => {
    resolved.push(route.request().postDataJSON());
    await route.fulfill(json(task));
  });
  for (const viewport of [{ width: 1672, height: 941 }, { width: 390, height: 844 }]) {
    await page.setViewportSize(viewport);
    await page.goto(`http://zenchron.test:${Number((globalThis as { process?: { env?: Record<string, string> } }).process?.env
      ?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173}/?objective=${task.id}#objectives`);
    await page.getByRole('tab', { name: 'Structure', exact: true }).click();
    const conflict = page.getByRole('region', { name: 'Structure' }).getByRole('group', { name: 'GitHub issue text conflict' });
    await expect(conflict).toContainText('Zenchron will not overwrite it');
    await expect(conflict).toContainText('“Couriers” · Quote rates.');
    await expect(conflict).toContainText('“Couriers (edited)” · Rates by zone.');
    await expect(conflict).not.toContainText('zenchron:work-item');
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(viewport.width);
    await conflict.screenshot({ path: testInfo.outputPath(`github-issue-conflict-${viewport.width}.png`) });
  }
  await page.getByRole('button', { name: 'Keep GitHub version' }).click();
  await expect.poll(() => resolved).toEqual([{
    keep: 'github',
    expected_revision: task.revision,
    expected_github_title: 'Couriers (edited)',
    expected_github_body: 'Rates by zone.\n\n<!-- zenchron:work-item ' + task.id + ' -->',
  }]);
  await expect(page.getByRole('button', { name: 'Re-apply Zenchron version' })).toBeVisible();
});

test('Live Structure imports GitHub issues as Tasks and shows refusals', async ({ page }, testInfo) => {
  const objective = { ...task, id: 'c'.repeat(32), title: 'Checkout', kind: 'objective' };
  const posted: unknown[] = [];
  await page.route('**/api/v1/**', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill(json({ authenticated: true, local: true, login: 'Local workspace' })));
  await page.route('**/api/v1/products', (route) => route.fulfill(json([{ id: task.product_id, name: 'Shop', description: '',
    repository_ids: ['r'.repeat(32)], created_at: task.created_at, updated_at: task.updated_at }])));
  await page.route('**/api/v1/projects', (route) => route.fulfill(json([{ id: 'r'.repeat(32), name: 'shop', branch: 'main',
    git_remote: 'github.com/acme/shop', worker_id: 'w'.repeat(32), worker_name: 'local', last_seen: task.created_at,
    worker_status: 'online' }])));
  await page.route('**/api/v1/objectives', (route) => route.fulfill(json([objective])));
  await page.route(`**/api/v1/objectives/${objective.id}/github-issues/import`, async (route) => {
    const body = route.request().postDataJSON() as { numbers: number[] };
    posted.push(body);
    if (body.numbers.includes(9)) return route.fulfill({ status: 409, body: 'acme/shop#9 already tracks "Reports", so nothing was imported' });
    await route.fulfill(json({ created: [{ ...task, id: 'd'.repeat(32), title: 'Payments', parent_id: objective.id,
      github_issue: { repository: 'acme/shop', number: 7, url: '', title: 'Payments', state: 'open', synced_at: task.created_at,
        created_by_zenchron: false } }] }, 201));
  });
  const port = Number((globalThis as { process?: { env?: Record<string, string> } }).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;
  for (const viewport of [{ width: 1672, height: 941 }, { width: 390, height: 844 }]) {
    await page.setViewportSize(viewport);
    await page.goto(`http://zenchron.test:${port}/?objective=${objective.id}#objectives`);
    // The same URL is a same-document navigation; reload so each viewport starts with an empty form.
    await page.reload();
    await page.getByRole('tab', { name: 'Structure', exact: true }).click();
    const openImport = page.getByRole('region', { name: 'Structure' }).getByRole('button', { name: 'Import GitHub issues…' });
    // #631 owner review: the import action is a 44px touch target on phones.
    if (viewport.width === 390) expect((await openImport.boundingBox())!.height).toBeGreaterThanOrEqual(44);
    await openImport.click();
    const control = page.getByRole('region', { name: 'Structure' }).getByRole('group', { name: 'Import GitHub issues' });
    await control.getByRole('combobox', { name: 'Product repository' }).click();
    await page.getByRole('option', { name: 'github.com/acme/shop' }).click();
    const numbers = control.getByRole('textbox', { name: 'Issue numbers' });
    await numbers.fill('7, x');
    await control.getByRole('button', { name: 'Import GitHub issues', exact: true }).click();
    await expect(control.getByRole('alert')).toHaveText('Issue numbers must be positive whole numbers.');
    await numbers.fill('9, 7');
    await control.getByRole('button', { name: 'Import GitHub issues', exact: true }).click();
    await expect(control.getByRole('alert')).toContainText('acme/shop#9 already tracks "Reports"');
    await numbers.fill('7, 7');
    await control.getByRole('button', { name: 'Import GitHub issues', exact: true }).click();
    await expect(control.getByRole('status')).toHaveText('Imported 1 Task: #7 Payments');
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(viewport.width);
    await control.screenshot({ path: testInfo.outputPath(`github-issue-import-${viewport.width}.png`) });
  }
  expect(posted.slice(0, 2)).toEqual([{ project_id: 'r'.repeat(32), numbers: [9, 7] }, { project_id: 'r'.repeat(32), numbers: [7] }]);
});

test('Mock Structure shows the GitHub issue import disabled', async ({ page }) => {
  await page.route('**/api/v1/auth/session', (route) => route.fulfill(json({ authenticated: true, local: true, login: 'local-user' })));
  const localURL = new URL(test.info().project.use.baseURL as string);
  localURL.hostname = '127.0.0.1';
  localURL.searchParams.set('mode', 'mock');
  localURL.hash = '#objectives';
  await page.goto(localURL.toString());
  await page.getByRole('tab', { name: 'Structure', exact: true }).click();
  // Mock offers only the closed, disabled control with a visible reason; nothing can be imported.
  await expect(page.getByRole('button', { name: 'Import GitHub issues…' })).toBeDisabled();
  await expect(page.getByText('Live only')).toBeVisible();
});

test('Live GitHub issue dialog allows confirming manual recovery of a sent pending creation', async ({ page }) => {
  const posted: unknown[] = [];
  const pendingTask = {
    ...task,
    github_issue: {
      repository: 'acme/shop', number: 0, url: '', title: '', state: '', synced_at: '2026-12-05T10:00:00Z',
      created_by_zenchron: false, pending: true, sent: true,
    },
  };
  await page.route('**/api/v1/**', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill(json({ authenticated: true, local: true, login: 'Local workspace' })));
  await page.route('**/api/v1/products', (route) => route.fulfill(json([{ id: task.product_id, name: 'Shop', description: '',
    repository_ids: ['r'.repeat(32)], created_at: task.created_at, updated_at: task.updated_at }])));
  await page.route('**/api/v1/projects', (route) => route.fulfill(json([{ id: 'r'.repeat(32), name: 'shop', branch: 'main',
    git_remote: 'github.com/acme/shop', worker_id: 'w'.repeat(32), worker_name: 'local', last_seen: task.created_at,
    worker_status: 'online' }])));
  await page.route('**/api/v1/objectives', (route) => route.fulfill(json([pendingTask])));
  await page.route(`**/api/v1/objectives/${task.id}/github-issue`, async (route) => {
    posted.push(route.request().postDataJSON());
    await route.fulfill(json(task));
  });
  await page.setViewportSize({ width: 1672, height: 941 });
  const port = Number((globalThis as { process?: { env?: Record<string, string> } }).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;
  await page.goto(`http://zenchron.test:${port}/?objective=${task.id}#objectives`);
  await page.getByRole('button', { name: 'More objective actions' }).click();
  await page.getByRole('menuitem', { name: 'GitHub issue…' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByRole('combobox', { name: 'Product repository' }).click();
  await page.getByRole('option', { name: 'github.com/acme/shop' }).click();
  await dialog.getByRole('textbox', { name: 'Existing issue number' }).fill('101');
  await dialog.getByRole('checkbox', { name: /Confirm linking this issue in acme\/shop/ }).check();
  await dialog.getByRole('button', { name: 'Link existing issue' }).click();
  expect(posted).toEqual([{ project_id: 'r'.repeat(32), number: 101, confirm_pending_link: true }]);
});
