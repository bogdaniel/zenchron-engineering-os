import { expect, test } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;

// The isolated worker runs the fake Codex CLI, which answers decomposition with a fixed two-Task backlog.
// This proves the pipeline from the dashboard to admitted Tasks, not a model's decomposition quality.
test('Live Objective decomposition runs on a real worker, shows a scope diff and adds the approved backlog', async ({ page }, testInfo) => {
  test.setTimeout(120_000);
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#objectives');
  const objectiveID = await page.evaluate(async (suffix) => {
    const send = async (path: string, body: unknown) => {
      const response = await fetch(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
      if (!response.ok) throw new Error(`${path}: HTTP ${response.status} ${await response.text()}`);
      return response.json();
    };
    await send('/api/v1/agents', { name: `Decomposer ${suffix}`, provider: 'codex-cli', model: 'default', tools: ['git.read'],
      system_prompt: 'Read only.', goal_prompt: 'Decompose.' });
    const projects = await fetch('/api/v1/projects').then((response) => response.json());
    const product = await send('/api/v1/products', { name: `Decomposition shop ${suffix}`, description: '',
      repository_ids: projects.map((project: { id: string }) => project.id) });
    return (await send('/api/v1/objectives', { title: `Storefront ${suffix}`, product_id: product.id })).id as string;
  }, String(Date.now()));
  await page.goto(`/?mode=live&objective=${objectiveID}#objectives`);
  await page.getByRole('button', { name: 'More objective actions' }).click();
  await page.getByRole('menuitem', { name: 'Decompose into Tasks…' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByRole('combobox', { name: 'Decomposition agent (read-only)' }).click();
  await page.getByRole('option', { name: /Decomposer/ }).click();
  await dialog.getByRole('combobox', { name: 'Product checkout' }).click();
  await page.getByRole('listbox').getByRole('option').first().click();
  await dialog.getByRole('button', { name: 'Decompose with AI' }).click();
  const proposed = dialog.getByRole('list', { name: 'Proposed Tasks' });
  await expect(proposed.getByRole('listitem')).toHaveCount(2, { timeout: 90_000 });
  const catalog = proposed.getByRole('listitem').filter({ hasText: 'E2E catalog task' });
  await expect(catalog).toContainText('Why: E2E: the catalog comes first');
  // Estimates are labelled as the agent's, never shown as measured facts.
  await expect(catalog).toContainText('Estimate (agent): medium risk, effort M');
  const diff = dialog.getByRole('region', { name: 'Scope diff' });
  await expect(diff.getByRole('list', { name: 'New Tasks' }).getByRole('listitem')).toHaveText(['E2E catalog task', 'E2E payments task']);
  await expect(diff).toContainText('Reuse existing issues (0)');
  await expect(diff).toContainText('Existing children, unchanged (0)');
  await page.screenshot({ path: testInfo.outputPath('decomposition-review.png') });
  await dialog.getByRole('checkbox', { name: 'Approve E2E catalog task' }).check();
  await dialog.getByRole('checkbox', { name: 'Approve E2E payments task' }).check();
  await dialog.getByRole('button', { name: 'Approve 2 selected Tasks' }).click();
  await expect(catalog).toContainText('Approved by', { timeout: 15_000 });
  await expect(dialog.getByRole('checkbox')).toHaveCount(0);
  await page.screenshot({ path: testInfo.outputPath('decomposition-dialog.png') });
  await page.keyboard.press('Escape');

  await page.getByRole('tab', { name: 'Structure', exact: true }).click();

  const structure = page.getByRole('region', { name: 'Structure' });
  await expect(structure).toContainText('Children (2)');
  await structure.getByRole('button', { name: /E2E payments task/ }).click();
  await expect(page.getByRole('region', { name: 'Structure' })).toContainText('Depends on (1)');
  await expect(page.getByRole('region', { name: 'Structure' }).getByRole('button', { name: /E2E catalog task/ })).toBeVisible();
});

test('Mock Objectives cannot start a decomposition', async ({ page }) => {
  const requests: string[] = [];
  page.on('request', (request) => { if (request.url().includes('/decomposition')) requests.push(request.url()); });
  await page.goto(`http://127.0.0.1:${dashboardPort}/#objectives`);
  await page.getByRole('button', { name: 'More objective actions' }).click();
  await expect(page.getByRole('menuitem', { name: 'Decompose into Tasks…' })).toBeDisabled();
  expect(requests).toEqual([]);
});
