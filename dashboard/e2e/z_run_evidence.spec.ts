import { expect, test, type Page } from '@playwright/test';

const profileID = 'ab'.repeat(16);
const projectID = 'ef'.repeat(16);
const workerID = 'cd'.repeat(16);
const runID = '12'.repeat(16);
const now = new Date().toISOString();
const viewports = [{ name: 'desktop', width: 1672, height: 941 }, { name: 'mobile', width: 390, height: 844 }];

const json = (body: unknown, status = 200) => ({ status, contentType: 'application/json', body: JSON.stringify(body) });

async function mockWorkspace(page: Page, options: { providerReady: boolean; providerReason?: string; issuesStatus?: number }) {
  await page.route('**/api/v1/auth/session', (route) => route.fulfill(json({ authenticated: true, local: true, login: 'E2E' })));
  await page.route('**/api/v1/agents', (route) => route.fulfill(json([{
    id: profileID, name: 'Codex engineer', description: 'Resolves GitHub issues.', provider: 'codex-cli', model: 'default',
    status: 'active', system_prompt: 'Follow AGENTS.md.', goal_prompt: '', tools: ['code.write'], version: 1, updated_at: now,
  }])));
  await page.route('**/api/v1/workers', (route) => route.fulfill(json([{
    id: workerID, name: 'dev-laptop', status: 'online', last_seen: now,
    providers: [{ id: 'codex-cli', version: 'codex-cli 0.167.0', ready: options.providerReady, reason: options.providerReason }],
  }])));
  await page.route('**/api/v1/projects', (route) => route.fulfill(json([{
    id: projectID, name: 'platform', branch: 'main', git_remote: 'github.com/acme/platform', worker_id: workerID,
    worker_name: 'dev-laptop', last_seen: now, worker_status: 'online',
  }])));
  await page.route(`**/api/v1/projects/${projectID}/issues`, (route) => route.fulfill(options.issuesStatus
    ? { status: options.issuesStatus, body: 'unavailable' }
    : json([{ number: 7, title: 'Bound the claim response body' }, { number: 9, title: 'Document worker enrollment' }])));
}

const evidenceRun = {
  id: runID, agent_id: profileID, agent_name: 'Codex engineer', project_id: projectID, project_name: 'platform',
  worker_id: workerID, worker_name: 'dev-laptop', branch: `zenchron/agent-run/${runID}`, base_branch: 'main',
  prompt: 'Resolve GitHub issue #7: Bound the claim response body', output: 'Bounded the body and added a test.',
  status: 'succeeded', attempts: 2, created_at: now, updated_at: now, diff_available: true, diff_attempt: 2,
  commit_sha: 'a'.repeat(40), base_commit: 'b'.repeat(40), repository: 'github.com/acme/platform',
  issue_number: 7, issue_title: 'Bound the claim response body', issue_url: 'https://github.com/acme/platform/issues/7',
  provider: 'codex-cli', provider_version: 'codex-cli 0.167.0', termination_reason: 'completed',
  verification: 'passed', publication: 'published', pull_request_enabled: true, pull_request_number: 23,
  pull_request_url: 'https://github.com/acme/platform/pull/23', usage: { input_tokens: 706042, output_tokens: 6570 },
  attempt_log: [
    { attempt: 1, worker_id: workerID, started_at: now, finished_at: now, status: 'lease_expired', termination_reason: 'lease_lost' },
    { attempt: 2, worker_id: workerID, started_at: now, finished_at: now, status: 'succeeded', commit_sha: 'a'.repeat(40),
      verification_environment: { kind: 'isolated_vm', platform: 'darwin/arm64', image: 'zenchron-verify-3', cpus: 2,
        memory_mib: 2048 } },
  ],
};

for (const viewport of viewports) {
  test(`queue dialog starts a run from a GitHub issue when the CLI provider is ready (${viewport.name})`, async ({ page }) => {
    await page.setViewportSize(viewport);
    await mockWorkspace(page, { providerReady: true });
    let queued: Record<string, unknown> | undefined;
    await page.route('**/api/v1/agent-runs', (route) => {
      if (route.request().method() !== 'POST') return route.fulfill(json([]));
      queued = route.request().postDataJSON();
      return route.fulfill(json({ ...evidenceRun, status: 'queued', attempts: 0, attempt_log: [] }, 202));
    });
    await page.goto('/#agents');
    await page.getByRole('button', { name: 'Run Agent' }).click();
    const dialog = page.getByRole('dialog', { name: 'Queue agent run' });
    await expect(dialog.getByLabel('Project')).toHaveValue('platform · dev-laptop · codex-cli ready');
    await expect(dialog.locator('.agents-queue-note')).toHaveText('dev-laptop reports codex-cli 0.167.0 installed and signed in.');
    await dialog.getByRole('button', { name: 'Queue run', exact: true }).click();
    await expect(dialog.getByText('Add a task prompt or choose an issue')).toBeVisible();
    expect(queued).toBeUndefined();
    await dialog.getByRole('combobox', { name: 'GitHub issue (optional)' }).click();
    await page.getByRole('option', { name: '#7 Bound the claim response body' }).click();
    await expect(dialog.locator('.agents-issue-note')).toHaveText(
      'The agent receives the issue text and the pull request will close issue #7.');
    await expect(dialog.getByLabel('Task prompt (optional)')).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await dialog.getByRole('button', { name: 'Queue run', exact: true }).click();
    await expect(dialog).toBeHidden();
    expect(queued).toEqual({ agent_id: profileID, project_id: projectID, prompt: '', issue_number: 7 });
  });
}

