import { expect, test } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;

// Runs against the isolated control plane: the plan is compiled from the workflow bound to the parent Objective.
test('a Task plan uses its parent Objective workflow and says which record chose it', async ({ page }, testInfo) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#objectives');
  const seeded = await page.evaluate(async (suffix) => {
    const send = async (path: string, body: unknown, method = 'POST') => {
      const response = await fetch(path, { method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
      if (!response.ok) throw new Error(`${path}: HTTP ${response.status} ${await response.text()}`);
      return response.json();
    };
    const writer = await send('/api/v1/agents', { name: `Binding writer ${suffix}`, provider: 'codex-cli', model: 'default',
      tools: ['code.write'], system_prompt: 'Write code.', goal_prompt: 'Build it.' });
    const reviewer = await send('/api/v1/agents', { name: `Binding reviewer ${suffix}`, provider: 'codex-cli', model: 'default',
      tools: ['git.diff'], system_prompt: 'Review code.', goal_prompt: 'Judge the integrated candidate.' });
    // Workflows list by name and Overview shows the first; a name that sorts last keeps this spec from replacing the
    // workflow other specs expect in the shared E2E control plane.
    const workflow = await send('/api/v1/workflows', { name: `zz E2E checkout flow ${suffix}`, description: 'Build and integrate.' });
    const node = (id: string, type: string, label: string, agentID = '') => ({ id, type, position: { x: 0, y: 0 },
      data: { label, description: label, agent_id: agentID, acceptance: type === 'agent-task' ? [`${label} works`] : [] } });
    const saved = await send(`/api/v1/workflows/${workflow.id}`, { name: workflow.name, description: workflow.description,
      status: workflow.status, nodes: [node('start', 'trigger', 'Start'), node('build', 'agent-task', 'Build', writer.id),
        node('integrate', 'integrate', 'Integrate'), node('review', 'code-reviewer', 'Review', reviewer.id)],
      edges: [{ id: 'a', source: 'start', target: 'build', label: '' }, { id: 'b', source: 'build', target: 'integrate', label: '' },
        { id: 'c', source: 'integrate', target: 'review', label: '' }] }, 'PUT');
    const projects = await fetch('/api/v1/projects').then((response) => response.json());
    const product = await send('/api/v1/products', { name: `Binding shop ${suffix}`, description: '',
      repository_ids: projects.map((project: { id: string }) => project.id) });
    const epic = await send('/api/v1/objectives', { title: `Checkout ${suffix}`, product_id: product.id, workflow_id: workflow.id });
    const task = await send('/api/v1/objectives', { title: `Payments ${suffix}`, kind: 'task', product_id: product.id,
      parent_id: epic.id });
    return { taskID: task.id as string, epicTitle: epic.title as string, version: saved.version as number };
  }, String(Date.now()));

  await page.goto(`/?mode=live&objective=${seeded.taskID}&tab=plan#objectives`);
  const form = page.getByRole('form', { name: 'Propose a plan' });
  await form.getByRole('combobox', { name: 'Repository checkout' }).click();
  await page.getByRole('listbox').getByRole('option').first().click();
  await form.getByRole('combobox', { name: 'Planning strategy' }).click();
  await page.getByRole('option', { name: /Use the effective workflow/ }).click();
  await form.getByRole('button', { name: 'Propose plan' }).click();
  await expect(page.getByText(`chosen by the objective "${seeded.epicTitle}"`)).toBeVisible();
  await expect(page.getByText(`version ${seeded.version}`, { exact: false }).first()).toBeVisible();
  await page.screenshot({ path: testInfo.outputPath('workflow-binding-plan.png'), fullPage: true });
  // Approve the plan so no proposal is left waiting in the shared E2E control plane, which other specs read.
  await page.getByRole('button', { name: 'Approve plan and start' }).click();
  await expect(page.getByRole('region', { name: /Work graph for Payments/ })).toBeVisible({ timeout: 60_000 });
});

test('Live Structure lists each workflow binding change, oldest first', async ({ page }) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#objectives');
  const seeded = await page.evaluate(async (suffix) => {
    const send = async (path: string, body: unknown, method = 'POST') => {
      const response = await fetch(path, { method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
      if (!response.ok) throw new Error(`${path}: HTTP ${response.status} ${await response.text()}`);
      return response.json();
    };
    const first = await send('/api/v1/workflows', { name: `zz E2E history first ${suffix}`, description: '' });
    const second = await send('/api/v1/workflows', { name: `zz E2E history second ${suffix}`, description: '' });
    const item = await send('/api/v1/objectives', { title: `History ${suffix}`, workflow_id: first.id });
    await send(`/api/v1/objectives/${item.id}`, { workflow_id: second.id }, 'PATCH');
    return { id: item.id as string, first: first.name as string, second: second.name as string,
      firstVersion: first.version as number, secondVersion: second.version as number };
  }, String(Date.now()));

  await page.goto(`/?mode=live&objective=${seeded.id}&tab=structure#objectives`);
  const history = page.getByRole('list', { name: 'Workflow binding history' }).getByRole('listitem');
  await expect(history).toHaveCount(2);
  await expect(history.nth(0)).toContainText(`none → ${seeded.first} (version ${seeded.firstVersion})`);
  await expect(history.nth(1)).toContainText(`${seeded.first} → ${seeded.second} (version ${seeded.secondVersion})`);
});

test('Mock Structure shows illustrative binding history without writing', async ({ page }, testInfo) => {
  const writes: string[] = [];
  page.on('request', (request) => { if (request.method() !== 'GET') writes.push(`${request.method()} ${request.url()}`); });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(`http://127.0.0.1:${dashboardPort}/?mode=mock&objective=OBJ-1520&tab=structure#objectives`);
  const history = page.getByRole('list', { name: 'Workflow binding history' }).getByRole('listitem');
  await expect(history).toHaveCount(2);
  await expect(history.nth(1)).toContainText('Ravi Kumar: Standard delivery → Reviewed delivery (version 1)');
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  await history.first().scrollIntoViewIfNeeded();
  await page.screenshot({ path: testInfo.outputPath('binding-history-390.png') });
  expect(writes).toEqual([]);
});
