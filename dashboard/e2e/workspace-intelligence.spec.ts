import { expect, test, type Page } from '@playwright/test';

const productID = 'a'.repeat(32);
const projectID = 'c'.repeat(32);
const objectiveID = '1'.repeat(32);
const createdAt = '2026-12-01T00:00:00Z';
const json = (body: unknown) => ({ status: 200, contentType: 'application/json', body: JSON.stringify(body) });
const longPath = 'docs/adr/0001-a-very-long-architecture-decision-record-name-that-must-wrap-on-small-screens.md';

const intelligence = {
  product_id: productID, generated_at: createdAt, hidden_repositories: 1,
  repositories: [{
    project_id: projectID, repository: 'github.com/zenchron/nova-platform', availability: 'admitted', latest_status: 'failed',
    freshness: 'stale', model_commit: '7'.repeat(40), current_commit: '9'.repeat(40), model_run_id: 'e'.repeat(32),
    agent_name: 'Reviewer', created_at: createdAt, problems: ['The run did not finish: failed'],
    provenance: `inferred by Reviewer from commit ${'7'.repeat(40)}; advisory, not verified by a person`,
    modules: [{ path: 'cmd/shop', purpose: 'HTTP server', language: 'Go' }, { path: longPath, purpose: 'Storage decision', language: '' }],
    dependencies: [{ from: 'cmd/shop', to: longPath }],
    architecture_references: [{ path: longPath, purpose: 'Storage decision',
      url: `https://github.com/zenchron/nova-platform/blob/${'7'.repeat(40)}/${longPath}` }],
    history: [{ module: 'cmd/shop', ref: '#42', note: 'Idempotency keys added' }], truncated: false,
  }, {
    project_id: 'd'.repeat(32), repository: 'github.com/zenchron/later', availability: 'not_modelled', freshness: 'unknown',
    problems: [], modules: [], dependencies: [], architecture_references: [], history: [], truncated: false,
  }],
};

const knowledge = {
  product_id: productID, generated_at: createdAt, knowledge_revision: 4, complete: false,
  incomplete_reason: 'some archived work graphs of this product could not be read',
  findings: [{ graph_id: 'f'.repeat(32), message_id: 'm1', objective_id: objectiveID, repository: 'github.com/zenchron/nova-platform',
    unit: 'review-api', title: 'Double charge on retry', file: 'internal/pay/card.go', created_at: createdAt, addressed: true,
    source_commit: '9'.repeat(40) }],
  decisions: [{ graph_id: 'f'.repeat(32), message_id: 'q1', objective_id: objectiveID, unit: 'api', question: 'Which payment provider?',
    resolution: 'Use the simulated provider.', resolved_by: 'octo-owner', resolved_at: createdAt, graph_status: 'completed' }],
  regression_obligations: [{ id: 'b'.repeat(32), repository: 'github.com/zenchron/nova-platform', criterion: 'Checkout completes in a browser',
    method: 'browser', status: 'active', objective_id: objectiveID, objective_revision: 2, origin_graph: 'f'.repeat(32),
    origin_run: 'e'.repeat(32), origin_candidate: '1'.repeat(40), origin_evidence: 'playwright passed', files: ['web/checkout.tsx'],
    since: createdAt }],
  limits: { findings: 50, decisions: 50, regression_obligations: 100 },
  truncated: { findings: false, decisions: false, regression_obligations: false },
};

async function serveLive(page: Page, routes: { intelligence?: unknown; knowledge?: unknown; failing?: boolean }) {
  await page.route('**/api/v1/**', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill(json({ authenticated: true, local: true, login: 'Local workspace' })));
  await page.route('**/api/v1/products', (route) => route.fulfill(json([{ id: productID, name: 'Nova Platform',
    description: 'Developer platform', repository_ids: [projectID], created_at: createdAt, updated_at: createdAt }])));
  await page.route('**/api/v1/products/*/environment', (route) => route.fulfill(json({
    product_id: productID, configuration_revision: 1, configuration_history_complete: true, knowledge_revision: 4,
    organization_knowledge_revision: 0, knowledge: [], configuration_history: [], objectives: [], decisions: [], history: [] })));
  await page.route('**/api/v1/products/*/team', (route) => route.fulfill(json({ available: false, members: [], reason: 'No policy.', note: 'n' })));
  const answer = (body: unknown) => (route: Parameters<Parameters<Page['route']>[1]>[0]) => routes.failing
    ? route.fulfill({ status: 503, contentType: 'text/plain', body: 'unavailable' }) : route.fulfill(json(body));
  await page.route('**/api/v1/products/*/repository-intelligence', answer(routes.intelligence));
  await page.route('**/api/v1/products/*/engineering-knowledge', answer(routes.knowledge));
}

const noHorizontalScroll = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth);

