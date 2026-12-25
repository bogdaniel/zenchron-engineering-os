import { expect, test, type Page } from '@playwright/test';

// The run endpoint is intercepted to lose a response; the ids the dashboard sends are what is under test (#937).
/** Opens the queue dialog of a new profile with the run POST intercepted: the first response is lost and a repeated
 * id answers with the run it named, marked replayed, in `resubmitted` status. */
async function loseFirstResponse(page: Page, resubmitted: string) {
  await page.goto('/?mode=live#agents');
  const agentID = await page.evaluate(async (suffix) => {
    const response = await fetch('/api/v1/agents', { method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name: `Retry engineer ${suffix}`, provider: 'codex-cli', model: 'default', tools: ['code.write'],
        system_prompt: 'Build.', goal_prompt: 'Build.' }) });
    return (await response.json()).id as string;
  }, String(Date.now()));
  const posted: { id: string }[] = [];
  await page.route('**/api/v1/agent-runs', (route) => {
    if (route.request().method() !== 'POST') return route.continue();
    const body = route.request().postDataJSON();
    posted.push(body);
    if (posted.length === 1) return route.abort();
    const now = new Date().toISOString();
    return route.fulfill({ status: 202, contentType: 'application/json', body: JSON.stringify({ id: body.id,
      agent_id: body.agent_id, agent_name: 'Retry engineer', project_id: body.project_id, project_name: 'repo',
      worker_id: 'c'.repeat(32), worker_name: 'worker', branch: 'zenchron/agent-run/1', prompt: body.prompt,
      replayed: body.id === posted[0].id, status: body.id === posted[0].id ? resubmitted : 'queued', attempts: 0, created_at: now, updated_at: now }) });
  });
  await page.goto(`/?mode=live&profile=${agentID}#agents`);
  const dialog = page.getByRole('dialog', { name: 'Queue agent run' });
  async function queue() {
    await page.getByRole('button', { name: 'Run Agent' }).click();
    await dialog.getByLabel('Task prompt').fill('Summarize the project');
    await dialog.getByRole('button', { name: 'Queue run', exact: true }).click();
  }
  return { posted, dialog, queue };
}

test('Queueing again after a lost response repeats the submission id', async ({ page }) => {
  const { posted, dialog, queue } = await loseFirstResponse(page, 'queued');
  await queue();
  await expect(dialog.getByRole('alert')).toBeVisible();
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  await queue();
  // Still queued, so only the replay marker tells it apart from a new run.
  await expect(dialog.getByRole('alert')).toContainText(`already queued as run ${posted[0].id.slice(0, 8)} (queued)`);
  await dialog.getByRole('button', { name: 'Queue run', exact: true }).click();
  await expect(dialog).toBeHidden();
  expect(posted.map((body) => body.id)).toEqual([expect.stringMatching(/^[a-f0-9]{32}$/), posted[0].id, expect.any(String)]);
  expect(posted[2].id).not.toBe(posted[0].id);
});

test('Resubmitting a run that already finished says so instead of reporting a new one', async ({ page }) => {
  const { posted, dialog, queue } = await loseFirstResponse(page, 'succeeded');
  await queue();
  await expect(dialog.getByRole('alert')).toBeVisible();
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  await queue();
  await expect(dialog.getByRole('alert')).toContainText(`already queued as run ${posted[0].id.slice(0, 8)} (succeeded)`);
  for (const [width, height] of [[1672, 941], [390, 844]]) {
    await page.setViewportSize({ width, height });
    await expect(dialog.getByRole('alert')).toBeInViewport();
    await page.screenshot({ path: `test-results/resubmitted-run-${width}.png` });
  }
  await dialog.getByRole('button', { name: 'Queue run', exact: true }).click();
  await expect(dialog).toBeHidden();
  expect(posted[2].id).not.toBe(posted[0].id);
});
