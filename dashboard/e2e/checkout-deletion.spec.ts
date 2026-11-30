import { expect, test, type Page } from '@playwright/test';

const createdAt = '2026-01-01T00:00:00Z';
const json = (body: unknown, status = 200) => ({ status, contentType: 'application/json', body: JSON.stringify(body) });
const workerID = 'd'.repeat(32);
const shopProject = 'c'.repeat(32);
const blogProject = '9'.repeat(32);
const active = { id: 'b'.repeat(32), name: 'Orion Analytics', description: '', repository_ids: [], created_at: createdAt, updated_at: createdAt };
const archived = [
  { id: 'a'.repeat(32), name: 'Shop', description: '', repository_ids: [shopProject], created_at: createdAt, updated_at: createdAt },
  { id: '8'.repeat(32), name: 'Blog', description: '', repository_ids: [blogProject], created_at: createdAt, updated_at: createdAt },
];
const project = (id: string, name: string) => ({ id, name, branch: 'main', git_remote: `github.com/alice/${name}`, worker_id: workerID,
  worker_name: 'Studio Mac', last_seen: createdAt, worker_status: 'online' });

async function useDeletionFixtures(page: Page) {
  const deletions: Record<string, unknown>[] = [{ id: '7'.repeat(32), product_id: archived[1].id, project_id: blogProject,
    project_name: 'blog', worker_name: 'Studio Mac', state: 'refused',
    error: 'the checkout has commits that are not on any remote; nothing was deleted' }];
  const calls: { path: string; body: unknown }[] = [];
  await page.route('**/api/v1/**', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill(json({ authenticated: true, local: false, login: 'alice' })));
  await page.route('**/api/v1/products**', (route) => route.fulfill(json(
    new URL(route.request().url()).searchParams.get('archived') === 'true' ? archived : [active])));
  await page.route('**/api/v1/projects', (route) => route.fulfill(json([project(shopProject, 'shop'), project(blogProject, 'blog')])));
  await page.route('**/api/v1/checkout-deletions**', async (route) => {
    const request = route.request();
    if (request.method() === 'GET') return route.fulfill(json(deletions));
    const path = new URL(request.url()).pathname;
    calls.push({ path, body: request.postDataJSON() as unknown });
    if (path === '/api/v1/checkout-deletions') {
      deletions.push({ id: '6'.repeat(32), product_id: archived[0].id, project_id: shopProject, project_name: 'shop',
        worker_name: 'Studio Mac', state: 'pending' });
      return route.fulfill(json(deletions.at(-1), 201));
    }
    deletions[0].state = 'pending';
    return route.fulfill(json(deletions[0]));
  });
  return calls;
}

test('Archived products deletes a local checkout only after its name is typed, and retries a refusal', async ({ page }) => {
  const calls = await useDeletionFixtures(page);
  await page.goto('/#workspace');
  await page.getByRole('button', { name: 'Product actions' }).click();
  await page.getByRole('menuitem', { name: 'Archived products…' }).click();
  const dialog = page.getByRole('dialog', { name: 'Archived products' });

  await expect(dialog.getByText('the checkout has commits that are not on any remote; nothing was deleted')).toBeVisible();
  await dialog.getByRole('button', { name: 'Delete local checkout shop' }).click();
  const confirm = dialog.getByRole('button', { name: 'Delete local checkout', exact: true });
  await expect(confirm).toBeDisabled();
  await dialog.getByLabel('Type shop to confirm').fill('Shop');
  await expect(confirm).toBeDisabled();
  await dialog.getByLabel('Type shop to confirm').fill('shop');
  await confirm.click();
  await expect(dialog.getByText('Waiting for the worker')).toBeVisible();
  expect(calls[0]).toEqual({ path: '/api/v1/checkout-deletions',
    body: { product_id: archived[0].id, project_id: shopProject, confirm_name: 'shop' } });

  await dialog.getByRole('button', { name: 'Retry deleting blog' }).click();
  await expect(dialog.getByText('Waiting for the worker')).toHaveCount(2);
  expect(calls[1].path).toBe(`/api/v1/checkout-deletions/${'7'.repeat(32)}/retry`);
});

test('Archived products offers no deletion when the checkout inventory fails, and shows retry failures', async ({ page }) => {
  await useDeletionFixtures(page);
  let projectsFail = true;
  await page.route('**/api/v1/projects', (route) => projectsFail ? route.fulfill({ status: 500, body: 'down' })
    : route.fulfill(json([project(shopProject, 'shop'), project(blogProject, 'blog')])));
  await page.route('**/api/v1/checkout-deletions/*/retry', (route) => route.fulfill({ status: 403, body: 'you may no longer use this checkout\'s worker' }));
  await page.goto('/#workspace');
  await page.getByRole('button', { name: 'Product actions' }).click();
  await page.getByRole('menuitem', { name: 'Archived products…' }).click();
  const dialog = page.getByRole('dialog', { name: 'Archived products' });
  await expect(dialog.getByText('Could not load checkouts (500)').first()).toBeVisible();
  await expect(dialog.getByRole('button', { name: /Delete local checkout/ })).toHaveCount(0);
  projectsFail = false;
  await dialog.getByRole('button', { name: 'Try again' }).first().click();
  await expect(dialog.getByRole('button', { name: 'Delete local checkout shop' })).toBeVisible();
  await dialog.getByRole('button', { name: 'Retry deleting blog' }).click();
  await expect(dialog.getByRole('alert').filter({ hasText: "you may no longer use this checkout's worker" })).toBeVisible();
});
