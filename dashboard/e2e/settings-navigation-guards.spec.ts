import { expect, test } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;

const adminSession = { authenticated: true, local: false, login: 'admin' };
const product = { id: 'product-1', name: 'Core Product' };
type Profile = { revision: number; name: string; slug: string; timezone: string; default_product_id: string; updated_at: string };

async function stubAdminSession(page: import('@playwright/test').Page) {
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({ json: adminSession }));
}

async function stubOrganization(page: import('@playwright/test').Page) {
  await stubAdminSession(page);
  await page.route('**/api/v1/system/organization', (route) => route.fulfill({ json: {
    settings: null, can_edit: true, products: [product],
  } }));
}

test('Settings draft survives Settings and Integrations routes and is guarded from both', async ({ page }) => {
  await stubOrganization(page);
  await page.goto(`http://127.0.0.1:${dashboardPort}/?mode=live#overview`);
  const mainNavigation = page.getByRole('navigation', { name: 'Main navigation' });
  await mainNavigation.getByRole('link', { name: 'Settings' }).click();
  const name = page.getByRole('textbox', { name: 'Organization Name' });
  await name.fill('Unsaved organization');

  await mainNavigation.getByRole('link', { name: 'Integrations' }).click();
  await expect(page).toHaveURL(/#integrations$/);
  await page.getByRole('navigation', { name: 'Settings and integrations' }).getByRole('link', { name: 'Settings' }).click();
  await expect(name).toHaveValue('Unsaved organization');

  await mainNavigation.getByRole('link', { name: 'Integrations' }).click();
  page.once('dialog', (dialog) => dialog.dismiss());
  await mainNavigation.getByRole('link', { name: 'Overview' }).click();
  await expect(page).toHaveURL(/#integrations$/);
  await page.getByRole('navigation', { name: 'Settings and integrations' }).getByRole('link', { name: 'Settings' }).click();
  await expect(name).toHaveValue('Unsaved organization');

  page.once('dialog', (dialog) => dialog.accept());
  await mainNavigation.getByRole('link', { name: 'Overview' }).click();
  await expect(page).toHaveURL(/#overview$/);
});

test('pending profile save stays alive across System routes and blocks leaving them', async ({ page }) => {
  await stubAdminSession(page);
  let savedProfile: Profile | null = null;
  let markStarted: () => void = () => {};
  let releaseSave: () => void = () => {};
  const started = new Promise<void>((resolve) => { markStarted = resolve; });
  const saveReleased = new Promise<void>((resolve) => { releaseSave = resolve; });
  await page.route('**/api/v1/system/organization', async (route) => {
    if (route.request().method() === 'GET') {
      await route.fulfill({ json: { settings: savedProfile, can_edit: true, products: [product] } });
      return;
    }
    expect(route.request().postDataJSON()).toEqual({
      expected_revision: 0,
      name: 'Saved organization',
      slug: 'saved-organization',
      timezone: 'UTC',
      default_product_id: 'product-1',
    });
    markStarted();
    await saveReleased;
    savedProfile = { revision: 1, name: 'Saved organization', slug: 'saved-organization', timezone: 'UTC',
      default_product_id: 'product-1', updated_at: '2026-12-03T00:00:00Z' };
    await route.fulfill({ json: { settings: savedProfile, can_edit: true, products: [product] } });
  });
  await page.goto(`http://127.0.0.1:${dashboardPort}/?mode=live#settings`);
  await page.getByRole('textbox', { name: 'Organization Name' }).fill('Saved organization');
  await page.getByRole('textbox', { name: 'Organization Slug' }).fill('saved-organization');
  await page.getByRole('textbox', { name: 'Timezone' }).fill('UTC');
  await page.getByRole('combobox', { name: 'Default Product' }).click();
  await page.getByRole('option', { name: 'Core Product' }).click();
  await page.getByRole('button', { name: /Save Changes/ }).click();
  await started;

  const mainNavigation = page.getByRole('navigation', { name: 'Main navigation' });
  await mainNavigation.getByRole('link', { name: 'Integrations' }).click();
  await expect(page).toHaveURL(/#integrations$/);
  const waitDialog = page.waitForEvent('dialog').then(async (dialog) => {
    const type = dialog.type();
    await dialog.dismiss();
    return type;
  });
  await mainNavigation.getByRole('link', { name: 'Overview' }).click();
  expect(await waitDialog).toBe('alert');
  await expect(page).toHaveURL(/#integrations$/);

  const savedResponse = page.waitForResponse((response) => response.request().method() === 'PUT' &&
    response.url().endsWith('/api/v1/system/organization'));
  releaseSave();
  await savedResponse;
  await page.getByRole('navigation', { name: 'Settings and integrations' }).getByRole('link', { name: 'Settings' }).click();
  await expect(page.getByRole('textbox', { name: 'Organization Name' })).toHaveValue('Saved organization');
});

test('a failed profile save keeps the edited values available for retry', async ({ page }) => {
  await stubAdminSession(page);
  await page.route('**/api/v1/system/organization', (route) => route.request().method() === 'GET'
    ? route.fulfill({ json: { settings: { revision: 1, name: 'Original organization', slug: 'original-organization',
      timezone: 'UTC', default_product_id: product.id, updated_at: '2026-12-03T00:00:00Z' }, can_edit: true, products: [product] } })
    : route.fulfill({ status: 500, body: 'could not persist organization settings' }));
  await page.goto(`http://127.0.0.1:${dashboardPort}/?mode=live#settings`);
  const name = page.getByRole('textbox', { name: 'Organization Name' });
  await name.fill('Retry this organization');
  const failedSave = page.waitForResponse((response) => response.request().method() === 'PUT' && response.status() === 500);
  await page.getByRole('button', { name: /Save Changes/ }).click();
  await failedSave;
  await expect(name).toHaveValue('Retry this organization');
  await expect(page.getByRole('alert')).toContainText('could not persist organization settings');
  await expect(page.getByRole('button', { name: /Save Changes/ })).toBeEnabled();
});

test('browser history cannot leave Settings while a profile save is pending', async ({ page }) => {
  let savedProfile: Profile | null = null;
  const writes: string[] = [];
  let markStarted: () => void = () => {};
  let releaseSave: () => void = () => {};
  const started = new Promise<void>((resolve) => { markStarted = resolve; });
  const saveReleased = new Promise<void>((resolve) => { releaseSave = resolve; });
  await stubAdminSession(page);
  await page.route('**/api/v1/system/organization', async (route) => {
    if (route.request().method() === 'GET') {
      await route.fulfill({ json: { settings: savedProfile, can_edit: true, products: [product] } });
      return;
    }
    writes.push(route.request().method());
    markStarted();
    await saveReleased;
    savedProfile = { revision: 1, name: 'History save', slug: 'history-save', timezone: 'UTC',
      default_product_id: product.id, updated_at: '2026-12-03T00:00:00Z' };
    await route.fulfill({ json: savedProfile });
  });
  await page.goto(`http://127.0.0.1:${dashboardPort}/?mode=mock#settings`);
  const modeSwitch = page.getByRole('radiogroup', { name: 'Data mode' }).first();
  await modeSwitch.getByText('Live', { exact: true }).click();
  expect(writes).toEqual([]);
  const name = page.getByRole('textbox', { name: 'Organization Name' });
  await name.fill('History save');
  await page.getByRole('textbox', { name: 'Organization Slug' }).fill('history-save');
  await page.getByRole('textbox', { name: 'Timezone' }).fill('UTC');
  await page.getByRole('combobox', { name: 'Default Product' }).click();
  await page.getByRole('option', { name: 'Core Product' }).click();
  await page.getByRole('button', { name: /Save Changes/ }).click();
  await started;
  await expect(page.getByRole('status')).toContainText('Saving organization profile');

  const backDialog = page.waitForEvent('dialog').then(async (dialog) => {
    const type = dialog.type();
    await dialog.dismiss();
    return type;
  });
  await page.goBack();
  expect(await backDialog).toBe('alert');
  await expect(page).toHaveURL(/mode=live.*#settings$/);
  await expect(name).toHaveValue('History save');

  const savedResponse = page.waitForResponse((response) => response.request().method() === 'PUT' &&
    response.url().endsWith('/api/v1/system/organization'));
  releaseSave();
  await savedResponse;
  expect(writes).toEqual(['PUT']);
  expect(savedProfile).toMatchObject({ revision: 1, name: 'History save', slug: 'history-save' });
  await page.goBack();
  await expect(page).toHaveURL(/mode=mock.*#settings$/);
  await expect(page.getByRole('heading', { name: 'Organization profile' })).toBeVisible();
});

test('Back, Forward and direct hash navigation guard drafts and restore canceled URLs', async ({ page }) => {
  await stubOrganization(page);
  await page.goto(`http://127.0.0.1:${dashboardPort}/?mode=mock#settings`);
  const modeSwitch = page.getByRole('radiogroup', { name: 'Data mode' }).first();
  await modeSwitch.getByText('Live', { exact: true }).click();
  await expect(page).toHaveURL(/mode=live/);
  const name = page.getByRole('textbox', { name: 'Organization Name' });
  await name.fill('History draft');

  const backDialog = page.waitForEvent('dialog').then(async (dialog) => {
    const type = dialog.type();
    await dialog.dismiss();
    return type;
  });
  await page.goBack();
  expect(await backDialog).toBe('confirm');
  await expect(page).toHaveURL(/mode=live.*#settings$/);
  await expect(name).toHaveValue('History draft');
  page.once('dialog', (dialog) => dialog.accept());
  await modeSwitch.getByText('Mock', { exact: true }).click();
  await expect(page).toHaveURL(/mode=mock.*#settings$/);
  await page.goBack();
  await expect(page).toHaveURL(/mode=live.*#settings$/);
  await expect(name).toHaveValue('');
  await name.fill('Forward draft');
  const forwardDialog = page.waitForEvent('dialog').then(async (dialog) => {
    const type = dialog.type();
    await dialog.dismiss();
    return type;
  });
  await page.goForward();
  expect(await forwardDialog).toBe('confirm');
  await expect(page).toHaveURL(/mode=live.*#settings$/);
  await expect(name).toHaveValue('Forward draft');

});

test('direct hash navigation guard restores the accepted URL and keeps the draft', async ({ page }) => {
  await stubOrganization(page);
  await page.goto(`http://127.0.0.1:${dashboardPort}/?mode=live#settings`);
  const name = page.getByRole('textbox', { name: 'Organization Name' });
  await name.fill('Direct hash draft');
  const directDialog = page.waitForEvent('dialog').then(async (dialog) => {
    const type = dialog.type();
    await dialog.dismiss();
    return type;
  });
  await page.evaluate(() => { window.location.hash = '#overview'; });
  expect(await directDialog).toBe('confirm');
  await expect(page).toHaveURL(/mode=live.*#settings$/);
  await expect(name).toHaveValue('Direct hash draft');

  await page.evaluate(() => { window.location.hash = '#integrations'; });
  await expect(page).toHaveURL(/#integrations$/);
  const secondDialog = page.waitForEvent('dialog').then(async (dialog) => {
    await dialog.dismiss();
  });
  await page.evaluate(() => { window.location.hash = '#overview'; });
  await secondDialog;
  await expect(page).toHaveURL(/#integrations$/);
  await page.getByRole('navigation', { name: 'Settings and integrations' }).getByRole('link', { name: 'Settings' }).click();
  await expect(name).toHaveValue('Direct hash draft');
});