test('queue dialog blocks a CLI profile whose worker has not signed in and reports unavailable issues', async ({ page }) => {
  await mockWorkspace(page, { providerReady: false, issuesStatus: 502 });
  let queued = false;
  await page.route('**/api/v1/agent-runs', (route) => {
    if (route.request().method() !== 'POST') return route.fulfill(json([]));
    queued = true;
    return route.fulfill(json({ ...evidenceRun, status: 'queued', attempts: 0, attempt_log: [] }, 202));
  });
  await page.goto('/#agents');
  await page.getByRole('button', { name: 'Run Agent' }).click();
  const dialog = page.getByRole('dialog', { name: 'Queue agent run' });
  await expect(dialog.getByLabel('Project')).toHaveValue('platform · dev-laptop · codex-cli not ready');
  await expect(dialog.locator('.agents-queue-note')).toHaveText(
    'dev-laptop does not report codex-cli installed and signed in; sign in on the worker and restart it.');
  await expect(dialog.locator('.agents-issue-note')).toHaveText(
    'GitHub issues are unavailable for this project; the run can still start from a task prompt.');
  await expect(dialog.getByRole('combobox', { name: 'GitHub issue (optional)' })).toBeDisabled();
  await dialog.getByLabel('Task prompt').fill('Tidy the worker README.');
  await expect(dialog.getByRole('button', { name: 'Queue run', exact: true })).toBeDisabled();
  expect(queued).toBe(false);
});

test('queue dialog explains when worker-process authentication cannot be confirmed', async ({ page }) => {
  await mockWorkspace(page, { providerReady: false, providerReason: 'auth status unavailable' });
  for (const viewport of viewports) {
    await page.setViewportSize(viewport);
    await page.goto('/#agents');
    await page.getByRole('button', { name: 'Run Agent' }).click();
    const dialog = page.getByRole('dialog', { name: 'Queue agent run' });
    await expect(dialog.locator('.agents-queue-note')).toHaveText(
      'dev-laptop could not confirm codex-cli authentication under the worker process environment; check the CLI auth state and process environment.');
    await expect(dialog.getByRole('button', { name: 'Queue run', exact: true })).toBeDisabled();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await dialog.getByRole('button', { name: 'Cancel' }).click();
  }
});

test('queue dialog explains an incomplete worker sandbox check', async ({ page }) => {
  await mockWorkspace(page, { providerReady: false, providerReason: 'sandbox verification pending' });
  for (const viewport of viewports) {
    await page.setViewportSize(viewport);
    await page.goto('/#agents');
    await page.getByRole('button', { name: 'Run Agent' }).click();
    const dialog = page.getByRole('dialog', { name: 'Queue agent run' });
    await expect(dialog.locator('.agents-queue-note')).toHaveText(
      'dev-laptop has codex-cli signed in, but its sandbox check is incomplete; the worker will retry before allowing runs.');
    await expect(dialog.getByRole('button', { name: 'Queue run', exact: true })).toBeDisabled();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await dialog.getByRole('button', { name: 'Cancel' }).click();
  }
});

test('Settings reports which coding CLIs are ready on online workers', async ({ page }) => {
  await mockWorkspace(page, { providerReady: true });
  await page.route('**/api/v1/agent-runs', (route) => route.fulfill(json([])));
  await page.goto('/#integrations');
  const workers = page.locator('.system-service-card').filter({ has: page.getByRole('heading', { name: 'Local workers' }) });
  await expect(workers).toContainText('1 of 1 workers reporting a recent heartbeat. Coding CLIs ready: codex-cli on 1.');
});

