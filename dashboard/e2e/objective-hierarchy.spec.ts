import { expect, test, type Locator } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;

const record = (id: string, title: string, extra: Record<string, unknown> = {}) => ({
  id: id.repeat(32), title, description: '', owner: '', product: '', product_id: '', status: 'in_progress',
  progress: 0, due_date: '', created_at: '2026-11-01T00:00:00Z', updated_at: '2026-11-01T00:00:00Z', ...extra,
});

test('Live objective hierarchy creates a Task under an Objective and links both ways', async ({ page }) => {
  await page.route('**/api/v1/**', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: '[]' }));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({ status: 200, contentType: 'application/json',
    body: JSON.stringify({ authenticated: true, local: true, login: 'Local workspace' }) }));
  // A legacy record (no kind or revision) must still read as a top-level objective.
  const persisted: Record<string, unknown>[] = [record('a', 'Checkout')];
  const posted: unknown[] = [];
  await page.route('**/api/v1/objectives', async (route) => {
    if (route.request().method() !== 'POST') {
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(persisted) });
      return;
    }
    const payload = route.request().postDataJSON();
    posted.push(payload);
    const created = record('b', payload.title, { kind: payload.kind, parent_id: payload.parent_id, revision: 1,
      created_at: '2026-11-02T00:00:00Z' });
    persisted.push(created);
    await route.fulfill({ status: 201, contentType: 'application/json', body: JSON.stringify(created) });
  });
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto(`http://zenchron.test:${dashboardPort}/#objectives`);

  await page.getByRole('button', { name: 'New Objective' }).click();
  await page.getByRole('textbox', { name: 'Objective title' }).fill('Payment methods');
  await page.getByRole('combobox', { name: 'Type' }).click();
  await page.getByRole('option', { name: 'Task', exact: true }).click();
  await page.getByRole('combobox', { name: 'Parent' }).click();
  await page.getByRole('option', { name: 'Objective: Checkout' }).click();
  await page.getByRole('button', { name: 'Create objective' }).click();
  expect(posted).toEqual([{ title: 'Payment methods', description: '', owner: '', product_id: '', due_date: '',
    kind: 'task', parent_id: 'a'.repeat(32), depends_on: [], workflow_id: '' }]);

  await page.getByRole('tab', { name: 'Structure', exact: true }).click();

  const structure = page.getByRole('region', { name: 'Structure' });
  await expect(structure).toContainText('Task');
  await structure.getByRole('button', { name: /Checkout/ }).click();
  await expect(page.locator('.objective-detail-head h3')).toContainText('Checkout');
  await expect(page.getByRole('region', { name: 'Structure' })).toContainText('Children (1)');
  await expect(page.getByRole('region', { name: 'Structure' }).getByRole('button', { name: /Payment methods/ })).toBeVisible();
});

