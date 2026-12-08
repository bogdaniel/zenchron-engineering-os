import { expect, test } from '@playwright/test';
import type { Page } from '@playwright/test';

// A completed Objective with six Tasks, answered by routed control-plane responses: the detail panel shows what the
// existing plan, WorkGraph, report and story endpoints record (#630), and says what the reader may not see.
const now = '2026-12-08T12:00:00Z';
const productID = 'b'.repeat(32);
const parentID = 'a'.repeat(32);
const catalogID = 'c'.repeat(32);
const paymentsID = 'd'.repeat(32);
const storyID = 'e'.repeat(32);
const missingStoryID = 'f'.repeat(32);
const forbiddenStoryID = '8'.repeat(32);
const hiddenID = '9'.repeat(32);
const [shippingID, callbackID, specsID, gatewayID] = ['1', '2', '3', '4'].map((digit) => digit.repeat(32));
// Mock is the signed-out view on a local address, so the Mock check opens the dashboard on 127.0.0.1.
const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;
const json = (body: unknown) => ({ status: 200, contentType: 'application/json', body: JSON.stringify(body) });
const forbidden = { status: 403, body: 'forbidden' };
const ref = (revision: number, story = storyID, requirement = 'req-1') =>
  ({ story_id: story, requirement_id: requirement, revision });
const item = (id: string, title: string, extra: Record<string, unknown>) => ({
  id, title, description: '', owner: 'alex', product: 'Shop', product_id: productID, status: 'completed', progress: 100,
  due_date: '',
  created_at: '2026-11-03T09:00:00Z', updated_at: now, kind: 'task', parent_id: parentID, revision: 3, ...extra });
const objectives = [
  item(parentID, 'Ceramics shop', { kind: 'objective', parent_id: '', requirement_refs: [ref(2)] }),
  item(catalogID, 'Catalog', { requirement_refs: [ref(1)],
    acceptance: { accepted_by: 'alex', accepted_at: '2026-11-20T10:00:00Z', revision: 3, evidence: 'checked',
      basis: 'work_graphs', graph_ids: ['g1'] },
    delivery: { run_id: 'r1', graph_id: 'g1', pull_request_url: 'https://github.com/acme/shop/pull/50',
      merge_commit: 'abc1234def', merged_by: 'sam', merged_at: '2026-11-19T15:00:00Z',
      recorded_at: '2026-11-19T15:00:00Z' } }),
  // Payments depends on an item this reader cannot see and names a story that no longer exists (404).
  item(paymentsID, 'Payments', { depends_on: [hiddenID], requirement_refs: [ref(1, missingStoryID, 'req-9')] }),
  // Four long-titled Tasks make the Structure tab taller than the desktop frame, as on a real decomposed Objective.
  // Shipping's WorkGraph and Callback's plans are forbidden (403); Specs names a forbidden Story; the gateway Task's
  // WorkGraph no longer exists (404).
  item(shippingID, 'Reject checkout when the shipping quote fails for any courier', {}),
  item(callbackID, 'Make payment callback and inventory update recoverable', {}),
  item(specsID, 'Mark payments, shipping, inventory, reports and branding specs as accepted',
    { requirement_refs: [ref(1, forbiddenStoryID, 'req-7')] }),
  item(gatewayID, 'Take the gateway lock before reserving stock for an order', {}),
];
const plan = (objectiveID: string, graphID: string) => ({ objective_id: objectiveID, revision: 1, status: 'approved',
  project_id: 'p1', summary: 'Build, integrate, review.', units: [], problems: [], graph_id: graphID,
  created_by: 'planner', created_at: '2026-11-10T09:00:00Z', approved_by: 'alex',
  approved_at: '2026-11-10T10:00:00Z' });
const message = (id: string, extra: Record<string, unknown>) =>
  ({ id, to: [], created_at: '2026-11-12T11:00:00Z', ...extra });
const graph = (id: string, objectiveID: string, title: string, pullRequest: number) => ({ id, objective_id: objectiveID,
  objective_title: title, plan_revision: 1, revision: 4, status: 'completed', project_name: 'shop', base_branch: 'main',
  max_parallel: 2, created_by: 'alex', created_at: '2026-11-10T10:00:00Z', updated_at: '2026-11-18T16:00:00Z',
  units: [{ key: 'integrate', kind: 'integrate', title: 'Integrate', state: 'completed', run_ids: [],
    pull_request_url: `https://github.com/acme/shop/pull/${pullRequest}` }],
  messages: [message(`${id}-m1`, { type: 'handoff', from: 'Codex engineer', title: `${title} implemented` }),
    message(`${id}-m2`, { type: 'finding', from: 'Reviewer', severity: 'minor', title: 'Rename a helper',
      created_at: '2026-11-13T11:00:00Z' })] });
