import { expect, test } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & { process?: { env?: Record<string, string | undefined> } })
  .process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;
// A local address, so the page opens in Mock; the port follows the suite so this never tests another checkout's server.
test.use({ baseURL: `http://127.0.0.1:${dashboardPort}` });

test('Agents phone preview matches the compact mobile reference and keeps profile management reachable', async ({ page }) => {
  const protectedReads: string[] = [];
  for (const endpoint of ['agents', 'agent-runs']) await page.route(`**/api/v1/${endpoint}`, (route) => {
    protectedReads.push(endpoint);
    return route.fulfill({ status: 401, body: 'authentication required' });
  });
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({ status: 401, body: 'authentication required' }));
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto('/#agents');

  await expect(page.locator('.agents-mobile-preview')).toBeVisible();
  await expect(page.locator('.notification-button')).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
  await expect(page.locator('.greeting')).toBeHidden();
  await expect(page.getByRole('heading', { name: 'Agents & Reviews' })).toBeVisible();
  await expect(page.locator('.agents-mobile-preview-label')).toHaveText('ILLUSTRATIVE DATA');
  await expect(page.locator('.agents-mobile-metrics')).toContainText('18');
  await expect(page.locator('.agents-mobile-metrics')).toContainText('42');
  await expect(page.locator('.agents-mobile-metrics')).toContainText('99.4%');
  await expect(page.locator('.agents-mobile-run')).toHaveCount(3);
  await expect(page.getByRole('heading', { name: 'Pull Request Reviews' })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Evidence Health' })).toBeVisible();
  const quickActionsClearNavigation = await page.evaluate(() =>
    document.querySelector('.agents-mobile-quick-actions')!.getBoundingClientRect().bottom
      <= document.querySelector('.sidebar nav')!.getBoundingClientRect().top,
  );
  expect(quickActionsClearNavigation).toBe(true);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
  expect(protectedReads).toEqual([]);

  await page.getByRole('button', { name: /All Runs/ }).click();
  await expect(page.locator('.agent-row')).toHaveCount(6);
  await expect(page.getByRole('tab', { name: 'Run History' })).toHaveAttribute('aria-selected', 'true');
  await page.getByRole('button', { name: '← Agents & Reviews' }).click();
  await expect(page.locator('.agents-mobile-preview')).toBeVisible();
  await page.getByRole('button', { name: /Manage profiles/ }).click();
  await expect(page.locator('.agents-preview-main')).toBeVisible();
  await page.getByRole('button', { name: '← Agents & Reviews' }).click();
  await expect(page.locator('.agents-mobile-preview')).toBeVisible();
});

test('Agents phone dashboard tabs and quick actions respond locally', async ({ page }) => {
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({ status: 401, body: 'authentication required' }));
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto('/#agents');

  await page.getByRole('tab', { name: 'Reviews' }).click();
  await expect(page.getByRole('heading', { name: 'Pull Request Reviews' })).toBeVisible();
  await page.getByRole('tab', { name: 'Evidence' }).click();
  await expect(page.getByRole('heading', { name: 'Evidence Health' })).toBeVisible();
  await page.getByRole('tab', { name: 'Agents' }).click();
  // In Mock, Run Agent records a labelled simulated run and opens the profile's run history; nothing is queued.
  await page.getByRole('button', { name: /Run Agent/ }).click();
  await expect(page.getByRole('dialog', { name: 'Queue agent run' })).toHaveCount(0);
  await expect(page.getByRole('tab', { name: 'Run History' })).toHaveAttribute('aria-selected', 'true');
  await expect(page.locator('.agents-runs-list')).toContainText('SIMULATED · local preview run');
  await page.getByRole('button', { name: '← Agents & Reviews' }).click();
  await page.getByRole('button', { name: /New Review/ }).click();
  await expect(page).toHaveURL(/#reviews$/);
  await expect(page.getByRole('heading', { name: 'Reviews' })).toBeVisible();
});

