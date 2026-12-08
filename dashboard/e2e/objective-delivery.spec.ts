import { expect, test } from '@playwright/test';

// Isolated control plane and worker: children of one Objective are planned from its bound workflow and run in their
// own WorkGraphs, in dependency order.
test('Live child delivery proposes ready Tasks and unblocks dependants', async ({ page }, testInfo) => {
  test.setTimeout(150_000);
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#objectives');
  const seeded = await page.evaluate(async (suffix) => {
    const send = async (path: string, body: unknown, method = 'POST') => {
      const response = await fetch(path, { method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
      if (!response.ok) throw new Error(`${path}: HTTP ${response.status} ${await response.text()}`);
      return response.json();
    };
    const writer = await send('/api/v1/agents', { name: `Delivery writer ${suffix}`, provider: 'codex-cli', model: 'default',
      tools: ['code.write'], system_prompt: 'Write code.', goal_prompt: 'Build it.' });
    const reviewer = await send('/api/v1/agents', { name: `Delivery reviewer ${suffix}`, provider: 'codex-cli', model: 'default',
      tools: ['git.diff'], system_prompt: 'Review code.', goal_prompt: 'Judge the integrated candidate.' });
    // Workflows list by name and Overview shows the first; sorting last keeps the shared E2E control plane stable.
    const workflow = await send('/api/v1/workflows', { name: `zz E2E delivery flow ${suffix}`, description: 'Build and integrate.' });
    const node = (id: string, type: string, label: string, agentID = '') => ({ id, type, position: { x: 0, y: 0 },
      data: { label, description: label, agent_id: agentID, acceptance: type === 'agent-task' ? [`${label} works`] : [] } });
    await send(`/api/v1/workflows/${workflow.id}`, { name: workflow.name, description: workflow.description, status: workflow.status,
      nodes: [node('start', 'trigger', 'Start'), node('build', 'agent-task', 'Build', writer.id), node('integrate', 'integrate', 'Integrate'),
        node('review', 'code-reviewer', 'Review', reviewer.id)],
      edges: [{ id: 'a', source: 'start', target: 'build', label: '' }, { id: 'b', source: 'build', target: 'integrate', label: '' },
        { id: 'c', source: 'integrate', target: 'review', label: '' }] }, 'PUT');
    const projects = await fetch('/api/v1/projects').then((response) => response.json());
    const product = await send('/api/v1/products', { name: `Delivery shop ${suffix}`, description: '',
      repository_ids: projects.map((project: { id: string }) => project.id) });
    const epic = await send('/api/v1/objectives', { title: `Shop ${suffix}`, product_id: product.id, workflow_id: workflow.id });
    const catalog = await send('/api/v1/objectives', { title: 'Catalog', kind: 'task', product_id: product.id, parent_id: epic.id });
    await send('/api/v1/objectives', { title: 'Payments', kind: 'task', product_id: product.id, parent_id: epic.id,
      depends_on: [catalog.id] });
    return { epicID: epic.id as string, catalogID: catalog.id as string };
  }, String(Date.now()));

  await page.goto(`/?mode=live&objective=${seeded.epicID}&tab=plan#objectives`);
  const delivery = page.getByRole('region', { name: 'Child delivery' });
  await expect(delivery).toContainText('waits for Catalog');
  await delivery.getByRole('combobox', { name: 'Checkout for ready Tasks' }).click();
  await page.getByRole('listbox').getByRole('option').first().click();
  await delivery.getByRole('button', { name: 'Propose plans for 1 ready' }).click();
  await expect(delivery).toContainText('Catalog: plan proposed');
  await expect(delivery).toContainText('awaits approval');
  await page.screenshot({ path: testInfo.outputPath('child-delivery.png'), fullPage: true });

  await delivery.getByRole('link', { name: 'Catalog' }).click();
  await page.getByRole('button', { name: 'Approve plan and start' }).click();
  await expect(page.getByRole('region', { name: /Work graph for Catalog/ })).toBeVisible({ timeout: 60_000 });

  await page.evaluate(async (catalogID) => {
    const response = await fetch(`/api/v1/objectives/${catalogID}`, { method: 'PATCH',
      headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ status: 'completed' }) });
    if (!response.ok) throw new Error(await response.text());
  }, seeded.catalogID);
  await page.goto(`/?mode=live&objective=${seeded.epicID}&tab=plan#objectives`);
  await expect(delivery.getByRole('button', { name: 'Propose plans for 1 ready' })).toBeVisible();
  await expect(delivery).not.toContainText('waits for Catalog');
});
