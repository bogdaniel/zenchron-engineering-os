import { expect, test } from '@playwright/test';

// #720: the Integrations page reports GitHub permission readiness per capability.
test('GitHub capabilities show unknown without a credential and explain a missing permission', async ({ page }) => {
  for (const [width, height] of [[1672, 941], [390, 844]]) {
    await page.setViewportSize({ width, height });
    // The isolated E2E control plane has no GitHub credential, so nothing can be verified.
    await page.goto('/?mode=live#integrations');
    const panel = page.locator('.github-capabilities-panel');
    await expect(panel.getByRole('heading', { name: 'GitHub capabilities' })).toBeVisible();
    const capabilities = panel.getByRole('list', { name: 'GitHub capabilities' });
    await expect(capabilities.getByRole('listitem')).toHaveCount(7);
    await expect(capabilities.getByRole('listitem').filter({ hasText: 'CI verification' })).toContainText('unknown');
    await expect(panel).toContainText('No GitHub credential is configured');
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  }

  // A GitHub App whose installation lacks Checks: the capability is unavailable, with how to grant it.
  await page.route('**/api/v1/system/github-capabilities', (route) => route.fulfill({ json: {
    auth_method: 'github_app', repository_selection: 'selected', settings_url: 'https://github.com/settings/installations/456',
    checked_at: '2026-12-06T10:00:00Z', capabilities: [
      { key: 'publication', label: 'Repository publication and merge', permission: 'contents', required: 'write', granted: 'write',
        state: 'verified', detail: 'Granted: Contents write.' },
      { key: 'checks', label: 'CI verification', permission: 'checks', required: 'read', state: 'unavailable',
        detail: 'The GitHub App has no access to Checks. Grant Checks: Read-only in the App\'s settings, then accept the updated permissions on the installation.' },
    ] } }));
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.reload();
  const panel = page.locator('.github-capabilities-panel');
  await expect(panel).toContainText('GitHub App');
  const checks = panel.getByRole('listitem').filter({ hasText: 'CI verification' });
  await expect(checks).toContainText('unavailable');
  await expect(checks).toContainText('Grant Checks: Read-only');
  await expect(panel.getByRole('listitem').filter({ hasText: 'Repository publication' })).toContainText('verified');
  await expect(panel.getByRole('link', { name: "Open the installation's GitHub settings" }))
    .toHaveAttribute('href', 'https://github.com/settings/installations/456');
  await page.screenshot({ path: 'test-results/github-capabilities-1672.png', fullPage: true });
});
