import { expect, test } from '@playwright/test';

const json = (body: unknown) => ({ status: 200, contentType: 'application/json', body: JSON.stringify(body) });

// #256 K6: native harness endpoints a worker's operator declares appear in the existing Integrations surface, with the
// readiness and capability the worker reports. There is no separate native-agent interface.
for (const viewport of [{ name: 'desktop', width: 1672, height: 941 }, { name: 'mobile', width: 390, height: 844 }]) {
  test(`Integrations shows declared local model endpoints with their reported capability (${viewport.name})`,
    async ({ page }) => {
      await page.setViewportSize(viewport);
      await page.route('**/api/v1/auth/session', (route) => route.fulfill(json({ authenticated: true, local: true, login: 'local' })));
      await page.route('**/api/v1/workers', (route) => route.fulfill(json([{
        id: 'w1', name: 'mac', status: 'online', last_seen: new Date().toISOString(), providers: [
          { id: 'codex-cli', version: 'codex-cli 0.173.0', ready: true, sandboxed_commands: true },
          { id: 'local:coder', version: 'openai-chat qwen-coder', ready: true, no_file_edits: true },
          { id: 'local:review', version: 'openai-chat llama3', ready: false,
            reason: 'the endpoint does not serve model "llama3"' }],
      }])));
      await page.goto('/?mode=live#integrations');
      const cards = page.locator('.system-preview-provider');
      const coder = cards.filter({ hasText: 'local:coder' });
      await expect(coder.getByRole('heading', { name: 'local:coder', exact: true })).toBeVisible();
      await expect(coder).toContainText('Local model endpoint · openai-chat qwen-coder');
      await expect(coder).toContainText('Ready');
      await expect(coder).toContainText('Cannot change files');
      await expect(coder).toContainText('Never a reviewer');
      const review = cards.filter({ hasText: 'local:review' });
      await expect(review).toContainText('Not ready');
      await expect(review).toContainText('does not serve model');
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
      await page.screenshot({ path: `test-results/native-endpoints-${viewport.name}.png`, fullPage: true });
    });
}

// A local endpoint profile is shown as unable to review: a review runs Git and checks, and a native endpoint runs no
// commands, so routing never makes it a reviewer.
test('Agents shows a local endpoint profile as ineligible to review', async ({ page }) => {
  await page.route('**/api/v1/auth/session', (route) => route.fulfill(json({ authenticated: true, local: true, login: 'E2E' })));
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#agents');
  await page.getByRole('button', { name: 'Create Agent' }).click();
  const create = page.getByRole('dialog', { name: 'Create agent profile' });
  const name = `Local reviewer ${Date.now()}`;
  await create.getByLabel('Profile name').fill(name);
  await create.getByLabel('Description').fill('Reads code through a local model.');
  await create.getByLabel('Provider identifier').fill('local:coder');
  await create.getByLabel('Model identifier').fill('qwen-coder');
  await create.getByRole('button', { name: 'Create profile' }).click();
  await expect(page.getByRole('heading', { name })).toBeVisible();
  const eligibility = page.getByLabel('Responsibility eligibility');
  await expect(eligibility).toContainText('Review: Ineligible: a local endpoint runs no commands.');
  await expect(eligibility).toContainText('Planning: Eligible by configured tools.');
});
