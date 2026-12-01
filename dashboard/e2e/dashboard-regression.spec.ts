import { expect, test } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;
test.use({ baseURL: `http://127.0.0.1:${dashboardPort}` });

const pages = [
  ['Overview', 'overview'], ['Objectives', 'objectives'], ['Workflows', 'workflows'], ['Agents', 'agents'],
  ['Projects', 'projects'], ['Product Workspace', 'workspace'], ['Reviews', 'reviews'],
  ['Integrations', 'integrations'], ['Reports', 'reports'], ['Settings', 'settings'],
] as const;

test('every dashboard route renders in Mock and Live with the matching navigation state', async ({ page }) => {
  await page.route('**/api/v1/**', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: '[]' }));
  await page.route('**/api/v1/system/update', (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: JSON.stringify({ running_revision: 'test', state: 'idle' }),
  }));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: JSON.stringify({ authenticated: true, local: true, login: 'E2E' }),
  }));
  await page.route('**/healthz', (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: JSON.stringify({ status: 'ok' }),
  }));

  for (const mode of ['mock', 'live'] as const) {
    for (const [label, route] of pages) {
      await page.goto(`/?mode=${mode}#${route}`);
      await expect(page.getByRole('radio', { name: mode === 'mock' ? 'Mock' : 'Live' })).toBeChecked();
      const activeLink = page.locator('.nav-link.active');
      if (route === 'projects') await expect(activeLink).toHaveCount(0);
      else await expect(activeLink).toHaveText(label);
      await expect(page.locator('.main-content h1, .main-content h2').first(), `${mode} ${route} heading`).toBeVisible();
      await expect(page.locator('.page-error-region')).toHaveCount(0);
    }
  }
});

test('sidebar navigation keeps the selected route and mode', async ({ page }) => {
  await page.route('**/api/v1/**', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: '[]' }));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: JSON.stringify({ authenticated: true, local: true, login: 'E2E' }),
  }));
  await page.route('**/healthz', (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: JSON.stringify({ status: 'ok' }),
  }));

  for (const mode of ['mock', 'live'] as const) {
    await page.goto(`/?mode=${mode}#overview`);
    for (const [label, route] of pages.filter(([_, route]) => route !== 'projects')) {
      await page.getByRole('link', { name: label, exact: true }).click();
      await expect(page).toHaveURL(new RegExp(`\\?mode=${mode}#${route}$`));
      await expect(page.getByRole('radio', { name: mode === 'mock' ? 'Mock' : 'Live' })).toBeChecked();
      await expect(page.locator('.nav-link.active')).toHaveText(label);
      await expect(page.locator('.main-content h1, .main-content h2').first()).toBeVisible();
    }
    await page.goBack();
    await expect(page).toHaveURL(new RegExp(`\\?mode=${mode}#reports$`));
    await expect(page.locator('.nav-link.active')).toHaveText('Reports');
    await page.goForward();
    await expect(page).toHaveURL(new RegExp(`\\?mode=${mode}#settings$`));
    await expect(page.locator('.nav-link.active')).toHaveText('Settings');
  }
});

test('switching Settings modes keeps the route and never carries mock secrets into Live', async ({ page }) => {
  const writes: string[] = [];
  page.on('request', (request) => {
    if (request.method() !== 'GET') writes.push(`${request.method()} ${request.url()}`);
  });
  await page.goto('/?mode=mock#settings');
  await expect(page.getByText('OPENAI_API_KEY', { exact: true })).toBeVisible();
  const modeSwitch = page.getByRole('radiogroup', { name: 'Data mode' });
  await modeSwitch.getByText('Live', { exact: true }).click();
  await expect(page).toHaveURL(/\?mode=live#settings$/);
  await expect(page.getByText('OPENAI_API_KEY', { exact: true })).toHaveCount(0);
  await expect(page.getByRole('textbox', { name: 'Organization Name' })).toHaveValue('Unavailable');
  await modeSwitch.getByText('Mock', { exact: true }).click();
  await expect(page).toHaveURL(/\?mode=mock#settings$/);
  await expect(page.getByText('OPENAI_API_KEY', { exact: true })).toBeVisible();
  expect(writes, 'the Mock/Live switch does not mutate dashboard data').toEqual([]);
});
