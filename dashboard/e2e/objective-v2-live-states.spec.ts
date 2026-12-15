import { expect, test, type Locator, type Page } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;
test.use({ baseURL: `http://127.0.0.1:${dashboardPort}`, locale: 'en-US', timezoneId: 'UTC' });

const productID = 'c'.repeat(32);
const now = '2026-01-15T12:00:00Z';
const json = (body: unknown, status = 200) => ({ status, contentType: 'application/json', body: JSON.stringify(body) });

// #594: Live empty and error states of the Objective v2 screens, from deterministic fixtures.
for (const viewport of [{ width: 1672, height: 941 }, { width: 390, height: 844 }]) {
  test(`Live objective tree empty state at ${viewport.width}`, async ({ page }) => {
    await page.clock.install({ time: new Date(now) });
    await page.route('**/api/v1/**', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: '[]' }));
    await page.route('**/api/v1/auth/session', (route) => route.fulfill({ status: 200, contentType: 'application/json',
      body: JSON.stringify({ authenticated: true, local: true, login: 'E2E' }) }));
    await page.setViewportSize(viewport);
    await page.goto('/?mode=live#objectives');
    await page.getByRole('group', { name: 'Objective views' }).getByRole('button', { name: 'Tree' }).click();
    const empty = page.getByText('No objectives match these filters.');
    await expect(empty).toBeVisible();
    await empty.scrollIntoViewIfNeeded();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await expect(page).toHaveScreenshot(`objective-tree-live-empty-${viewport.width}.png`, { animations: 'disabled' });
  });

  test(`Live stories load failure at ${viewport.width}`, async ({ page }) => {
    await page.clock.install({ time: new Date(now) });
    await page.route('**/api/v1/**', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: '[]' }));
    await page.route('**/api/v1/auth/session', (route) => route.fulfill({ status: 200, contentType: 'application/json',
      body: JSON.stringify({ authenticated: true, local: true, login: 'E2E' }) }));
    await page.route('**/api/v1/products', (route) => route.fulfill({ status: 200, contentType: 'application/json',
      body: JSON.stringify([{ id: productID, name: 'Shop', description: '', repository_ids: [], created_at: now, updated_at: now }]) }));
    await page.route(`**/api/v1/products/${productID}/stories`, (route) => route.fulfill({ status: 500, body: 'unavailable' }));
    await page.setViewportSize(viewport);
    await page.goto(`/?mode=live&product=${productID}#workspace`);
    await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Stories' }).click();
    const alert = page.getByRole('alert').filter({ hasText: 'Could not load stories.' });
    await expect(alert).toBeVisible();
    await expect(alert.getByRole('button', { name: 'Retry' })).toBeVisible();
    await expect(alert.getByText('Could not load stories.')).toHaveCSS('color', 'rgb(241, 138, 158)');
    await alert.scrollIntoViewIfNeeded();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await expect(page).toHaveScreenshot(`stories-live-error-${viewport.width}.png`, { animations: 'disabled' });
  });

  test(`Live stories loading state at ${viewport.width}`, async ({ page }) => {
    await page.clock.install({ time: new Date(now) });
    await page.route('**/api/v1/**', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: '[]' }));
    await page.route('**/api/v1/auth/session', (route) => route.fulfill({ status: 200, contentType: 'application/json',
      body: JSON.stringify({ authenticated: true, local: true, login: 'E2E' }) }));
    await page.route('**/api/v1/products', (route) => route.fulfill({ status: 200, contentType: 'application/json',
      body: JSON.stringify([{ id: productID, name: 'Shop', description: '', repository_ids: [], created_at: now, updated_at: now }]) }));
    // The stories request is never answered, so the loading state stays on screen.
    await page.route(`**/api/v1/products/${productID}/stories`, () => undefined);
    await page.setViewportSize(viewport);
    await page.goto(`/?mode=live&product=${productID}#workspace`);
    await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Stories' }).click();
    const loading = page.getByText(/Loading stories/);
    await expect(loading).toBeVisible();
    // #631: the Delivery Metrics caption is not cut off at 390, and at 1672 Stories sits beside the product list.
    const caption = await page.getByText('Observed feature PR links').boundingBox();
    const metric = await page.getByText('Delivery Metrics', { exact: true }).locator('xpath=ancestor::div[contains(@class, "shared-metric-card")]').boundingBox();
    expect(caption!.x + caption!.width).toBeLessThanOrEqual(metric!.x + metric!.width);
    if (viewport.width > 1050) {
      const directory = await page.getByRole('complementary', { name: 'Product workspaces' }).boundingBox();
      expect((await loading.boundingBox())!.x).toBeGreaterThan(directory!.x + directory!.width);
    }
    await loading.scrollIntoViewIfNeeded();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await expect(page).toHaveScreenshot(`stories-live-loading-${viewport.width}.png`, { animations: 'disabled' });
  });

  test(`Live objective tree loading state at ${viewport.width}`, async ({ page }) => {
    await page.clock.install({ time: new Date(now) });
    await page.route('**/api/v1/**', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: '[]' }));
    await page.route('**/api/v1/auth/session', (route) => route.fulfill({ status: 200, contentType: 'application/json',
      body: JSON.stringify({ authenticated: true, local: true, login: 'E2E' }) }));
    // The objectives request is never answered, so the loading state stays on screen.
    await page.route('**/api/v1/objectives', () => undefined);
    await page.setViewportSize(viewport);
    await page.goto('/?mode=live#objectives');
    await page.getByRole('group', { name: 'Objective views' }).getByRole('button', { name: 'Tree' }).click();
    const loading = page.getByText(/Loading objectives/).first();
    await expect(loading).toBeVisible();
    // Loading is not a failure: it must not use the error colour (screenshot tolerance does not catch a recolour).
    await expect(page.locator('.objective-grid-wrap [role="status"]')).not.toHaveCSS('color', 'rgb(237, 128, 150)');
    await expect(page.locator('.objective-detail-empty').getByRole('button', { name: 'Create objective' })).toHaveCount(0);
    await loading.scrollIntoViewIfNeeded();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await expect(page).toHaveScreenshot(`objective-tree-live-loading-${viewport.width}.png`, { animations: 'disabled' });
  });

}


