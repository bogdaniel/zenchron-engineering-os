import { expect, test } from '@playwright/test';

test('Mock Workflow Builder tablists support keyboard navigation', async ({ page }) => {
  const requests: string[] = [];
  page.on('request', (request) => {
    if (request.url().includes('/api/v1/')) requests.push(request.url());
  });
  await page.route('**/api/v1/**', (route) => route.fulfill({ status: 401, body: 'authentication required' }));
  const url = new URL('/?mode=mock#workflows', test.info().project.use.baseURL ?? 'http://127.0.0.1:4173');
  url.hostname = '127.0.0.1';
  await page.goto(url.toString());

  const previewTabs = page.getByRole('tablist', { name: 'Run preview views' });
  const preview = (name: string) => previewTabs.getByRole('tab', { name, exact: true });
  await expect(previewTabs.getByRole('tab')).toHaveCount(4);
  await expect(previewTabs.locator('[tabindex="0"]')).toHaveCount(1);
  await expect(previewTabs.locator('[tabindex="-1"]')).toHaveCount(3);
  await expect(preview('Execution Graph')).toHaveAttribute('tabindex', '0');
  await preview('Execution Graph').focus();
  await page.keyboard.press('ArrowRight');
  await expect(preview('Logs')).toBeFocused();
  await expect(preview('Logs')).toHaveAttribute('aria-selected', 'true');
  await expect(previewTabs.locator('[tabindex="0"]')).toHaveCount(1);
  await page.keyboard.press('End');
  await expect(preview('Artifacts')).toBeFocused();
  await page.keyboard.press('ArrowLeft');
  await expect(preview('Outputs')).toBeFocused();
  await page.keyboard.press('Home');
  await expect(preview('Execution Graph')).toBeFocused();

  await page.locator('.workflow-canvas .workflow-node.agent-router').click();
  const settingsTabs = page.getByRole('tablist', { name: 'Component settings' });
  const settings = (name: string) => settingsTabs.getByRole('tab', { name, exact: true });
  await expect(settings('Properties')).toHaveAttribute('tabindex', '0');
  await expect(settingsTabs.locator('[tabindex="0"]')).toHaveCount(1);
  await expect(settingsTabs.locator('[tabindex="-1"]')).toHaveCount(3);
  await settings('Properties').focus();
  await page.keyboard.press('ArrowRight');
  await expect(settings('Prompt')).toBeFocused();
  await expect(settings('Prompt')).toHaveAttribute('aria-selected', 'true');
  await expect(settingsTabs.locator('[tabindex="0"]')).toHaveCount(1);
  await page.keyboard.press('End');
  await expect(settings('Advanced')).toBeFocused();
  await page.keyboard.press('ArrowLeft');
  await expect(settings('Variables')).toBeFocused();
  await page.keyboard.press('Home');
  await expect(settings('Properties')).toBeFocused();

  await page.getByRole('navigation', { name: 'Workflow sections' }).getByRole('button', { name: 'Runs' }).click();
  const detailTabs = page.getByRole('tablist', { name: 'Run detail views' });
  const detail = (name: string) => detailTabs.getByRole('tab', { name, exact: true });
  await expect(detail('STEPS')).toHaveAttribute('tabindex', '0');
  await expect(detailTabs.locator('[tabindex="0"]')).toHaveCount(1);
  await expect(detailTabs.locator('[tabindex="-1"]')).toHaveCount(3);
  await detail('STEPS').focus();
  await page.keyboard.press('ArrowRight');
  await expect(detail('LOGS')).toBeFocused();
  await expect(detail('LOGS')).toHaveAttribute('aria-selected', 'true');
  await expect(detailTabs.locator('[tabindex="0"]')).toHaveCount(1);
  await page.keyboard.press('End');
  await expect(detail('EVENTS')).toBeFocused();
  await page.keyboard.press('ArrowLeft');
  await expect(detail('ARTIFACTS')).toBeFocused();
  await page.keyboard.press('Home');
  await expect(detail('STEPS')).toBeFocused();
  expect(requests.map((request) => new URL(request).pathname)).toEqual(['/api/v1/auth/session']);
});
