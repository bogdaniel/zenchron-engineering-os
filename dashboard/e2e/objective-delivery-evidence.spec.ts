import { expect, test } from '@playwright/test';
import type { Page } from '@playwright/test';

// A completed Objective with two delivered Tasks, answered by routed control-plane responses: the detail panel shows
// what the existing plan, WorkGraph, report and story endpoints record (#630).
const now = '2026-12-08T12:00:00Z';
const productID = 'b'.repeat(32);
const parentID = 'a'.repeat(32);
const catalogID = 'c'.repeat(32);
const paymentsID = 'd'.repeat(32);
const storyID = 'e'.repeat(32);
const missingStoryID = 'f'.repeat(32);
const hiddenID = '9'.repeat(32);
const shippingID = '1'.repeat(32);
// Mock is the signed-out view on a local address, so the Mock check opens the dashboard on 127.0.0.1.
const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;
const json = (body: unknown) => ({ status: 200, contentType: 'application/json', body: JSON.stringify(body) });
const ref = (revision: number) => ({ story_id: storyID, requirement_id: 'req-1', revision });
const item = (id: string, title: string, extra: Record<string, unknown>) => ({ id, title, description: '', owner: 'alex',
  product: 'Shop', product_id: productID, status: 'completed', progress: 100, due_date: '', created_at: '2026-11-03T09:00:00Z',
  updated_at: now, kind: 'task', parent_id: parentID, revision: 3, ...extra });
const objectives = [
  item(parentID, 'Ceramics shop', { kind: 'objective', parent_id: '', requirement_refs: [ref(2)] }),
  item(catalogID, 'Catalog', { requirement_refs: [ref(1)],
    acceptance: { accepted_by: 'alex', accepted_at: '2026-11-20T10:00:00Z', revision: 3, evidence: 'checked', basis: 'work_graphs', graph_ids: ['g1'] },
    delivery: { run_id: 'r1', graph_id: 'g1', pull_request_url: 'https://github.com/acme/shop/pull/50', merge_commit: 'abc1234def',
      merged_by: 'sam', merged_at: '2026-11-19T15:00:00Z', recorded_at: '2026-11-19T15:00:00Z' } }),
  // Payments depends on an item this reader cannot see and names a story that no longer exists.
  item(paymentsID, 'Payments', { depends_on: [hiddenID],
    requirement_refs: [{ story_id: missingStoryID, requirement_id: 'req-9', revision: 1 }] }),
  // Four more long-titled Tasks make the Structure tab taller than the desktop frame, as on a real decomposed Objective.
  ...['Reject checkout when the shipping quote fails for any courier', 'Make payment callback and inventory update recoverable',
    'Mark payments, shipping, inventory, reports and branding specs as accepted', 'Take the gateway lock before reserving stock for an order'].map((title, index) => item(String(index + 1).repeat(32), title, {})),
];
const plan = (objectiveID: string, graphID: string) => ({ objective_id: objectiveID, revision: 1, status: 'approved', project_id: 'p1',
  summary: 'Build, integrate, review.', units: [], problems: [], graph_id: graphID, created_by: 'planner', created_at: '2026-11-10T09:00:00Z',
  approved_by: 'alex', approved_at: '2026-11-10T10:00:00Z' });
const graph = (id: string, objectiveID: string, title: string, pullRequest: number) => ({ id, objective_id: objectiveID, objective_title: title,
  plan_revision: 1, revision: 4, status: 'completed', project_name: 'shop', base_branch: 'main', max_parallel: 2, created_by: 'alex',
  created_at: '2026-11-10T10:00:00Z', updated_at: '2026-11-18T16:00:00Z',
  units: [{ key: 'integrate', kind: 'integrate', title: 'Integrate', state: 'completed', run_ids: [],
    pull_request_url: `https://github.com/acme/shop/pull/${pullRequest}` }],
  messages: [{ id: `${id}-m1`, type: 'handoff', from: 'Codex engineer', to: [], title: `${title} implemented`, created_at: '2026-11-12T11:00:00Z' },
    { id: `${id}-m2`, type: 'finding', from: 'Reviewer', to: [], severity: 'minor', title: 'Rename a helper', created_at: '2026-11-13T11:00:00Z' }] });
const report = (graphID: string, objectiveID: string, title: string, pullRequest: number, merged: boolean) => ({ graph_id: graphID,
  objective_id: objectiveID, objective_title: title, plan_revision: 1, status: 'completed', units: [], handoffs: [], decisions: [],
  outstanding_steps: [], measurements: { unit_count: 1, run_count: 1, attempt_count: 1, failed_attempts: 0, review_rounds: 1, findings: 1,
    remediation_passes: 0, decisions_requested: 0, decisions_resolved: 0, human_actions: 1, human_actions_complete: false,
    max_concurrency: 1, runs_with_usage: 0, runs_with_cost: 0, unknown: [] },
  pull_request_url: `https://github.com/acme/shop/pull/${pullRequest}`,
  publication_authority: { source_run_id: 'r9', graph_id: graphID, graph_revision: 4, plan_revision: 1, plan_hash: 'h', commit_sha: 'abc',
    by: 'alex', at: '2026-11-17T09:00:00Z', attempt: 1 },
  pull_request_external_state: { number: pullRequest, state: merged ? 'closed' : 'open', draft: false, merged, head_sha: 'abc',
    observed_at: '2026-12-08T11:00:00Z' } });
