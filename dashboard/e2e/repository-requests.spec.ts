import { expect, test, type Page } from '@playwright/test';

const createdAt = '2026-01-01T00:00:00Z';
const productID = 'b'.repeat(32);
const workerID = 'd'.repeat(32);
const requestID = 'e'.repeat(32);
const json = (body: unknown, status = 200) => ({ status, contentType: 'application/json', body: JSON.stringify(body) });
const product = { id: productID, name: 'Orion Analytics', description: 'Data tools', repository_ids: [], created_at: createdAt,
  updated_at: createdAt };

type Request = { id: string; owner: string; name: string; private: boolean; worker_id: string; worker_name: string;
  state: string; created_at: string; error?: string; repository_url?: string; product_id?: string };

/** Serves a signed-in Live workspace with one online worker and a stateful repository-request API. */
async function useRepositoryFixtures(page: Page, requests: Request[], products: unknown[] = [product]) {
  const calls: { method: string; path: string; body: unknown }[] = [];
  await page.route('**/api/v1/**', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill(json({ authenticated: true, local: false, login: 'alice' })));
  await page.route('**/api/v1/products**', (route) => route.fulfill(json(products)));
  await page.route('**/api/v1/workers', (route) => route.fulfill(json([
    { id: workerID, name: 'Studio Mac', status: 'online', providers: [] },
    { id: 'f'.repeat(32), name: 'Old laptop', status: 'offline', providers: [] }])));
  await page.route('**/api/v1/repository-requests**', async (route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname;
    if (request.method() === 'GET') return route.fulfill(json(requests));
    const body = request.postDataJSON() as unknown;
    calls.push({ method: request.method(), path, body });
    if (path === '/api/v1/repository-requests') {
      const input = body as { owner: string; name: string; private: boolean; worker_id: string };
      if (input.name === 'taken') return route.fulfill({ status: 403, body: 'owner must be your own GitHub account' });
      const created = { id: requestID, ...input, worker_name: 'Studio Mac', state: 'awaiting_authorization', created_at: createdAt };
      requests.unshift(created);
      return route.fulfill(json(created, 201));
    }
    if (path.endsWith('/authorize')) return route.fulfill(json({ url: 'http://127.0.0.1:4173/github-authorize-fixture' }));
    const retried = requests.find((item) => path === `/api/v1/repository-requests/${item.id}/retry`);
    if (retried) retried.state = 'created';
    return route.fulfill(json(retried ?? {}));
  });
  await page.route('**/github-authorize-fixture', (route) => route.fulfill({ status: 200, contentType: 'text/html',
    body: '<title>GitHub authorization</title><h1>GitHub authorization</h1>' }));
  return calls;
}

async function openNewRepository(page: Page) {
  await page.goto('/#workspace');
  await page.getByRole('button', { name: 'Product actions' }).click();
  await page.getByRole('menuitem', { name: 'New repository…' }).click();
  return page.getByRole('dialog', { name: 'New repository' });
}

test('New repository creates a private request for the signed-in owner and sends them to GitHub', async ({ page }) => {
  const calls = await useRepositoryFixtures(page, []);
  const dialog = await openNewRepository(page);
  await expect(dialog.getByLabel('Owner')).toHaveValue('alice');
  await expect(dialog.getByText('No repository requests.')).toBeVisible();
  await dialog.getByLabel('Repository name').fill('taken');
  await dialog.getByLabel('Clone on worker').click();
  await expect(page.getByRole('option', { name: 'Old laptop' })).toHaveCount(0);
  await page.getByRole('option', { name: 'Studio Mac' }).click();
  await dialog.getByRole('button', { name: 'Create request' }).click();
  await expect(dialog.getByRole('alert')).toHaveText('owner must be your own GitHub account');

  await dialog.getByLabel('Repository name').fill('shop');
  await dialog.getByRole('button', { name: 'Create request' }).click();
  await expect(dialog.getByText('Waiting for your GitHub authorization · Studio Mac')).toBeVisible();
  expect(calls[1]).toEqual({ method: 'POST', path: '/api/v1/repository-requests',
    body: { owner: 'alice', name: 'shop', private: true, worker_id: workerID } });

  await dialog.getByRole('button', { name: 'Authorize alice/shop on GitHub' }).click();
  await expect(page).toHaveTitle('GitHub authorization');
  expect(calls.at(-1)?.path).toBe(`/api/v1/repository-requests/${requestID}/authorize`);
});

