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

const capability = (key: string, label: string, permission: string, required: string, granted?: string) => ({
  key, label, permission, required, granted, state: granted ? 'verified' : 'unavailable',
  detail: granted ? `Granted: ${permission} ${granted}.` : `The GitHub App has no access to ${permission}.`,
});
const longRepositories = Array.from({ length: 40 }, (_, index) =>
  `github.com/acme/a-very-long-repository-name-that-must-wrap-on-a-phone-${index}`);

// Each control-plane identity is its own section: engineering available, review not configured, integration missing a
// permission and unable to reach a registered project.
test('GitHub capabilities show each identity with its actor, permissions, reach and fix', async ({ page }) => {
  await page.route('**/api/v1/system/github-capabilities', (route) => route.fulfill({ json: {
    auth_method: 'github_app', checked_at: '2026-12-15T10:00:00Z',
    capabilities: [capability('publication', 'Repository publication and merge', 'contents', 'write', 'write')],
    identities: [
      { role: 'engineering', state: 'available', auth_method: 'github_app', actor_login: 'zenchron-engineering[bot]',
        installation_id: '9101', repository_selection: 'selected', settings_url: 'https://github.com/settings/installations/9101',
        repositories: ['github.com/acme/api', 'github.com/acme/web', ...longRepositories], repositories_complete: true,
        unreachable_projects: [], failures: [],
        capabilities: [capability('publication', 'Repository publication and merge', 'contents', 'write', 'write')],
        configure_command: 'zenchron-engineering auth github-app configure --role engineering --app-id ID --installation-id ID --private-key FILE' },
      { role: 'review', state: 'unconfigured', auth_method: 'missing', repositories: [], repositories_complete: false,
        unreachable_projects: [], failures: [],
        // As the control plane reports an unconfigured role: fail-closed state with the missing-credential reason.
        capabilities: [{ ...capability('pull_request_reviews', 'Pull request reviews', 'pull_requests', 'write'),
          detail: 'No GitHub credential is configured, so no GitHub permission can be used or checked.' }],
        fix: 'No review GitHub App is configured. Create one with only this role\'s permissions, install it on selected repositories only, and configure it with the command below.',
        configure_command: 'zenchron-engineering auth github-app configure --role review --app-id ID --installation-id ID --private-key FILE' },
      { role: 'integration', state: 'unavailable', auth_method: 'github_app', actor_login: 'zenchron-integration[bot]',
        installation_id: '9103', repository_selection: 'selected', settings_url: 'https://github.com/settings/installations/9103',
        repositories: ['github.com/acme/api'], repositories_complete: true, unreachable_projects: ['github.com/acme/web'], failures: [],
        capabilities: [capability('merge', 'Repository merge', 'contents', 'write'), capability('checks', 'CI verification', 'checks', 'read', 'read')],
        fix: 'Grant Contents: Read and write in the integration App\'s settings, then accept the updated permissions on the installation. Add the unreachable repositories to the integration App installation\'s selected repositories.',
        configure_command: 'zenchron-engineering auth github-app configure --role integration --app-id ID --installation-id ID --private-key FILE' },
    ] } }));
  for (const [width, height] of [[1672, 941], [390, 844]]) {
    await page.setViewportSize({ width, height });
    await page.goto('about:blank');
    await page.goto('/?mode=live#integrations');
    const panel = page.locator('.github-capabilities-panel');
    const engineering = panel.getByRole('region', { name: 'Engineering identity' });
    const review = panel.getByRole('region', { name: 'Review identity' });
    const integration = panel.getByRole('region', { name: 'Integration identity' });
    await expect(engineering).toContainText('zenchron-engineering[bot]');
    await expect(engineering).toContainText('Available');
    await expect(engineering.getByRole('list', { name: 'GitHub capabilities' }).getByRole('listitem')).toHaveCount(1);
    await engineering.getByText('Accessible repositories (42)').click();
    await expect(engineering.getByRole('list', { name: 'Repositories the engineering identity reaches' }).getByRole('listitem'))
      .toHaveCount(42);
    await expect(engineering).not.toContainText('Fix:');

    await expect(review).toContainText('Not configured');
    await expect(review).toContainText('Not confirmed');
    await expect(review).toContainText('No review GitHub App is configured');
    await expect(review.locator('code')).toHaveText(/auth github-app configure --role review /);
    // An unconfigured role is not reported as an App that lacks access.
    const reviewPermissions = review.getByRole('list', { name: 'Review GitHub App permissions' }).getByRole('listitem');
    await expect(reviewPermissions).toHaveText(/Pull request reviews.*not configured/);
    await expect(reviewPermissions).not.toContainText('unavailable');
    await expect(review).not.toContainText('has no access');
    await expect(review).not.toContainText('No GitHub credential is configured');

    await expect(integration).toContainText('Unavailable');
    await expect(integration.getByRole('list', { name: 'Integration GitHub App permissions' })
      .getByRole('listitem').filter({ hasText: 'Repository merge' })).toContainText('unavailable');
    await expect(integration.getByRole('list', { name: 'Registered projects it cannot reach' })).toHaveText('github.com/acme/web');
    await expect(integration).toContainText('Grant Contents: Read and write');
    await expect(integration.locator('code')).toHaveText(/--role integration /);
    await expect(integration.getByRole('link', { name: "Open the installation's GitHub settings" }))
      .toHaveAttribute('href', 'https://github.com/settings/installations/9103');
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await panel.screenshot({ path: `test-results/github-identities-${width}.png` });
  }
});
