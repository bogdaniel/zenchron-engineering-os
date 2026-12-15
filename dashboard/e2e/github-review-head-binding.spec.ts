import { expect, test } from '@playwright/test';
import type { Page, Route } from '@playwright/test';

// #1060: a GitHub review is published only for the head whose diff the operator viewed on the Code changes tab.
const projectID = 'fedcbafedcbafedcbafedcbafedcbafe';
const firstHead = '0123456789abcdef0123456789abcdef01234567';
const newerHead = '89abcdef0123456789abcdef0123456789abcdef';
const short = (sha: string) => sha.slice(0, 12);
type Review = { body: string; event: string; head_sha: string };

const serveRequestedHead = (route: Route, requestedHead: string) => route.fulfill({ status: 200,
  contentType: 'application/json', body: JSON.stringify({ head_sha: requestedHead, diff: 'diff --git a/retry.go b/retry.go' }) });

/** Pull request 42 of one connected repository; its listed head and diff responses are controlled by the test. */
async function servePullRequest(page: Page, serveDiff: (route: Route, requestedHead: string) => Promise<void> = serveRequestedHead) {
  const server = { listedHead: firstHead, submittedReviews: [] as Review[] };
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({ status: 200, contentType: 'application/json',
    body: JSON.stringify({ authenticated: true, local: true, login: 'Local workspace' }) }));
  await page.route('**/api/v1/agent-runs', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: '[]' }));
  await page.route('**/api/v1/projects', (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: JSON.stringify([{
      id: projectID, name: 'Nova Platform', branch: 'main', git_remote: 'github.com/acme/platform',
      worker_id: '0123456789abcdef0123456789abcdef', worker_name: 'Mac', last_seen: new Date().toISOString(),
      worker_status: 'online',
    }]),
  }));
  await page.route(`**/api/v1/projects/${projectID}/pull-requests`, (route) => route.fulfill({
    status: 200, contentType: 'application/json', body: JSON.stringify([{
      number: 42, title: 'Reviewed change', state: 'open', html_url: 'https://github.com/acme/platform/pull/42',
      body: '', draft: false, updated_at: new Date().toISOString(), user: { login: 'maya' },
      head: { ref: 'feature/reviewed-change', sha: server.listedHead }, base: { ref: 'main' },
    }]),
  }));
  await page.route(`**/api/v1/projects/${projectID}/issues`, (route) => route.fulfill({ status: 200, body: '[]' }));
  await page.route(`**/api/v1/projects/${projectID}/pull-requests/42/diff?**`,
    (route) => serveDiff(route, new URL(route.request().url()).searchParams.get('head_sha') ?? ''));
  await page.route(`**/api/v1/projects/${projectID}/pull-requests/42/reviews`, async (route) => {
    const review = route.request().postDataJSON() as Review;
    server.submittedReviews.push(review);
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({
      status: 'submitted', head_sha: review.head_sha, published_as: review.event, agent_run_linked: false,
      agent_run_queued: false,
    }) });
  });
  return server;
}

/** Moves the listed head and triggers the pull request list refetch. */
async function moveListedHead(page: Page, server: { listedHead: string }, head: string) {
  server.listedHead = head;
  await page.evaluate(() => window.dispatchEvent(new Event('visibilitychange')));
}

const detailSection = (page: Page, name: string) =>
  page.getByRole('group', { name: 'Review detail sections' }).getByRole('button', { name, exact: true });
const inspectedHeadLabel = (page: Page) => page.locator('.reviews-governance-row b').nth(2);
const movedNotice = `The pull request head moved from ${short(firstHead)} to ${short(newerHead)} after this review ` +
  'was started. Review the current changes before submitting.';