test('Live tree view nests Tasks and Subtasks and collapses by keyboard', async ({ page }) => {
  await page.route('**/api/v1/**', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: '[]' }));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({ status: 200, contentType: 'application/json',
    body: JSON.stringify({ authenticated: true, local: true, login: 'Local workspace' }) }));
  const items = [record('a', 'Checkout'), record('b', 'Payments', { kind: 'task', parent_id: 'a'.repeat(32) }),
    record('c', 'Card form', { kind: 'subtask', parent_id: 'b'.repeat(32) }), record('d', 'Reports', { kind: 'task' })];
  await page.route('**/api/v1/objectives', (route) => route.fulfill({ status: 200, contentType: 'application/json',
    body: JSON.stringify(items) }));
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto(`http://zenchron.test:${dashboardPort}/#objectives`);
  await page.getByRole('group', { name: 'Objective views' }).getByRole('button', { name: 'Tree' }).click();
  const tree = page.getByRole('tree', { name: 'Objective backlog' });
  await expect(tree.getByRole('treeitem')).toHaveCount(4);
  await expect(tree.getByRole('treeitem', { name: /Checkout/ }).getByRole('treeitem', { name: /Card form/ })).toBeVisible();
  await tree.getByRole('button', { name: 'Collapse Checkout' }).focus();
  await page.keyboard.press('Enter');
  await expect(tree.getByRole('treeitem')).toHaveCount(2);
  await tree.getByRole('button', { name: /Reports/ }).click();
  await expect(page.locator('.objective-detail-head h3')).toContainText('Reports');

  // Keyboard: the tree is one tab stop; arrows move, expand and collapse; Home, End and Enter work.
  await tree.getByRole('button', { name: 'Expand Checkout' }).click();
  await expect(tree.locator('[role="treeitem"][tabindex="0"]')).toHaveCount(1);
  const item = (name: RegExp) => tree.getByRole('treeitem', { name }).first();
  await item(/Checkout/).focus();
  await page.keyboard.press('ArrowDown');
  await expect(item(/Payments/)).toBeFocused();
  await page.keyboard.press('ArrowLeft');
  await expect(item(/Payments/)).toHaveAttribute('aria-expanded', 'false');
  await page.keyboard.press('ArrowLeft');
  await expect(item(/Checkout/)).toBeFocused();
  await page.keyboard.press('ArrowLeft');
  await expect(tree.getByRole('treeitem')).toHaveCount(2);
  await page.keyboard.press('ArrowRight');
  await expect(tree.getByRole('treeitem')).toHaveCount(3);
  await page.keyboard.press('End');
  await expect(item(/Reports/)).toBeFocused();
  await page.keyboard.press('Home');
  await expect(item(/Checkout/)).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page.locator('.objective-detail-head h3')).toContainText('Checkout');
});

test('Mock objective hierarchy stays in the preview and fits mobile', async ({ page }) => {
  const requests: string[] = [];
  page.on('request', (request) => { if (request.url().includes('/api/v1/objectives')) requests.push(request.url()); });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(`http://127.0.0.1:${dashboardPort}/?objective=OBJ-1506#objectives`);
  await page.getByRole('tab', { name: 'Structure', exact: true }).click();
  const structure = page.getByRole('region', { name: 'Structure' });
  await expect(structure).toContainText('Children (2)');
  await structure.getByRole('button', { name: /Engineering objective 11/ }).click();
  await expect(page.getByRole('region', { name: 'Structure' })).toContainText('Depends on (1)');
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  // Mock offers the same Tree view as Live, built from the illustrative hierarchy.
  await page.getByRole('group', { name: 'Objective views' }).getByRole('button', { name: 'Tree' }).click();
  const tree = page.getByRole('tree', { name: 'Objective backlog' });
  await expect(tree.getByRole('treeitem', { name: /Expand test coverage/ }).first()
    .getByRole('treeitem', { name: /Engineering objective 11/ })).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  expect(requests).toEqual([]);
});

// #620, #624: related items are listed on the Structure card and select each other.
test('Live related work items link from the Structure card', async ({ page }) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#objectives');
  const ids = await page.evaluate(async (suffix) => {
    const post = async (body: object) => (await fetch('/api/v1/objectives', { method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body) })).json();
    const search = await post({ title: `Search ${suffix}`, kind: 'task' });
    const catalog = await post({ title: `Catalog ${suffix}`, kind: 'task', related: [search.id] });
    return { search: search.id as string, catalog: catalog.id as string };
  }, String(Date.now()));
  await page.goto(`/?mode=live&objective=${ids.catalog}#objectives`);
  await page.getByRole('tab', { name: 'Structure', exact: true }).click();
  const structure = page.getByRole('region', { name: 'Structure' });
  await expect(structure).toContainText('Related (1)');
  await structure.getByRole('button', { name: /Search/ }).click();
  await expect(page.locator('.objective-detail-head h3')).toContainText('Search');
  // The link shows on the linked item too, and leads back.
  const back = page.getByRole('region', { name: 'Structure' });
  await expect(back).toContainText('Related (1)');
  await back.getByRole('button', { name: /Catalog/ }).click();
  await expect(page.locator('.objective-detail-head h3')).toContainText('Catalog');
});

