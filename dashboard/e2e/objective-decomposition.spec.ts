import { expect, test } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;

// The isolated worker runs the fake Codex CLI, which answers decomposition with a fixed two-Task backlog.
// This proves the pipeline from the dashboard to admitted Tasks, not a model's decomposition quality.
for (const viewport of [{ name: 'desktop', width: 1672, height: 941 }, { name: 'mobile', width: 390, height: 844 }]) {
  test(`Live Objective decomposition runs on a real worker, shows a scope diff and adds the approved backlog (${viewport.name})`, async ({ page }, testInfo) => {
    test.setTimeout(120_000);
    await page.setViewportSize({ width: viewport.width, height: viewport.height });
    await page.goto('/?mode=live#objectives');
    const suffix = String(Date.now());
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
    }, suffix);
    await page.goto(`/?mode=live&objective=${objectiveID}#objectives`);
    await page.getByRole('button', { name: 'More objective actions' }).click();
    await page.getByRole('menuitem', { name: 'Decompose into Tasks…' }).click();
    const dialog = page.getByRole('dialog');
    await dialog.getByRole('combobox', { name: 'Decomposition agent (read-only)' }).click();
    await page.getByRole('option', { name: `Decomposer ${suffix}` }).click();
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
    await expect(dialog.getByRole('button', { name: 'Approve 0 selected Tasks' })).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    expect(await dialog.evaluate((element) => element.scrollWidth <= element.clientWidth)).toBe(true);
    await page.screenshot({ path: testInfo.outputPath(`decomposition-review-${viewport.name}.png`) });
    await dialog.getByRole('checkbox', { name: 'Approve E2E catalog task' }).check();
    await dialog.getByRole('checkbox', { name: 'Approve E2E payments task' }).check();
    await dialog.getByRole('button', { name: 'Approve 2 selected Tasks' }).click();
    await expect(catalog).toContainText('Approved by', { timeout: 15_000 });
    await expect(dialog.getByRole('checkbox')).toHaveCount(0);
    // Once every Task is approved the pass is settled: no scope diff or approval remains.
    await expect(dialog.getByRole('region', { name: 'Scope diff' })).toHaveCount(0);
    await expect(dialog.getByText('approved', { exact: true })).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath(`decomposition-dialog-${viewport.name}.png`) });
    await page.keyboard.press('Escape');

    await page.getByRole('tab', { name: 'Structure', exact: true }).click();

    const structure = page.getByRole('region', { name: 'Structure' });
    await expect(structure).toContainText('Children (2)');
    await structure.getByRole('button', { name: /E2E payments task/ }).click();
    await expect(page.getByRole('region', { name: 'Structure' })).toContainText('Depends on (1)');
    await expect(page.getByRole('region', { name: 'Structure' }).getByRole('button', { name: /E2E catalog task/ })).toBeVisible();
  });
}

test('Live decomposition waits for a person decision and resumes with the answer', async ({ page }, testInfo) => {
  test.setTimeout(120_000);
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#objectives');
  // The fake Codex CLI asks for a decision when the Objective says so, and decomposes once the resumed pass
  // carries the person's answer (the decision comes before the Objective in the prompt).
  const objectiveID = await page.evaluate(async (suffix) => {
    const send = async (path: string, body: unknown) => {
      const response = await fetch(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
      if (!response.ok) throw new Error(`${path}: HTTP ${response.status} ${await response.text()}`);
      return response.json();
    };
    await send('/api/v1/agents', { name: `Decider ${suffix}`, provider: 'codex-cli', model: 'default', tools: ['git.read'],
      system_prompt: 'Read only.', goal_prompt: 'Decompose.' });
    const projects = await fetch('/api/v1/projects').then((response) => response.json());
    const product = await send('/api/v1/products', { name: `Decision decomposition ${suffix}`, description: '',
      repository_ids: projects.map((project: { id: string }) => project.id) });
    return (await send('/api/v1/objectives', { title: `Payments ${suffix}`, description: 'E2E: ask for a decision.',
      product_id: product.id })).id as string;
  }, String(Date.now()));
  await page.goto(`/?mode=live&objective=${objectiveID}#objectives`);
  await page.getByRole('button', { name: 'More objective actions' }).click();
  await page.getByRole('menuitem', { name: 'Decompose into Tasks…' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByRole('combobox', { name: 'Decomposition agent (read-only)' }).click();
  await page.getByRole('option', { name: /Decider/ }).click();
  await dialog.getByRole('combobox', { name: 'Product checkout' }).click();
  await page.getByRole('listbox').getByRole('option').first().click();
  await dialog.getByRole('button', { name: 'Decompose with AI' }).click();

  const decision = dialog.getByRole('group', { name: 'Decision needed: E2E: which payment provider?' });
  await expect(decision).toBeVisible({ timeout: 90_000 });
  await expect(dialog.getByText('waiting for decision', { exact: true })).toBeVisible();
  await expect(dialog.getByRole('button', { name: 'Waiting for your decision' })).toBeDisabled();
  await expect(decision.getByRole('button', { name: 'Invoices' })).toBeVisible();
  await page.screenshot({ path: testInfo.outputPath('decomposition-decision-desktop.png') });
  await page.setViewportSize({ width: 390, height: 844 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  await page.screenshot({ path: testInfo.outputPath('decomposition-decision-mobile.png') });
  await page.setViewportSize({ width: 1672, height: 941 });

  await decision.getByRole('button', { name: 'Cards' }).click();
  await expect(dialog).toContainText('decided by local: Cards');
  // The resumed pass proposes its Tasks and, like any pass, creates them only on a person's approval (#627).
  await expect(dialog.getByRole('list', { name: 'Proposed Tasks' }).getByRole('listitem')).toHaveCount(2, { timeout: 90_000 });
  await expect(dialog.getByRole('group', { name: /Decision needed/ })).toHaveCount(0);
  await dialog.getByRole('checkbox', { name: 'Approve E2E catalog task' }).check();
  await dialog.getByRole('button', { name: 'Approve 1 selected Task' }).click();
  await expect(dialog.getByRole('list', { name: 'Proposed Tasks' }).getByRole('listitem').filter({ hasText: 'E2E catalog task' }))
    .toContainText('Approved by', { timeout: 15_000 });
});

test('Mock Objectives cannot start a decomposition', async ({ page }) => {
  const requests: string[] = [];
  page.on('request', (request) => { if (request.url().includes('/decomposition')) requests.push(request.url()); });
  await page.goto(`http://127.0.0.1:${dashboardPort}/#objectives`);
  await page.getByRole('button', { name: 'More objective actions' }).click();
  await expect(page.getByRole('menuitem', { name: 'Decompose into Tasks…' })).toBeDisabled();
  expect(requests).toEqual([]);
});
