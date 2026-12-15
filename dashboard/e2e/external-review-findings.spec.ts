import { expect, test, type Page } from '@playwright/test';

const now = '2026-12-14T08:00:00Z';
const objectiveID = '11'.repeat(16);
const graphID = '22'.repeat(16);
const runID = '33'.repeat(16);
const pullRequestURL = 'https://github.com/acme/platform/pull/23';
const maliciousText = 'Render this literally: <img src=x onerror=alert(1)> and <b>not bold</b>.';
const json = (body: unknown) => ({ status: 200, contentType: 'application/json', body: JSON.stringify(body) });
const viewports = [{ width: 1672, height: 941 }, { width: 390, height: 844 }];

const objective = { id: objectiveID, title: 'Ship usage export', description: 'Export usage as CSV.', owner: 'Alex Chen',
  product: 'Core Product', product_id: '44'.repeat(16), status: 'in_progress', progress: 10, due_date: '', created_at: now,
  updated_at: now };
const finding = (id: string, line: number, revision: number, body: string, withdrawn = false) => ({
  id, type: 'finding', from: 'github:octocat', to: ['api'], commit: 'a'.repeat(40),
  title: `GitHub change request 23 by octocat inline comment #${id}`, body, file: 'api.go', line, severity: 'high',
  review_comment_revision: revision, review_comment_withdrawn: withdrawn, created_at: now,
});
// #1032: an external assumption a reviewer recorded, addressed to nobody; its contract source is untrusted text.
const assumption = { id: 'assumption', type: 'finding', from: 'review-api', to: [], commit: 'a'.repeat(40),
  title: 'Provider retries are idempotent', body: 'The client relies on the provider deduplicating retries.',
  file: 'api.go', line: 3, severity: 'medium', classification: 'external-assumption',
  contract_source: `https://provider.example/docs/retries-and-idempotency-keys-for-every-endpoint?version=2 <a href="https://evil.example">not a link</a>`,
  consequence: 'A retried charge is billed twice.', created_at: now };
const graph = { id: graphID, objective_id: objectiveID, objective_title: objective.title, plan_revision: 1, revision: 4,
  status: 'completed', project_name: 'platform', base_branch: 'main', max_parallel: 2, created_at: now, updated_at: now,
  units: [{ key: 'integrate', kind: 'integrate', title: 'Integrate', instructions: '', acceptance: [], depends_on: [],
    capabilities: [], state: 'completed', run_ids: [runID], pull_request_url: pullRequestURL }],
  messages: [finding('edited', 12, 2,
    `A GitHub reviewer requested changes.\n<<<GitHub review\n${maliciousText}\n>>>`),
  finding('withdrawn', 18, 3, 'The reviewer withdrew this inline comment.', true), assumption] };
const plan = { objective_id: objectiveID, revision: 1, status: 'approved', project_id: 'ef'.repeat(16),
  summary: 'One producer and an integration unit.', max_parallel: 2, units: [], graph_id: graphID, created_at: now };
const integration = { id: runID, agent_id: '0'.repeat(32), agent_name: 'Zenchron integrator', project_id: 'ef'.repeat(16),
  project_name: 'platform', worker_id: 'cd'.repeat(16), worker_name: 'dev-laptop', branch: 'zenchron/agent-run',
  base_branch: 'main', prompt: objective.title, status: 'succeeded', attempts: 1, created_at: now, updated_at: now,
  diff_available: true, diff_attempt: 1, commit_sha: 'c'.repeat(40), graph_id: graphID, unit_key: 'integrate',
  merge: [{ branch: 'producer', commit: 'a'.repeat(40) }] };

async function mockLiveGraph(page: Page) {
  await page.route('**/api/v1/**', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill(json({ authenticated: true, local: true, login: 'E2E' })));
  await page.route('**/healthz', (route) => route.fulfill(json({ status: 'ok' })));
  await page.route('**/api/v1/objectives', (route) => route.fulfill(json([objective])));
  await page.route('**/api/v1/products', (route) => route.fulfill(json([{ id: objective.product_id, name: 'Core Product',
    description: '', repository_ids: ['ef'.repeat(16)], created_at: now, updated_at: now }])));
  await page.route('**/api/v1/work-graphs', (route) => route.fulfill(json([graph])));
  await page.route(`**/api/v1/objectives/${objectiveID}/plans`, (route) => route.fulfill(json([plan])));
  await page.route('**/api/v1/agent-runs', (route) => route.fulfill(json([integration])));
  await page.route(`**/api/v1/agent-runs/${runID}/diff`, (route) => route.fulfill(json({ run_id: runID, diff: '', truncated: false })));
}