test('a review drafted on one head is never published against a newer head', async ({ page }) => {
  // The draft is bound to the inspected head; a refetch that moves the head must not rebind it.
  await page.setViewportSize({ width: 1672, height: 941 });
  const server = await servePullRequest(page);
  await page.goto('/?mode=live#reviews');
  await expect(inspectedHeadLabel(page)).toHaveText(short(firstHead));
  await detailSection(page, 'Conversations').click();
  const reviewInput = page.getByLabel('GitHub pull request review');
  await reviewInput.fill('Written against the first head.');

  await moveListedHead(page, server, newerHead);
  await expect(inspectedHeadLabel(page)).toHaveText(short(newerHead));
  const composer = page.locator('.reviews-github-composer');
  await expect(composer.getByRole('alert')).toHaveText(movedNotice);
  await expect(composer.getByRole('button', { name: 'Request changes' })).toBeDisabled();
  await expect(composer.getByRole('button', { name: 'Comment', exact: true })).toBeDisabled();
  await expect(reviewInput).toHaveValue('Written against the first head.');
  expect(server.submittedReviews, 'nothing is published while the draft belongs to another head').toEqual([]);

  // Re-reviewing is explicit: the operator confirms the current head, and only then can the draft be sent for it.
  await composer.getByRole('button', { name: 'I reviewed the current head' }).click();
  await expect(composer.getByRole('alert')).toHaveCount(0);
  await composer.getByRole('button', { name: 'Request changes' }).click();
  await expect(composer.getByRole('status')).toHaveText('Changes requested on GitHub.');
  expect(server.submittedReviews).toEqual([
    { body: 'Written against the first head.', event: 'REQUEST_CHANGES', head_sha: newerHead }]);
});

test('a review typed after a newer diff replaced the viewed one in place needs an explicit re-review', async ({ page }) => {
  // The operator reads the first head's diff without typing; a refetch swaps in the newer head's diff on the same tab.
  await page.setViewportSize({ width: 1672, height: 941 });
  const server = await servePullRequest(page);
  await page.goto('/?mode=live#reviews');
  await expect(inspectedHeadLabel(page)).toHaveText(short(firstHead));
  await expect(detailSection(page, 'Code changes')).toHaveAttribute('aria-pressed', 'true');

  await moveListedHead(page, server, newerHead);
  await expect(inspectedHeadLabel(page)).toHaveText(short(newerHead));
  await detailSection(page, 'Conversations').click();
  const reviewInput = page.getByLabel('GitHub pull request review');
  await reviewInput.fill('Written from the first head diff.');

  const composer = page.locator('.reviews-github-composer');
  await expect(composer.getByRole('alert')).toHaveText(movedNotice);
  await expect(composer.getByRole('button', { name: 'Request changes' })).toBeDisabled();
  await expect(composer.getByRole('button', { name: 'Comment', exact: true })).toBeDisabled();
  await composer.getByRole('button', { name: 'Comment', exact: true }).click({ force: true });
  // Clearing and retyping the draft never re-binds it to the head on screen.
  await reviewInput.fill('');
  await reviewInput.fill('Retyped from the first head diff.');
  await expect(composer.getByRole('alert')).toHaveText(movedNotice);
  await expect(composer.getByRole('button', { name: 'Comment', exact: true })).toBeDisabled();
  await page.screenshot({ path: test.info().outputPath('replaced-diff-desktop.png') });
  await page.setViewportSize({ width: 390, height: 844 });
  await composer.getByRole('alert').scrollIntoViewIfNeeded();
  await page.screenshot({ path: test.info().outputPath('replaced-diff-mobile.png') });
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  expect(server.submittedReviews, 'a review written from the replaced diff is never published').toEqual([]);

  await composer.getByRole('button', { name: 'I reviewed the current head' }).click();
  await expect(composer.getByRole('alert')).toHaveCount(0);
  await composer.getByRole('button', { name: 'Comment', exact: true }).click();
  await expect(composer.getByRole('status')).toBeVisible();
  expect(server.submittedReviews).toEqual([
    { body: 'Retyped from the first head diff.', event: 'COMMENT', head_sha: newerHead }]);
});

