import { expect, test } from '@playwright/test';

// The batch endpoints are intercepted because the isolated control plane cannot reach GitHub issues; the panel's request
// and its rendering of the aggregate, including a run that succeeded without a handoff, are what is under test.
test('Live issue batch panel starts one batch and shows per-issue status', async ({ page }) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#agents');
  const agentID = await page.evaluate(async (suffix) => {
    const response = await fetch('/api/v1/agents', { method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name: `Batch engineer ${suffix}`, provider: 'codex-cli', model: 'default', tools: ['code.write'],
        system_prompt: 'Build.', goal_prompt: 'Build.' }) });
    return (await response.json()).id as string;
  }, String(Date.now()));
  const status = { id: 'b'.repeat(32), counts: { succeeded: 1, needs_handoff: 1, queued: 1 }, runs: [
    { issue_number: 7, issue_title: 'Bound the claim body', run_id: '1'.repeat(32), status: 'succeeded', needs_handoff: true },
    { issue_number: 12, issue_title: 'Add retry budget', run_id: '2'.repeat(32), status: 'queued' }] };
  const posted: unknown[] = [];
  await page.route('**/api/v1/issue-batches', (route) => { posted.push(route.request().postDataJSON());
    return route.fulfill({ status: 201, contentType: 'application/json', body: JSON.stringify(status) }); });
  await page.route('**/api/v1/issue-batches/*', (route) => route.fulfill({ status: 200, contentType: 'application/json',
    body: JSON.stringify(status) }));
  await page.goto(`/?mode=live&profile=${agentID}#agents`);
  await page.getByRole('tab', { name: 'Run History' }).click();
  const panel = page.getByRole('region', { name: 'Issue batch' });
  await panel.getByRole('combobox', { name: 'Checkout' }).click();
  await page.getByRole('listbox').getByRole('option').first().click();
  await panel.getByRole('textbox', { name: 'Issue numbers' }).fill('7, #12, 7');
  await panel.getByRole('button', { name: 'Start batch' }).click();
  await expect(panel.getByRole('status')).toContainText('1 needs handoff');
  await expect(panel.getByRole('list', { name: 'Batch runs' })).toContainText('needs handoff #7 Bound the claim body');
  expect(posted).toEqual([{ agent_id: agentID, project_id: expect.any(String), issue_numbers: [7, 12],
    id: expect.stringMatching(/^[a-f0-9]{32}$/) }]);
});

test('Restarting a batch after a lost response says it was already started', async ({ page }) => {
  await page.goto('/?mode=live#agents');
  const agentID = await page.evaluate(async (suffix) => {
    const response = await fetch('/api/v1/agents', { method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name: `Batch retry engineer ${suffix}`, provider: 'codex-cli', model: 'default', tools: ['code.write'],
        system_prompt: 'Build.', goal_prompt: 'Build.' }) });
    return (await response.json()).id as string;
  }, String(Date.now()));
  const status = { id: 'b'.repeat(32), counts: { queued: 1 }, runs: [
    { issue_number: 7, issue_title: 'Bound the claim body', run_id: '1'.repeat(32), status: 'queued' }] };
  const posted: string[] = [];
  await page.route('**/api/v1/issue-batches', (route) => {
    posted.push(route.request().postDataJSON().id);
    if (posted.length === 1) return route.abort();
    // As the control plane does, only a repeated id is answered as replayed.
    return route.fulfill({ status: 201, contentType: 'application/json',
      body: JSON.stringify({ ...status, replayed: posted.indexOf(posted.at(-1)!) < posted.length - 1 }) });
  });
  await page.route('**/api/v1/issue-batches/*', (route) => route.fulfill({ status: 200, contentType: 'application/json',
    body: JSON.stringify(status) }));
  await page.goto(`/?mode=live&profile=${agentID}#agents`);
  await page.getByRole('tab', { name: 'Run History' }).click();
  const panel = page.getByRole('region', { name: 'Issue batch' });
  await panel.getByRole('combobox', { name: 'Checkout' }).click();
  await page.getByRole('listbox').getByRole('option').first().click();
  await panel.getByRole('textbox', { name: 'Issue numbers' }).fill('7');
  const start = panel.getByRole('button', { name: 'Start batch' });
  await start.click();
  await expect(panel.getByRole('alert')).toBeVisible();
  await start.click();
  await expect(panel.getByRole('alert')).toContainText('This batch was already started');
  for (const [width, height] of [[1672, 941], [390, 844]]) {
    await page.setViewportSize({ width, height });
    // The phone layout shows the profile editor, and with it the panel, only behind "Manage profiles".
    if (width === 390) {
      await page.getByRole('button', { name: /^Manage profiles/ }).click();
      await page.getByRole('tab', { name: 'Run History' }).click();
    }
    await panel.getByRole('alert').scrollIntoViewIfNeeded();
    await expect(panel.getByRole('alert')).toBeInViewport();
    await page.screenshot({ path: `test-results/resubmitted-batch-${width}.png` });
  }
  await start.click();
  await expect(panel.getByRole('alert')).toBeHidden();
  await expect.poll(() => posted.length).toBe(3);
  expect(posted).toEqual([expect.stringMatching(/^[a-f0-9]{32}$/), posted[0], expect.any(String)]);
  expect(posted[2]).not.toBe(posted[0]);
});
