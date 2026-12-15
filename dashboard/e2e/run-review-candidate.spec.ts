import { expect, test } from '@playwright/test';
import type { Page } from '@playwright/test';

// #1107: a run review names the candidate whose diff was viewed (its commit at its diff attempt), so feedback never
// lands on, or requeues, a later attempt nobody reviewed.
const runID = '0123456789abcdef0123456789abcdef';
const firstCommit = '0123456789abcdef0123456789abcdef01234567';
const secondCommit = '89abcdef0123456789abcdef0123456789abcdef';
type ReviewBody = { comment: string; commit_sha: string; diff_attempt: number };

/** One finished run whose candidate the test moves; review posts are recorded and answered like the control plane. */
async function serveRun(page: Page) {
  const server = { commit: firstCommit, attempt: 1, posts: [] as { action: string; body: ReviewBody }[] };
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({ status: 200, contentType: 'application/json',
    body: JSON.stringify({ authenticated: true, local: true, login: 'Local workspace' }) }));
  await page.route('**/api/v1/agent-runs', (route) => route.fulfill({ status: 200, contentType: 'application/json',
    body: JSON.stringify([{
      id: runID, agent_id: 'abcdefabcdefabcdefabcdefabcdefab', agent_name: 'Code Reviewer',
      project_id: 'fedcbafedcbafedcbafedcbafedcbafe', project_name: 'Nova Platform',
      worker_id: 'abcdefabcdefabcdefabcdefabcdefab', worker_name: 'Mac',
      branch: `zenchron/agent-run/${runID}`, base_branch: 'main', prompt: 'Bound the retry', status: 'succeeded',
      attempts: server.attempt, commit_sha: server.commit, diff_attempt: server.attempt, diff_available: true,
      diff_truncated: false, can_request_changes: true, review_comments: [],
      created_at: new Date().toISOString(), updated_at: new Date().toISOString(),
    }]),
  }));
  await page.route('**/api/v1/agent-runs/*/diff', (route) => route.fulfill({ status: 200, contentType: 'application/json',
    body: JSON.stringify({ run_id: runID, truncated: false, commit_sha: server.commit, diff_attempt: server.attempt,
      diff: `diff --git a/retry.go b/retry.go\n--- a/retry.go\n+++ b/retry.go\n@@ -1 +1 @@\n-old\n+attempt ${server.attempt}\n` }),
  }));
  for (const action of ['comments', 'request-changes']) {
    await page.route(`**/api/v1/agent-runs/*/${action}`, async (route) => {
      server.posts.push({ action, body: route.request().postDataJSON() as ReviewBody });
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ ok: true }) });
    });
  }
  return server;
}

async function openLocalBranch(page: Page) {
  await page.goto('/');
  await page.getByRole('link', { name: 'Reviews', exact: true }).click();
  await page.getByRole('button', { name: 'Local branches' }).click();
  await expect(page.locator('.reviews-code-editor .view-lines')).toContainText('+attempt 1');
}

test('run review sends the viewed attempt commit', async ({ page }) => {
  const server = await serveRun(page);
  await openLocalBranch(page);
  await page.getByRole('textbox', { name: 'Review comment' }).fill('Bound the retry loop.');
  await page.getByRole('button', { name: 'Request changes' }).click();
  await expect.poll(() => server.posts).toEqual([{ action: 'request-changes',
    body: { comment: 'Bound the retry loop.', commit_sha: firstCommit, diff_attempt: 1 } }]);
});

test('run review is blocked when a later attempt replaces the viewed diff', async ({ page }) => {
  for (const viewport of [{ width: 1672, height: 941 }, { width: 390, height: 844 }]) {
    await page.setViewportSize(viewport);
    const server = await serveRun(page);
    await openLocalBranch(page);
    await page.getByRole('textbox', { name: 'Review comment' }).fill('Feedback written for attempt 1.');
    server.commit = secondCommit;
    server.attempt = 2;
    await expect(page.locator('.reviews-code-editor .view-lines')).toContainText('+attempt 2', { timeout: 10_000 });
    const alert = page.locator('.reviews-comment-composer').getByRole('alert');
    await expect(alert).toContainText(`from commit ${firstCommit.slice(0, 12)} (attempt 1) to commit ${secondCommit.slice(0, 12)} (attempt 2)`);
    await expect(page.getByRole('button', { name: 'Add comment' })).toBeDisabled();
    await expect(page.getByRole('button', { name: 'Request changes' })).toBeDisabled();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await alert.scrollIntoViewIfNeeded();
    await page.screenshot({ path: test.info().outputPath(`moved-candidate-${viewport.width}.png`) });
    await page.getByRole('button', { name: 'I reviewed the current candidate' }).click();
    await expect(alert).toHaveCount(0);
    await page.getByRole('button', { name: 'Add comment' }).click();
    await expect.poll(() => server.posts).toEqual([{ action: 'comments',
      body: { comment: 'Feedback written for attempt 1.', commit_sha: secondCommit, diff_attempt: 2 } }]);
    await page.unrouteAll({ behavior: 'ignoreErrors' });
  }
});