const revision = (number: number, statement: string) => ({ revision: number, statement, status: 'confirmed', by: 'client', at: now,
  acceptance_criteria: [`${statement} within two seconds`] });
const story = { id: storyID, product_id: productID, title: 'Checkout story', created_at: now, updated_at: now, entries: [],
  requirements: [{ id: 'req-1', kind: 'functional', sources: [], effective_revision: 2,
    revisions: [revision(1, 'Show the catalog'), revision(2, 'Show the catalog with stock')] }] };

async function routeLive(page: Page, storyStatus = 200) {
  await page.clock.install({ time: new Date(now) });
  await page.route('**/api/v1/**', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill(json({ authenticated: true, local: true, login: 'E2E' })));
  await page.route('**/api/v1/products', (route) => route.fulfill(json([{ id: productID, name: 'Shop', description: '',
    repository_ids: [], created_at: now, updated_at: now }])));
  await page.route('**/api/v1/objectives', (route) => route.fulfill(json(objectives)));
  await page.route(`**/api/v1/objectives/${catalogID}/plans`, (route) => route.fulfill(json([plan(catalogID, 'g1')])));
  await page.route(`**/api/v1/objectives/${paymentsID}/plans`, (route) => route.fulfill(json([plan(paymentsID, 'g2')])));
  await page.route('**/api/v1/work-graphs/g1', (route) => route.fulfill(json(graph('g1', catalogID, 'Catalog', 50))));
  await page.route('**/api/v1/work-graphs/g2', (route) => route.fulfill(json(graph('g2', paymentsID, 'Payments', 51))));
  await page.route('**/api/v1/work-graphs/g1/report', (route) => route.fulfill(json(report('g1', catalogID, 'Catalog', 50, true))));
  await page.route('**/api/v1/work-graphs/g2/report', (route) => route.fulfill(json(report('g2', paymentsID, 'Payments', 51, false))));
  // A descendant's WorkGraph is forbidden and a story is gone: those records are absent, the rest still renders.
  await page.route(`**/api/v1/objectives/${shippingID}/plans`, (route) => route.fulfill(json([plan(shippingID, 'g3')])));
  await page.route('**/api/v1/work-graphs/g3', (route) => route.fulfill({ status: 403, body: 'forbidden' }));
  await page.route(`**/api/v1/stories/${missingStoryID}`, (route) => route.fulfill({ status: 404, body: 'not found' }));
  await page.route(`**/api/v1/stories/${storyID}`, (route) => storyStatus === 200 ? route.fulfill(json(story))
    : route.fulfill({ status: storyStatus, body: 'story store unavailable' }));
}

const open = (page: Page) => page.goto(`/?mode=live&objective=${parentID}#objectives`);
const showTab = (page: Page, name: string) => page.getByRole('tablist', { name: 'Objective details' }).getByRole('tab', { name }).click();