// #624: a Task moves to another Objective from the editor; the table names its parent and the Structure card lists
// the dependencies that still block it (`blocked_by`, derived by the server).
test('Live Task reparents to another Objective and shows its parent and blockers', async ({ page }, testInfo) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#objectives');
  const suffix = String(Date.now());
  const ids = await page.evaluate(async (suffix) => {
    const post = async (body: object) => (await fetch('/api/v1/objectives', { method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body) })).json();
    const checkout = await post({ title: `Checkout ${suffix}` });
    await post({ title: `Billing ${suffix}` });
    const cart = await post({ title: `Cart ${suffix}`, kind: 'task', parent_id: checkout.id });
    const pay = await post({ title: `Pay ${suffix}`, kind: 'task', parent_id: checkout.id, depends_on: [cart.id] });
    return { pay: pay.id as string };
  }, suffix);
  await page.goto(`/?mode=live&objective=${ids.pay}#objectives`);
  await page.getByRole('textbox', { name: 'Search objectives' }).fill(suffix);
  await expect(page.getByRole('row', { name: new RegExp(`Pay ${suffix}`) })).toContainText(`in Checkout ${suffix}`);

  await page.getByRole('tab', { name: 'Structure', exact: true }).click();
  await expect(page.getByRole('region', { name: 'Structure' })).toContainText(new RegExp(`Blocked by\\s*Cart ${suffix}`));

  await page.getByRole('button', { name: 'More objective actions' }).click();
  await page.getByRole('menuitem', { name: 'Edit objective' }).click();
  await page.locator('.detail-edit-grid').getByRole('combobox', { name: 'Parent', exact: true }).click();
  await page.getByRole('option', { name: `Objective: Billing ${suffix}` }).click();
  await page.getByRole('button', { name: 'Save updates' }).click();
  await expect(page.getByRole('row', { name: new RegExp(`Pay ${suffix}`) })).toContainText(`in Billing ${suffix}`);

  await page.getByRole('group', { name: 'Objective views' }).getByRole('button', { name: 'Tree' }).click();
  const tree = page.getByRole('tree', { name: 'Objective backlog' });
  await expect(tree.getByRole('treeitem', { name: new RegExp(`Billing ${suffix}`) })
    .getByRole('treeitem', { name: new RegExp(`Pay ${suffix}`) })).toBeVisible();
  await expect(tree.getByRole('treeitem', { name: new RegExp(`Checkout ${suffix}`) })
    .getByRole('treeitem', { name: new RegExp(`Pay ${suffix}`) })).toHaveCount(0);

  // On a phone the parent stays readable in both views, without horizontal page scroll.
  const fitsViewport = () => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth);
  const withinViewport = async (label: Locator) => {
    await expect(label).toBeInViewport({ ratio: 1 });
    expect(await label.evaluate((element) => element.scrollWidth <= element.clientWidth)).toBe(true);
  };
  await page.setViewportSize({ width: 390, height: 844 });
  const parentInTree = tree.getByText(`Billing ${suffix}`, { exact: true });
  await parentInTree.scrollIntoViewIfNeeded();
  await page.screenshot({ path: testInfo.outputPath('reparent-tree-390.png') });
  await withinViewport(parentInTree);
  expect(await fitsViewport()).toBe(true);
  await page.getByRole('group', { name: 'Objective views' }).getByRole('button', { name: 'Table' }).click();
  const parentInTable = page.getByRole('row', { name: new RegExp(`Pay ${suffix}`) }).getByText(`in Billing ${suffix}`);
  await parentInTable.scrollIntoViewIfNeeded();
  await page.screenshot({ path: testInfo.outputPath('reparent-table-390.png') });
  await withinViewport(parentInTable);
  expect(await fitsViewport()).toBe(true);
});