for (const viewport of viewports) {
  test(`external review findings are labeled, safe, and linked at ${viewport.width}px`, async ({ page }) => {
    await page.setViewportSize(viewport);
    await mockLiveGraph(page);
    await page.goto(`/?mode=live&objective=${objectiveID}#objectives`);
    await page.getByRole('tab', { name: 'Plan', exact: true }).click();
    const graphRegion = page.getByRole('region', { name: `Work graph for ${objective.title}` });
    if (viewport.width === 390) {
      await graphRegion.getByRole('tab', { name: 'Activity' }).click();
    }
    const edited = graphRegion.getByRole('listitem').filter({ hasText: maliciousText });
    await expect(edited.getByText('External review')).toBeVisible();
    await expect(edited).toContainText('octocat');
    await expect(edited.getByText('Edited', { exact: true })).toBeVisible();
    await expect(edited.getByRole('link', { name: 'Pull request ↗' })).toHaveAttribute('href', pullRequestURL);
    await expect(edited.locator('p')).toHaveText(maliciousText);
    await expect(edited.locator('p').locator('img, b')).toHaveCount(0);
    const withdrawn = graphRegion.getByRole('listitem').filter({ hasText: 'The reviewer withdrew this inline comment.' });
    await expect(withdrawn.getByText('Withdrawn', { exact: true })).toBeVisible();
    const recorded = graphRegion.getByRole('listitem').filter({ hasText: assumption.title });
    await expect(recorded.getByText('External assumption · not revalidated')).toBeVisible();
    await expect(recorded.getByText(`Contract source: ${assumption.contract_source}`)).toBeVisible();
    await expect(recorded.getByText(`If the contract is false: ${assumption.consequence}`)).toBeVisible();
    await expect(recorded.getByRole('link')).toHaveCount(0);
    await expect(recorded.locator('img, b b')).toHaveCount(0);
    await recorded.scrollIntoViewIfNeeded();
    await page.screenshot({ path: test.info().outputPath(`external-assumption-${viewport.width}.png`) });
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);

    await page.goto('/?mode=live#reviews');
    await page.getByRole('button', { name: /Local branches/ }).click();
    const runDetails = page.getByRole('region', { name: 'Objective context of this run' });
    const runFinding = runDetails.getByRole('listitem').filter({ hasText: maliciousText });
    await expect(runFinding.getByText('External review')).toBeVisible();
    await expect(runFinding).toContainText('octocat');
    await expect(runFinding.getByText('Edited', { exact: true })).toBeVisible();
    await expect(runFinding.getByRole('link', { name: 'Pull request ↗' })).toHaveAttribute('href', pullRequestURL);
    await expect(runFinding.locator('p')).toHaveText(maliciousText);
    await expect(runDetails.getByRole('listitem').filter({ hasText: 'The reviewer withdrew this inline comment.' })
      .getByText('Withdrawn', { exact: true })).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  });
}

test('Mock WorkGraph displays fixture review findings without reading Live APIs', async ({ page }) => {
  const liveReads: string[] = [];
  page.on('request', (request) => {
    const path = new URL(request.url()).pathname;
    if (path === '/healthz' || path.startsWith('/api/v1/') && path !== '/api/v1/auth/session') liveReads.push(path);
  });
  await page.route('**/api/v1/**', (route) => route.fulfill({ status: 500, contentType: 'application/json', body: '{}' }));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill(json({ authenticated: true, local: true, login: 'local-user' })));
  await page.route('**/healthz', (route) => route.fulfill(json({ status: 'ok' })));
  const localURL = new URL(test.info().project.use.baseURL as string);
  localURL.hostname = '127.0.0.1';
  localURL.searchParams.set('mode', 'mock');
  localURL.searchParams.set('objective', 'OBJ-1510');
  localURL.hash = '#objectives';
  await page.goto(localURL.toString());
  await page.getByRole('tab', { name: 'Plan', exact: true }).click();
  const graphRegion = page.getByRole('region', { name: 'Work graph for Ship agent orchestration' });
  await expect(graphRegion.getByText('External review').first()).toBeVisible();
  await expect(graphRegion).toContainText('octocat');
  await expect(graphRegion.getByText('Edited', { exact: true })).toBeVisible();
  await expect(graphRegion.getByText('Withdrawn', { exact: true })).toBeVisible();
  expect(liveReads).toEqual([]);
});
