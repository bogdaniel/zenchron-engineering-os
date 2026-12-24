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
