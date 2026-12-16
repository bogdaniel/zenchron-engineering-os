import { expect, test } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;

test('stale product editor rejects overwriting concurrent budget and repository updates (#950)', async ({ browser }) => {
  const contextA = await browser.newContext({ viewport: { width: 1672, height: 941 } });
  const contextB = await browser.newContext({ viewport: { width: 1672, height: 941 } });
  const pageA = await contextA.newPage();
  const pageB = await contextB.newPage();

  try {
    await pageA.goto(`http://127.0.0.1:${dashboardPort}/?mode=live#workspace`);
    const created = await pageA.evaluate(async (suffix) => {
      const response = await fetch('/api/v1/products', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          name: `Budget Product ${suffix}`,
          description: 'Initial description',
          repository_ids: [],
          monthly_budget_cents: 50000,
        }),
      });
      if (!response.ok) throw new Error(`POST /api/v1/products: HTTP ${response.status} ${await response.text()}`);
      return response.json() as Promise<{ id: string; name: string; configuration_revision: number }>;
    }, String(Date.now()));
    expect(created.configuration_revision).toBe(1);

    const url = `http://127.0.0.1:${dashboardPort}/?mode=live#workspace`;
    await pageA.goto(url);
    await pageB.goto(url);
    for (const page of [pageA, pageB]) {
      await page.getByRole('button', { name: new RegExp(created.name) }).first().click();
      await page.getByRole('button', { name: 'Product actions' }).click();
      await page.getByRole('menuitem', { name: 'Edit product' }).click();
    }

    // Tab A edits only description at revision 1.
    const dialogA = pageA.getByRole('dialog', { name: 'Edit product' });
    await dialogA.getByRole('textbox', { name: 'Description' }).fill('Edited by A');

    // Tab B lowers budget to $100 and saves -> configuration_revision 2.
    const dialogB = pageB.getByRole('dialog', { name: 'Edit product' });
    await dialogB.getByRole('textbox', { name: 'Monthly budget (USD)' }).fill('100');
    const saveB = pageB.waitForResponse((response) =>
      response.request().method() === 'PUT' && response.url().endsWith(`/api/v1/products/${created.id}`));
    await dialogB.getByRole('button', { name: 'Save product' }).click();
    const respB = await saveB;
    expect(respB.status()).toBe(200);
    const savedB = await respB.json() as { configuration_revision: number; monthly_budget_cents: number };
    expect(savedB).toMatchObject({ configuration_revision: 2, monthly_budget_cents: 10000 });

    // Background refresh reaches Tab A while modal stays open.
    const refreshA = pageA.waitForResponse(async (response) => {
      if (response.request().method() !== 'GET' || !response.url().endsWith('/api/v1/products')) return false;
      const items = await response.json() as { id: string; configuration_revision: number }[];
      return items.some((item) => item.id === created.id && item.configuration_revision === 2);
    });
    await pageA.evaluate(() => {
      window.dispatchEvent(new Event('visibilitychange'));
      document.dispatchEvent(new Event('visibilitychange'));
      window.dispatchEvent(new Event('focus'));
    });
    await refreshA;

    // Tab A clicks Save product -> must send expected_revision: 1 and receive 409 Conflict.
    const saveA = pageA.waitForResponse((response) =>
      response.request().method() === 'PUT' && response.url().endsWith(`/api/v1/products/${created.id}`));
    await dialogA.getByRole('button', { name: 'Save product' }).click();
    const respA = await saveA;
    const sentA = respA.request().postDataJSON() as { expected_revision: number; monthly_budget_cents: number };
    expect(sentA.expected_revision).toBe(1);
    expect(respA.status()).toBe(409);

    // Draft is preserved and B's $100 budget survives on the server.
    await expect(dialogA.getByRole('alert')).toContainText('product configuration changed since revision 1');
    await expect(dialogA.getByRole('textbox', { name: 'Description' })).toHaveValue('Edited by A');

    // Explicit reload rebases Tab A onto rev 2 ($100 budget) so A can reapply its description cleanly.
    await dialogA.getByRole('button', { name: 'Reload latest (rev 2)' }).click();
    await expect(dialogA.getByRole('textbox', { name: 'Monthly budget (USD)' })).toHaveValue('100');
    await dialogA.getByRole('textbox', { name: 'Description' }).fill('Edited by A');
    const mergedSave = pageA.waitForResponse((response) =>
      response.request().method() === 'PUT' && response.url().endsWith(`/api/v1/products/${created.id}`));
    await dialogA.getByRole('button', { name: 'Save product' }).click();
    const mergedResp = await mergedSave;
    expect(mergedResp.status()).toBe(200);
    const merged = await mergedResp.json() as {
      configuration_revision: number; description: string; monthly_budget_cents: number;
    };
    expect(merged).toMatchObject({
      configuration_revision: 3, description: 'Edited by A', monthly_budget_cents: 10000,
    });
  } finally {
    await contextA.close();
    await contextB.close();
  }
});
