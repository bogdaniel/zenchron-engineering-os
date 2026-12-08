import { expect, test } from '@playwright/test';
import type { Page } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;

type Seeded = { productID: string; storyID: string; first: string; second: string; payments: string; couriers: string };

// A story with two confirmed requirements, one proposal approved into an Objective and two still proposed.
async function seedStory(page: Page): Promise<Seeded> {
  await page.goto('/?mode=live#workspace');
  return page.evaluate(async (suffix) => {
    const send = async (path: string, body: unknown, method = 'POST') => {
      const response = await fetch(path, { method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
      if (!response.ok) throw new Error(`${path}: HTTP ${response.status} ${await response.text()}`);
      return response.json();
    };
    const product = await send('/api/v1/products', { name: `Decision shop ${suffix}`, description: '', repository_ids: [] });
    const story = await send(`/api/v1/products/${product.id}/stories`, { title: 'Checkout decisions' });
    const entry = (await send(`/api/v1/stories/${story.id}/entries`, { kind: 'conversation',
      text: 'Cards at checkout; courier rates per order.' })).entries[0].id;
    const ids: string[] = [];
    for (const statement of ['Accept card payments', 'Quote courier rates per order']) {
      const saved = await send(`/api/v1/stories/${story.id}/requirements`, { kind: 'functional', statement, sources: [entry] });
      const id = saved.requirements[saved.requirements.length - 1].id;
      await send(`/api/v1/stories/${story.id}/requirements/${id}`, { status: 'confirmed', expected_revision: 1 }, 'PATCH');
      ids.push(id);
    }
    const proposals = `/api/v1/stories/${story.id}/proposals`;
    const made = async (title: string, requirement: string) => {
      const saved = await send(proposals, { title, requirement_ids: [requirement] });
      return saved.proposals[saved.proposals.length - 1].id as string;
    };
    const payments = await made('Payments', ids[0]);
    await send(`${proposals}/${payments}/approve`, { expected_revision: 1 });
    await made('Courier rates', ids[1]);
    await made('Rate cache', ids[1]);
    const stored = await (await fetch(`/api/v1/stories/${story.id}`)).json();
    const byTitle = (title: string) => stored.proposals.find((item: { title: string }) => item.title === title).id as string;
    return { productID: product.id, storyID: story.id, first: ids[0], second: ids[1], payments,
      couriers: byTitle('Courier rates') };
  }, String(Date.now()));
}

async function openStories(page: Page, productID: string) {
  await page.goto(`/?mode=live&product=${productID}#workspace`);
  await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Stories' }).click();
}

// #788, #789: each proposal shows its short ID, times, proposer and decision; approval can add to an existing Objective.
test('Live proposals show their record and approve into an existing Objective', async ({ page }, testInfo) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  const seeded = await seedStory(page);
  await openStories(page, seeded.productID);
  const proposals = page.getByRole('region', { name: 'Objective proposals of Checkout decisions' });
  const card = (title: string) => proposals.getByRole('listitem').filter({ has: page.getByText(title, { exact: true }) });

  await expect(card('Payments')).toContainText(seeded.payments.slice(0, 8));
  await expect(card('Payments')).toContainText(/proposed by local · created .+ · updated .+ · revision 2/);
  await expect(card('Payments')).toContainText(/Approved by local · .+/);
  const requirements = page.getByRole('region', { name: 'Requirements of Checkout decisions' });
  await expect(requirements).toContainText(seeded.first.slice(0, 8));

  // Rejecting keeps the proposal listed, marked as rejected by the person who decided.
  await proposals.getByRole('button', { name: 'Reject proposal: Rate cache' }).click();
  await expect(card('Rate cache')).toContainText(/Rejected by local · .+/);
  await expect(card('Rate cache')).toHaveClass(/rejected/);

  const approveAs = proposals.getByRole('radiogroup', { name: 'Approve Courier rates as' });
  // #789: no target is preselected, so Approve cannot create a new Objective by accident.
  await expect(approveAs.getByRole('radio', { name: 'Create new item' })).not.toBeChecked();
  await expect(approveAs.getByRole('radio', { name: 'Add to existing Objective' })).not.toBeChecked();
  const approveCourier = proposals.getByRole('button', { name: /^Approve proposal: Courier rates/ });
  await expect(approveCourier).toBeDisabled();
  await expect(approveCourier).toHaveText('Choose a target to approve');
  await approveAs.getByRole('radio', { name: 'Create new item' }).check();
  await expect(approveCourier).toBeEnabled();
  await expect(approveCourier).toHaveText('Create new Objective');
  const revisions = proposals.getByRole('list', { name: 'Requirement revisions Courier rates will link' });
  await expect(revisions).toContainText('Quote courier rates per order · links revision 2');
  await approveAs.getByRole('radio', { name: 'Add to existing Objective' }).check();
  await expect(proposals.getByRole('button', { name: 'Approve proposal: Courier rates' })).toBeDisabled();
  await proposals.getByRole('combobox', { name: 'Existing Objective for Courier rates' }).click();
  await page.getByRole('option', { name: `Payments · ${seeded.payments.slice(0, 8)}` }).click();
  await expect(revisions).toContainText('links revision 2');
  await expect(approveCourier).toHaveText('Add to Payments');
  await expect(approveCourier).toHaveAccessibleName('Approve proposal: Courier rates (Add to Payments)');
  await page.screenshot({ path: testInfo.outputPath('story-decisions-desktop.png'), fullPage: true });
  await proposals.getByRole('button', { name: 'Approve proposal: Courier rates' }).click();
  await expect(card('Courier rates')).toContainText('Approved by local');
  await expect(card('Courier rates').getByRole('link', { name: 'Open the work item it was added to' })).toBeVisible();
  const refs = await page.evaluate(async (id) => (await (await fetch('/api/v1/objectives')).json())
    .find((item: { id: string }) => item.id === id).requirement_refs.length,
    seeded.payments);
  expect(refs).toBe(2);

  await page.setViewportSize({ width: 390, height: 844 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  await page.screenshot({ path: testInfo.outputPath('story-decisions-mobile.png'), fullPage: true });
});

test('Live approval shows the server message when the proposal changed since it was read', async ({ page }) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  const seeded = await seedStory(page);
  await openStories(page, seeded.productID);
  const proposals = page.getByRole('region', { name: 'Objective proposals of Checkout decisions' });
  await proposals.getByRole('radiogroup', { name: 'Approve Courier rates as' }).getByRole('radio', { name: 'Create new item' }).check();
  await expect(proposals.getByRole('button', { name: 'Approve proposal: Courier rates' })).toBeEnabled();
  // Someone else edits the proposal after this page read it.
  await page.evaluate(async ({ storyID, couriers }) => {
    await fetch(`/api/v1/stories/${storyID}/proposals/${couriers}`, { method: 'PATCH',
      headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ title: 'Courier rates', expected_revision: 1 }) });
  }, seeded);
  await proposals.getByRole('button', { name: 'Approve proposal: Courier rates' }).click();
  await expect(proposals.getByRole('alert')).toHaveText('the proposal is no longer the proposed revision you reviewed; reload and retry');
});

