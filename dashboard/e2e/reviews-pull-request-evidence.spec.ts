import { expect, test, type Page } from '@playwright/test';

const projectID = 'fe'.repeat(16);
const workerID = 'cd'.repeat(16);
const now = new Date();
const at = (minutesAgo: number) => new Date(now.getTime() - minutesAgo * 60_000).toISOString();
const head = 'c'.repeat(40);
const result = 'a'.repeat(40);
const viewports = [{ name: 'desktop', width: 1672, height: 941 }, { name: 'mobile', width: 390, height: 844 }];
const json = (body: unknown, status = 200) => ({ status, contentType: 'application/json', body: JSON.stringify(body) });

function publishedRun(id: string, overrides: Record<string, unknown> = {}) {
  return {
    id, agent_id: 'ab'.repeat(16), agent_name: 'Codex engineer', project_id: projectID, project_name: 'platform',
    worker_id: workerID, worker_name: 'dev-laptop', branch: `zenchron/agent-run/${id}`, base_branch: 'main',
    prompt: 'Resolve GitHub issue #7', output: 'Done.', status: 'succeeded', attempts: 1, created_at: at(30),
    updated_at: at(30), diff_available: false, commit_sha: result, base_commit: 'b'.repeat(40),
    repository: 'github.com/Acme/Platform', termination_reason: 'completed', verification: 'passed',
    publication: 'published', pull_request_number: 23, pull_request_url: 'https://github.com/acme/platform/pull/23',
    usage: { input_tokens: 706042, output_tokens: 6570 },
    github_reviews: [{ id: 1, state: 'CHANGES_REQUESTED', author: 'maya', commit_sha: result }],
    ...overrides,
  };
}

async function mockReviews(page: Page, runs: unknown[] | 'pending' | number, pullRequestStatus: number | undefined = undefined) {
  await page.route('**/api/v1/auth/session', (route) => route.fulfill(json({ authenticated: true, local: true, login: 'E2E' })));
  await page.route('**/api/v1/projects', (route) => route.fulfill(json([{
    id: projectID, name: 'platform', branch: 'main', git_remote: 'github.com/acme/platform', worker_id: workerID,
    worker_name: 'dev-laptop', last_seen: now.toISOString(), worker_status: 'online',
  }])));
  await page.route(`**/api/v1/projects/${projectID}/pull-requests`, (route) => route.fulfill(json([{
    number: 23, title: 'Bound the claim response body '.repeat(4).trim(), state: 'open',
    html_url: 'https://github.com/acme/platform/pull/23', body: 'Closes #7.', draft: false, updated_at: at(5),
    user: { login: 'zenchron-bot' }, head: { ref: 'zenchron/agent-run/' + '12'.repeat(16), sha: head }, base: { ref: 'main' },
  }])));
  await page.route(`**/api/v1/projects/${projectID}/issues`, (route) => route.fulfill(json([])));
  await page.route(`**/api/v1/projects/${projectID}/pull-requests/23/diff?**`, (route) => route.fulfill(json({ head_sha: head, diff: '' })));
  // 'pending' never answers the runs list; a number answers it with that error status.
  await page.route('**/api/v1/agent-runs', (route) => runs === 'pending' ? undefined
    : route.fulfill(typeof runs === 'number' ? { status: runs, body: 'unavailable' } : json(runs)));
  await page.route('**/api/v1/agent-runs/*/events', (route) => route.fulfill(json([
    { sequence: 1, attempt: 1, at: at(29), kind: 'status', message: 'Published pull request #23' },
  ])));
  await page.route('**/api/v1/agent-runs/*/pull-request', (route) => route.fulfill(pullRequestStatus ? { status: pullRequestStatus, body: 'unavailable' }
    : json({
      number: 23, url: 'https://github.com/acme/platform/pull/23', state: 'open', merged: false, head_sha: head,
      merge_blocked_by_review: true, checks: [{ name: 'go', status: 'completed', conclusion: 'success' }],
      reviews: [
        { id: 1, state: 'CHANGES_REQUESTED', user: { login: 'maya' }, commit_id: result },
        { id: 2, state: 'APPROVED', user: { login: 'omar' }, commit_id: head },
      ],
    })));
}

async function openEvidence(page: Page) {
  await page.goto('/?mode=live#reviews');
  await page.getByRole('group', { name: 'Review detail sections' }).getByRole('button', { name: /Evidence/ }).click();
}

const fact = (page: Page, name: string) => page.getByLabel('Run evidence summary').locator(`div:has(> dt:text-is("${name}")) > dd`);

