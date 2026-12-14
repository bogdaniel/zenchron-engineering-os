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
  // Configuration has no primary cards, so its panels sit beside the product list, not below an empty band.
  expect(await page.locator('.workspace-mock-bottom').evaluate((element) => getComputedStyle(element).gridColumnStart)).toBe('2');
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
  await expect(card.getByRole('region', { name: 'Approved backlog' })).toHaveCount(0);

  // #59: opting in to backlog advancement lists the product's leaf items with the durable reason for each state.
  await page.evaluate(async (id) => {
    const response = await fetch('/api/v1/objectives', { method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ title: 'zz Backlog task', kind: 'task', product_id: id }) });
    if (!response.ok) throw new Error(`create task: HTTP ${response.status}`);
  }, productID);
  await card.getByRole('switch', { name: 'Advance the approved backlog' }).click();
  await card.getByRole('textbox', { name: 'Items active at once' }).fill('2');
  await card.getByRole('button', { name: 'Save delegation' }).click();
  const backlog = card.getByRole('region', { name: 'Approved backlog' });
  const row = backlog.getByRole('listitem').filter({ hasText: 'zz Backlog task' });
  await expect(row).toContainText('Deferred');
  await expect(row).toContainText("the item's workflow is not delegated; plan it by hand");
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(row).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  await page.setViewportSize({ width: 1672, height: 941 });

  // A failed read is an error with Retry, never an empty backlog.
  await page.route(`**/api/v1/products/${productID}/backlog`, (route) => route.fulfill({ status: 500, body: 'store unavailable' }));
  await page.reload();
  await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Configuration' }).click();
  await expect(card.getByRole('alert')).toContainText('store unavailable');
  await expect(card.getByRole('button', { name: 'Retry' })).toBeVisible();
  await page.unroute(`**/api/v1/products/${productID}/backlog`);

  await card.getByRole('button', { name: 'Revoke' }).click();
  await expect(card).toContainText('Not delegated: every plan is approved by a person.');
});
