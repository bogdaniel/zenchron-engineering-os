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
  // Stubbed: the E2E control plane is shared by every spec and has no profile deletion, so this test adds nothing to it.
  await page.route('**/api/v1/auth/session', (route) => route.fulfill(json({ authenticated: true, local: true, login: 'E2E' })));
  await page.route('**/api/v1/agents', (route) => route.fulfill(json([{ id: 'a'.repeat(32), name: 'Local reviewer',
    description: 'Reads code through a local model.', provider: 'local:coder', model: 'qwen-coder', status: 'active',
    system_prompt: '', goal_prompt: '', tools: [], version: 1, updated_at: new Date().toISOString() }])));
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#agents');
  await expect(page.getByRole('heading', { name: 'Local reviewer' })).toBeVisible();
  const eligibility = page.getByLabel('Responsibility eligibility');
  await expect(eligibility).toContainText('Review: Ineligible: a local endpoint runs no commands.');
  await expect(eligibility).toContainText('Planning: Eligible by configured tools.');
});

// The workflow builder applies the same reviewer rule as the Agents page and routing (stubbed, nothing written).
test('Workflow builder refuses a local endpoint profile as code reviewer', async ({ page }) => {
  const profile = (id: string, name: string, provider: string) => ({ id, name, description: '', provider,
    model: 'm', status: 'active', system_prompt: '', goal_prompt: '', tools: ['git.diff'], version: 1,
    updated_at: '2026-12-11T10:00:00Z' });
  const workflow = { id: 'b'.repeat(32), name: 'Native review', description: 'Review step.', status: 'draft', version: 1,
    updated_at: '2026-12-11T10:00:00Z', edges: [],
    nodes: [{ id: 'review', type: 'code-reviewer', position: { x: 200, y: 120 },
      data: { label: 'Review candidate', description: 'Review', kind: 'code-reviewer' } }] };
  await page.route('**/api/v1/**', (route) => route.fulfill(json([])));
  await page.route('**/healthz', (route) => route.fulfill(json({ status: 'ok' })));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill(json({ authenticated: true, local: true, login: 'E2E' })));
  await page.route('**/api/v1/workflows', (route) => route.fulfill(json([workflow])));
  await page.route('**/api/v1/agents', (route) => route.fulfill(json([profile('c'.repeat(32), 'Local reader', 'local:coder'),
    profile('d'.repeat(32), 'CLI reader', 'codex-cli')])));
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#workflows');
  await page.getByRole('group', { name: 'Review candidate', exact: true }).click();
  await page.getByRole('combobox', { name: 'Assigned CLI agent profile' }).click();
  await expect(page.getByRole('option', { name: 'Local reader · local:coder · m · A local endpoint runs no commands' }))
    .toHaveAttribute('aria-disabled', 'true');
  await expect(page.getByRole('option', { name: 'CLI reader · codex-cli · m', exact: true })).not.toHaveAttribute(
    'aria-disabled', 'true');
});