for (const viewport of [{ width: 1672, height: 941 }, { width: 390, height: 844 }]) {
  test(`Live objective shows recorded delivery evidence at ${viewport.width}`, async ({ page }, testInfo) => {
    await routeLive(page);
    await page.setViewportSize(viewport);
    await open(page);
    const requirements = page.getByRole('list', { name: 'Delivered requirements' });
    await expect(requirements).toContainText('Show the catalog with stock');
    await expect(requirements).toContainText('Show the catalog within two seconds');
    await expect(requirements).toContainText('changed since approval: now revision 2');
    await expect(requirements).toContainText('via Catalog (accepted)');
    await expect(page.getByRole('link', { name: '#50' }).first()).toHaveAttribute('href', 'https://github.com/acme/shop/pull/50');
    await expect(page.getByText('Unavailable: the control plane does not record')).toHaveCount(0);
    await expect(page.getByText('Could not load recorded evidence')).toHaveCount(0);
    await expect(page.locator('.objective-overview-card').filter({ hasText: 'Blockers' })).toContainText('No open dependency blocks this item.');
    const milestones = page.locator('.objective-milestones-card');
    await expect(milestones).toContainText('6 of 6 Tasks completed');
    await expect(milestones).toContainText('Finished Nov 18, 2026');
    await expect(page.locator('.objective-capacity')).toContainText('completed counts items accepted or merged');
    await expect(page.locator('.objective-capacity .recharts-surface').first()).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath('overview.png'), fullPage: true });

    await showTab(page, 'Related PRs');
    const pullRequests = page.getByRole('tabpanel', { name: 'Related pull requests' });
    await expect(pullRequests.getByRole('link', { name: '#50' })).toBeVisible();
    await expect(pullRequests).toContainText('Merged · merged by sam on Nov 19, 2026');
    await expect(pullRequests.getByRole('link', { name: '#51' })).toHaveAttribute('href', 'https://github.com/acme/shop/pull/51');
    await expect(pullRequests).toContainText('Open · observed on GitHub');

    await showTab(page, 'Activity');
    const activity = page.getByRole('tabpanel', { name: 'Activity' });
    await expect(activity).toContainText('alex accepted Catalog');
    await expect(activity).toContainText('sam merged #50 for Catalog');
    await expect(activity).toContainText('alex authorized publication for Payments');
    await expect(activity).toContainText('Reviewer raised a minor finding on Payments: Rename a helper');
    await expect(activity).toContainText('alex approved plan revision 1 for Catalog');
    await expect(activity.locator('time').first()).toHaveAttribute('datetime', '2026-11-20T10:00:00Z');

    await showTab(page, 'Plan');
    await expect(page.getByRole('region', { name: 'Plans and WorkGraphs' }))
      .toContainText('Payments: plan revision 1 approved by alex · WorkGraph completed · started Nov 10, 2026 · finished Nov 18, 2026');

    await showTab(page, 'Milestones');
    await expect(page.getByRole('tabpanel')).toContainText('None recorded: the control plane has no milestone records for objectives.');

    await showTab(page, 'Structure');
    const accept = page.getByRole('button', { name: 'Accept Ceramics shop' });
    // A person scrolls with the wheel; a programmatic scroll would also reach content an overflow: hidden panel clips.
    const region = (await page.getByRole('region', { name: 'Structure' }).boundingBox())!;
    await page.mouse.move(region.x + region.width / 2, region.y + 20);
    for (let step = 0; step < 6; step++) await page.mouse.wheel(0, 300);
    await expect(accept).toBeInViewport({ ratio: 1 });
    const box = (await accept.boundingBox())!;
    const covered = await page.evaluate(({ x, y }) => !document.elementFromPoint(x, y)?.closest('button[aria-label="Accept Ceramics shop"]'),
      { x: box.x + box.width / 2, y: box.y + box.height / 2 });
    expect(covered).toBe(false);
    await expect(page.getByRole('checkbox', { name: /I attest to the manual evidence/ })).toBeInViewport({ ratio: 1 });
    await page.getByRole('textbox', { name: 'Acceptance evidence for Ceramics shop' }).fill('Checked both Tasks on staging.');
    await expect(accept).toBeEnabled();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await page.screenshot({ path: testInfo.outputPath('structure.png'), fullPage: true });
  });

  test(`Live objective evidence load failure at ${viewport.width}`, async ({ page }) => {
    await routeLive(page, 500);
    await page.setViewportSize(viewport);
    await open(page);
    await showTab(page, 'Related PRs');
    const failure = page.getByRole('tabpanel', { name: 'Related pull requests' }).getByRole('alert');
    await expect(failure).toContainText('Could not load recorded evidence: story store unavailable');
    await expect(failure.getByRole('button', { name: 'Retry' })).toBeVisible();
  });
}

test('Live blocker card says unavailable when a dependency is not visible', async ({ page }) => {
  await routeLive(page);
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto(`/?mode=live&objective=${paymentsID}#objectives`);
  await expect(page.locator('.objective-overview-card').filter({ hasText: 'Blockers' }))
    .toContainText('Unavailable: a dependency of this item is not visible to you, so its state was not read.');
});

test('Mock objective detail reads no evidence from the control plane', async ({ page }) => {
  const evidenceRequests: string[] = [];
  page.on('request', (request) => {
    if (/\/api\/v1\/(objectives\/[^/]+\/plans|work-graphs|stories)/.test(request.url())) evidenceRequests.push(request.url());
  });
  // Signed out on a local address is Mock, as in objectives-views.spec.ts.
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({ status: 401, body: 'authentication required' }));
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto(`http://127.0.0.1:${dashboardPort}/#objectives`);
  await expect(page.getByRole('tablist', { name: 'Objective details' })).toBeVisible();
  for (const name of ['Overview', 'Plan', 'Milestones', 'Related PRs', 'Activity']) {
    await page.getByRole('tablist', { name: 'Objective details' }).getByRole('tab', { name, exact: true }).click();
  }
  await expect(page.getByRole('tablist', { name: 'Objective details' }).getByRole('tab', { name: 'Activity' }))
    .toHaveAttribute('aria-selected', 'true');
  expect(evidenceRequests).toEqual([]);
});