test('Settings lists each worker\'s CLIs and the queue dialog explains a failed sandbox or a missing command sandbox', async ({ page }) => {
  await mockWorkspace(page, { providerReady: true });
  await page.route('**/api/v1/agent-runs', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/agents', (route) => route.fulfill(json([{
    id: profileID, name: 'Claude engineer', description: '', provider: 'claude-code', model: 'default',
    status: 'active', system_prompt: '', goal_prompt: '', tools: ['code.write', 'tests.run'], version: 1, updated_at: now,
  }])));
  const providers = [
    { id: 'codex-cli', version: 'codex-cli 0.167.0', ready: false, reason: 'sandbox self-test failed', sandboxed_commands: false },
    { id: 'claude-code', version: '2.1.322 (Claude Code)', ready: true, sandboxed_commands: false },
  ];
  await page.route('**/api/v1/workers', (route) => route.fulfill(json([{
    id: workerID, name: 'dev-laptop', status: 'online', last_seen: now, providers,
  }])));
  for (const viewport of viewports) {
    await page.setViewportSize(viewport);
    await page.goto('/#settings');
    const row = page.locator('.system-preview-controller-values').filter({ hasText: 'CLIs on dev-laptop' });
    await expect(row).toContainText(
      'codex-cli 0.167.0 not ready (sandbox self-test failed) · 2.1.322 (Claude Code) ready, cannot run commands');
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await page.screenshot({ path: `test-results/settings-worker-clis-${viewport.name}.png`, fullPage: true });
  }
  await page.goto('/#agents');
  await page.getByRole('button', { name: 'Run Agent' }).click();
  const dialog = page.getByRole('dialog', { name: 'Queue agent run' });
  await expect(dialog.locator('.agents-queue-note')).toHaveText('dev-laptop reports 2.1.322 (Claude Code) installed and signed in.'
    + ' It can edit files but cannot run commands or tests there: its command sandbox is not available on that worker.');
  await page.route('**/api/v1/agents', (route) => route.fulfill(json([{
    id: profileID, name: 'Codex engineer', description: '', provider: 'codex-cli', model: 'default',
    status: 'active', system_prompt: '', goal_prompt: '', tools: ['code.write'], version: 1, updated_at: now,
  }])));
  await page.reload();
  await page.getByRole('button', { name: 'Run Agent' }).click();
  await expect(dialog.locator('.agents-queue-note')).toHaveText(
    'dev-laptop has codex-cli signed in, but its sandbox did not confine a test command on that machine, so agents cannot run there.');
  await expect(dialog.getByRole('button', { name: 'Queue run', exact: true })).toBeDisabled();
});