const report = (graphID: string, objectiveID: string, title: string, pullRequest: number, merged: boolean) => ({
  graph_id: graphID, objective_id: objectiveID, objective_title: title, plan_revision: 1, status: 'completed',
  units: [], handoffs: [], decisions: [], outstanding_steps: [],
  measurements: { unit_count: 1, run_count: 1, attempt_count: 1, failed_attempts: 0, review_rounds: 1, findings: 1,
    remediation_passes: 0, decisions_requested: 0, decisions_resolved: 0, human_actions: 1,
    human_actions_complete: false,
    max_concurrency: 1, runs_with_usage: 0, runs_with_cost: 0, unknown: [] },
  pull_request_url: `https://github.com/acme/shop/pull/${pullRequest}`,
  publication_authority: { source_run_id: 'r9', graph_id: graphID, graph_revision: 4, plan_revision: 1, plan_hash: 'h',
    commit_sha: 'abc', by: 'alex', at: '2026-11-17T09:00:00Z', attempt: 1 },
  pull_request_external_state: { number: pullRequest, state: merged ? 'closed' : 'open', draft: false, merged,
    head_sha: 'abc', observed_at: '2026-12-08T11:00:00Z' } });
const revision = (number: number, statement: string) => ({ revision: number, statement, status: 'confirmed',
  by: 'client', at: now, acceptance_criteria: [`${statement} within two seconds`] });
const story = { id: storyID, product_id: productID, title: 'Checkout story', created_at: now, updated_at: now,
  entries: [],
  requirements: [{ id: 'req-1', kind: 'functional', sources: [], effective_revision: 2,
    revisions: [revision(1, 'Show the catalog'), revision(2, 'Show the catalog with stock')] }] };

async function routeSession(page: Page, items: unknown[]) {
  await page.clock.install({ time: new Date(now) });
  await page.route('**/api/v1/**', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/auth/session', (route) =>
    route.fulfill(json({ authenticated: true, local: true, login: 'E2E' })));
  await page.route('**/api/v1/products', (route) => route.fulfill(json([{ id: productID, name: 'Shop', description: '',
    repository_ids: [], created_at: now, updated_at: now }])));
  await page.route('**/api/v1/objectives', (route) => route.fulfill(json(items)));
}

async function routeLive(page: Page, storyStatus = 200) {
  await routeSession(page, objectives);
  const routes: [string, unknown][] = [
    [`objectives/${catalogID}/plans`, [plan(catalogID, 'g1')]],
    [`objectives/${paymentsID}/plans`, [plan(paymentsID, 'g2')]],
    [`objectives/${shippingID}/plans`, [plan(shippingID, 'g3')]],
    [`objectives/${gatewayID}/plans`, [plan(gatewayID, 'g4')]],
    ['work-graphs/g1', graph('g1', catalogID, 'Catalog', 50)],
    ['work-graphs/g2', graph('g2', paymentsID, 'Payments', 51)],
    ['work-graphs/g1/report', report('g1', catalogID, 'Catalog', 50, true)],
    ['work-graphs/g2/report', report('g2', paymentsID, 'Payments', 51, false)]];
  for (const [path, body] of routes) await page.route(`**/api/v1/${path}`, (route) => route.fulfill(json(body)));
  for (const path of [`objectives/${callbackID}/plans`, 'work-graphs/g3', `stories/${forbiddenStoryID}`]) {
    await page.route(`**/api/v1/${path}`, (route) => route.fulfill(forbidden));
  }
  for (const path of [`stories/${missingStoryID}`, 'work-graphs/g4']) {
    await page.route(`**/api/v1/${path}`, (route) => route.fulfill({ status: 404, body: 'not found' }));
  }
  await page.route(`**/api/v1/stories/${storyID}`, (route) => storyStatus === 200 ? route.fulfill(json(story))
    : route.fulfill({ status: storyStatus, body: 'story store unavailable' }));
}

const open = (page: Page, id = parentID) => page.goto(`/?mode=live&objective=${id}#objectives`);
const showTab = (page: Page, name: string) =>
  page.getByRole('tablist', { name: 'Objective details' }).getByRole('tab', { name, exact: true }).click();
