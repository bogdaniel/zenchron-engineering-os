import { expect, test } from '@playwright/test';

// Isolated control plane: a person delegates plan approval within explicit limits, then revokes it.
test('Live product delegation is saved within limits and can be revoked', async ({ page }) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#workspace');
  const productID = await page.evaluate(async (suffix) => {
    const send = async (path: string, body: unknown) => {
      const response = await fetch(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
      if (!response.ok) throw new Error(`${path}: HTTP ${response.status} ${await response.text()}`);
      return response.json();
    };
    await send('/api/v1/workflows', { name: `zz Delegated flow ${suffix}`, description: 'Build', scope: 'engineering' });
    await send('/api/v1/agents', { name: `zz Delegated builder ${suffix}`, provider: 'codex-cli', model: 'default', tools: ['code.write'],
      system_prompt: 'Build.', goal_prompt: 'Build.' });
    const projects = await fetch('/api/v1/projects').then((response) => response.json());
    return (await send('/api/v1/products', { name: `Delegated shop ${suffix}`, description: '',
      repository_ids: projects.map((project: { id: string }) => project.id) })).id as string;
  }, String(Date.now()));
  await page.goto(`/?mode=live&product=${productID}#workspace`);
  await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Configuration' }).click();
  const card = page.getByRole('region', { name: 'Plan approval delegation' });
  await expect(card).toContainText('Not delegated: every plan is approved by a person.');
  const pick = async (label: string, option: RegExp) => {
    await card.getByRole('combobox', { name: label }).click();
    await page.getByRole('listbox').getByRole('option', { name: option }).first().click();
    await page.keyboard.press('Escape');
  };
  await pick('Engineering workflows', /zz Delegated flow/);
  await pick('Agent profiles', /zz Delegated builder/);
  await pick('Repositories', /./);
  await card.getByRole('button', { name: 'Delegate plan approval' }).click();
  await expect(card).toContainText('Delegated by');
  await card.getByRole('button', { name: 'Revoke' }).click();
  await expect(card).toContainText('Not delegated: every plan is approved by a person.');
});