for (const viewport of viewports) {
  test(`Reviews shows run evidence, attempts, checks, and events (${viewport.name})`, async ({ page }) => {
    await page.setViewportSize(viewport);
    await mockWorkspace(page, { providerReady: true });
    // The webhook recorded that the maintainer's change request queued a follow-up attempt.
    await page.route('**/api/v1/agent-runs', (route) => route.fulfill(json([{ ...evidenceRun, github_reviews: [
      { id: 901, state: 'changes_requested', author: 'maintainer', commit_sha: 'a'.repeat(40), submitted_at: now, imported: true, queued: true },
    ] }])));
    await page.route(`**/api/v1/agent-runs/${runID}/diff`, (route) => route.fulfill(json({
      run_id: runID, diff: 'diff --git a/a.go b/a.go\n+bound\n', truncated: false })));
    await page.route(`**/api/v1/agent-runs/${runID}/events`, (route) => route.fulfill(json([
      { sequence: 1, attempt: 2, at: now, kind: 'status', message: 'Attempt 2 claimed by worker dev-laptop' },
      { sequence: 2, attempt: 2, at: now, kind: 'tool', message: `$ go test ./... ${'long-argument-'.repeat(30)}` },
      { sequence: 3, attempt: 2, at: now, kind: 'verification', message: 'passed: go vet ./...' },
      { sequence: 4, attempt: 2, at: now, kind: 'status', message: 'Publication: published https://github.com/acme/platform/pull/23' },
    ])));
    await page.route(`**/api/v1/agent-runs/${runID}/pull-request`, (route) => route.fulfill(json({
      number: 23, url: 'https://github.com/acme/platform/pull/23', state: viewport.name === 'desktop' ? 'closed' : 'open',
      merged: viewport.name === 'desktop', head_sha: 'a'.repeat(40),
      review_stage: viewport.name === 'desktop' ? 'fresh_approval_received' : 'awaiting_human_rereview',
      merge_blocked_by_review: viewport.name !== 'desktop',
      checks: [{ name: 'go', status: 'completed', conclusion: 'success' }, { name: 'dashboard', status: 'in_progress', conclusion: '' }],
      reviews: [
        { id: 900, state: 'COMMENTED', user: { login: 'colleague' }, body: '', submitted_at: now },
        { id: 901, state: 'CHANGES_REQUESTED', user: { login: 'maintainer' }, body: 'Handle the empty body.', submitted_at: now },
        { id: 902, state: 'COMMENTED', user: { login: 'maintainer' }, body: 'One extra thought.', submitted_at: now },
      ],
    })));
    await page.goto('/#reviews');
    await page.getByRole('button', { name: 'Local branches' }).click();
    await page.getByRole('group', { name: 'Review detail sections' }).getByRole('button', { name: 'Evidence' }).click();
    const summary = page.getByLabel('Run evidence summary');
    for (const [name, value] of [
      ['Issue', '#7 Bound the claim response body'], ['Provider', 'codex-cli 0.167.0'], ['Worker', 'dev-laptop'],
      ['Base commit', 'bbbbbbbbbbbb'], ['Result commit', 'aaaaaaaaaaaa'], ['Execution', 'Completed'],
      ['Verification', 'Passed'], ['Publication', 'Pull request published'], ['Pull request', '#23 on GitHub'],
      ['Pull request status', viewport.name === 'desktop' ? 'Merged' : 'Open'],
      ['Human review', viewport.name === 'desktop' ? 'Fresh approval received' : 'Remediation complete · awaiting human re-review'],
      ...(viewport.name === 'desktop' ? [] : [['Merge status', 'Blocked by an outstanding change request']]),
      ['Usage', '706,042 input · 6,570 output tokens'],
      ['Review and CI', '1 check running · changes requested by maintainer'],
    ]) {
      await expect(summary.locator('div').filter({ has: page.getByText(name, { exact: true }) }).locator('dd')).toContainText(value);
    }
    await expect(summary.getByRole('link', { name: '#7 Bound the claim response body' }))
      .toHaveAttribute('href', 'https://github.com/acme/platform/issues/7');
    const checks = page.getByRole('region', { name: 'Pull request checks' });
    await expect(checks.getByRole('listitem')).toHaveText(['gosuccess', 'dashboardin_progress']);
    await expect(page.getByRole('region', { name: 'Pull request reviews' }).getByRole('listitem'))
      .toHaveText([
        'colleagueCommented', 'maintainerChanges requested · follow-up attempt queued', 'maintainerCommented',
      ]);
    const attempts = page.getByRole('region', { name: 'Run attempts' });
    await expect(attempts.getByRole('listitem').first()).toContainText('Attempt 1Worker lease expired');
    await expect(attempts.getByRole('listitem').nth(1)).toContainText('Attempt 2Succeeded · commit aaaaaaaaaaaa');
    // #873: the environment verification actually used is shown with its attempt; an attempt without one shows none.
    await expect(attempts.getByRole('listitem').nth(1)).toContainText(
      'Verification ran in an isolated VM · zenchron-verify-3 · 2 CPUs, 2048 MiB · darwin/arm64');
    await expect(attempts.getByRole('listitem').first()).not.toContainText('Verification ran');
    const events = page.getByRole('region', { name: 'Run events' }).getByRole('listitem');
    await expect(events).toHaveCount(4);
    await expect(events.nth(2)).toContainText('verificationpassed: go vet ./...');
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    const panel = await page.locator('.reviews-change-empty:has(.run-evidence)').boundingBox();
    expect(panel?.height).toBeGreaterThanOrEqual(220);
    await page.screenshot({ path: `test-results/run-evidence-${viewport.name}.png`, fullPage: true });
    if (viewport.name !== 'mobile') return;
    // On a phone the evidence is laid out at its full length and the whole detail pane scrolls, not a strip inside it.
    expect(await page.locator('.reviews-change-empty:has(.run-evidence)')
      .evaluate((element) => element.scrollHeight <= element.clientHeight)).toBe(true);
    const pane = await page.locator('.reviews-detail')
      .evaluate((element) => ({ visible: element.clientHeight, scrolls: element.scrollHeight > element.clientHeight }));
    expect(pane.visible).toBeGreaterThanOrEqual(viewport.height / 2);
    expect(pane.scrolls).toBe(true);
    await events.last().scrollIntoViewIfNeeded();
    await expect(events.last()).toBeInViewport();
    const addComment = page.getByRole('button', { name: 'Add comment' });
    await addComment.scrollIntoViewIfNeeded();
    await expect(addComment).toBeInViewport();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  });
}

