import { expect, test, type Page } from '@playwright/test';

// #860 Product Workspace: knowledge withdrawal (#824, #838) and planning lessons with overrides (#822, #840).
const environment = (globalThis as typeof globalThis & { process?: { env?: Record<string, string | undefined> } })
  .process?.env ?? {};
const dashboardPort = Number(environment.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;
test.use({ baseURL: `http://127.0.0.1:${dashboardPort}` });

const productID = 'a'.repeat(32);
const projectID = 'b'.repeat(32);
const at = '2026-12-01T10:00:00Z';
const json = (body: unknown, status = 200) => ({ status, contentType: 'application/json', body: JSON.stringify(body) });
const entry = (id: string, content: string, extra: Record<string, unknown> = {}) => ({ id, revision: 1, scope: 'product',
  content, created_by: 'alex', created_at: at, ...extra });
const lessons = { repository: 'github.com/acme/platform', lessons: [
  { id: 'verification:go-vet', status: 'active', latest_at: at, line: 'go vet failed in 4 of 11 produce runs.' },
  { id: 'review:auth', status: 'suppressed', line: 'Reviewers found missing authorization checks.',
    override: { action: 'suppress', reason: 'Fixed by middleware', by: 'sam', at } },
] };

async function routeWorkspace(page: Page, options: { lessonsStatus?: number; overrideStatus?: number } = {}) {
  const posts: { url: string; body: unknown }[] = [];
  await page.route('**/api/v1/**', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill(json({ authenticated: true, local: true, login: 'E2E' })));
  await page.route('**/api/v1/products**', (route) => route.fulfill(json([{ id: productID, name: 'Shop', description: '',
    repository_ids: [projectID], created_at: at, updated_at: at }])));
  await page.route('**/api/v1/projects', (route) => route.fulfill(json([{ id: projectID, name: 'platform', branch: 'main',
    git_remote: 'github.com/acme/platform', worker_id: 'w', worker_name: 'Worker', last_seen: at, worker_status: 'online' }])));
  await page.route('**/api/v1/products/*/environment', (route) => route.fulfill(json({ product_id: productID,
    objectives: [], decisions: [], history: [], configuration_history: [], knowledge_revision: 4, organization_knowledge_revision: 0,
    knowledge: [entry('k1', 'Prices are stored in cents.'),
      entry('k2', 'Tokens may be logged for debugging.', { withdrawal: { reason: 'Leaks credentials', kind: 'security', by: 'admin', at } }),
      entry('k3', 'Use the legacy tax table.', { withdrawal: { reason: 'Superseded', by: '', at } })] })));
  await page.route('**/api/v1/products/*/knowledge/*/withdraw', async (route) => {
    posts.push({ url: route.request().url(), body: route.request().postDataJSON() });
    await route.fulfill({ status: 403, body: 'a security withdrawal needs an administrator' });
  });
  await page.route('**/api/v1/planning-lessons?**', (route) => options.lessonsStatus
    ? route.fulfill({ status: options.lessonsStatus, body: 'repository not readable' }) : route.fulfill(json(lessons)));
  await page.route('**/api/v1/planning-lessons/overrides', async (route) => {
    posts.push({ url: route.request().url(), body: route.request().postDataJSON() });
    await route.fulfill(options.overrideStatus ? { status: options.overrideStatus, body: 'administrator required' } : json({}));
  });
  await page.goto('/?mode=live#workspace');
  await page.getByRole('button', { name: 'Knowledge', exact: true }).click();
  return posts;
}

for (const viewport of [{ name: 'desktop', width: 1672, height: 941 }, { name: 'mobile', width: 390, height: 844 }]) {
  test(`knowledge shows withdrawals and planning lessons with their status (${viewport.name})`, async ({ page }, testInfo) => {
    await page.setViewportSize(viewport);
    await routeWorkspace(page);
    await expect(page.getByLabel('Withdrawal of k2')).toContainText('Withdrawn (security) by admin');
    await expect(page.getByLabel('Withdrawal of k2')).toContainText('Leaks credentials');
    await expect(page.getByLabel('Withdrawal of k3')).toContainText('Withdrawn (correction) by someone not visible to you');
    const list = page.getByRole('list', { name: 'Planning lessons for github.com/acme/platform' });
    await expect(list.getByRole('listitem')).toHaveCount(2);
    await expect(list.getByRole('listitem').first()).toContainText('active');
    await expect(list.getByRole('listitem').nth(1)).toContainText('suppress by sam');
    await expect(list.getByRole('listitem').nth(1).getByRole('button', { name: 'Restore' })).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await list.scrollIntoViewIfNeeded();
    await page.screenshot({ path: testInfo.outputPath(`knowledge-learning-${viewport.name}.png`), fullPage: true });
  });
}

test('a security withdrawal refused without administrator shows the returned reason', async ({ page }) => {
  const posts = await routeWorkspace(page);
  const active = page.locator('article').filter({ hasText: 'Prices are stored in cents.' });
  await active.getByRole('button', { name: 'Withdraw' }).click();
  const form = page.getByRole('form', { name: 'Withdraw knowledge k1' });
  await form.getByText('Security').click();
  await expect(form).toContainText('needs an administrator');
  await form.getByLabel('Reason for withdrawal').fill('Contains a secret');
  await form.getByRole('button', { name: 'Withdraw knowledge' }).click();
  await expect(form.getByRole('alert')).toHaveText('a security withdrawal needs an administrator');
  expect(posts).toEqual([{ url: expect.stringContaining(`/products/${productID}/knowledge/k1/withdraw`),
    body: { reason: 'Contains a secret', kind: 'security' } }]);
});

test('correcting a lesson sends advice and reason; a refusal is shown as returned', async ({ page }) => {
  const posts = await routeWorkspace(page, { overrideStatus: 403 });
  const lesson = page.getByRole('list', { name: /Planning lessons/ }).getByRole('listitem').first();
  await lesson.getByRole('button', { name: 'Correct' }).click();
  const form = page.getByRole('form', { name: 'correct lesson verification:go-vet' });
  await expect(form.getByRole('button', { name: 'Record correct' })).toBeDisabled();
  await form.getByLabel('Corrected advice').fill('Run go vet before handoff.');
  await form.getByLabel('Reason').fill('Clearer advice');
  await form.getByRole('button', { name: 'Record correct' }).click();
  await expect(form.getByRole('alert')).toHaveText('403: administrator required');
  expect(posts.at(-1)?.body).toEqual({ repository: 'github.com/acme/platform', lesson: 'verification:go-vet',
    action: 'correct', reason: 'Clearer advice', advice: 'Run go vet before handoff.' });
});

test('an unreadable repository shows the lessons error as returned', async ({ page }) => {
  await routeWorkspace(page, { lessonsStatus: 404 });
  await expect(page.getByText('Could not load planning lessons: 404: repository not readable')).toBeVisible();
});

test('Mock shows sample lessons without calling the lessons API', async ({ page }) => {
  const calls: string[] = [];
  page.on('request', (request) => { if (request.url().includes('planning-lessons')) calls.push(request.url()); });
  await page.goto('/?mode=mock#workspace');
  await page.getByRole('button', { name: 'Knowledge', exact: true }).click();
  const list = page.getByRole('list', { name: 'Planning lessons for github.com/acme/shop' });
  await expect(list.getByRole('listitem')).toHaveCount(3);
  await expect(list).toContainText('corrected');
  await expect(list.getByRole('button')).toHaveCount(0);
  expect(calls).toEqual([]);
});