// The phone Agents page is a separate run and review dashboard without the profile list, so this state is desktop-only.
test('Live agents loading state at 1672', async ({ page }) => {
  await page.clock.install({ time: new Date(now) });
  await page.route('**/api/v1/**', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: '[]' }));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({ status: 200, contentType: 'application/json',
    body: JSON.stringify({ authenticated: true, local: true, login: 'E2E' }) }));
  // The profiles request is never answered, so the loading state stays on screen.
  await page.route('**/api/v1/agents', () => undefined);
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#agents');
  const loading = page.getByRole('status').filter({ hasText: 'Loading agent profiles' });
  await expect(loading).toBeVisible();
  await loading.scrollIntoViewIfNeeded();
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  await expect(page).toHaveScreenshot('agents-live-loading-1672.png', { animations: 'disabled' });
});

// #594 / #277: Live Product Workspace objective states, each from intercepted API responses.
const itemID = 'd'.repeat(32);
const otherID = 'e'.repeat(32);
const graphID = 'f'.repeat(32);
const workItem = { id: itemID, title: 'Checkout payments', description: 'Take card payments at checkout.', owner: 'Alex Chen',
  product: 'Shop', product_id: productID, status: 'in_progress', progress: 40, due_date: '', created_at: now, updated_at: now,
  kind: 'task', parent_id: '', revision: 3, depends_on: [], blocked_by: [] };
const catalog = { ...workItem, id: otherID, title: 'Product catalog', status: 'at_risk' };
const delivery = { run_id: '1'.repeat(32), graph_id: graphID, pull_request_url: 'https://github.com/acme/shop/pull/42',
  merge_commit: 'abcdef1234567890', merged_by: 'alex', merged_at: now, recorded_at: now };