test('run review opened from a run link asks for the diff before feedback', async ({ page }) => {
  const server = await serveRun(page);
  await page.goto(`/?run=${runID}#reviews`);
  await page.getByRole('textbox', { name: 'Review comment' }).fill('Not reviewed yet.');
  await expect(page.getByText('Open Code changes to review this run\'s diff before sending feedback.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Request changes' })).toBeDisabled();
  await page.getByRole('button', { name: 'Code changes' }).click();
  await expect(page.locator('.reviews-code-editor .view-lines')).toContainText('+attempt 1');
  await page.getByRole('button', { name: 'Request changes' }).click();
  await expect.poll(() => server.posts.map((post) => post.body.commit_sha)).toEqual([firstCommit]);
});


test('commitless failure feedback carries attempt provenance without a diff', async ({ page }) => {
  const server = await serveRun(page);
  await page.unroute('**/api/v1/agent-runs');
  await page.route('**/api/v1/agent-runs', (route) => route.fulfill({ status: 200, contentType: 'application/json',
    body: JSON.stringify([{
      id: runID, agent_id: 'abcdefabcdefabcdefabcdefabcdefab', agent_name: 'Code Reviewer',
      project_id: 'fedcbafedcbafedcbafedcbafedcbafe', project_name: 'Nova Platform',
      worker_id: 'abcdefabcdefabcdefabcdefabcdefab', worker_name: 'Mac', branch: `zenchron/agent-run/${runID}`,
      base_branch: 'main', prompt: 'Diagnose the failed attempt', status: 'failed', attempts: 1,
      diff_available: false, can_request_changes: false, can_request_attempt_remediation: true, review_comments: [],
      attempt_log: [{ attempt: 1, worker_id: 'abcdefabcdefabcdefabcdefabcdefab', execution_id: 'fedcbafedcbafedcbafedcbafedcbafe',
        started_at: new Date().toISOString(), status: 'failed',
        finished_at: new Date().toISOString(), source_baseline: firstCommit }],
      created_at: new Date().toISOString(), updated_at: new Date().toISOString(),
    }]),
  }));
  await page.goto('/');
  await page.getByRole('link', { name: 'Reviews', exact: true }).click();
  await page.getByRole('button', { name: 'Local branches' }).click();
  await expect(page.getByRole('textbox', { name: 'Review comment' })).toBeEnabled();
  await page.screenshot({ path: test.info().outputPath('commitless-attempt-feedback.png') });
  await expect(page.getByText('Open Code changes to review this run\'s diff before sending feedback.')).toHaveCount(0);
  await page.getByRole('textbox', { name: 'Review comment' }).fill('Retry with the configured provider.');
  await page.getByRole('button', { name: 'Request changes' }).click();
  await expect.poll(() => server.posts).toEqual([{ action: 'request-changes', body: {
    comment: 'Retry with the configured provider.', feedback_type: 'attempt-remediation', attempt: 1,
    execution_id: 'fedcbafedcbafedcbafedcbafedcbafe', source_baseline: firstCommit,
  } }]);
});

test('commitless attempt feedback is disabled without its source baseline', async ({ page }) => {
  const server = await serveRun(page);
  await page.unroute('**/api/v1/agent-runs');
  await page.route('**/api/v1/agent-runs', (route) => route.fulfill({ status: 200, contentType: 'application/json',
    body: JSON.stringify([{
      id: runID, agent_id: 'abcdefabcdefabcdefabcdefabcdefab', agent_name: 'Code Reviewer',
      project_id: 'fedcbafedcbafedcbafedcbafedcbafe', project_name: 'Nova Platform',
      worker_id: 'abcdefabcdefabcdefabcdefabcdefab', worker_name: 'Mac', branch: `zenchron/agent-run/${runID}`,
      base_branch: 'main', prompt: 'Diagnose the failed attempt', status: 'failed', attempts: 1,
      diff_available: false, can_request_changes: true, can_request_attempt_remediation: false, review_comments: [],
      attempt_log: [{ attempt: 1, worker_id: 'abcdefabcdefabcdefabcdefabcdefab', execution_id: 'fedcbafedcbafedcbafedcbafedcbafe',
        started_at: new Date().toISOString(), status: 'failed', finished_at: new Date().toISOString(), source_baseline: '' }],
      created_at: new Date().toISOString(), updated_at: new Date().toISOString(),
    }]),
  }));
  await page.goto('/');
  await page.getByRole('link', { name: 'Reviews', exact: true }).click();
  await page.getByRole('button', { name: 'Local branches' }).click();
  await expect(page.getByRole('textbox', { name: 'Review comment' })).toBeDisabled();
  await expect(page.getByRole('button', { name: 'Add comment' })).toBeDisabled();
  await expect(page.getByRole('button', { name: 'Request changes' })).toBeDisabled();
  expect(server.posts).toEqual([]);
});
