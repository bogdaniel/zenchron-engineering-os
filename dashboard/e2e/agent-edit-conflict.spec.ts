import { expect, test } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;

test('stale agent editor cannot re-enable a disabled agent and recovers after reload (#951)', async ({ browser }) => {
  const contextA = await browser.newContext({ viewport: { width: 1672, height: 941 } });
  const contextB = await browser.newContext({ viewport: { width: 1672, height: 941 } });
  const pageA = await contextA.newPage();
  const pageB = await contextB.newPage();

  try {
    await pageA.goto(`http://127.0.0.1:${dashboardPort}/?mode=live#agents`);
    const created = await pageA.evaluate(async (suffix) => {
      const response = await fetch('/api/v1/agents', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          name: `Concurrent Agent ${suffix}`,
          description: 'Initial description',
          provider: 'codex-cli',
          model: 'gpt-5.4',
          status: 'active',
          system_prompt: 'Review carefully.',
          goal_prompt: 'Find real defects.',
          tools: ['git.read'],
        }),
      });
      if (!response.ok) throw new Error(`POST /api/v1/agents: HTTP ${response.status} ${await response.text()}`);
      return response.json() as Promise<{ id: string; name: string; version: number; status: string }>;
    }, String(Date.now()));
    expect(created.version).toBe(1);
    expect(created.status).toBe('active');

    const url = `http://127.0.0.1:${dashboardPort}/?mode=live#agents`;
    await pageA.goto(url);
    await pageB.goto(url);
    await pageA.getByRole('button', { name: new RegExp(created.name) }).first().click();
    await pageB.getByRole('button', { name: new RegExp(created.name) }).first().click();

    // Editor A opens Edit profile at version 1 and edits only description.
    await pageA.getByRole('button', { name: 'More agent actions' }).click();
    await pageA.getByRole('menuitem', { name: 'Edit profile' }).click();
    await pageA.getByRole('textbox', { name: 'Description' }).fill('Edited by A');

    // Editor B disables the agent at version 1 -> advances to version 2, disabled.
    const disablePut = pageB.waitForResponse((response) =>
      response.request().method() === 'PUT' && response.url().endsWith(`/api/v1/agents/${created.id}`));
    await pageB.getByRole('button', { name: 'Disable', exact: true }).click();
    const disableResp = await disablePut;
    expect(disableResp.status()).toBe(200);
    const disabled = await disableResp.json() as { version: number; status: string };
    expect(disabled).toMatchObject({ version: 2, status: 'disabled' });

    // Background refresh reaches Editor A while form stays open; A's draft and base version (1) must stay intact.
    const refreshA = pageA.waitForResponse(async (response) => {
      if (response.request().method() !== 'GET' || !response.url().endsWith('/api/v1/agents')) return false;
      const items = await response.json() as { id: string; version: number; status: string }[];
      return items.some((item) => item.id === created.id && item.version === 2 && item.status === 'disabled');
    });
    await pageA.evaluate(() => {
      window.dispatchEvent(new Event('visibilitychange'));
      document.dispatchEvent(new Event('visibilitychange'));
      window.dispatchEvent(new Event('focus'));
    });
    await refreshA;

    // Editor A clicks Save profile -> must send expected_version: 1 and receive 409 Conflict.
    const stalePut = pageA.waitForResponse((response) =>
      response.request().method() === 'PUT' && response.url().endsWith(`/api/v1/agents/${created.id}`));
    await pageA.getByRole('button', { name: 'Save profile' }).click();
    const staleResp = await stalePut;
    const sent = staleResp.request().postDataJSON() as { expected_version: number; status: string };
    expect(sent.expected_version).toBe(1);
    expect(staleResp.status()).toBe(409);

    // Editor A sees conflict alert, keeps draft, and server remains disabled at version 2.
    await expect(pageA.locator('.agents-error')).toContainText('agent profile changed since version 1');
    await expect(pageA.getByRole('textbox', { name: 'Description' })).toHaveValue('Edited by A');
    const stored = await pageA.evaluate(async (id) => {
      const response = await fetch('/api/v1/agents');
      const items = await response.json() as { id: string; version: number; status: string; description: string }[];
      return items.find((item) => item.id === id);
    }, created.id);
    expect(stored).toMatchObject({ version: 2, status: 'disabled', description: 'Initial description' });

    // Reload latest (v2) then intentionally re-enable via Enable button -> version 3, active.
    await pageA.getByRole('button', { name: 'Reload latest (v2)' }).click();
    await pageA.getByRole('button', { name: 'Cancel', exact: true }).click();
    const enablePut = pageA.waitForResponse((response) =>
      response.request().method() === 'PUT' && response.url().endsWith(`/api/v1/agents/${created.id}`));
    await pageA.getByRole('button', { name: 'Enable', exact: true }).click();
    const enableResp = await enablePut;
    expect(enableResp.status()).toBe(200);
    const reenabled = await enableResp.json() as { version: number; status: string };
    expect(reenabled).toMatchObject({ version: 3, status: 'active' });
  } finally {
    await contextA.close();
    await contextB.close();
  }
});
