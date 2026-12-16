import { expect, test, type Page } from '@playwright/test';

// #276: the delivery report shows worker-measured time by stage, its coverage, and says Unknown when nothing reported.
const now = new Date().toISOString();
const objectiveID = '11'.repeat(16);
const graphID = '22'.repeat(16);
const projectID = 'ef'.repeat(16);
const json = (body: unknown, status = 200) => ({ status, contentType: 'application/json', body: JSON.stringify(body) });

const objective = { id: objectiveID, title: 'Ship usage export', description: 'Export usage as CSV.', owner: 'Alex Chen',
  product: 'Core Product', product_id: '44'.repeat(16), status: 'in_progress', progress: 10, due_date: '', created_at: now,
  updated_at: now };
const units = [{ key: 'api', kind: 'produce', title: 'API', instructions: '', acceptance: [], depends_on: [], capabilities: [],
  agent_id: 'aa'.repeat(16) }];
const graph = { id: graphID, objective_id: objectiveID, objective_title: objective.title, plan_revision: 1, revision: 3,
  status: 'completed', project_id: projectID, project_name: 'platform', base_branch: 'main', max_parallel: 1, created_at: now,
  updated_at: now, messages: [], units: [{ ...units[0], state: 'completed', run_ids: ['33'.repeat(16)] }] };
const plan = { objective_id: objectiveID, revision: 1, status: 'approved', project_id: projectID, summary: 'One producer.',
  max_parallel: 1, units, graph_id: graphID, created_at: now, approved_by: 'local operator' };
const baseMeasurements = { unit_count: 1, run_count: 1, attempt_count: 2, failed_attempts: 0, review_rounds: 0, findings: 0,
  remediation_passes: 0, decisions_requested: 0, decisions_resolved: 0, human_actions: 1, human_actions_complete: false,
  max_concurrency: 1, runs_with_usage: 0, runs_with_cost: 0 };

async function openReport(page: Page, measurements: Record<string, unknown>, units: unknown[] = []) {
  await page.route('**/api/v1/**', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill(json({ authenticated: true, local: true, login: 'E2E' })));
  await page.route('**/healthz', (route) => route.fulfill(json({ status: 'ok' })));
  await page.route('**/api/v1/objectives', (route) => route.fulfill(json([objective])));
  await page.route('**/api/v1/work-graphs', (route) => route.fulfill(json([graph])));
  await page.route(`**/api/v1/objectives/${objectiveID}/plans`, (route) => route.fulfill(json([plan])));
  await page.route(`**/api/v1/work-graphs/${graphID}/report`, (route) => route.fulfill(json({
    graph_id: graphID, graph_revision: 3, objective_id: objectiveID, objective_title: objective.title, plan_revision: 1,
    status: 'completed', units, handoffs: [], decisions: [], outstanding_steps: [],
    measurements: { ...baseMeasurements, ...measurements } })));
  await page.goto(`/?mode=live&objective=${objectiveID}#objectives`);
  await page.getByRole('tab', { name: 'Plan', exact: true }).click();
  const report = page.getByRole('region', { name: 'Objective delivery report' });
  await report.getByRole('button', { name: 'View delivery report' }).click();
  return report;
}

for (const viewport of [{ name: 'desktop', width: 1672, height: 941 }, { name: 'mobile', width: 390, height: 844 }]) {
  test(`delivery report shows measured time by stage longest first (${viewport.name})`, async ({ page }) => {
    await page.setViewportSize(viewport);
    const report = await openReport(page, { stage_seconds: { queue_wait: 3.2, provider_execution: 41.6, verification: 6.4 },
      attempts_with_phases: 1, unknown: ['supervision_minutes', 'attempt_phase_seconds_for_some_attempts'] });
    await expect(report).toContainText(
      'provider execution 42 s · verification 6 s · queue wait 3 s · phases reported on 1 attempts');
    await expect(report).toContainText('time by stage for some attempts');
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  });
}

