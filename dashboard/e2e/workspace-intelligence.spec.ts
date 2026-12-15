import { expect, test, type Page } from '@playwright/test';

const environment = (globalThis as typeof globalThis & { process?: { env?: Record<string, string | undefined> } })
  .process?.env ?? {};
const dashboardPort = Number(environment.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;
test.use({ baseURL: `http://127.0.0.1:${dashboardPort}` });

const productID = 'a'.repeat(32);
const projectID = 'b'.repeat(32);
const timestamp = '2026-12-01T10:00:00Z';
const product = { id: productID, name: 'Intelligence Product', description: 'Projection fixture',
  repository_ids: [projectID],
  created_at: timestamp, updated_at: timestamp };
const repository = {
  project_id: projectID, repository: 'acme/platform', availability: 'admitted', freshness: 'stale',
  model_commit: '1'.repeat(40), current_commit: '2'.repeat(40), model_run_id: 'run-1', agent_name: 'Modeler',
  created_at: timestamp, provenance: 'agent', latest_status: 'admitted', problems: [],
  modules: [{ path: 'internal/billing', purpose: 'Billing rules', language: 'Go' }], dependencies: [],
  architecture_references: [{ path: 'docs/architecture/billing.md', purpose: 'Billing boundaries',
    url: 'https://github.com/acme/platform/blob/main/docs/architecture/billing.md' }], history: [], truncated: true, problems_truncated: false,
};
const unknownFreshnessRepository = { ...repository, project_id: 'e'.repeat(32), repository: 'acme/cli',
  freshness: 'unknown',
  availability: 'not_modelled', modules: [], architecture_references: [], truncated: false,
  model_commit: undefined, current_commit: undefined, model_run_id: undefined, agent_name: undefined,
  created_at: undefined, provenance: undefined, latest_status: undefined };
const unidentifiedRepository = { ...unknownFreshnessRepository, project_id: 'f'.repeat(32), repository: '',
  model_commit: undefined, current_commit: undefined };
const sshRepository = { ...repository, project_id: '9'.repeat(32), repository: 'git@github.com:acme/ssh.git',
  freshness: 'current', truncated: false, problems: ['Model run reported a parser warning'], problems_truncated: true,
  architecture_references: [{ path: 'docs/adr/0001-ssh.md', purpose: 'SSH remote decision' }] };
const knowledge = {
  product_id: productID, generated_at: timestamp, knowledge_revision: 3, complete: true, incomplete_reason: '',
  history: { archived_read: 1, missing: 0, unreadable: 0, not_read: 0 },
  findings: [{ graph_id: 'c'.repeat(32), message_id: 'finding-1', objective_id: 'd'.repeat(32),
    repository: 'acme/platform',
    unit: 'billing', title: 'Validate currency before conversion', file: 'internal/billing/money.go',
    created_at: timestamp,
    addressed: false, source_commit: '1'.repeat(40) },
  { graph_id: 'c'.repeat(32), message_id: 'finding-2', objective_id: 'd'.repeat(32), repository: 'acme/platform',
    unit: 'review-billing', title: 'Rates provider rounds half-even', file: 'internal/billing/rates.go',
    created_at: timestamp, addressed: false, source_commit: '1'.repeat(40), classification: 'external-assumption',
    contract_source: 'https://rates.example/docs/rounding v3' }],
  decisions: [{ graph_id: 'c'.repeat(32), message_id: 'decision-1', objective_id: 'd'.repeat(32), unit: 'billing',
    question: 'Where should tax be calculated?', resolution: 'At the invoice boundary',
    resolved_by: 'operator',
    resolved_at: timestamp, graph_status: 'completed' }],
  regression_obligations: [{ id: 'obligation-1', repository: 'acme/platform', criterion: 'Reject invalid currency',
    method: 'focused test', status: 'active', objective_id: 'd'.repeat(32), objective_revision: 2,
    origin_graph: 'c'.repeat(32), origin_run: 'run-1', origin_candidate: 'candidate-1',
    origin_evidence: 'evidence-1', files: ['internal/billing/money.go'], since: timestamp }],
  limits: { findings: 50, decisions: 50, regression_obligations: 100, archived_graph_reads: 50 },
  truncated: { findings: true, decisions: false, regression_obligations: false },
};
const json = (body: unknown, status = 200) => ({ status, contentType: 'application/json', body: JSON.stringify(body) });

async function routeWorkspace(page: Page, state:
  'populated' | 'empty' | 'denied' | 'error' | 'incomplete' | 'loading') {
  const pending: (() => void)[] = [];
  const waitForRelease = () => new Promise<void>((resolve) => pending.push(resolve));
  let repositoryHeld!: () => void;
  let knowledgeHeld!: () => void;
  const repositoryWaiting = new Promise<void>((resolve) => { repositoryHeld = resolve; });
  const knowledgeWaiting = new Promise<void>((resolve) => { knowledgeHeld = resolve; });
  await page.route('**/api/v1/**', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill(json({
    authenticated: true, local: true, login: 'Local workspace',
  })));
  await page.route('**/api/v1/products**', (route) => route.fulfill(json([product])));
  await page.route('**/api/v1/products/*/environment', (route) => route.fulfill(json({
    product_id: productID, objectives: [], decisions: [], history: [],
    knowledge: [], configuration_history: [],
  })));
  await page.route('**/api/v1/products/*/team', (route) => route.fulfill(json({
    available: false, reason: '', note: '', members: [],
  })));
  await page.route('**/api/v1/products/*/design-references', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/projects', (route) => route.fulfill(json([{
    id: projectID, name: 'platform', branch: 'main', git_remote: 'github.com/acme/platform', worker_id: 'worker',
    worker_name: 'Worker', last_seen: timestamp, worker_status: 'online',
  }])));
  await page.route('**/api/v1/products/*/repository-intelligence', (route) => {
    if (state === 'loading') {
      repositoryHeld();
      return waitForRelease().then(() => route.fulfill(json({ product_id: productID,
        generated_at: timestamp, repositories: [repository], hidden_repositories: 0 })));
    }
    if (state === 'denied') return route.fulfill(json({ error: 'not found' }, 404));
    if (state === 'error') return route.fulfill(json({ error: 'unavailable' }, 503));
    return route.fulfill(json({ product_id: productID, generated_at: timestamp,
      repositories: state === 'empty' ? [] : [repository,
        ...(state === 'populated' ? [unknownFreshnessRepository, sshRepository, unidentifiedRepository] : [])], hidden_repositories: 0 }));
  });
  await page.route('**/api/v1/products/*/engineering-knowledge', (route) => {
    if (state === 'loading') {
      knowledgeHeld();
      return waitForRelease().then(() => route.fulfill(json(knowledge)));
    }
    if (state === 'denied') return route.fulfill(json({ error: 'not found' }, 404));
    if (state === 'error') return route.fulfill(json({ error: 'unavailable' }, 503));
    if (state === 'empty') return route.fulfill(json({ ...knowledge, findings: [], decisions: [],
      regression_obligations: [] }));
    return route.fulfill(json(state === 'incomplete' ? { ...knowledge, complete: false,
      incomplete_reason: 'some archived graphs are not indexed' } : knowledge));
  });
  return {
    waitUntilBothRequestsAreHeld: () => Promise.all([repositoryWaiting, knowledgeWaiting]),
    release: () => pending.splice(0).forEach((release) => release()),
  };
}

