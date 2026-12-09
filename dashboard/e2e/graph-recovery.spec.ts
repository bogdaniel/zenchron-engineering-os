import { expect, test, type Page } from '@playwright/test';

const now = new Date().toISOString();
const objectiveID = '11'.repeat(16);
const graphID = '22'.repeat(16);
const writerID = 'aa'.repeat(16);
const reviewerID = 'bb'.repeat(16);
const projectID = 'ef'.repeat(16);
const workerID = 'cd'.repeat(16);
const apiRunID = '33'.repeat(16);
const json = (body: unknown, status = 200) => ({ status, contentType: 'application/json', body: JSON.stringify(body) });

const objective = { id: objectiveID, title: 'Ship usage export', description: 'Export usage as CSV.', owner: 'Alex Chen',
  product: 'Core Product', product_id: '44'.repeat(16), status: 'in_progress', progress: 10, due_date: '', created_at: now, updated_at: now };
const units = [
  { key: 'api', kind: 'produce', title: 'API', instructions: '', acceptance: [], depends_on: [], capabilities: [], agent_id: writerID },
  { key: 'review-api', kind: 'review', title: 'Review API', instructions: '', acceptance: [], depends_on: ['api'], capabilities: [],
    agent_id: reviewerID },
  { key: 'ui', kind: 'produce', title: 'UI', instructions: '', acceptance: [], depends_on: [], capabilities: [], agent_id: writerID },
  { key: 'integrate', kind: 'integrate', title: 'Combine', instructions: '', acceptance: [], depends_on: ['review-api', 'ui'],
    capabilities: [] },
];
const graph = { id: graphID, objective_id: objectiveID, objective_title: objective.title, plan_revision: 1, revision: 6,
  status: 'failed', project_id: projectID, project_name: 'platform', base_branch: 'main', max_parallel: 2, created_at: now,
  updated_at: now, messages: [], units: [
    { ...units[0], state: 'completed', run_ids: [apiRunID], candidate: 'a'.repeat(40) },
    { ...units[1], state: 'completed', run_ids: ['44'.repeat(16)], verdict: 'accept' },
    { ...units[2], state: 'failed', failure: 'provider crashed', run_ids: ['55'.repeat(16)] },
    { ...units[3], state: 'cancelled', run_ids: [] },
  ] };
const plan = { objective_id: objectiveID, revision: 1, status: 'approved', project_id: projectID, summary: 'Two producers.',
  max_parallel: 2, units, graph_id: graphID, created_at: now, approved_by: 'local operator' };
const recovery = { graph_id: graphID, project_id: projectID,
  plan: { summary: plan.summary, max_parallel: 2, units: [{ ...units[0], from_run: apiRunID }, ...units.slice(1)] },
  units: [
    { key: 'api', kind: 'produce', reuse: true, from_run: apiRunID, reason: 'its candidate was accepted by review' },
    { key: 'review-api', kind: 'review', reuse: false, reason: 'reviews the recovered candidates again' },
    { key: 'ui', kind: 'produce', reuse: false, reason: 'has no handed-off candidate' },
    { key: 'integrate', kind: 'integrate', reuse: false, reason: 'combines the recovered candidates again' },
  ] };

async function mockFailedGraph(page: Page, recoveryStatus = 200, answer: unknown = recovery) {
  const proposals: unknown[] = [];
  await page.route('**/api/v1/**', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill(json({ authenticated: true, local: true, login: 'E2E' })));
  await page.route('**/healthz', (route) => route.fulfill(json({ status: 'ok' })));
  await page.route('**/api/v1/objectives', (route) => route.fulfill(json([objective])));
  await page.route('**/api/v1/projects', (route) => route.fulfill(json([{ id: projectID, name: 'platform', branch: 'main',
    git_remote: 'github.com/acme/platform', worker_id: workerID, worker_name: 'dev-laptop', last_seen: now, worker_status: 'online' }])));
  await page.route('**/api/v1/work-graphs', (route) => route.fulfill(json([graph])));
  await page.route(`**/api/v1/work-graphs/${graphID}/recovery-plan`, (route) => recoveryStatus === 200
    ? route.fulfill(json(answer)) : route.fulfill({ status: recoveryStatus, body: 'only a failed or cancelled work graph can be recovered' }));
  await page.route(`**/api/v1/objectives/${objectiveID}/plans`, (route) => {
    if (route.request().method() === 'GET') return route.fulfill(json([plan]));
    proposals.push(route.request().postDataJSON());
    return route.fulfill(json({ ...plan, revision: 2, status: 'proposed', graph_id: undefined }, 201));
  });
  return proposals;
}

async function openPlan(page: Page) {
  await page.goto(`/?objective=${objectiveID}#objectives`);
  await page.getByRole('tab', { name: 'Plan', exact: true }).click();
  return page.getByRole('region', { name: 'Recovery plan' });
}

for (const viewport of [{ name: 'desktop', width: 1672, height: 941 }, { name: 'mobile', width: 390, height: 844 }]) {
  test(`a failed graph proposes a recovery plan that reuses accepted candidates (${viewport.name})`, async ({ page }) => {
    await page.setViewportSize(viewport);
    const proposals = await mockFailedGraph(page);
    const recoveryPanel = await openPlan(page);
    await recoveryPanel.getByRole('button', { name: 'Propose recovery plan' }).click();
    const decisions = recoveryPanel.getByRole('list', { name: 'Recovery of each unit' });
    await expect(decisions.getByRole('listitem')).toHaveText([/api · Reused/, /review-api · Runs again/,
      /ui · Runs again.*has no handed-off candidate/, /integrate · Runs again/]);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await recoveryPanel.getByRole('button', { name: 'Propose this recovery plan' }).click();
    await expect(recoveryPanel.getByRole('button', { name: 'Propose recovery plan' })).toBeVisible();
    expect(proposals).toEqual([{ project_id: projectID, plan: recovery.plan }]);
  });
}

test('a refused recovery plan is reported and nothing is proposed', async ({ page }) => {
  const proposals = await mockFailedGraph(page, 409);
  const recoveryPanel = await openPlan(page);
  await recoveryPanel.getByRole('button', { name: 'Propose recovery plan' }).click();
  await expect(recoveryPanel.getByRole('alert')).toHaveText('Could not load the recovery plan (409)');
  expect(proposals).toEqual([]);
});

test('each unit is labelled by the plan that will be proposed, not by the summary', async ({ page }) => {
  const disagreeing = { ...recovery, plan: { ...recovery.plan, units: units } };
  await mockFailedGraph(page, 200, disagreeing);
  const recoveryPanel = await openPlan(page);
  await recoveryPanel.getByRole('button', { name: 'Propose recovery plan' }).click();
  await expect(recoveryPanel.getByRole('list', { name: 'Recovery of each unit' }).getByRole('listitem').first())
    .toHaveText(/api · Runs again/);
});