// #1024: the run's risk domains and mutation guard outcome are shown, and a record of an earlier commit says so.
for (const viewport of viewports) {
  test(`Reviews shows a run's risk domains and mutation guard outcome (${viewport.name})`, async ({ page }) => {
    await page.setViewportSize(viewport);
    await mockWorkspace(page, { providerReady: true });
    let risk: Record<string, unknown> = {
      commit: 'a'.repeat(40), guard: 'killed', reason: 'Verification detected 2 of 2 inverted if guards.',
      domains: [{ name: 'security', path: 'internal/auth/session.go' }, { name: 'ci_policy', path: '.github/workflows/ci.yml' }],
      mutants: [{ file: 'internal/auth/session.go', line: 42, killed: true }, { file: 'internal/auth/session.go', line: 57, killed: true }],
    };
    await page.route('**/api/v1/agent-runs', (route) => route.fulfill(json([{ ...evidenceRun, risk_verification: risk }])));
    await page.route(`**/api/v1/agent-runs/${runID}/diff`, (route) => route.fulfill(json({ run_id: runID, diff: '', truncated: false })));
    await page.route(`**/api/v1/agent-runs/${runID}/events`, (route) => route.fulfill(json([])));
    await page.route(`**/api/v1/agent-runs/${runID}/pull-request`, (route) => route.fulfill(json({
      number: 23, url: evidenceRun.pull_request_url, state: 'open', merged: false, head_sha: 'a'.repeat(40), checks: [], reviews: [] })));
    const fact = async () => {
      await page.goto('/#reviews');
      await page.getByRole('button', { name: 'Local branches' }).click();
      await page.getByRole('group', { name: 'Review detail sections' }).getByRole('button', { name: 'Evidence' }).click();
      return page.getByLabel('Run evidence summary').locator('div')
        .filter({ has: page.getByText('Risk verification', { exact: true }) }).locator('dd');
    };
    await expect(await fact()).toHaveText(
      'Risk: security, ci policy · mutation guard killed 2 of 2 · Verification detected 2 of 2 inverted if guards.');
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await page.screenshot({ path: `test-results/run-risk-verification-${viewport.name}.png`, fullPage: true });
    risk = { commit: 'b'.repeat(40), guard: 'unsupported', domains: [{ name: 'unknown' }],
      reason: 'The change has no if guard on a changed line of non-test, non-generated Go code to invert.' };
    await page.reload();
    await expect(await fact()).toHaveText('Risk: unknown · mutation guard unsupported · The change has no if guard on a '
      + 'changed line of non-test, non-generated Go code to invert. · recorded for earlier commit bbbbbbbbbbbb');
  });
}

test('Reviews explains selected, unavailable, and unselected run summaries', async ({ page }) => {
  await mockWorkspace(page, { providerReady: true });
  let runs: unknown[] = [{ ...evidenceRun, output: undefined, error: undefined }];
  await page.route('**/api/v1/agent-runs', (route) => route.fulfill(json(runs)));
  await page.goto('/#reviews');
  await page.getByRole('button', { name: 'Local branches' }).click();
  const summaryCopy = page.locator('.reviews-summary-copy');
  await expect(summaryCopy).toHaveText('No review summary was recorded for this run.');
  await expect(summaryCopy).not.toContainText('Select a local branch');

  runs = [{ ...evidenceRun, output: '    const value = 1;\n    console.log(value);' }];
  await page.reload();
  await page.getByRole('button', { name: 'Local branches' }).click();
  await expect(page.locator('.reviews-summary-copy pre code')).toHaveText('const value = 1;\nconsole.log(value);');

  runs = [];
  await page.reload();
  await page.getByRole('button', { name: 'Local branches' }).click();
  await expect(summaryCopy).toHaveText('Select a local branch to review its agent run.');
});

test('Review run evidence only labels direct-run publication authorization', async ({ page }) => {
  await mockWorkspace(page, { providerReady: true });
  const authorization = { commit_sha: 'a'.repeat(40), by: 'maintainer', at: now, attempt: 2 };
  let run: Record<string, unknown> = { ...evidenceRun, pull_request_number: undefined, pull_request_url: undefined,
    publication_authorizations: [authorization] };
  await page.route('**/api/v1/agent-runs', (route) => route.fulfill(json([run])));
  await page.route(`**/api/v1/agent-runs/${runID}/diff`, (route) => route.fulfill(json({ run_id: runID, diff: '', truncated: false })));
  await page.route(`**/api/v1/agent-runs/${runID}/events`, (route) => route.fulfill(json([])));
  await page.goto('/#reviews');
  await page.getByRole('button', { name: 'Local branches' }).click();
  await page.getByRole('group', { name: 'Review detail sections' }).getByRole('button', { name: 'Evidence' }).click();
  const summary = page.getByLabel('Run evidence summary');
  await expect(summary).toContainText('Publication authorized');

  run = { ...run, graph_id: 'f'.repeat(32), publication_authorizations: [{ ...authorization,
    graph_id: 'f'.repeat(32), graph_revision: 4, plan_revision: 1, plan_hash: 'plan-hash' }] };
  await page.reload();
  await page.getByRole('button', { name: 'Local branches' }).click();
  await page.getByRole('group', { name: 'Review detail sections' }).getByRole('button', { name: 'Evidence' }).click();
  await expect(page.getByLabel('Run evidence summary')).not.toContainText('Publication authorized');
});

