import { expect, test } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;
test.use({ baseURL: `http://127.0.0.1:${dashboardPort}`, locale: 'en-US', timezoneId: 'UTC' });

const pages = [
  ['Overview', 'overview'], ['Objectives', 'objectives'], ['Workflows', 'workflows'], ['Agents', 'agents'],
  ['Projects', 'projects'], ['Product Workspace', 'workspace'], ['Reviews', 'reviews'],
  ['Integrations', 'integrations'], ['Reports', 'reports'], ['Settings', 'settings'],
] as const;

test('every dashboard route renders without horizontal overflow in Mock and Live', async ({ page }) => {
  await page.clock.install({ time: new Date('2026-01-15T12:00:00Z') });
  const browserErrors: string[] = [];
  page.on('console', (message) => { if (message.type() === 'error') browserErrors.push(message.text()); });
  page.on('pageerror', (error) => browserErrors.push(error.message));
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

  for (const viewport of [{ width: 1672, height: 941 }, { width: 390, height: 844 }]) {
    await page.setViewportSize(viewport);
    for (const mode of ['mock', 'live'] as const) {
      for (const [label, route] of pages) {
        await page.goto(`/?mode=${mode}#${route}`);
        expect(new URL(page.url()).searchParams.get('mode')).toBe(mode);
        const modeRadio = page.getByRole('radio', { name: mode === 'mock' ? 'Mock' : 'Live' });
        if (await modeRadio.count()) await expect(modeRadio).toBeChecked();
        if (route === 'reviews') {
          const reviewPage = page.locator('.reviews-page');
          if (mode === 'mock') {
            await expect(reviewPage).toHaveAttribute('data-preview', 'mock');
            await expect(reviewPage).toContainText('Add AI feedback signals and evidence capture');
          } else {
            await expect(reviewPage).not.toHaveAttribute('data-preview', 'mock');
            await expect(reviewPage).toContainText('No open pull requests');
          }
        }
        if (route === 'workflows') {
          const workflowPage = page.locator('.workflow-page');
          if (mode === 'mock') {
            await expect(workflowPage).toContainText('PR Review & Release Orchestration');
          } else {
            await expect(workflowPage).toContainText('No workflows available');
            await expect(workflowPage).not.toContainText('PR Review & Release Orchestration');
          }
        }
        const activeLink = page.locator('.nav-link.active');
        if (route === 'projects') await expect(activeLink).toHaveCount(0);
        else await expect(activeLink).toHaveText(label);
        await expect(page.locator('h1:visible, h2:visible').first(), `${mode} ${route} heading`).toBeVisible();
        if (route === 'agents') {
          await expect(page.getByRole('heading', { name: 'Agents', level: 1 })).toBeVisible();
        }
        await expect(page.locator('.page-error-region')).toHaveCount(0);
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth),
          `${mode} ${route} at ${viewport.width}px has no horizontal page overflow`).toBe(true);
        // The Live verification policy's revision changes as other specs save it (#873); its own spec asserts it.
        await expect(page).toHaveScreenshot(`dashboard-${route}-${mode}-${viewport.width}.png`, { animations: 'disabled',
          mask: [page.locator('#system-verification .verification-settings')] });
      }
    }
  }
  expect(browserErrors, 'all route renders are free from console and uncaught page errors').toEqual([]);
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

test('switching modes preserves every route and does not write or leak Mock secrets', async ({ page }) => {
  const writes: string[] = [];
  page.on('request', (request) => {
    if (request.method() !== 'GET') writes.push(`${request.method()} ${request.url()}`);
  });
  await page.route('**/api/v1/**', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: '[]' }));
  await page.route('**/api/v1/system/update', (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: JSON.stringify({
      running_revision: 'test', state: 'idle', worker_compatible: true, active_runs: 0,
    }),
  }));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: JSON.stringify({ authenticated: true, local: true, login: 'E2E' }),
  }));
  await page.route('**/healthz', (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: JSON.stringify({ status: 'ok' }),
  }));

  for (const [label, route] of pages) {
    await page.goto(`/?mode=mock#${route}`);
    if (route === 'settings') await expect(page.getByText('OPENAI_API_KEY', { exact: true })).toBeVisible();
    const modeSwitch = page.getByRole('radiogroup', { name: 'Data mode' });
    await modeSwitch.getByText('Live', { exact: true }).click();
    await expect(page).toHaveURL(new RegExp(`\\?mode=live#${route}$`));
    await expect(page.getByRole('radio', { name: 'Live' })).toBeChecked();
    if (route === 'settings') {
      await expect(page.getByText('OPENAI_API_KEY', { exact: true })).toHaveCount(0);
      await expect(page.getByRole('textbox', { name: 'Organization Name' })).toHaveValue('Unavailable');
    }
    if (route === 'projects') await expect(page.locator('.nav-link.active')).toHaveCount(0);
    else await expect(page.locator('.nav-link.active')).toHaveText(label);

    await modeSwitch.getByText('Mock', { exact: true }).click();
    await expect(page).toHaveURL(new RegExp(`\\?mode=mock#${route}$`));
    await expect(page.getByRole('radio', { name: 'Mock' })).toBeChecked();
    if (route === 'settings') await expect(page.getByText('OPENAI_API_KEY', { exact: true })).toBeVisible();
    if (route === 'projects') await expect(page.locator('.nav-link.active')).toHaveCount(0);
    else await expect(page.locator('.nav-link.active')).toHaveText(label);
  }
  expect(writes, 'switching data modes never mutates dashboard data').toEqual([]);
});

test('browser history restores mode without leaving Settings', async ({ page }) => {
  const writes: string[] = [];
  page.on('request', (request) => {
    if (request.method() !== 'GET') writes.push(`${request.method()} ${request.url()}`);
  });
  await page.route('**/api/v1/**', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: '[]' }));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: JSON.stringify({ authenticated: true, local: true, login: 'E2E' }),
  }));
  await page.route('**/healthz', (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: JSON.stringify({ status: 'ok' }),
  }));
  await page.goto('/?mode=mock#settings');

  const modeSwitch = page.getByRole('radiogroup', { name: 'Data mode' });
  await expect(page.getByText('OPENAI_API_KEY', { exact: true })).toBeVisible();
  await modeSwitch.getByText('Live', { exact: true }).click();
  await expect(page).toHaveURL(/\?mode=live#settings$/);
  await expect(page.getByText('OPENAI_API_KEY', { exact: true })).toHaveCount(0);
  await page.goBack();
  await expect(page).toHaveURL(/\?mode=mock#settings$/);
  await expect(page.getByRole('radio', { name: 'Mock' })).toBeChecked();
  await expect(page.getByText('OPENAI_API_KEY', { exact: true })).toBeVisible();
  await page.goForward();
  await expect(page).toHaveURL(/\?mode=live#settings$/);
  await expect(page.getByRole('radio', { name: 'Live' })).toBeChecked();
  await expect(page.getByRole('textbox', { name: 'Organization Name' })).toHaveValue('Unavailable');
  expect(writes, 'browser history only changes the selected data source').toEqual([]);
});
