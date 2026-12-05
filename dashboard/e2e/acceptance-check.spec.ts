import { expect, test } from '@playwright/test';

// Isolated control plane and worker with the fake Codex CLI: proves the advisory check pipeline, not model judgement.
test('Live AI acceptance check reports criteria without accepting the work', async ({ page }) => {
  test.setTimeout(120_000);
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#objectives');
  const taskID = await page.evaluate(async (suffix) => {
    const send = async (path: string, body: unknown) => {
      const response = await fetch(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
      if (!response.ok) throw new Error(`${path}: HTTP ${response.status} ${await response.text()}`);
      return response.json();
    };
    await send('/api/v1/agents', { name: `Checker ${suffix}`, provider: 'codex-cli', model: 'default', tools: ['git.read'],
      system_prompt: 'Read only.', goal_prompt: 'Check.' });
    const projects = await fetch('/api/v1/projects').then((response) => response.json());
    const product = await send('/api/v1/products', { name: `Check shop ${suffix}`, description: '',
      repository_ids: projects.map((project: { id: string }) => project.id) });
    return (await send('/api/v1/objectives', { title: `Card form ${suffix}`, kind: 'task', description: 'Cards must work.',
      product_id: product.id })).id as string;
  }, String(Date.now()));
  await page.goto(`/?mode=live&objective=${taskID}#objectives`);
  await page.getByRole('tab', { name: 'Structure', exact: true }).click();
  const structure = page.getByRole('region', { name: 'Structure' });
  await structure.getByRole('button', { name: 'Run AI acceptance check' }).click();
  await structure.getByRole('combobox', { name: 'Checking agent (read-only)' }).click();
  await page.getByRole('option', { name: /Checker/ }).click();
  await structure.getByRole('combobox', { name: 'Product checkout' }).click();
  await page.getByRole('listbox').getByRole('option').first().click();
  await structure.getByRole('button', { name: 'Check acceptance' }).click();
  await expect(structure).toContainText('1 of 1 criteria met', { timeout: 90_000 });
  await expect(structure).toContainText('Not accepted');
});
