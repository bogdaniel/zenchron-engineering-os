import { expect, test } from '@playwright/test';

test('non-local hosts ignore the Mock query parameter', async ({ page }) => {
  const writes: string[] = [];
  page.on('request', (request) => {
    if (request.method() !== 'GET') writes.push(`${request.method()} ${request.url()}`);
  });
  await page.route('**/api/v1/**', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: '[]' }));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({
    status: 200, contentType: 'application/json',
    body: JSON.stringify({ authenticated: true, local: false, login: 'remote-user' }),
  }));
  await page.route('**/api/v1/system/update', (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: JSON.stringify({ running_revision: 'test', state: 'idle' }),
  }));
  await page.route('**/healthz', (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: JSON.stringify({ status: 'ok' }),
  }));

  await page.goto('/?mode=mock#settings');

  await expect(page.getByRole('heading', { name: 'Good morning, remote-user' })).toBeVisible();
  await expect(page.getByRole('radiogroup', { name: 'Data mode' })).toHaveCount(0);
  await expect(page.getByRole('textbox', { name: 'Organization Name' })).toHaveValue('Unavailable');
  await expect(page.getByText('OPENAI_API_KEY', { exact: true })).toHaveCount(0);
  expect(writes, 'remote-host route rendering never mutates dashboard data').toEqual([]);
});

test('local Mock mode requests no Live endpoints beyond session verification', async ({ page }) => {
  const liveReads: string[] = [];
  await page.clock.install({ time: new Date('2026-01-15T12:00:00Z') });
  page.on('request', (request) => {
    const url = new URL(request.url());
    if (url.pathname === '/healthz' || url.pathname.startsWith('/api/v1/') && url.pathname !== '/api/v1/auth/session') {
      liveReads.push(url.pathname);
    }
  });
  await page.route('**/api/v1/**', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: '[]' }));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({
    status: 200, contentType: 'application/json',
    body: JSON.stringify({ authenticated: true, local: true, login: 'local-user' }),
  }));
  await page.route('**/healthz', (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: JSON.stringify({ status: 'ok' }),
  }));

  const localURL = new URL(test.info().project.use.baseURL as string);
  localURL.hostname = '127.0.0.1';
  localURL.searchParams.set('mode', 'mock');
  localURL.hash = '#settings';
  await page.goto(localURL.toString());

  await expect(page.getByRole('heading', { name: 'Good morning, Alex' })).toBeVisible();
  expect(liveReads, 'Mock mode does not read control-plane or worker endpoints').toEqual([]);
  const modeSwitch = page.getByRole('radiogroup', { name: 'Data mode' });
  await modeSwitch.getByText('Live').click();
  await expect(page).toHaveURL(/\?mode=live#settings$/);
  await expect.poll(() => liveReads.filter((path) => path === '/healthz').length).toBe(1);
  await modeSwitch.getByText('Mock').click();
  await expect(page).toHaveURL(/\?mode=mock#settings$/);
  await page.clock.fastForward(5_000);
  expect(liveReads.filter((path) => path === '/healthz')).toHaveLength(1);
});

test('every Mock dashboard route stays isolated from Live endpoints', async ({ page }) => {
  const liveReads: string[] = [];
  page.on('request', (request) => {
    const path = new URL(request.url()).pathname;
    if (path === '/healthz' || path.startsWith('/api/v1/') && path !== '/api/v1/auth/session') {
      liveReads.push(`${request.method()} ${path}`);
    }
  });
  await page.route('**/api/v1/**', (route) => route.fulfill({ status: 500, contentType: 'application/json',
    body: '{"error":"Mock mode must not request Live data"}' }));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({ status: 200, contentType: 'application/json',
    body: JSON.stringify({ authenticated: true, local: true, login: 'local-user' }) }));
  await page.route('**/healthz', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: '{"status":"ok"}' }));

  const localURL = new URL(test.info().project.use.baseURL as string);
  localURL.hostname = '127.0.0.1';
  localURL.searchParams.set('mode', 'mock');
  for (const route of ['overview', 'objectives', 'workflows', 'agents', 'projects', 'workspace', 'reviews',
    'integrations', 'reports', 'settings']) {
    localURL.hash = `#${route}`;
    await page.goto(localURL.toString());
    await expect(page.locator('.main-content h1, .main-content h2').first(), `${route} Mock route`).toBeVisible();
  }
  expect(liveReads, 'Mock routes must not fetch cached or current Live data').toEqual([]);
});