test('a review is blocked until the current head diff is viewed, even after it loads', async ({ page }) => {
  // A diff that loaded behind another tab was never inspected, so the draft has no head to be published against.
  await page.setViewportSize({ width: 1672, height: 941 });
  let releaseDiff = () => {};
  const diffHeld = new Promise<void>((resolve) => { releaseDiff = resolve; });
  const server = await servePullRequest(page, async (route, requestedHead) => {
    await diffHeld;
    await serveRequestedHead(route, requestedHead);
  });
  await page.goto('/?mode=live#reviews');
  await detailSection(page, 'Conversations').click();
  const reviewInput = page.getByLabel('GitHub pull request review');
  await reviewInput.fill('Written without reading the diff.');
  releaseDiff();
  await expect(inspectedHeadLabel(page)).toHaveText(short(firstHead));

  const composer = page.locator('.reviews-github-composer');
  await expect(composer.getByRole('alert')).toHaveText(`No diff for the current head ${short(firstHead)} was inspected ` +
    'before this review was started. Review the current changes before submitting.');
  await expect(composer.getByRole('button', { name: 'I reviewed the current head' })).toBeDisabled();
  await expect(composer.getByRole('button', { name: 'Comment', exact: true })).toBeDisabled();
  await composer.getByRole('button', { name: 'Comment', exact: true }).click({ force: true });
  expect(server.submittedReviews, 'a review for an unviewed diff is never published').toEqual([]);

  await detailSection(page, 'Code changes').click();
  await detailSection(page, 'Conversations').click();
  await expect(composer.getByRole('alert')).toHaveCount(0);
  await expect(reviewInput).toHaveValue('Written without reading the diff.');
  await composer.getByRole('button', { name: 'Comment', exact: true }).click();
  await expect(composer.getByRole('status')).toBeVisible();
  expect(server.submittedReviews).toEqual([
    { body: 'Written without reading the diff.', event: 'COMMENT', head_sha: firstHead }]);
});

for (const [scenario, diffForNewerHead] of [['still serves the inspected head', 'inspected'], ['fails', 'failed']] as const) {
  test(`a review typed after the listed head moved is blocked while the diff route ${scenario}`, async ({ page }) => {
    // The bound head comes from the diff the operator inspected, never from the refreshed pull request list.
    await page.setViewportSize({ width: 1672, height: 941 });
    const server = await servePullRequest(page, (route, requestedHead) => requestedHead !== firstHead && diffForNewerHead === 'failed'
      ? route.fulfill({ status: 502, contentType: 'text/plain', body: 'GitHub diff unavailable' })
      : serveRequestedHead(route, firstHead));
    await page.goto('/?mode=live#reviews');
    await expect(inspectedHeadLabel(page)).toHaveText(short(firstHead));

    await moveListedHead(page, server, newerHead);
    await expect(inspectedHeadLabel(page)).not.toHaveText(short(firstHead));
    await detailSection(page, 'Conversations').click();
    await page.getByLabel('GitHub pull request review').fill('Written from the first head diff.');

    const composer = page.locator('.reviews-github-composer');
    await expect(composer.getByRole('alert')).toHaveText(movedNotice);
    await expect(composer.getByRole('button', { name: 'I reviewed the current head' })).toBeDisabled();
    await expect(composer.getByRole('button', { name: 'Request changes' })).toBeDisabled();
    await expect(composer.getByRole('button', { name: 'Comment', exact: true })).toBeDisabled();
    await composer.getByRole('button', { name: 'Request changes' }).click({ force: true });
    await page.screenshot({ path: test.info().outputPath(`stale-head-${diffForNewerHead}-desktop.png`) });
    await page.setViewportSize({ width: 390, height: 844 });
    await expect(composer.getByRole('alert')).toBeVisible();
    await composer.getByRole('alert').scrollIntoViewIfNeeded();
    await page.screenshot({ path: test.info().outputPath(`stale-head-${diffForNewerHead}-mobile.png`) });
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    expect(server.submittedReviews, 'a review written from another head diff is never published').toEqual([]);
  });
}
