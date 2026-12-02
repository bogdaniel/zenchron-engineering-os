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