test('Agents mobile section tabs support keyboard navigation in Mock and Live', async ({ page }) => {
  let mode: 'mock' | 'live' = 'mock';
  const protectedRequests: Record<'mock' | 'live', Array<{ method: string; path: string }>> = { mock: [], live: [] };
  await page.route('**/api/v1/**', (route) => {
    const path = new URL(route.request().url()).pathname;
    if (path !== '/api/v1/auth/session') protectedRequests[mode].push({ method: route.request().method(), path });
    return route.fulfill({ status: 200, contentType: 'application/json', body: '[]' });
  });
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({
    status: 200, contentType: 'application/json',
    body: JSON.stringify({ authenticated: true, local: true, login: 'E2E' }),
  }));
  await page.setViewportSize({ width: 390, height: 844 });

  for (const currentMode of ['mock', 'live'] as const) {
    mode = currentMode;
    await page.goto(`/?mode=${mode}#agents`);
    const tabs = page.getByRole('tablist', { name: 'Agents dashboard sections' });
    const agents = tabs.getByRole('tab', { name: 'Agents', exact: true });
    const reviews = tabs.getByRole('tab', { name: 'Reviews', exact: true });
    const evidence = tabs.getByRole('tab', { name: 'Evidence', exact: true });
    await expect(agents).toHaveAttribute('tabindex', '0');
    await expect(reviews).toHaveAttribute('tabindex', '-1');
    await agents.focus();
    await page.keyboard.press('ArrowRight');
    await expect(reviews).toBeFocused();
    await expect(reviews).toHaveAttribute('aria-selected', 'true');
    await page.keyboard.press('End');
    await expect(evidence).toBeFocused();
    await page.keyboard.press('ArrowRight');
    await expect(agents).toBeFocused();
    await page.keyboard.press('ArrowLeft');
    await expect(evidence).toBeFocused();
    await page.keyboard.press('Home');
    await expect(agents).toBeFocused();
  }

  expect(protectedRequests.mock).toEqual([]);
  expect(protectedRequests.live.some(({ path }) => path === '/api/v1/agents')).toBe(true);
  const allowedLiveRequests = new Set([
    '/api/v1/agents', '/api/v1/system/update', '/api/v1/personas', '/api/v1/agent-runs', '/api/v1/workers',
    '/api/v1/projects', '/api/v1/objectives',
  ]);
  expect(protectedRequests.live.filter(({ method, path }) => method !== 'GET' || !allowedLiveRequests.has(path))).toEqual([]);
});

test('Live Agents phone summary opens profile, history, review, and run controls safely', async ({ page }) => {
  const writes: string[] = [];
  await page.route('**/api/v1/**', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: '[]' }));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({
    status: 200, contentType: 'application/json',
    body: JSON.stringify({ authenticated: true, local: true, login: 'E2E' }),
  }));
  await page.route('**/api/v1/agents', (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: JSON.stringify([{
      id: '01'.repeat(16), name: 'Mobile profile', description: '', provider: 'custom', model: 'default',
      status: 'active', system_prompt: 'System prompt.', goal_prompt: 'Goal prompt.', tools: [], version: 1,
      updated_at: new Date().toISOString(),
    }]),
  }));
  page.on('request', (request) => { if (request.method() !== 'GET') writes.push(request.method()); });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto('/?mode=live#agents');

  const summary = page.locator('.agents-mobile-preview');
  await expect(summary).toBeVisible();
  await page.getByRole('tab', { name: 'Evidence' }).click();
  await expect(page.getByRole('heading', { name: 'Evidence Health' })).toBeVisible();
  await expect(summary).toContainText('Evidence health is not reported by the control plane.');
  await page.getByRole('tab', { name: 'Reviews' }).click();
  await expect(page.getByRole('heading', { name: 'Pull Request Reviews' })).toBeVisible();
  await page.getByRole('tab', { name: 'Agents' }).click();
  await page.getByRole('button', { name: /New Review/ }).click();
  await expect(page).toHaveURL(/\?mode=live#reviews$/);
  await expect(page.getByRole('heading', { name: 'Reviews' })).toBeVisible();

  await page.goto('/?mode=live#agents');
  await page.getByRole('button', { name: /Manage profiles/ }).click();
  await expect(page.locator('.agents-preview-main')).toBeVisible();
  await page.getByRole('button', { name: '← Agents & Reviews' }).click();
  await expect(summary).toBeVisible();
  await page.getByRole('button', { name: /All Runs/ }).click();
  await expect(page.getByRole('tab', { name: 'Run History' })).toHaveAttribute('aria-selected', 'true');
  await page.getByRole('button', { name: '← Agents & Reviews' }).click();
  await page.getByRole('button', { name: /Run Agent/ }).click();
  await expect(page.getByRole('dialog', { name: 'Queue agent run' })).toBeVisible();
  await expect(page).toHaveURL(/\?mode=live#agents$/);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
  expect(writes).toEqual([]);
});
