import { expect, test } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;

test('stale Workflow Builder save rejects overwriting newer version and recovers after reload (#952)', async ({ browser }) => {
  const contextA = await browser.newContext({ viewport: { width: 1672, height: 941 } });
  const contextB = await browser.newContext({ viewport: { width: 1672, height: 941 } });
  const pageA = await contextA.newPage();
  const pageB = await contextB.newPage();

  try {
    await pageA.goto(`http://127.0.0.1:${dashboardPort}/?mode=live#workflows`);
    const created = await pageA.evaluate(async (suffix) => {
      const response = await fetch('/api/v1/workflows', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          name: `Concurrent Workflow ${suffix}`,
          description: 'Original',
          scope: 'engineering',
        }),
      });
      if (!response.ok) throw new Error(`POST /api/v1/workflows: HTTP ${response.status} ${await response.text()}`);
      return response.json() as Promise<{ id: string; name: string; version: number }>;
    }, String(Date.now()));
    expect(created.version).toBe(1);

    const url = `http://127.0.0.1:${dashboardPort}/?mode=live#workflows`;
    await pageA.goto(url);
    await pageB.goto(url);
    for (const page of [pageA, pageB]) {
      await page.getByRole('button', { name: 'Workflow menu' }).click();
      await page.getByRole('menuitem', { name: created.name }).click();
      await page.locator('.workflow-canvas .react-flow__node').first().click();
    }

    // Editor B changes the selected node description and saves -> version 2.
    await pageB.getByRole('textbox', { name: 'Description' }).fill('Edited by B');
    const saveB = pageB.waitForResponse((response) =>
      response.request().method() === 'PUT' && response.url().endsWith(`/api/v1/workflows/${created.id}`));
    await pageB.getByRole('button', { name: 'Save', exact: true }).click();
    const respB = await saveB;
    expect(respB.status()).toBe(200);
    const savedB = await respB.json() as { version: number };
    expect(savedB.version).toBe(2);

    // Editor A edits the node name and receives a background refresh carrying v2 while its draft stays at base v1.
    await pageA.getByRole('textbox', { name: 'Node Name' }).fill('Renamed by A');
    const refreshA = pageA.waitForResponse(async (response) => {
      if (response.request().method() !== 'GET' || !response.url().endsWith('/api/v1/workflows')) return false;
      const items = await response.json() as { id: string; version: number }[];
      return items.some((item) => item.id === created.id && item.version === 2);
    });
    await pageA.evaluate(() => {
      window.dispatchEvent(new Event('visibilitychange'));
      document.dispatchEvent(new Event('visibilitychange'));
      window.dispatchEvent(new Event('focus'));
    });
    await refreshA;

    // Editor A clicks Save -> must send expected_version: 1 and get 409 Conflict.
    const saveA = pageA.waitForResponse((response) =>
      response.request().method() === 'PUT' && response.url().endsWith(`/api/v1/workflows/${created.id}`));
    await pageA.getByRole('button', { name: 'Save', exact: true }).click();
    const respA = await saveA;
    const sentA = respA.request().postDataJSON() as { expected_version: number };
    expect(sentA.expected_version).toBe(1);
    expect(respA.status()).toBe(409);

    // Draft is preserved and server still holds B's v2 edit.
    await expect(pageA.getByRole('textbox', { name: 'Node Name' })).toHaveValue('Renamed by A');
    await expect(pageA.locator('.workflow-status')).toContainText('workflow changed since version 1');
    const stored = await pageA.evaluate(async (id) => {
      const response = await fetch('/api/v1/workflows');
      const items = await response.json() as { id: string; version: number; nodes: { data: { description: string } }[] }[];
      return items.find((item) => item.id === id);
    }, created.id);
    expect(stored?.version).toBe(2);
    expect(stored?.nodes.some((n) => n.data.description === 'Edited by B')).toBe(true);

    // Explicit reload rebases A onto v2, keeping B's description, and allows a clean v3 save.
    await pageA.getByRole('button', { name: 'Reload latest (v2)' }).click();
    await pageA.locator('.workflow-canvas .react-flow__node').first().click();
    await expect(pageA.getByRole('textbox', { name: 'Description' })).toHaveValue('Edited by B');
    await pageA.getByRole('textbox', { name: 'Node Name' }).fill('Renamed by A');
    const saveMerged = pageA.waitForResponse((response) =>
      response.request().method() === 'PUT' && response.url().endsWith(`/api/v1/workflows/${created.id}`));
    await pageA.getByRole('button', { name: 'Save', exact: true }).click();
    const mergedResp = await saveMerged;
    expect(mergedResp.status()).toBe(200);
    const merged = await mergedResp.json() as { version: number; nodes: { data: { label: string; description: string } }[] };
    expect(merged.version).toBe(3);
    expect(merged.nodes.some((n) => n.data.label === 'Renamed by A' && n.data.description === 'Edited by B')).toBe(true);
  } finally {
    await contextA.close();
    await contextB.close();
  }
});