for (const viewport of [{ name: 'desktop', width: 1672, height: 941 }, { name: 'mobile', width: 390, height: 844 }]) {
  test(`Repos and Knowledge tabs show repository intelligence and engineering knowledge (${viewport.name})`, async ({ page }, testInfo) => {
    await page.setViewportSize({ width: viewport.width, height: viewport.height });
    await serveLive(page, { intelligence, knowledge });
    await page.goto('/?mode=live#workspace');

    await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Repos' }).click();
    const entry = page.getByRole('article', { name: 'Repository intelligence for github.com/zenchron/nova-platform' });
    await expect(entry).toBeVisible();
    await expect(entry.getByLabel(/Freshness: stale, model at 777777777777, checkout at 999999999999/)).toBeVisible();
    await expect(entry).toContainText('advisory, not verified by a person');
    await expect(entry).toContainText('showing the last admitted model');
    await entry.getByText('Architecture references (1)').click();
    await expect(entry.getByRole('link', { name: longPath })).toHaveAttribute('href', /\/blob\/7{40}\//);
    await expect(page.getByRole('article', { name: 'Repository intelligence for github.com/zenchron/later' }))
      .toContainText('No repository model has been requested');
    await expect(page.getByText('1 linked repository is not shown because you do not have access.')).toBeVisible();
    expect(await noHorizontalScroll(page)).toBe(true);
    await page.screenshot({ path: testInfo.outputPath(`repos-${viewport.name}.png`), fullPage: true });

    await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Knowledge' }).click();
    const findings = page.getByRole('region', { name: 'Review findings' });
    await expect(findings.getByRole('link', { name: 'Double charge on retry' })).toHaveAttribute('href', /objective=1{32}.*#objectives/);
    await expect(findings).toContainText('Addressed');
    await expect(page.getByRole('region', { name: 'Resolved decisions' })).toContainText('Use the simulated provider.');
    await expect(page.getByRole('region', { name: 'Regression obligations' })).toContainText('Checkout completes in a browser');
    await expect(page.getByRole('alert').filter({ hasText: 'Incomplete: some archived work graphs' })).toBeVisible();
    await expect(page.getByText(/Knowledge revision 4/)).toBeVisible();
    expect(await noHorizontalScroll(page)).toBe(true);
    await page.screenshot({ path: testInfo.outputPath(`knowledge-${viewport.name}.png`), fullPage: true });
  });
}

test('Repository intelligence and engineering knowledge report errors and empty states', async ({ page }) => {
  await serveLive(page, { failing: true });
  await page.goto('/?mode=live#workspace');
  const tabs = page.getByRole('navigation', { name: 'Product sections' });
  await tabs.getByRole('button', { name: 'Repos' }).click();
  await expect(page.getByRole('alert').filter({ hasText: 'Could not load repository intelligence (503)' })).toBeVisible();
  await tabs.getByRole('button', { name: 'Knowledge' }).click();
  await expect(page.getByRole('alert').filter({ hasText: 'Could not load engineering knowledge (503)' })).toBeVisible();

  await page.unrouteAll({ behavior: 'ignoreErrors' });
  await serveLive(page, { intelligence: { ...intelligence, repositories: [], hidden_repositories: 0 },
    knowledge: { ...knowledge, complete: true, incomplete_reason: undefined, findings: [], decisions: [], regression_obligations: [] } });
  await page.reload();
  await tabs.getByRole('button', { name: 'Knowledge' }).click();
  await expect(page.getByText('No findings recorded by finished work of this product.')).toBeVisible();
  await expect(page.getByText(/Incomplete:/)).toHaveCount(0);
  await tabs.getByRole('button', { name: 'Repos' }).click();
  await expect(page.locator('.repository-intelligence').getByText('No repositories linked yet.')).toBeVisible();
});

const environment = (
  globalThis as typeof globalThis & { process?: { env?: Record<string, string | undefined> } }
).process?.env ?? {};

test.describe('local preview', () => {
  // Mock is shown only on a loopback host.
  test.use({ baseURL: `http://127.0.0.1:${Number(environment.ZENCHRON_E2E_DASHBOARD_PORT) || 4173}` });

  test('Mock workspace shows intelligence as unavailable instead of sample data', async ({ page }) => {
    let requested = false;
    page.on('request', (request) => { if (/repository-intelligence|engineering-knowledge/.test(request.url())) requested = true; });
    await page.goto('/#workspace');
    const tabs = page.getByRole('navigation', { name: 'Product sections' });
    await tabs.getByRole('button', { name: 'Repos' }).click();
    await expect(page.getByText('Repository intelligence is unavailable in this preview fixture.')).toBeVisible();
    await tabs.getByRole('button', { name: 'Knowledge' }).click();
    await expect(page.getByText('Engineering knowledge is unavailable in this preview fixture.')).toBeVisible();
    expect(requested).toBe(false);
  });
});