// #790: a person rewords a confirmed requirement; the rewording waits beside the revision in force until confirmed.
test('Live requirement revision waits beside the revision in force until a person confirms it', async ({ page }, testInfo) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  const seeded = await seedStory(page);
  await openStories(page, seeded.productID);
  const requirements = page.getByRole('region', { name: 'Requirements of Checkout decisions' });
  await requirements.getByRole('button', { name: 'Revise requirement: Accept card payments' }).click();
  await requirements.getByRole('textbox', { name: 'Revised wording' }).fill('Accept card and PayPal payments');
  await requirements.getByRole('textbox', { name: /Acceptance criteria, one per line/ }).fill('Each method completes a test order');
  await requirements.getByRole('button', { name: 'Propose revision' }).click();

  const inForce = requirements.getByRole('region', { name: 'Revision 2, in force' });
  await expect(inForce.getByText('Accept card payments', { exact: true })).toBeVisible();
  const pending = requirements.getByRole('region', { name: 'Revision 3, proposed, not in force' });
  await expect(pending).toContainText('proposed by local');
  await expect(pending.getByText('Accept card and PayPal payments', { exact: true })).toBeVisible();
  await expect(pending.getByRole('list', { name: 'Acceptance criteria of revision 3' })).toContainText('Each method completes a test order');
  await page.screenshot({ path: testInfo.outputPath('story-revision-desktop.png'), fullPage: true });
  await page.setViewportSize({ width: 390, height: 844 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  await page.screenshot({ path: testInfo.outputPath('story-revision-mobile.png'), fullPage: true });

  await requirements.getByRole('button', { name: 'Confirm requirement: Accept card and PayPal payments' }).click();
  await expect(requirements.getByRole('region', { name: /not in force/ })).toHaveCount(0);
  await expect(requirements.getByRole('paragraph').filter({ hasText: 'Accept card and PayPal payments' })).toBeVisible();
  await expect(requirements).toContainText('confirmed by local · revision 4');
});

test('Mock Stories show proposal records and the approval choice without writes', async ({ page }) => {
  const writes: string[] = [];
  page.on('request', (request) => { if (request.method() !== 'GET' && request.url().includes('/api/v1/')) writes.push(request.url()); });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(`http://127.0.0.1:${dashboardPort}/#workspace`);
  await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Stories' }).click();
  const proposals = page.getByRole('region', { name: /Objective proposals of/ });
  const card = (title: string) => proposals.getByRole('listitem').filter({ has: page.getByText(title, { exact: true }) });
  await expect(proposals).toContainText('c47e19b2');
  await expect(card('Klarna at checkout')).toContainText('Rejected by Alex Chen');
  await expect(proposals.getByRole('radio', { name: 'Create new item' })).toBeDisabled();
  await expect(page.getByRole('button', { name: /Revise requirement/ }).first()).toBeDisabled();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  expect(writes).toEqual([]);
});
