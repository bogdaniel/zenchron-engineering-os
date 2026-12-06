import { expect, test } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;
test.use({ baseURL: `http://127.0.0.1:${dashboardPort}`, locale: 'en-US', timezoneId: 'UTC' });

const productID = 'c'.repeat(32);
const now = '2026-01-15T12:00:00Z';

// #594: Live empty and error states of the Objective v2 screens, from deterministic fixtures.
for (const viewport of [{ width: 1672, height: 941 }, { width: 390, height: 844 }]) {
  test(`Live objective tree empty state at ${viewport.width}`, async ({ page }) => {
    await page.clock.install({ time: new Date(now) });
    await page.route('**/api/v1/**', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: '[]' }));
    await page.route('**/api/v1/auth/session', (route) => route.fulfill({ status: 200, contentType: 'application/json',
      body: JSON.stringify({ authenticated: true, local: true, login: 'E2E' }) }));
    await page.setViewportSize(viewport);
    await page.goto('/?mode=live#objectives');
    await page.getByRole('group', { name: 'Objective views' }).getByRole('button', { name: 'Tree' }).click();
    const empty = page.getByText('No objectives match these filters.');
    await expect(empty).toBeVisible();
    await empty.scrollIntoViewIfNeeded();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await expect(page).toHaveScreenshot(`objective-tree-live-empty-${viewport.width}.png`, { animations: 'disabled' });
  });

  test(`Live stories load failure at ${viewport.width}`, async ({ page }) => {
    await page.clock.install({ time: new Date(now) });
    await page.route('**/api/v1/**', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: '[]' }));
    await page.route('**/api/v1/auth/session', (route) => route.fulfill({ status: 200, contentType: 'application/json',
      body: JSON.stringify({ authenticated: true, local: true, login: 'E2E' }) }));
    await page.route('**/api/v1/products', (route) => route.fulfill({ status: 200, contentType: 'application/json',
      body: JSON.stringify([{ id: productID, name: 'Shop', description: '', repository_ids: [], created_at: now, updated_at: now }]) }));
    await page.route(`**/api/v1/products/${productID}/stories`, (route) => route.fulfill({ status: 500, body: 'unavailable' }));
    await page.setViewportSize(viewport);
    await page.goto(`/?mode=live&product=${productID}#workspace`);
    await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Stories' }).click();
    const alert = page.getByRole('alert').filter({ hasText: 'Could not load stories.' });
    await expect(alert).toBeVisible();
    await expect(alert.getByRole('button', { name: 'Retry' })).toBeVisible();
    await alert.scrollIntoViewIfNeeded();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await expect(page).toHaveScreenshot(`stories-live-error-${viewport.width}.png`, { animations: 'disabled' });
  });

  test(`Live stories loading state at ${viewport.width}`, async ({ page }) => {
    await page.clock.install({ time: new Date(now) });
    await page.route('**/api/v1/**', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: '[]' }));
    await page.route('**/api/v1/auth/session', (route) => route.fulfill({ status: 200, contentType: 'application/json',
      body: JSON.stringify({ authenticated: true, local: true, login: 'E2E' }) }));
    await page.route('**/api/v1/products', (route) => route.fulfill({ status: 200, contentType: 'application/json',
      body: JSON.stringify([{ id: productID, name: 'Shop', description: '', repository_ids: [], created_at: now, updated_at: now }]) }));
    // The stories request is never answered, so the loading state stays on screen.
    await page.route(`**/api/v1/products/${productID}/stories`, () => undefined);
    await page.setViewportSize(viewport);
    await page.goto(`/?mode=live&product=${productID}#workspace`);
    await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Stories' }).click();
    const loading = page.getByText(/Loading stories/);
    await expect(loading).toBeVisible();
    await loading.scrollIntoViewIfNeeded();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await expect(page).toHaveScreenshot(`stories-live-loading-${viewport.width}.png`, { animations: 'disabled' });
  });

  test(`Live objective tree loading state at ${viewport.width}`, async ({ page }) => {
    await page.clock.install({ time: new Date(now) });
    await page.route('**/api/v1/**', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: '[]' }));
    await page.route('**/api/v1/auth/session', (route) => route.fulfill({ status: 200, contentType: 'application/json',
      body: JSON.stringify({ authenticated: true, local: true, login: 'E2E' }) }));
    // The objectives request is never answered, so the loading state stays on screen.
    await page.route('**/api/v1/objectives', () => undefined);
    await page.setViewportSize(viewport);
    await page.goto('/?mode=live#objectives');
    await page.getByRole('group', { name: 'Objective views' }).getByRole('button', { name: 'Tree' }).click();
    const loading = page.getByText(/Loading objectives/).first();
    await expect(loading).toBeVisible();
    // Loading is not a failure: it must not use the error colour (screenshot tolerance does not catch a recolour).
    await expect(page.locator('.objective-grid-wrap [role="status"]')).not.toHaveCSS('color', 'rgb(237, 128, 150)');
    await loading.scrollIntoViewIfNeeded();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await expect(page).toHaveScreenshot(`objective-tree-live-loading-${viewport.width}.png`, { animations: 'disabled' });
  });

}


// The phone Agents page is a separate run and review dashboard without the profile list, so this state is desktop-only.
test('Live agents loading state at 1672', async ({ page }) => {
  await page.clock.install({ time: new Date(now) });
  await page.route('**/api/v1/**', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: '[]' }));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({ status: 200, contentType: 'application/json',
    body: JSON.stringify({ authenticated: true, local: true, login: 'E2E' }) }));
  // The profiles request is never answered, so the loading state stays on screen.
  await page.route('**/api/v1/agents', () => undefined);
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#agents');
  const loading = page.getByRole('status').filter({ hasText: 'Loading agent profiles' });
  await expect(loading).toBeVisible();
  await loading.scrollIntoViewIfNeeded();
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  await expect(page).toHaveScreenshot('agents-live-loading-1672.png', { animations: 'disabled' });
});