const graphUnit = (key: string, kind: string, state: string, extra = {}) => ({ key, kind, title: key, instructions: '',
  acceptance: [], depends_on: [], capabilities: [], agent_name: kind === 'integrate' ? '' : 'Codex engineer', state, run_ids: [],
  ...extra });
const graphFor = (status: string, messages: unknown[] = [], plan_revision = 1) => ({ id: graphID, objective_id: itemID,
  objective_title: workItem.title, plan_revision, revision: 5, status, project_name: 'shop', base_branch: 'main', max_parallel: 2,
  created_at: now, updated_at: now, messages, units: [
    graphUnit('payments', 'produce', status === 'completed' ? 'completed' : 'blocked',
      status === 'completed' ? {} : { reason: 'Waiting for a decision from a person.' }),
    graphUnit('integrate', 'integrate', status === 'completed' ? 'completed' : 'waiting',
      status === 'completed' ? { pull_request_url: delivery.pull_request_url } : {}),
  ] });
const planFor = (revision: number, status: string) => ({ objective_id: itemID, revision, status, project_id: 'r'.repeat(32),
  summary: 'One producer, then integrate.', max_parallel: 2, units: [], graph_id: revision === 1 ? graphID : undefined,
  created_at: now, approved_by: 'alex' });
const reportFor = (graphStatus: string, planStatus: string) => ({ graph_id: graphID, graph_revision: 5, objective_id: itemID,
  objective_title: workItem.title, plan_revision: 1, status: graphStatus,
  approved_plan: { revision: 1, status: planStatus, hash: 'h1', summary: 'One producer, then integrate.', approved_by: 'alex',
    approved_at: now },
  units: [{ key: 'payments', kind: 'produce', agent_name: 'Codex engineer', state: 'completed', run_ids: [], attempts: 1,
    providers: ['codex-cli'], executions: [] }],
  handoffs: [], decisions: [], outstanding_steps: [],
  measurements: { unit_count: 2, run_count: 1, attempt_count: 1, failed_attempts: 0, review_rounds: 0, findings: 0,
    remediation_passes: 0, decisions_requested: 0, decisions_resolved: 0, human_actions: 1, human_actions_complete: true,
    max_concurrency: 1, runs_with_usage: 0, runs_with_cost: 0, unknown: [] },
  pull_request_url: delivery.pull_request_url,
  criteria: [{ unit: 'payments', criterion: 'Card payments succeed', status: planStatus === 'superseded' ? 'outstanding' : 'evidenced',
    owner: 'payments', evidence: planStatus === 'superseded' ? []
      : [{ kind: 'zenchron_verified', result: 'go test ./payments passed', source: 'worker' }] }] });

/** A signed-in Live dashboard whose API answers with the given objective-page state. */
async function routeLive(page: Page, state: { objectives?: unknown[]; objectivesStatus?: number; graphs?: unknown[];
  plans?: unknown[]; report?: unknown }) {
  await page.clock.install({ time: new Date(now) });
  await page.route('**/api/v1/**', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill(json({ authenticated: true, local: true, login: 'E2E' })));
  await page.route('**/api/v1/products', (route) => route.fulfill(json([{ id: productID, name: 'Shop', description: '',
    repository_ids: [], created_at: now, updated_at: now }])));
  await page.route('**/api/v1/objectives', (route) => state.objectivesStatus
    ? route.fulfill({ status: state.objectivesStatus, body: 'invalid request origin' }) : route.fulfill(json(state.objectives ?? [])));
  await page.route('**/api/v1/work-graphs', (route) => route.fulfill(json(state.graphs ?? [])));
  await page.route(`**/api/v1/objectives/${itemID}/plans`, (route) => route.fulfill(json(state.plans ?? [])));
  await page.route(`**/api/v1/work-graphs/${graphID}/report`, (route) => route.fulfill(json(state.report ?? {})));
}