for (const viewport of [{ width: 1672, height: 941 }, { width: 390, height: 844 }]) {
  test(`workspace intelligence renders sources and bounded states at ${viewport.width}px`, async ({ page }) => {
    await page.setViewportSize(viewport);
    await routeWorkspace(page, 'populated');
    await page.goto('/?mode=live#workspace');

    await page.getByRole('button', { name: 'Repos', exact: true }).click();
    await expect(page.getByText('Model admitted').first()).toBeVisible();
    await expect(page.getByText('Stale: checkout moved on')).toBeVisible();
    await expect(page.getByText('Freshness unknown').first()).toBeVisible();
    await expect(page.getByText('Not modelled').first()).toBeVisible();
    const cliCard = page.locator('article').filter({ has: page.getByRole('heading', { name: 'acme/cli' }) });
    await expect(cliCard.getByText(/Model commit|Current checkout commit/)).toHaveCount(0);
    await expect(page.getByText(`Current checkout commit: ${'2'.repeat(40)}`).first()).toBeVisible();
    await expect(page.getByRole('heading', { name: 'Repository not yet identified' })).toBeVisible();
    await expect(page.getByText('docs/adr/0001-ssh.md')).toBeVisible();
    await expect(page.getByRole('link', { name: 'Open source docs/adr/0001-ssh.md' })).toHaveCount(0);
    await expect(page.getByText('Modeling problems are truncated.')).toBeVisible();
    await expect(page.getByText(/Repository intelligence is truncated/)).toBeVisible();
    await expect(page.getByRole('link', { name: 'Open source docs/architecture/billing.md' }))
      .toHaveAttribute('href', /github\.com\/acme\/platform/);
    await page.screenshot({ path: test.info().outputPath(`repos-${viewport.width}.png`), fullPage: true });
    await page.getByRole('button', { name: 'Knowledge', exact: true }).click();
    await expect(page.getByRole('link', { name: 'Validate currency before conversion' })).toBeVisible();
    await expect(page.getByText('Findings are truncated at 50 records')).toBeVisible();
    await expect(page.getByText(/source commit 111111111111/).first()).toBeVisible();
    const assumption = page.getByRole('listitem').filter({ hasText: 'Rates provider rounds half-even' });
    await expect(assumption).toContainText('External assumption · not revalidated');
    await expect(assumption).not.toContainText('Open');
    await expect(assumption.getByText('Contract source: https://rates.example/docs/rounding v3')).toBeVisible();
    await expect(assumption.getByRole('link', { name: /rates\.example/ })).toHaveCount(0);
    await assumption.scrollIntoViewIfNeeded();
    await page.screenshot({ path: test.info().outputPath(`external-assumption-knowledge-${viewport.width}.png`) });
    await expect(page.getByText(/resolved \d/)).toBeVisible();
    await expect(page.getByText(/run run-1 · candidate candidate-1 · evidence evidence-1/)).toBeVisible();
    await page.screenshot({ path: test.info().outputPath(`knowledge-${viewport.width}.png`), fullPage: true });
    await expect(page.getByRole('link', { name: 'Where should tax be calculated?' }))
      .toHaveAttribute('href', /objective=/);
    await expect(page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).resolves.toBe(true);
  });

  test(`workspace intelligence reports unavailable states at ${viewport.width}px`, async ({ page }) => {
    await page.setViewportSize(viewport);
    await routeWorkspace(page, 'denied');
    await page.goto('/?mode=live#workspace');
    await page.getByRole('button', { name: 'Repos', exact: true }).click();
    await expect(page.locator('[role="alert"]:visible').filter({ hasText: 'denied or unavailable' }))
      .toBeVisible({ timeout: 10_000 });
    await page.getByRole('button', { name: 'Knowledge', exact: true }).click();
    await expect(page.locator('[role="alert"]:visible').filter({ hasText: 'denied or unavailable' }))
      .toBeVisible({ timeout: 10_000 });

    await routeWorkspace(page, 'empty');
    await page.reload();
    await page.getByRole('button', { name: 'Repos', exact: true }).click();
    await expect(page.getByText('No accessible repositories have repository intelligence.')).toBeVisible();
    await page.getByRole('button', { name: 'Knowledge', exact: true }).click();
    await expect(page.getByText('No engineering findings, decisions, or regression obligations are recorded.'))
      .toBeVisible();

    await routeWorkspace(page, 'incomplete');
    await page.reload();
    await page.getByRole('button', { name: 'Knowledge', exact: true }).click();
    await expect(page.getByText(/Knowledge coverage is incomplete: some archived graphs/)).toBeVisible();
    await expect(page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).resolves.toBe(true);

    await routeWorkspace(page, 'error');
    await page.reload();
    await page.getByRole('button', { name: 'Repos', exact: true }).click();
    await expect(page.locator('[role="alert"]:visible').filter({ hasText: '503' }))
      .toBeVisible({ timeout: 10_000 });
    await page.getByRole('button', { name: 'Knowledge', exact: true }).click();
    await expect(page.locator('[role="alert"]:visible').filter({ hasText: '503' }))
      .toBeVisible({ timeout: 10_000 });
  });

  test(`workspace intelligence exposes loading at ${viewport.width}px`, async ({ page }) => {
    await page.setViewportSize(viewport);
    const loading = await routeWorkspace(page, 'loading');
    await page.goto('/?mode=live#workspace');
    await loading.waitUntilBothRequestsAreHeld();
    await page.getByRole('button', { name: 'Repos', exact: true }).click();
    await expect(page.getByRole('status').filter({ hasText: 'Loading repository intelligence' })).toBeVisible();
    await page.getByRole('button', { name: 'Knowledge', exact: true }).click();
    await expect(page.getByRole('status').filter({ hasText: 'Loading engineering knowledge' })).toBeVisible();
    loading.release();
    await page.getByRole('button', { name: 'Repos', exact: true }).click();
    await expect(page.getByText('Model admitted').first()).toBeVisible();
    await page.getByRole('button', { name: 'Knowledge', exact: true }).click();
    await expect(page.getByText('Knowledge revision 3')).toBeVisible();
  });
}

for (const viewport of [{ width: 1672, height: 941 }, { width: 390, height: 844 }]) {
  test(`workspace intelligence shows Mock unavailability at ${viewport.width}px`, async ({ page }) => {
    await page.setViewportSize(viewport);
    let projectionRequests = 0;
    await page.route('**/api/v1/products/*/repository-intelligence', (route) => {
      projectionRequests++;
      return route.fulfill(json({}));
    });
    await page.route('**/api/v1/products/*/engineering-knowledge', (route) => {
      projectionRequests++;
      return route.fulfill(json({}));
    });
    await page.goto('/?mode=mock#workspace');
    await page.getByRole('button', { name: 'Repos', exact: true }).click();
    await expect(page.getByText('Repository intelligence is unavailable in Mock mode.')).toBeVisible();
    await page.getByRole('button', { name: 'Knowledge', exact: true }).click();
    await expect(page.getByText('Engineering knowledge is unavailable in Mock mode.')).toBeVisible();
    expect(projectionRequests).toBe(0);
  });
}