// The forbidden Task plans and the forbidden descendant WorkGraph; the WorkGraph that no longer exists.
const hiddenNote = '2 records not visible to you';
const missingNote = '1 record no longer exists';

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
    const forbiddenStory = requirements.getByRole('listitem').filter({ hasText: 'Story not visible to you' });
    await expect(forbiddenStory).toHaveCount(1);
    await expect(forbiddenStory).not.toContainText('pinned revision');
    await expect(requirements.getByRole('listitem').filter({ hasText: 'Story no longer exists' })).toHaveCount(1);
    await expect(page.getByRole('link', { name: '#50' }).first())
      .toHaveAttribute('href', 'https://github.com/acme/shop/pull/50');
    await expect(page.getByText('Unavailable: the control plane does not record')).toHaveCount(0);
    await expect(page.getByText('Could not load recorded evidence')).toHaveCount(0);
    await expect(page.locator('.objective-overview-card').filter({ hasText: 'Blockers' }))
      .toContainText('No open dependency blocks this item.');
    const milestones = page.locator('.objective-milestones-card');
    await expect(milestones).toContainText('6 of 6 Tasks completed');
    await expect(milestones).toContainText('Finished Nov 18, 2026');
    await expect(milestones).toContainText('Finish dates leave out 1 WorkGraph not visible to you.');
    await expect(milestones).toContainText('Finish dates leave out 1 WorkGraph that no longer exists.');
    await expect(page.locator('.objective-capacity')).toContainText('completed counts items accepted or merged');
    await expect(page.locator('.objective-capacity .recharts-surface').first()).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath('overview.png'), fullPage: true });

    await showTab(page, 'Related PRs');
    const pullRequests = page.getByRole('tabpanel', { name: 'Related pull requests' });
    await expect(pullRequests.getByRole('link', { name: '#50' })).toBeVisible();
    await expect(pullRequests).toContainText('Merged · merged by sam on Nov 19, 2026');
    await expect(pullRequests.getByRole('link', { name: '#51' }))
      .toHaveAttribute('href', 'https://github.com/acme/shop/pull/51');
    await expect(pullRequests).toContainText('Open · observed on GitHub');
    await expect(pullRequests).toContainText(hiddenNote);
    await expect(pullRequests).toContainText(missingNote);

    await showTab(page, 'Activity');
    const activity = page.getByRole('tabpanel', { name: 'Activity' });
    await expect(activity).toContainText('alex accepted Catalog');
    await expect(activity).toContainText('sam merged #50 for Catalog');
    await expect(activity).toContainText('alex authorized publication for Payments');
    await expect(activity).toContainText('Reviewer raised a minor finding on Payments: Rename a helper');
    await expect(activity).toContainText('alex approved plan revision 1 for Catalog');
    await expect(activity.locator('time').first()).toHaveAttribute('datetime', '2026-11-20T10:00:00Z');
    await expect(activity).toContainText(hiddenNote);
    await expect(activity).toContainText(missingNote);

    await showTab(page, 'Plan');
    const plans = page.getByRole('region', { name: 'Plans and WorkGraphs' });
    await expect(plans).toContainText('Payments: plan revision 1 approved by alex · WorkGraph completed · '
      + 'started Nov 10, 2026 · finished Nov 18, 2026');
    await expect(plans)
      .toContainText('Make payment callback and inventory update recoverable: plan not visible to you');
    await expect(plans).toContainText('Reject checkout when the shipping quote fails for any courier: plan revision 1 '
      + 'approved by alex · WorkGraph not visible to you');
    await expect(plans).toContainText('Take the gateway lock before reserving stock for an order: plan revision 1 '
      + 'approved by alex · WorkGraph no longer exists');
    await expect(plans).toContainText(hiddenNote);
    await expect(plans).toContainText(missingNote);

    await showTab(page, 'Milestones');
    await expect(page.getByRole('tabpanel'))
      .toContainText('None recorded: the control plane has no milestone records for objectives.');

    await showTab(page, 'Structure');
    const accept = page.getByRole('button', { name: 'Accept Ceramics shop' });
    // A person scrolls with the wheel; a programmatic scroll would also reach content an overflow: hidden panel clips.
    const region = (await page.getByRole('region', { name: 'Structure' }).boundingBox())!;
    await page.mouse.move(region.x + region.width / 2, region.y + 20);
    for (let step = 0; step < 6; step++) await page.mouse.wheel(0, 300);
    await expect(accept).toBeInViewport({ ratio: 1 });
    const box = (await accept.boundingBox())!;
    const covered = await page.evaluate(({ x, y }) =>
      !document.elementFromPoint(x, y)?.closest('button[aria-label="Accept Ceramics shop"]'),
    { x: box.x + box.width / 2, y: box.y + box.height / 2 });
    expect(covered).toBe(false);
    await expect(page.getByRole('checkbox', { name: /I attest to the manual evidence/ })).toBeInViewport({ ratio: 1 });
    await page.getByRole('textbox', { name: 'Acceptance evidence for Ceramics shop' })
      .fill('Checked both Tasks on staging.');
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

