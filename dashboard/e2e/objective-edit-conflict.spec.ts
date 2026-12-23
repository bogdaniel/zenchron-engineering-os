import { expect, test } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;

test('refreshing an open objective editor preserves edit-time revision and rejects overwriting concurrent edits (#963)', async ({ browser }) => {
  const contextA = await browser.newContext({ viewport: { width: 1672, height: 941 } });
  const contextB = await browser.newContext({ viewport: { width: 1672, height: 941 } });
  const pageA = await contextA.newPage();
  const pageB = await contextB.newPage();

  try {
    await pageA.goto(`http://127.0.0.1:${dashboardPort}/?mode=live#objectives`);
    const created = await pageA.evaluate(async (title) => {
      const response = await fetch('/api/v1/objectives', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          title,
          description: 'Before',
          owner: 'Alex Chen',
          product_id: '',
          due_date: '',
          kind: 'objective',
          parent_id: '',
          depends_on: [],
          workflow_id: '',
        }),
      });
      if (!response.ok) throw new Error(`POST /api/v1/objectives: HTTP ${response.status} ${await response.text()}`);
      return response.json() as Promise<{ id: string; revision: number; title: string; description: string }>;
    }, `Concurrent edit target ${Date.now()}`);
    expect(created.revision).toBe(1);

    const url = `http://127.0.0.1:${dashboardPort}/?mode=live&objective=${created.id}#objectives`;
    await pageA.goto(url);
    await pageB.goto(url);
    await expect(pageA.locator('.objective-detail-head h3')).toContainText(created.title);
    await expect(pageB.locator('.objective-detail-head h3')).toContainText(created.title);

    // Editor A opens Edit objective at revision 1 and changes only the title.
    await pageA.getByRole('button', { name: 'More objective actions' }).click();
    await pageA.getByRole('menuitem', { name: 'Edit objective' }).click();
    const formA = pageA.locator('.detail-edit-grid');
    await expect(formA.getByRole('textbox', { name: 'Description' })).toHaveValue('Before');
    await formA.getByRole('textbox', { name: 'Objective title' }).fill('Edited by A');

    // Editor B saves a concurrent description change at revision 1 -> server advances to revision 2.
    await pageB.getByRole('button', { name: 'More objective actions' }).click();
    await pageB.getByRole('menuitem', { name: 'Edit objective' }).click();
    const formB = pageB.locator('.detail-edit-grid');
    await formB.getByRole('textbox', { name: 'Description' }).fill('Edited by B');
    const saveB = pageB.waitForResponse((response) =>
      response.request().method() === 'PATCH' && response.url().endsWith(`/api/v1/objectives/${created.id}`));
    await formB.getByRole('button', { name: 'Save updates' }).click();
    const responseB = await saveB;
    expect(responseB.status()).toBe(200);
    const savedByB = await responseB.json() as { revision: number; description: string };
    expect(savedByB.revision).toBe(2);
    expect(savedByB.description).toBe('Edited by B');

    // Trigger a visibility refresh in Editor A while the form stays open, and wait for the GET carrying rev 2.
    const refreshA = pageA.waitForResponse(async (response) => {
      if (response.request().method() !== 'GET' || !response.url().endsWith('/api/v1/objectives')) return false;
      const items = await response.json() as { id: string; revision: number; description: string }[];
      return items.some((item) => item.id === created.id && item.revision === 2 && item.description === 'Edited by B');
    });
    await pageA.evaluate(() => {
      window.dispatchEvent(new Event('visibilitychange'));
      document.dispatchEvent(new Event('visibilitychange'));
      window.dispatchEvent(new Event('focus'));
    });
    await refreshA;

    // Editor A clicks Save updates; the PATCH must still carry edit-time expected_revision 1 and conflict (409).
    const patchA = pageA.waitForResponse((response) =>
      response.request().method() === 'PATCH' && response.url().endsWith(`/api/v1/objectives/${created.id}`));
    await formA.getByRole('button', { name: 'Save updates' }).click();
    const responseA = await patchA;
    const sentByA = responseA.request().postDataJSON() as { expected_revision: number; title: string; description: string };
    expect(sentByA.expected_revision).toBe(1);
    expect(responseA.status()).toBe(409);

    // Editor A sees the conflict alert and keeps its unsaved title draft intact.
    const alertA = formA.getByRole('alert');
    await expect(alertA).toContainText('objective changed since it was read');
    await expect(formA.getByRole('textbox', { name: 'Objective title' })).toHaveValue('Edited by A');
    await expect(formA.getByRole('button', { name: 'Reload latest (rev 2)' })).toBeVisible();
    await expect(formA.getByRole('button', { name: 'Keep my draft on rev 2' })).toBeVisible();

    await pageA.setViewportSize({ width: 390, height: 844 });
    await alertA.scrollIntoViewIfNeeded();
    const mobileOverflow = await pageA.evaluate(() => document.documentElement.scrollWidth > window.innerWidth);
    expect(mobileOverflow).toBe(false);
    await pageA.setViewportSize({ width: 1672, height: 941 });

    // A fresh GET confirms Editor B's description was not overwritten.
    const latest = await pageA.evaluate(async (id) => {
      const response = await fetch('/api/v1/objectives');
      const items = await response.json() as { id: string; revision: number; title: string; description: string }[];
      return items.find((item) => item.id === id);
    }, created.id);
    expect(latest).toMatchObject({ revision: 2, title: created.title, description: 'Edited by B' });

    // Explicit reload rebases the editor onto revision 2 so A can reapply its title edit without losing B's text.
    await formA.getByRole('button', { name: 'Reload latest (rev 2)' }).click();
    await expect(formA.getByRole('textbox', { name: 'Description' })).toHaveValue('Edited by B');
    await formA.getByRole('textbox', { name: 'Objective title' }).fill('Edited by A');
    const mergedSave = pageA.waitForResponse((response) =>
      response.request().method() === 'PATCH' && response.url().endsWith(`/api/v1/objectives/${created.id}`));
    await formA.getByRole('button', { name: 'Save updates' }).click();
    const mergedResponse = await mergedSave;
    expect(mergedResponse.status()).toBe(200);
    const merged = await mergedResponse.json() as { revision: number; title: string; description: string };
    expect(merged).toMatchObject({ revision: 3, title: 'Edited by A', description: 'Edited by B' });
  } finally {
    await contextA.close();
    await contextB.close();
  }
});
