import { expect, test } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;

const adminSession = { authenticated: true, local: false, login: 'admin' };
const product = { id: 'product-1', name: 'Core Product' };
type Profile = { revision: number; name: string; slug: string; timezone: string; default_product_id: string; updated_at: string };

test('organization revision conflict preserves edits until reviewed against the current revision', async ({ page }) => {
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({ json: adminSession }));
  let saved: Profile = { revision: 1, name: 'Original organization', slug: 'original-organization', timezone: 'UTC',
    default_product_id: product.id, updated_at: '2026-12-03T00:00:00Z' };
  let conflictOnce = true;
  const expectedRevisions: number[] = [];
  await page.route('**/api/v1/system/organization', async (route) => {
    if (route.request().method() === 'GET') {
      await route.fulfill({ json: { settings: saved, can_edit: true, products: [product] } });
      return;
    }
    const body = route.request().postDataJSON() as { expected_revision: number; name: string };
    expectedRevisions.push(body.expected_revision);
    if (conflictOnce) {
      conflictOnce = false;
      saved = { ...saved, revision: 2, name: 'Concurrent organization', slug: 'concurrent-organization' };
      await route.fulfill({ status: 409, body: 'organization settings changed; reload revision 2' });
      return;
    }
    expect(body.expected_revision).toBe(2);
    saved = { ...saved, revision: 3, name: body.name, slug: 'my-edited-organization' };
    await route.fulfill({ json: saved });
  });

  await page.goto(`http://127.0.0.1:${dashboardPort}/?mode=live#settings`);
  const name = page.getByRole('textbox', { name: 'Organization Name' });
  await name.fill('My edited organization');
  await page.getByRole('textbox', { name: 'Organization Slug' }).fill('my-edited-organization');
  await page.getByRole('button', { name: /Save Changes/ }).click();

  const conflict = page.getByRole('alert', { name: 'Organization profile conflict' });
  await expect(conflict).toContainText('Your draft is retained');
  await expect(conflict).toContainText('Concurrent organization');
  await expect(name).toHaveValue('My edited organization');
  await expect(conflict.getByRole('button', { name: 'Keep my edits and use revision 2' })).toBeEnabled();
  expect(expectedRevisions).toEqual([1]);

  await conflict.getByRole('button', { name: 'Keep my edits and use revision 2' }).click();
  await expect(page.getByRole('status')).toContainText('Your edits are retained');
  const savedResponse = page.waitForResponse((response) => response.request().method() === 'PUT' && response.status() === 200);
  await page.getByRole('button', { name: /Save Changes/ }).click();
  await savedResponse;
  await expect(page.getByRole('status')).toContainText('Organization profile saved.');
  expect(expectedRevisions).toEqual([1, 2]);
  expect(saved).toMatchObject({ revision: 3, name: 'My edited organization', slug: 'my-edited-organization' });
});

test('reverting a draft clears its stale revision before settings refresh', async ({ page }) => {
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({ json: adminSession }));
  let saved: Profile = { revision: 1, name: 'Original organization', slug: 'original-organization', timezone: 'UTC',
    default_product_id: product.id, updated_at: '2026-12-03T00:00:00Z' };
  const expectedRevisions: number[] = [];
  await page.route('**/api/v1/system/organization', async (route) => {
    if (route.request().method() === 'GET') {
      await route.fulfill({ json: { settings: saved, can_edit: true, products: [product] } });
      return;
    }
    const body = route.request().postDataJSON() as { expected_revision: number; name: string };
    expectedRevisions.push(body.expected_revision);
    saved = { ...saved, revision: saved.revision + 1, name: body.name };
    await route.fulfill({ json: saved });
  });

  await page.goto(`http://127.0.0.1:${dashboardPort}/?mode=live#settings`);
  const name = page.getByRole('textbox', { name: 'Organization Name' });
  await name.fill('Temporary edit');
  await name.fill('Original organization');
  await expect(page.getByRole('button', { name: /Save Changes/ })).toBeDisabled();

  saved = { ...saved, revision: 2, name: 'Concurrent organization', slug: 'concurrent-organization' };
  const navigation = page.getByRole('navigation', { name: 'Main navigation' });
  await navigation.getByRole('link', { name: 'Overview' }).click();
  await navigation.getByRole('link', { name: 'Settings' }).click();
  await expect(name).toHaveValue('Concurrent organization');
  await name.fill('My edited organization');
  await page.getByRole('button', { name: /Save Changes/ }).click();
  await expect(page.getByRole('status')).toContainText('Organization profile saved.');

  expect(expectedRevisions).toEqual([2]);
  expect(saved).toMatchObject({ revision: 3, name: 'My edited organization' });
});