test('Live objective with nothing recorded says each evidence section is empty', async ({ page }) => {
  await routeSession(page, [item(parentID, 'Ceramics shop', { kind: 'objective', parent_id: '' })]);
  await page.setViewportSize({ width: 1672, height: 941 });
  await open(page);
  const card = (heading: string) => page.locator('.objective-overview-card').filter({ hasText: heading });
  await expect(card('Acceptance Criteria'))
    .toContainText('No story requirements are linked to this item or its descendants.');
  await expect(card('Related PRs'))
    .toContainText('No pull request has been published for this item or its descendants.');
  await expect(card('Activity Feed')).toContainText('No plan, WorkGraph, merge or acceptance is recorded yet.');
  await expect(page.getByText('not visible to you')).toHaveCount(0);
  await showTab(page, 'Related PRs');
  await expect(page.getByRole('tabpanel'))
    .toContainText('No pull request has been published for this item or its descendants.');
  await showTab(page, 'Activity');
  await expect(page.getByRole('tabpanel')).toContainText('No plan, WorkGraph, merge or acceptance is recorded yet.');
  await showTab(page, 'Plan');
  await expect(page.getByRole('region', { name: 'Plans and WorkGraphs' }))
    .toContainText('Ceramics shop: no plan proposed');
});

test('Live related PRs only says records are hidden when every PR-bearing record is forbidden', async ({ page }) => {
  await routeSession(page, [item(parentID, 'Ceramics shop', { kind: 'objective', parent_id: '' }),
    item(catalogID, 'Catalog', {})]);
  await page.route(`**/api/v1/objectives/${catalogID}/plans`, (route) => route.fulfill(json([plan(catalogID, 'g1')])));
  await page.route('**/api/v1/work-graphs/g1', (route) => route.fulfill(forbidden));
  await page.setViewportSize({ width: 1672, height: 941 });
  await open(page);
  await showTab(page, 'Related PRs');
  const pullRequests = page.getByRole('tabpanel', { name: 'Related pull requests' });
  await expect(pullRequests).toContainText('1 record not visible to you');
  await expect(pullRequests).not.toContainText('No pull request has been published');
});

test('Live evidence is an error with Retry when no item\'s plans can be read', async ({ page }) => {
  await routeSession(page, [item(parentID, 'Ceramics shop', { kind: 'objective', parent_id: '' }),
    item(catalogID, 'Catalog', { due_date: '2026-12-20' })]);
  await page.route('**/api/v1/objectives/*/plans', (route) => route.fulfill(forbidden));
  await page.setViewportSize({ width: 1672, height: 941 });
  await open(page);
  await showTab(page, 'Plan');
  const failure = page.getByRole('region', { name: 'Plans and WorkGraphs' }).getByRole('alert');
  await expect(failure).toContainText("None of these items' plans could be read.");
  await expect(failure.getByRole('button', { name: 'Retry' })).toBeVisible();
  // Milestone Progress (hidden while the Plan tab shows its work panel) shows the same failure, not due dates.
  await showTab(page, 'Overview');
  const milestones = page.locator('.objective-milestones-card');
  await expect(milestones.getByRole('alert')).toContainText("None of these items' plans could be read.");
  await expect(milestones.getByRole('alert').getByRole('button', { name: 'Retry' })).toBeVisible();
  await expect(milestones.locator('.objective-milestones-list')).toHaveCount(0);
});

test('Live milestone progress says it is loading until the evidence arrives', async ({ page }) => {
  await routeSession(page, objectives);
  // Plans never answer, so the evidence stays loading.
  await page.route('**/api/v1/objectives/*/plans', () => undefined);
  await page.setViewportSize({ width: 1672, height: 941 });
  await open(page);
  await expect(page.locator('.objective-milestones-card').getByRole('status'))
    .toHaveText('Loading recorded evidence…');
});

test('Live blocker card says unavailable when a dependency is not visible', async ({ page }) => {
  await routeLive(page);
  await page.setViewportSize({ width: 1672, height: 941 });
  await open(page, paymentsID);
  await expect(page.locator('.objective-overview-card').filter({ hasText: 'Blockers' }))
    .toContainText('Unavailable: a dependency of this item is not visible to you, so its state was not read.');
});

test('Mock objective detail reads no evidence from the control plane', async ({ page }) => {
  const evidenceRequests: string[] = [];
  page.on('request', (request) => {
    if (/\/api\/v1\/(objectives\/[^/]+\/plans|work-graphs|stories)/.test(request.url())) {
      evidenceRequests.push(request.url());
    }
  });
  // Signed out on a local address is Mock, as in objectives-views.spec.ts.
  await page.route('**/api/v1/auth/session',
    (route) => route.fulfill({ status: 401, body: 'authentication required' }));
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto(`http://127.0.0.1:${dashboardPort}/#objectives`);
  await expect(page.getByRole('tablist', { name: 'Objective details' })).toBeVisible();
  for (const name of ['Overview', 'Plan', 'Milestones', 'Related PRs', 'Activity']) await showTab(page, name);
  await expect(page.getByRole('tablist', { name: 'Objective details' }).getByRole('tab', { name: 'Activity' }))
    .toHaveAttribute('aria-selected', 'true');
  expect(evidenceRequests).toEqual([]);
});
