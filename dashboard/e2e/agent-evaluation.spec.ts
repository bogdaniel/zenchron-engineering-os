import { expect, test, type Page } from '@playwright/test';

// #860: the Agents Evaluation tab shows recorded cohorts with denominators; unknown sums stay unknown.
const environment = (
  globalThis as typeof globalThis & { process?: { env?: Record<string, string | undefined> } }
).process?.env ?? {};
const localDashboardURL = `http://127.0.0.1:${Number(environment.ZENCHRON_E2E_DASHBOARD_PORT) || 4173}`;
const json = (body: unknown, status = 200) => ({ status, contentType: 'application/json', body: JSON.stringify(body) });
const viewports = [{ name: 'desktop', width: 1672, height: 941 }, { name: 'mobile', width: 390, height: 844 }];
const cohort = { provider: 'codex-cli', provider_version: 'codex-cli 0.173.0', model: '', role: 'producer',
  repository: 'github.com/acme/shop', runs: 3, evidence: 'insufficient', succeeded: 3, failed: 0, cancelled: 0,
  first_attempt_succeeded: 2, terminations: null, verification_passed: 3, verification_failed: 0, median_active_seconds: 0,
  input_tokens: 400000, output_tokens: 5000, runs_with_usage: 3, cost_usd: 0, runs_with_cost: 0, reviewed_units: 3,
  independently_accepted: 3, accepted_first_review: 2, review_findings: 1, later_findings: 0, remediation_passes: 1,
  review_verdicts: 0, review_accepts: 0, escaped_findings: 0, delivered_candidates: 2, attested_candidates: 1,
  escaped_defects: 0, escaped_defects_state: 'unknown' };

async function live(page: Page, evaluation: { status: number; body: unknown }) {
  await page.route('**/api/v1/**', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill(json({ authenticated: true, local: true, login: 'E2E' })));
  await page.route('**/api/v1/agents', (route) => route.fulfill(json([{ id: '01'.repeat(16), name: 'Codex engineer',
    description: '', provider: 'codex-cli', model: 'default', status: 'active', system_prompt: 'S.', goal_prompt: 'G.',
    tools: ['code.write'], version: 1, updated_at: new Date().toISOString() }])));
  await page.route('**/api/v1/agent-evaluations', (route) => route.fulfill(
    evaluation.status === 200 ? json(evaluation.body) : { status: evaluation.status, body: String(evaluation.body) }));
  await page.goto(`${localDashboardURL}/?mode=live#agents`);
  // On a phone, profile sections open from the summary's "Manage profiles" action.
  if ((page.viewportSize()?.width ?? 1672) < 700) await page.getByRole('button', { name: /Manage profiles/ }).click();
  await page.getByRole('tab', { name: 'Run History' }).click();
  return page.getByRole('region', { name: 'Agent evaluation' });
}

for (const viewport of viewports) {
  test(`Live evaluation shows cohorts with denominators and unknowns (${viewport.name})`, async ({ page }, testInfo) => {
    await page.setViewportSize(viewport);
    const panel = await live(page, { status: 200, body: { cohorts: [cohort, { ...cohort, provider: 'claude-code' }],
      unknown: ['escaped_defects_after_merge'] } });
    const cohorts = panel.getByRole('list', { name: 'Evaluation cohorts' }).getByRole('listitem');
    await expect(cohorts).toHaveCount(1);
    await expect(cohorts.first()).toContainText('producer · github.com/acme/shop');
    await expect(cohorts.first()).toContainText('codex-cli 0.173.0 · model unknown');
    await expect(cohorts.first()).toContainText('Evidence: insufficient (3 runs)');
    await expect(cohorts.first()).toContainText('2 of 3');
    // No run was timed, so the median is unknown rather than 0 s.
    await expect(cohorts.first()).toContainText('Median active timeunknown');
    await expect(cohorts.first()).not.toContainText('0 s');
    await expect(cohorts.first()).toContainText('3 of 3 units accepted');
    await expect(cohorts.first()).not.toContainText('codex-cli codex-cli');
    await expect(cohorts.first()).toContainText('unknown (1 of 2 delivered candidates attested)');
    await expect(cohorts.first()).toContainText('unknown (no run reported a cost)');
    await expect(cohorts.first()).not.toContainText('$0');
    await expect(panel).toContainText('Not measured: escaped defects after merge.');
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await panel.scrollIntoViewIfNeeded();
    await page.screenshot({ path: testInfo.outputPath(`agent-evaluation-${viewport.name}.png`) });
  });
}

test('Live evaluation shows an empty state', async ({ page }) => {
  const panel = await live(page, { status: 200, body: { cohorts: null, unknown: [] } });
  await expect(panel).toContainText('No settled runs of codex-cli are recorded in repositories you can read.');
});

test('Live evaluation shows a refused read as returned', async ({ page }) => {
  const panel = await live(page, { status: 403, body: 'forbidden' });
  await expect(panel.getByRole('alert')).toHaveText('Could not load evaluation: 403: forbidden');
});

test('Mock evaluation uses sample cohorts and never calls the API', async ({ page }) => {
  const calls: string[] = [];
  page.on('request', (request) => { if (request.url().includes('agent-evaluations')) calls.push(request.url()); });
  await page.goto(`${localDashboardURL}/?mode=mock#agents`);
  await page.getByRole('tab', { name: 'Run History' }).click();
  const panel = page.getByRole('region', { name: 'Agent evaluation' });
  await expect(panel.getByRole('listitem')).toHaveCount(2);
  await expect(panel).toContainText('verified zero over 8 delivered candidates');
  await expect(panel).toContainText('Evidence: insufficient (2 runs)');
  await expect(panel).toContainText('unknown (no run reported a cost)');
  expect(calls).toEqual([]);
});