test('Reviews distinguishes every human re-review stage reported by the control plane', async ({ page }) => {
  await mockWorkspace(page, { providerReady: true });
  await page.route('**/api/v1/agent-runs', (route) => route.fulfill(json([{ ...evidenceRun, github_reviews: [] }])));
  await page.route(`**/api/v1/agent-runs/${runID}/diff`, (route) => route.fulfill(json({ run_id: runID, diff: '', truncated: false })));
  await page.route(`**/api/v1/agent-runs/${runID}/events`, (route) => route.fulfill(json([])));
  let stage = 'feedback_not_addressed';
  await page.route(`**/api/v1/agent-runs/${runID}/pull-request`, (route) => route.fulfill(json({
    number: 23, url: 'https://github.com/acme/platform/pull/23', state: 'open', merged: false,
    head_sha: 'a'.repeat(40), review_stage: stage, merge_blocked_by_review: stage !== 'fresh_approval_received',
    checks: [], reviews: [],
  })));
  const labels: Record<string, string> = {
    feedback_not_addressed: 'Feedback not addressed', remediation_in_progress: 'Remediation in progress',
    awaiting_human_rereview: 'Remediation complete · awaiting human re-review',
    fresh_approval_received: 'Fresh approval received',
  };
  for (const value of Object.keys(labels)) {
    stage = value;
    if (value !== 'feedback_not_addressed') await page.reload();
    await page.goto('/#reviews');
    await page.getByRole('button', { name: 'Local branches' }).click();
    await page.getByRole('group', { name: 'Review detail sections' }).getByRole('button', { name: 'Evidence' }).click();
    const reviewFact = page.getByLabel('Run evidence summary').locator('div')
      .filter({ has: page.getByText('Human review', { exact: true }) }).locator('dd');
    await expect(reviewFact).toHaveText(labels[value]!);
  }
});

test('Reviews evidence reports loading failures and an empty event log', async ({ page }) => {
  await mockWorkspace(page, { providerReady: true });
  await page.route('**/api/v1/agent-runs', (route) => route.fulfill(json([{ ...evidenceRun, attempt_log: [] }])));
  await page.route(`**/api/v1/agent-runs/${runID}/diff`, (route) => route.fulfill(json({ run_id: runID, diff: '', truncated: false })));
  let eventsStatus = 500;
  await page.route(`**/api/v1/agent-runs/${runID}/events`, (route) => route.fulfill(
    eventsStatus === 200 ? json([]) : { status: eventsStatus, body: 'failed' }));
  await page.route(`**/api/v1/agent-runs/${runID}/pull-request`, (route) => route.fulfill({ status: 502, body: 'unavailable' }));
  await page.goto('/#reviews');
  await page.getByRole('button', { name: 'Local branches' }).click();
  await page.getByRole('group', { name: 'Review detail sections' }).getByRole('button', { name: 'Evidence' }).click();
  await expect(page.getByRole('region', { name: 'Pull request checks' }).getByRole('alert'))
    .toHaveText('Pull request status unavailable (502)');
  await expect(page.getByRole('region', { name: 'Run events' }).getByRole('alert'))
    .toHaveText('Run events unavailable (500)', { timeout: 15_000 });
  await expect(page.getByRole('region', { name: 'Run attempts' })).toHaveCount(0);
  eventsStatus = 200;
  await page.reload();
  await page.getByRole('button', { name: 'Local branches' }).click();
  await page.getByRole('group', { name: 'Review detail sections' }).getByRole('button', { name: 'Evidence' }).click();
  await expect(page.getByRole('region', { name: 'Run events' })).toContainText('No events recorded for this run.');
});

