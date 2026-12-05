import { expect, test } from '@playwright/test';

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
    // Workflows list by name and Overview shows the first; a name that sorts last keeps this spec from replacing the
    // workflow other specs expect in the shared E2E control plane.
    const workflow = await send('/api/v1/workflows', { name: `zz E2E checkout flow ${suffix}`, description: 'Build and integrate.' });
    const node = (id: string, type: string, label: string, agentID = '') => ({ id, type, position: { x: 0, y: 0 },
      data: { label, description: label, agent_id: agentID, acceptance: type === 'agent-task' ? [`${label} works`] : [] } });
    const saved = await send(`/api/v1/workflows/${workflow.id}`, { name: workflow.name, description: workflow.description,
      status: workflow.status, nodes: [node('start', 'trigger', 'Start'), node('build', 'agent-task', 'Build', writer.id),
        node('integrate', 'integrate', 'Integrate')],
      edges: [{ id: 'a', source: 'start', target: 'build', label: '' }, { id: 'b', source: 'build', target: 'integrate', label: '' }] }, 'PUT');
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
