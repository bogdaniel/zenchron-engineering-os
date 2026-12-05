import { expect, test } from '@playwright/test';

// Isolated control plane: the dialog queues an ordinary run that writes the approved specification; nothing is published.
test('Live Objective specification is queued as a governed agent run', async ({ page }) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#objectives');
  const objectiveID = await page.evaluate(async (suffix) => {
    const send = async (path: string, body: unknown) => {
      const response = await fetch(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
      if (!response.ok) throw new Error(`${path}: HTTP ${response.status} ${await response.text()}`);
      return response.json();
    };
    await send('/api/v1/agents', { name: `Spec writer ${suffix}`, provider: 'codex-cli', model: 'default', tools: ['code.write'],
      system_prompt: 'Write files.', goal_prompt: 'Write the spec.' });
    const projects = await fetch('/api/v1/projects').then((response) => response.json());
    const product = await send('/api/v1/products', { name: `Spec shop ${suffix}`, description: '',
      repository_ids: projects.map((project: { id: string }) => project.id) });
    return (await send('/api/v1/objectives', { title: `Payments ${suffix}`, description: 'Checkout payments.',
      product_id: product.id })).id as string;
  }, String(Date.now()));
  await page.goto(`/?mode=live&objective=${objectiveID}#objectives`);
  await page.getByRole('button', { name: 'More objective actions' }).click();
  await page.getByRole('menuitem', { name: 'Write specification…' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByRole('combobox', { name: 'Writing agent' }).click();
  await page.getByRole('option', { name: /Spec writer/ }).click();
  await dialog.getByRole('combobox', { name: 'Product checkout' }).click();
  await page.getByRole('listbox').getByRole('option').first().click();
  await dialog.getByRole('button', { name: 'Write specification' }).click();
  await expect(dialog.getByRole('status')).toContainText('Queued run');
  const prompt = await page.evaluate(async () => {
    const runs = await fetch('/api/v1/agent-runs').then((response) => response.json());
    return (runs.find((run: { prompt: string }) => run.prompt.includes('BEGIN SPECIFICATION')) ?? {}).prompt as string;
  });
  expect(prompt).toContain(`docs/specs/${objectiveID}.md`);
  expect(prompt).toContain('Checkout payments.');
});