test('queue dialog creates a GitHub issue and selects it for the run', async ({ page }) => {
  await mockWorkspace(page, { providerReady: true });
  let created: Record<string, unknown> | undefined;
  let failCreation = true;
  await page.route(`**/api/v1/projects/${projectID}/issues`, (route) => {
    if (route.request().method() !== 'POST') return route.fulfill(json([{ number: 7, title: 'Bound the claim response body' }]));
    if (failCreation) return route.fulfill({ status: 502, body: 'GitHub could not create this issue; verify token permissions and provider access' });
    created = route.request().postDataJSON();
    return route.fulfill(json({ number: 41, title: 'Reject control characters in worker names' }, 201));
  });
  let queued: Record<string, unknown> | undefined;
  await page.route('**/api/v1/agent-runs', (route) => {
    if (route.request().method() !== 'POST') return route.fulfill(json([]));
    queued = route.request().postDataJSON();
    return route.fulfill(json({ ...evidenceRun, status: 'queued', attempts: 0, attempt_log: [] }, 202));
  });
  await page.goto('/#agents');
  await page.getByRole('button', { name: 'Run Agent' }).click();
  const dialog = page.getByRole('dialog', { name: 'Queue agent run' });
  await dialog.getByRole('button', { name: 'Create a new issue' }).click();
  const draft = dialog.getByRole('group', { name: 'New GitHub issue' });
  await expect(draft.getByRole('button', { name: 'Create issue' })).toBeDisabled();
  await draft.getByLabel('Issue title').fill('Reject control characters in worker names');
  await draft.getByLabel('Issue description').fill('Problem, expected behavior, acceptance criteria.');
  await draft.getByRole('button', { name: 'Create issue' }).click();
  await expect(draft.getByRole('alert')).toContainText('GitHub could not create this issue');
  failCreation = false;
  await draft.getByRole('button', { name: 'Create issue' }).click();
  await expect(draft).toBeHidden();
  expect(created).toEqual({ title: 'Reject control characters in worker names', body: 'Problem, expected behavior, acceptance criteria.' });
  await expect(dialog.getByRole('combobox', { name: 'GitHub issue (optional)' })).toHaveValue('#41 Reject control characters in worker names');
  await dialog.getByRole('button', { name: 'Queue run', exact: true }).click();
  await expect(dialog).toBeHidden();
  expect(queued).toEqual({ agent_id: profileID, project_id: projectID, prompt: '', issue_number: 41 });
});

test('Reviews evidence imports GitHub change requests and retries a failed pull request', async ({ page }) => {
  await mockWorkspace(page, { providerReady: true });
  let run: Record<string, unknown> = { ...evidenceRun, publication: 'pull_request_failed', pull_request_number: undefined,
    pull_request_url: undefined, pull_request_error: 'The branch was pushed, but GitHub could not create the pull request.' };
  const calls: string[] = [];
  let publicationBody: unknown;
  await page.route('**/api/v1/agent-runs', (route) => route.fulfill(json([run])));
  await page.route(`**/api/v1/agent-runs/${runID}/diff`, (route) => route.fulfill(json({ run_id: runID, diff: '', truncated: false })));
  await page.route(`**/api/v1/agent-runs/${runID}/events`, (route) => route.fulfill(json([])));
  await page.route(`**/api/v1/agent-runs/${runID}/pull-request`, (route) => route.fulfill(json({
    number: 23, url: evidenceRun.pull_request_url, state: 'open', merged: false, head_sha: 'a'.repeat(40), checks: [], reviews: [] })));
  await page.route(`**/api/v1/agent-runs/${runID}/publish`, (route) => {
    calls.push('publish');
    publicationBody = route.request().postDataJSON();
    run = { ...evidenceRun };
    return route.fulfill({ status: 204, body: '' });
  });
  let importStatus = 409;
  let importBody: unknown = { imported: 2, run };
  await page.route(`**/api/v1/agent-runs/${runID}/sync-reviews`, (route) => {
    calls.push('sync-reviews');
    return route.fulfill(importStatus === 200 ? json(importBody) : { status: 409, body: 'agent run review history is full' });
  });
  await page.goto('/#reviews');
  await page.getByRole('button', { name: 'Local branches' }).click();
  await page.getByRole('group', { name: 'Review detail sections' }).getByRole('button', { name: 'Evidence' }).click();
  const summary = page.getByLabel('Run evidence summary');
  await expect(summary).toContainText('Branch pushed; pull request not created');
  await expect(page.getByRole('button', { name: 'Import change requests from GitHub' })).toHaveCount(0);
  await page.getByRole('button', { name: 'Retry authorized pull request' }).click();
  await expect(page.locator('.run-evidence-actions').getByRole('status')).toHaveText('Pull request created.');
  await expect(summary).toContainText('Pull request published', { timeout: 10_000 });
  await expect(page.getByRole('button', { name: 'Retry authorized pull request' })).toHaveCount(0);
  expect(publicationBody).toEqual({ candidate_sha: 'a'.repeat(40) });
  await page.getByRole('button', { name: 'Import change requests from GitHub' }).click();
  await expect(page.locator('.run-evidence-actions').getByRole('alert')).toHaveText('agent run review history is full');
  importStatus = 200;
  importBody = { wrong: true };
  await page.getByRole('button', { name: 'Import change requests from GitHub' }).click();
  await expect(page.locator('.run-evidence-actions').getByRole('alert')).toContainText('Invalid input');
  importBody = { imported: 2, run };
  await page.getByRole('button', { name: 'Import change requests from GitHub' }).click();
  await expect(page.locator('.run-evidence-actions').getByRole('status')).toHaveText('Imported 2 change requests from GitHub.');
  expect(calls).toEqual(['publish', 'sync-reviews', 'sync-reviews', 'sync-reviews']);
});