async function expectStableCapture(page: Page, target: Locator, name: string) {
  // The detail panel's recorded-evidence cards settle asynchronously and change height; scroll only after they have.
  await expect(page.getByText('Loading recorded evidence…')).toHaveCount(0);
  await target.scrollIntoViewIfNeeded();
  // Capture only once layout and scroll position hold still across consecutive frames.
  await expect.poll(() => page.evaluate(() => new Promise<boolean>((resolve) => {
    const before = [window.scrollY, document.documentElement.scrollHeight].join();
    requestAnimationFrame(() => requestAnimationFrame(() =>
      resolve(before === [window.scrollY, document.documentElement.scrollHeight].join())));
  }))).toBe(true);
  // Start every capture from the same scroll origin so scrollIntoViewIfNeeded lands deterministically.
  await page.evaluate(() => {
    window.scrollTo(0, 0);
    for (const element of document.querySelectorAll<HTMLElement>('*')) if (element.scrollTop) element.scrollTop = 0;
  });
  await target.scrollIntoViewIfNeeded();
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  await expect(page).toHaveScreenshot(name, { animations: 'disabled' });
}

for (const viewport of [{ width: 1672, height: 941 }, { width: 390, height: 844 }]) {
  test(`Live objectives authorization denied at ${viewport.width}`, async ({ page }) => {
    await routeLive(page, { objectivesStatus: 403 });
    await page.setViewportSize(viewport);
    await page.goto('/?mode=live#objectives');
    const denied = page.getByRole('alert').filter({ hasText: "You don't have access to these objectives." });
    await expect(denied).toContainText('ask an administrator');
    await expect(page.getByText('Could not load objectives.')).toHaveCount(0);
    await expect(page.getByRole('button', { name: /Retry/ })).toHaveCount(0);
    // The capacity card mirrors the refused list; it never plots zeros as if the list were empty.
    await expect(page.locator('.objective-capacity'))
      .toContainText("Unavailable: you don't have access to these objectives.");
    await expect(page.locator('.objective-capacity-chart')).toHaveCount(0);
    await expect(page.locator('.objective-detail-empty').getByRole('button', { name: 'Create objective' })).toHaveCount(0);
    if (viewport.width === 390) {
      const message = await denied.getByText("You don't have access to these objectives.").boundingBox();
      const hint = await denied.getByText('ask an administrator', { exact: false }).boundingBox();
      expect(hint!.y).toBeGreaterThanOrEqual(message!.y + message!.height);
    }
    await expectStableCapture(page, denied, `objective-live-forbidden-${viewport.width}.png`);
  });

  test(`Live objective dependency blocked at ${viewport.width}`, async ({ page }) => {
    await routeLive(page, { objectives: [{ ...workItem, status: 'blocked', depends_on: [otherID], blocked_by: [otherID] }, catalog] });
    await page.setViewportSize(viewport);
    await page.goto(`/?mode=live&objective=${itemID}&tab=structure#objectives`);
    const structure = page.getByRole('region', { name: 'Structure' });
    await expect(structure.getByText('Blocked by', { exact: true })).toBeVisible();
    await expect(structure.getByRole('definition').filter({ hasText: /^Product catalog$/ })).toBeVisible();
    await expectStableCapture(page, structure, `objective-live-blocked-${viewport.width}.png`);
  });

  test(`Live work graph with contradictory findings awaiting a decision at ${viewport.width}`, async ({ page }) => {
    const finding = (id: string, from: string, title: string) => ({ id, type: 'finding', from, to: ['payments'], commit: 'a'.repeat(40),
      title, body: title, severity: 'high', created_at: now });
    const messages = [finding('m-1', 'review-security', 'Store the card token server-side'),
      finding('m-2', 'review-compliance', 'Never store the card token'),
      { id: 'm-3', type: 'decision_request', from: 'payments', body: 'The reviews disagree: store the card token or not?',
        notes: ['Store it', 'Do not store it'], created_at: now }];
    await routeLive(page, { objectives: [workItem], graphs: [graphFor('blocked', messages)], plans: [planFor(1, 'approved')] });
    await page.setViewportSize(viewport);
    await page.goto(`/?mode=live&objective=${itemID}&tab=plan#objectives`);
    // The single-graph read is not served here, so the evidence load fails; the Plan tab says so rather than
    // omitting the section.
    const taskPlans = page.getByRole('region', { name: 'Plans and WorkGraphs' });
    await expect(taskPlans.getByRole('alert')).toContainText('Could not load recorded evidence');
    await expect(taskPlans.getByRole('button', { name: 'Retry' })).toBeVisible();
    if (viewport.width === 390) {
      await page.getByRole('tablist', { name: 'Work graph sections' }).getByRole('tab', { name: /^Decisions/ }).click();
    }
    const decision = page.getByRole('form', { name: 'Decision for payments' });
    await expect(decision).toContainText('payments needs a decision');
    await expect(decision).toContainText('The reviews disagree: store the card token or not?');
    await expect(decision.getByRole('button', { name: 'Resolve decision' })).toBeVisible();
    await expectStableCapture(page, decision, `objective-live-decision-pending-${viewport.width}.png`);
  });

  test(`Live delivery report for a superseded plan at ${viewport.width}`, async ({ page }) => {
    await routeLive(page, { objectives: [workItem], graphs: [graphFor('completed')],
      plans: [planFor(2, 'approved'), planFor(1, 'superseded')], report: reportFor('completed', 'superseded') });
    await page.setViewportSize(viewport);
    await page.goto(`/?mode=live&objective=${itemID}&tab=plan&graph_id=${graphID}#objectives`);
    const report = page.getByRole('region', { name: 'Objective delivery report' });
    await report.getByRole('button', { name: 'View delivery report' }).click();
    await expect(report).toContainText('Approved plan revision 1 · superseded');
    await expect(report.getByRole('list', { name: 'Acceptance criteria evidence' })).toContainText('Card payments succeed · outstanding');
    await expectStableCapture(page, report.getByText(/Approved plan revision 1/), `objective-live-evidence-superseded-${viewport.width}.png`);
  });

  test(`Live GitHub issue synchronization conflict at ${viewport.width}`, async ({ page }) => {
    await routeLive(page, { objectives: [{ ...workItem, github_issue: { repository: 'acme/shop', number: 101,
      url: 'https://github.com/acme/shop/issues/101', title: 'Checkout payments', state: 'open', synced_at: now,
      created_by_zenchron: true, sync_state: 'conflict', conflict_at: now, github_title: 'Checkout payments (edited)',
      github_body: 'Card and wallet payments.' } }] });
    await page.setViewportSize(viewport);
    await page.goto(`/?mode=live&objective=${itemID}&tab=structure#objectives`);
    const structure = page.getByRole('region', { name: 'Structure' });
    const conflict = structure.getByRole('group', { name: 'GitHub issue text conflict' });
    await expect(conflict).toContainText('“Checkout payments” · Take card payments at checkout.');
    await expect(conflict).toContainText('“Checkout payments (edited)” · Card and wallet payments.');
    await expect(conflict.getByRole('button', { name: 'Keep GitHub version' })).toBeEnabled();
    await expect(conflict.getByRole('button', { name: 'Re-apply Zenchron version' })).toBeEnabled();
    await expect(structure.getByRole('link', { name: 'acme/shop#101' })).toBeVisible();
    for (const name of ['Keep GitHub version', 'Re-apply Zenchron version']) {
      const button = conflict.getByRole('button', { name });
      // Scrolling the button to the bottom edge, as keyboard focus and touch scrolling do, must keep it clear of the bottom nav.
      await button.evaluate((element) => element.scrollIntoView({ block: 'end' }));
      expect(await button.evaluate((element) => {
        const box = element.getBoundingClientRect();
        return box.top >= 0 && box.bottom <= window.innerHeight
          && element.contains(document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2));
      }), `${name} is fully in view and not covered`).toBe(true);
    }
    if (viewport.width === 390) {
      // #631 owner review: conflict and refresh actions are 44px touch targets on phones.
      for (const button of [conflict.getByRole('button', { name: 'Keep GitHub version' }),
        conflict.getByRole('button', { name: 'Re-apply Zenchron version' }),
        structure.getByRole('button', { name: 'Refresh GitHub issue acme/shop#101' })]) {
        expect((await button.boundingBox())!.height).toBeGreaterThanOrEqual(44);
      }
      const conflictBox = (await conflict.boundingBox())!;
      for (const name of ['Keep GitHub version', 'Re-apply Zenchron version']) {
        expect((await conflict.getByRole('button', { name }).boundingBox())!.width).toBeGreaterThan(conflictBox.width - 30);
      }
    }
    await expectStableCapture(page, conflict, `objective-live-issue-conflict-${viewport.width}.png`);
  });

  test(`Live delivery completed at ${viewport.width}`, async ({ page }) => {
    await routeLive(page, { objectives: [{ ...workItem, status: 'completed', progress: 100, delivery }],
      graphs: [graphFor('completed')], plans: [planFor(1, 'approved')], report: reportFor('completed', 'approved') });
    await page.setViewportSize(viewport);
    await page.goto(`/?mode=live&objective=${itemID}&tab=plan#objectives`);
    const report = page.getByRole('region', { name: 'Objective delivery report' });
    await report.getByRole('button', { name: 'View delivery report' }).click();
    await expect(report).toContainText('WorkGraph execution: completed');
    await expect(report.getByRole('link', { name: delivery.pull_request_url }).first()).toBeVisible();
    await expect(report.getByRole('list', { name: 'Acceptance criteria evidence' })).toContainText('Card payments succeed · evidenced');
    await expectStableCapture(page, report.getByText('WorkGraph execution: completed'), `objective-live-delivered-${viewport.width}.png`);
  });

  test(`Live delivery report finding evidence at ${viewport.width}`, async ({ page }) => {
    // #1022: each finding shows its evidence class apart from severity and blocking; criteria evidence shows its class.
    const base = reportFor('blocked', 'approved');
    const review = { key: 'check', kind: 'review', agent_name: 'Codex reviewer', state: 'failed', run_ids: ['c'.repeat(32)],
      attempts: 1, providers: ['codex-cli'], executions: [{ run_id: 'c'.repeat(32), status: 'failed', attempts: 1,
        review_outcome: 'provider_failure' }] };
    const report = { ...base, units: [...base.units, review], criteria: [{ ...base.criteria[0], evidence: [{ kind: 'zenchron_verified', result: 'passed',
      source: 'run 1', evidence_class: 'NOT_TESTED' }, { kind: 'same_profile_review', result: 'accept', source: 'review review-api (run 2)',
      evidence_class: 'UNVERIFIED' }] }], finding_evidence: [
      { message_id: 'f-1', lineage: 'f-1', origin: 'review', from: 'check', title: 'Header row is missing', severity: 'high',
        commit: '4'.repeat(40), subject: '5'.repeat(40), evidence_class: 'UNVERIFIED', basis: 'no finding evidence on 555555555555',
        blocking: true },
      { message_id: 'f-2', lineage: 'f-2', origin: 'verification', from: 'zenchron', title: 'Verification failed on your commit',
        severity: 'high', commit: '1'.repeat(40), subject: '1'.repeat(40), evidence_class: 'CONFIRMED',
        basis: `run ${'a'.repeat(32)} attempt 1 failed verification of 111111111111, output sha256 0123456789ab`, blocking: false },
      { message_id: 'f-3', lineage: 'f-3', origin: 'protocol_failure', from: 'zenchron',
        title: 'The attempt ended without an admissible result', commit: '2'.repeat(40), evidence_class: 'NOT_TESTED',
        basis: `run ${'b'.repeat(32)} attempt 2 ended without an admissible result`, blocking: false }] };
    await routeLive(page, { objectives: [workItem], graphs: [graphFor('blocked')], plans: [planFor(1, 'approved')], report });
    await page.setViewportSize(viewport);
    await page.goto(`/?mode=live&objective=${itemID}&tab=plan&graph_id=${graphID}#objectives`);
    const panel = page.getByRole('region', { name: 'Objective delivery report' });
    await panel.getByRole('button', { name: 'View delivery report' }).click();
    const findings = panel.getByRole('list', { name: 'Finding evidence' });
    await expect(findings.getByRole('listitem')).toHaveText([
      'Header row is missing · review · high · unverified · blocking · no finding evidence on 555555555555',
      /^Verification failed on your commit · verification · high · confirmed · not blocking · run a{32} attempt 1/,
      /^The attempt ended without an admissible result · protocol failure · no severity · not tested · not blocking/]);
    await expect(panel.getByRole('list', { name: 'Acceptance criteria evidence' }))
      .toContainText("Card payments succeed · evidenced · Zenchron verified: passed · evidence: not tested; review by the producer's own profile: accept · evidence: unverified");
    await expect(panel).toContainText('Review outcome: provider failure · no verdict');
    await expect(panel).not.toContainText('Review verdict:');
    await expect(page.getByText('Loading recorded evidence…')).toHaveCount(0);
    await findings.scrollIntoViewIfNeeded();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await page.screenshot({ path: test.info().outputPath(`finding-evidence-${viewport.width}.png`) });
  });

  test(`Live acceptance pending at ${viewport.width}`, async ({ page }) => {
    await routeLive(page, { objectives: [{ ...workItem, status: 'completed', progress: 100, delivery }] });
    await page.setViewportSize(viewport);
    await page.goto(`/?mode=live&objective=${itemID}&tab=structure#objectives`);
    const structure = page.getByRole('region', { name: 'Structure' });
    await expect(structure).toContainText('Merged abcdef1 by alex');
    await expect(structure).toContainText('Completed, not yet accepted');
    const evidence = structure.getByRole('textbox', { name: 'Acceptance evidence for Checkout payments' });
    await expect(evidence).toBeVisible();
    // #631: the evidence box stays inside the Structure card at 390 instead of being clipped.
    const [evidenceBox, structureBox] = [await evidence.boundingBox(), await structure.boundingBox()];
    expect(evidenceBox!.x + evidenceBox!.width).toBeLessThanOrEqual(structureBox!.x + structureBox!.width);
    const accept = structure.getByRole('button', { name: 'Accept Checkout payments' });
    await expect(accept).toBeDisabled();
    if (viewport.width === 390) {
      // #631 owner review: the evidence form and its action span the card, not the narrow value column.
      for (const box of [evidenceBox!, (await accept.boundingBox())!]) {
        expect(box.x).toBeLessThan(structureBox!.x + 30);
        expect(box.width).toBeGreaterThan(structureBox!.width - 60);
      }
      const check = structure.getByRole('button', { name: 'Run AI acceptance check' });
      expect((await check.boundingBox())!.height).toBeGreaterThanOrEqual(44);
    }
    await expectStableCapture(page, structure.getByText('Completed, not yet accepted'), `objective-live-acceptance-pending-${viewport.width}.png`);
  });

  test(`Live accepted at ${viewport.width}`, async ({ page }) => {
    await routeLive(page, { objectives: [{ ...workItem, status: 'completed', progress: 100, delivery, acceptance: {
      accepted_by: 'alex', accepted_at: now, revision: 3, evidence: 'Paid with a test card', basis: 'work_graphs', graph_ids: [graphID] } }] });
    await page.setViewportSize(viewport);
    await page.goto(`/?mode=live&objective=${itemID}&tab=structure#objectives`);
    const structure = page.getByRole('region', { name: 'Structure' });
    const accepted = structure.getByText(/^Accepted by alex on/);
    await expect(accepted).toContainText('revision 3 · 1 completed WorkGraph(s) · Paid with a test card');
    await expect(structure.getByRole('button', { name: 'Run AI acceptance check' })).toHaveCount(0);
    await expect(structure.getByRole('button', { name: 'Accept Checkout payments' })).toHaveCount(0);
    await expectStableCapture(page, accepted, `objective-live-accepted-${viewport.width}.png`);
  });
}
