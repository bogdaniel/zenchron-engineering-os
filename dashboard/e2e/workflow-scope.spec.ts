import { expect, test } from '@playwright/test';

// Isolated control plane: a workflow's purpose is chosen at creation and stored.
test('Live Workflow Builder creates a discovery workflow that cannot be bound to engineering work', async ({ page }) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#workflows');
  await page.getByRole('button', { name: 'Workflow menu' }).click();
  await page.getByRole('menuitem', { name: 'New workflow…' }).click();
  const dialog = page.getByRole('dialog', { name: 'New Workflow' });
  // Sorts last so Overview, which shows the alphabetically first workflow, is undisturbed.
  const name = `zz E2E discovery ${Date.now()}`;
  await dialog.getByLabel('Workflow name').fill(name);
  await dialog.getByRole('combobox', { name: 'Purpose' }).click();
  await page.getByRole('option', { name: /Discovery/ }).click();
  await dialog.getByRole('button', { name: 'Create workflow' }).click();
  await expect(page.getByRole('heading', { name: `Workflow Builder — ${name}` })).toBeVisible();
  const result = await page.evaluate(async (workflowName) => {
    const workflows = await fetch('/api/v1/workflows').then((response) => response.json());
    const created = workflows.find((item: { name: string }) => item.name === workflowName);
    const bound = await fetch('/api/v1/objectives', { method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ title: 'Wrong purpose', kind: 'task', workflow_id: created.id }) });
    return { scope: created.scope, bindStatus: bound.status };
  }, name);
  expect(result).toEqual({ scope: 'discovery', bindStatus: 400 });
});