test('the Mock and Live switch selects the data source, keeps the page, and stays in the address', async ({ page, baseURL }) => {
  const local = new URL(baseURL!);
  local.hostname = '127.0.0.1';
  const projectRequests: string[] = [];
  await mockWorkspace(page, { providerReady: true });
  await page.route('**/api/v1/agent-runs', (route) => route.fulfill(json([evidenceRun])));
  await page.route(`**/api/v1/agent-runs/${runID}/diff`, (route) => route.fulfill(json({ run_id: runID, diff: '', truncated: false })));
  await page.route(`**/api/v1/agent-runs/${runID}/events`, (route) => route.fulfill(json([
    { sequence: 1, attempt: 2, at: now, kind: 'status', message: 'Attempt 2 claimed by worker dev-laptop' },
  ])));
  await page.route(`**/api/v1/agent-runs/${runID}/pull-request`, (route) => route.fulfill(json({
    number: 23, url: evidenceRun.pull_request_url, state: 'open', merged: false, head_sha: 'a'.repeat(40), checks: [], reviews: [] })));
  // A local address starts in Mock and offers the selector.
  await page.goto(`${local.origin}/#agents`);
  const mode = page.getByRole('radiogroup', { name: 'Data mode' });
  await expect(mode.getByRole('radio', { name: 'Mock' })).toBeChecked();
  await expect(page.locator('.agents-preview-notice')).toHaveText('ILLUSTRATIVE DATA');
  await expect(page.getByRole('heading', { name: 'Agent Profiles (6)' })).toBeVisible();
  await mode.getByText('Live').click();
  await expect(page).toHaveURL(/\?mode=live#agents$/);
  await expect(page.locator('.agents-preview-notice')).toHaveCount(0);
  await expect(page.getByRole('heading', { name: 'Agent Profiles (1)' })).toBeVisible();
  await expect(page.locator('.agents-design-preview .agent-row')).toContainText('Codex engineer');
  await page.getByRole('link', { name: 'Reviews' }).click();
  await expect(page).toHaveURL(/\?mode=live#reviews$/);
  await page.goto(`${local.origin}/?mode=mock#agents`);
  await expect(page.locator('.agents-preview-notice')).toHaveText('ILLUSTRATIVE DATA');
  // Projects has no fixtures: Mock says the inventory is Live-only instead of showing an empty one.
  await page.goto(`${local.origin}/?mode=mock#projects`);
  await page.route('**/api/v1/**', (route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname;
    if (/^\/api\/v1\/(projects|agent-runs|worktrees)(\/|$)/.test(path)) {
      projectRequests.push(`${request.method()} ${path}`);
    }
    return route.fallback();
  });
  await page.clock.install();
  projectRequests.length = 0;
  await page.reload();
  await expect(page.locator('.projects-live-badge')).toHaveText('No sample data');
  await expect(page.getByRole('heading', { name: 'Live data only' })).toBeVisible();
  await page.clock.fastForward(4_000);
  expect(projectRequests).toEqual([]);
  await page.goto(`${local.origin}/?mode=live#projects`);
  await expect(page.locator('.projects-live-badge')).toHaveText(/Worker inventory · live/i);
  await expect(page.getByRole('gridcell', { name: 'platform' })).toBeVisible();
  await expect.poll(() => projectRequests).toEqual(expect.arrayContaining([
    'GET /api/v1/projects', 'GET /api/v1/agent-runs',
  ]));
  projectRequests.length = 0;
  await page.goto(`${local.origin}/?mode=mock#projects`);
  await expect(page.getByRole('heading', { name: 'Live data only' })).toBeVisible();
  await page.clock.fastForward(4_000);
  expect(projectRequests).toEqual([]);
  // Off a local address there is no selector and no Mock, whatever the address says.
  await page.goto(`${baseURL}/?mode=mock#agents`);
  await expect(page.getByRole('heading', { name: 'Agent Profiles (1)' })).toBeVisible();
  await expect(page.locator('.agents-preview-notice')).toHaveCount(0);
  await expect(page.getByRole('radiogroup', { name: 'Data mode' })).toHaveCount(0);
  await page.goto(`${local.origin}/?mode=live#reviews`);
  await page.getByRole('button', { name: 'Local branches' }).click();
  await page.getByRole('group', { name: 'Review detail sections' }).getByRole('button', { name: 'Evidence' }).click();
  await expect(page.getByLabel('Run evidence summary')).toContainText('#7 Bound the claim response body');
  await expect(page.getByRole('region', { name: 'Run events' })).toContainText('Attempt 2 claimed by worker dev-laptop');
});