test('delivery report says time by stage is unknown when no attempt reported phases', async ({ page }) => {
  const report = await openReport(page, { attempts_with_phases: 0, unknown: ['attempt_phase_seconds'] });
  await expect(report.getByRole('term').filter({ hasText: /^Time by stage$/ })).toBeVisible();
  await expect(report.getByRole('definition').filter({ hasText: /^Unknown$/ }).first()).toBeVisible();
  await expect(report).toContainText('Unknown or incomplete: time by stage');
});

// #873: each run row shows where its verification ran and the policy that chose it.
test('delivery report shows the verification environment of each run', async ({ page }) => {
  const report = await openReport(page, { attempts_with_phases: 0, unknown: ['attempt_phase_seconds'] }, [{
    key: 'integrate', kind: 'integrate', agent_name: '', state: 'completed', run_ids: ['55'.repeat(16)], attempts: 1,
    providers: ['zenchron-merge'], executions: [{ run_id: '55'.repeat(16), updated_at: now, status: 'succeeded', attempts: 1,
      verification: 'passed', verification_environment: { kind: 'isolated_vm', platform: 'darwin/arm64',
        image: 'zenchron-verify-3', cpus: 2, memory_mib: 2048 }, verification_policy: 'repository isolated_vm' }] }]);
  await expect(report.locator('.objective-delivery-run')).toContainText(
    'Verification ran in an isolated VM · zenchron-verify-3 · 2 CPUs, 2048 MiB · darwin/arm64 · policy: repository isolated_vm');
});

// #873 check groups: a run whose groups ran on the host and in the VM says so.
test('delivery report shows a mixed host and VM verification', async ({ page }) => {
  const report = await openReport(page, { attempts_with_phases: 0, unknown: ['attempt_phase_seconds'] }, [{
    key: 'integrate', kind: 'integrate', agent_name: '', state: 'completed', run_ids: ['66'.repeat(16)], attempts: 1,
    providers: ['zenchron-merge'], executions: [{ run_id: '66'.repeat(16), updated_at: now, status: 'succeeded', attempts: 1,
      verification: 'passed', verification_environment: { kind: 'mixed', platform: 'darwin/arm64',
        image: 'zenchron-verify-3', cpus: 2, memory_mib: 2048, host_groups: ['lint', 'unit'], vm_groups: ['journey'] } }] }]);
  await expect(report.locator('.objective-delivery-run')).toContainText(
    'Verification ran on the host, confined, and in an isolated VM · zenchron-verify-3 · darwin/arm64'
    + ' · host: lint, unit · VM: journey');
});

// #1024: an integrate run's row states its risk domains and the mutation guard outcome for its candidate.
test('delivery report shows the risk domains and mutation guard of a run', async ({ page }) => {
  const report = await openReport(page, { attempts_with_phases: 0, unknown: ['attempt_phase_seconds'] }, [{
    key: 'integrate', kind: 'integrate', agent_name: '', state: 'completed', run_ids: ['77'.repeat(16)], attempts: 1,
    providers: ['zenchron-merge'], executions: [{ run_id: '77'.repeat(16), updated_at: now, status: 'succeeded', attempts: 1,
      verification: 'failed', candidate_commit: 'c'.repeat(40), risk_verification: { commit: 'c'.repeat(40), guard: 'survived',
        reason: 'Verification passed with the if guard at internal/auth/session.go:42 inverted.',
        domains: [{ name: 'security', path: 'internal/auth/session.go' }],
        mutants: [{ file: 'internal/auth/session.go', line: 42, killed: false }] } }] }]);
  await expect(report.locator('.objective-delivery-run')).toContainText('Risk: security · mutation guard survived 0 of 1 · '
    + 'Verification passed with the if guard at internal/auth/session.go:42 inverted.');
});

// #54: a review reused for an identical integrated tree is counted apart from the review runs.
test('delivery report counts a reused review separately from review runs', async ({ page }) => {
  const report = await openReport(page, { review_rounds: 1, reused_reviews: 1, attempts_with_phases: 0,
    unknown: ['attempt_phase_seconds'] });
  await expect(report.getByRole('definition').filter({ hasText: /^1 \(\+1 reused for an identical tree\) \/ 0 \/ 0$/ })).toBeVisible();
});