for (const viewport of viewports) {
  test(`Live Reviews shows the evidence of the run that published the selected pull request (${viewport.name})`, async ({ page }) => {
    await page.setViewportSize(viewport);
    await mockReviews(page, [publishedRun('12'.repeat(16))]);
    await openEvidence(page);
    await expect(page.getByLabel('Run evidence summary')).toBeVisible();
    await expect(fact(page, 'Pull request head')).toHaveText(head);
    await expect(fact(page, 'Head vs result commit')).toHaveText('Differs: the pull request shows a commit other than this run\'s result');
    await expect(fact(page, 'Merge status')).toHaveText('Blocked by an outstanding change request');
    await expect(fact(page, 'Usage')).toHaveText('706,042 input · 6,570 output tokens · cost unknown (not reported by every attempt)');
    const reviews = page.getByRole('region', { name: 'Pull request reviews' }).getByRole('listitem');
    await expect(reviews.filter({ hasText: 'maya' })).toHaveText('mayaChanges requested · submitted on aaaaaaaaaaaa, not the current head');
    await expect(reviews.filter({ hasText: 'omar' })).toHaveText('omarApproved · submitted on cccccccccccc');
    await expect(page.getByRole('button', { name: 'Import change requests from GitHub' })).toBeVisible();
    await expect(page.getByText('runs published this pull request')).toHaveCount(0);
    // The pipeline and the summary pane agree with the Evidence tab on the same screen.
    await expect(page.getByLabel('Review pipeline').locator('.reviews-stage small'))
      .toHaveText(['Open', 'Verification passed', 'Unavailable', '1 passed', 'Blocked by review']);
    await expect(page.locator('.reviews-checks-heading')).toHaveText('Required checks1 passed · required set not reported');
    await expect(page.locator('.reviews-preview-checks span')).toHaveText(['gosuccess']);
    await expect(page.getByRole('button', { name: 'Merge to protected branch' })).toBeDisabled();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await fact(page, 'Pull request head').scrollIntoViewIfNeeded();
    await page.screenshot({ path: `test-results/pr-evidence-${viewport.name}.png` });
  });
}

test('a pull request published from another repository keeps Evidence unavailable', async ({ page }) => {
  await mockReviews(page, [publishedRun('12'.repeat(16), { repository: 'github.com/other/platform' })]);
  await openEvidence(page);
  await expect(page.getByText('Evidence unavailable')).toBeVisible();
  await expect(page.getByLabel('Run evidence summary')).toHaveCount(0);
});

test('several runs for one pull request show the newest and say how many', async ({ page }) => {
  const newest = '34'.repeat(16);
  await mockReviews(page, [publishedRun('12'.repeat(16)), publishedRun(newest, { created_at: at(2), commit_sha: head })]);
  await openEvidence(page);
  await expect(page.getByRole('status').filter({ hasText: 'runs published' }))
    .toHaveText('2 agent runs published this pull request; showing the newest.');
  await expect(fact(page, 'Branch')).toHaveText(`zenchron/agent-run/${newest}`);
  await expect(fact(page, 'Head vs result commit')).toHaveText('Same commit');
});

test('pull request evidence reports a failed status read and keeps the recorded facts', async ({ page }) => {
  await mockReviews(page, [publishedRun('12'.repeat(16), { usage: { input_tokens: 10, output_tokens: 2, cost_usd: 0.5 } })], 502);
  await openEvidence(page);
  await expect(page.getByRole('region', { name: 'Pull request checks' }).getByRole('alert'))
    .toHaveText('Pull request status unavailable (502)');
  await expect(fact(page, 'Result commit')).toHaveText('aaaaaaaaaaaa');
  await expect(fact(page, 'Usage')).toHaveText('10 input · 2 output tokens · $0.50 reported');
  // The open pull request list still names the head, so staleness survives a failed live read.
  await expect(fact(page, 'Pull request head')).toHaveText(head);
  await expect(page.getByRole('region', { name: 'Pull request reviews' }).getByRole('listitem'))
    .toHaveText('mayaChanges requested · submitted on aaaaaaaaaaaa, not the current head');
});

test('pull request evidence says the agent runs are loading instead of claiming none exist', async ({ page }) => {
  await mockReviews(page, 'pending');
  await openEvidence(page);
  await expect(page.getByRole('status').filter({ hasText: 'Loading agent runs' }))
    .toHaveText('Loading agent runs to find the run that published this pull request…');
  await expect(page.getByText('Evidence unavailable')).toHaveCount(0);
  await expect(page.getByLabel('Review pipeline').locator('.reviews-stage small').nth(3)).toHaveText('Unavailable');
});

test('pull request evidence reports a failed agent runs read instead of claiming none exist', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await mockReviews(page, 500);
  await openEvidence(page);
  // The runs list retries before it reports failure.
  await expect(page.getByRole('alert').filter({ hasText: 'Agent runs could not be loaded' }))
    .toHaveText('Agent runs could not be loaded, so this pull request\'s evidence is unknown. Refresh to retry.', { timeout: 15_000 });
  await expect(page.getByText('Evidence unavailable')).toHaveCount(0);
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  await page.getByText('Evidence unknown').scrollIntoViewIfNeeded();
  await page.screenshot({ path: 'test-results/pr-evidence-runs-failed-mobile.png' });
});