test('New repository shows each request state, retries failures, and opens the registered product', async ({ page }) => {
  const requests: Request[] = [
    { id: requestID, owner: 'alice', name: 'shop', private: true, worker_id: workerID, worker_name: 'Studio Mac',
      state: 'clone_failed', error: 'the worker could not clone the repository: this worker\'s worker.json does not list github.com/alice/shop',
      repository_url: 'https://github.com/alice/shop', created_at: createdAt },
    { id: 'a'.repeat(32), owner: 'alice', name: 'orion-analytics-with-a-very-long-repository-name-that-wraps', private: false,
      worker_id: workerID, worker_name: 'Studio Mac', state: 'registered', product_id: productID,
      repository_url: 'https://github.com/alice/orion-analytics-with-a-very-long-repository-name-that-wraps', created_at: createdAt },
  ];
  const calls = await useRepositoryFixtures(page, requests);
  await page.setViewportSize({ width: 390, height: 844 });
  const dialog = await openNewRepository(page);
  await expect(dialog.getByText('Clone failed · Studio Mac')).toBeVisible();
  await expect(dialog.getByText(/does not list github.com\/alice\/shop/)).toBeVisible();
  await expect(dialog.getByRole('link', { name: 'https://github.com/alice/shop' })).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);

  await dialog.getByRole('button', { name: 'Retry alice/shop' }).click();
  await expect(dialog.getByText('Created on GitHub; waiting for the worker · Studio Mac')).toBeVisible();
  expect(calls.map((call) => call.path)).toEqual([`/api/v1/repository-requests/${requestID}/retry`]);

  await dialog.getByRole('button', { name: 'Open product orion-analytics-with-a-very-long-repository-name-that-wraps' }).click();
  await expect(dialog).toBeHidden();
  await expect(page.locator('.workspace-mock-heading h1')).toHaveText('Orion Analytics');
});

test('Open product refreshes the product list before selecting a newly registered product', async ({ page }) => {
  const products: unknown[] = [product];
  const shopID = '5'.repeat(32);
  await useRepositoryFixtures(page, [{ id: requestID, owner: 'alice', name: 'shop', private: true, worker_id: workerID,
    worker_name: 'Studio Mac', state: 'registered', product_id: shopID, created_at: createdAt }], products);
  const dialog = await openNewRepository(page);
  // The product was registered after the workspace loaded its product list.
  products.push({ ...product, id: shopID, name: 'shop' });
  await dialog.getByRole('button', { name: 'Open product shop' }).click();
  await expect(dialog).toBeHidden();
  await expect(page.locator('.workspace-mock-heading h1')).toHaveText('shop');
});

test('New repository explains failed loads and shows only the latest operation error', async ({ page }) => {
  await useRepositoryFixtures(page, [{ id: requestID, owner: 'alice', name: 'shop', private: true, worker_id: workerID,
    worker_name: 'Studio Mac', state: 'clone_failed', created_at: createdAt }]);
  let workersFail = true;
  await page.route('**/api/v1/workers', (route) => workersFail ? route.fulfill({ status: 503, body: 'down' })
    : route.fulfill(json([{ id: workerID, name: 'Studio Mac', status: 'online', providers: [] }])));
  await page.route('**/api/v1/repository-requests/*/retry', (route) => route.fulfill({ status: 403, body: 'you may no longer use this worker' }));
  const dialog = await openNewRepository(page);
  await expect(dialog.getByRole('alert').filter({ hasText: 'Could not load workers (503)' })).toBeVisible();
  workersFail = false;
  await dialog.getByRole('button', { name: 'Try again' }).click();
  await expect(dialog.getByText('Could not load workers (503)')).toHaveCount(0);

  await dialog.getByLabel('Repository name').fill('taken');
  await dialog.getByLabel('Clone on worker').click();
  await page.getByRole('option', { name: 'Studio Mac' }).click();
  await dialog.getByRole('button', { name: 'Create request' }).click();
  await expect(dialog.getByText('owner must be your own GitHub account')).toBeVisible();
  await dialog.getByRole('button', { name: 'Retry alice/shop' }).click();
  await expect(dialog.getByText('you may no longer use this worker')).toBeVisible();
  await expect(dialog.getByText('owner must be your own GitHub account')).toHaveCount(0);
});
