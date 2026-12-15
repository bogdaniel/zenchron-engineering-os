import { expect, test } from '@playwright/test';
import type { Page } from '@playwright/test';

// #1030: the product's engineering policy and delivery grant are shown read-only, as the control plane enforces them.
const createProduct = (page: Page, name: string) => page.evaluate(async (productName) => {
  const projects = await fetch('/api/v1/projects').then((response) => response.json());
  const response = await fetch('/api/v1/products', { method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ name: productName, description: '', repository_ids: projects.map((project: { id: string }) => project.id) }) });
  if (!response.ok) throw new Error(`create product: HTTP ${response.status} ${await response.text()}`);
  return (await response.json()).id as string;
}, name);

const put = (page: Page, path: string, body: unknown) => page.evaluate(async ([target, payload]) => {
  const response = await fetch(target as string, { method: 'PUT', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload) });
  if (!response.ok) throw new Error(`${target}: HTTP ${response.status} ${await response.text()}`);
}, [path, body] as const);

type ProductJSON = { id: string; repository_ids: string[]; delivery_delegation?: Record<string, unknown> };
// The browser resolves zenchron.test; route.fetch runs in Node and cannot, so fixtures start from a page-side read.
const listProducts = (page: Page) => page.evaluate(async () =>
  (await fetch('/api/v1/products').then((response) => response.json())) as ProductJSON[]);

// Serves GET /api/v1/products with change applied to productID's record.
async function routeProduct(page: Page, productID: string, change: (product: ProductJSON) => void) {
  const products = await listProducts(page);
  change(products.find((product) => product.id === productID)!);
  await page.route('**/api/v1/products', (route) => route.fulfill({ json: products }));
}

async function openConfiguration(page: Page, productID: string) {
  await page.goto(`/?mode=live&product=${productID}#workspace`);
  // goto to the same URL with a hash does not reload, so reload to read the seeded state.
  await page.reload();
  await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Configuration' }).click();
}

const noHorizontalScroll = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth);

test('Live product shows its engineering policy read-only', async ({ page }) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#workspace');
  const productID = await createProduct(page, `Policy shop ${Date.now()}`);
  await openConfiguration(page, productID);
  const policy = page.getByRole('region', { name: 'Engineering policy' });
  await expect(policy).toContainText('No engineering policy is configured for this product.');

  await put(page, `/api/v1/products/${productID}/engineering-policy`,
    { min_reviews: 2, reviewer_role: 'Security reviewer', independence: ['provider', 'vendor_family'] });
  await openConfiguration(page, productID);
  await expect(policy).toContainText('Version 1');
  await expect(policy).toContainText('2 reviews of each produce unit');
  await expect(policy).toContainText('Security reviewer');
  await expect(policy).toContainText('provider, vendor family');
  await expect(policy).toContainText('Editor not recorded');
  await expect(policy).toContainText('Earlier versions are not kept.');
  for (const role of ['textbox', 'combobox', 'switch', 'button'] as const) await expect(policy.getByRole(role)).toHaveCount(0);

  // A policy with no review obligation is shown as such, never as "0 reviews"; deterministic routing still applies.
  await put(page, `/api/v1/products/${productID}/engineering-policy`, { min_reviews: 0, deterministic_routing: true });
  await openConfiguration(page, productID);
  await expect(policy).toContainText('Version 2');
  await expect(policy).toContainText('No review obligation: plans are not checked for reviews.');
  await expect(policy).toContainText('Deterministic routing');
  await expect(policy).not.toContainText('0 reviews');
});

test('Live product shows its delivery grant, its effects and its derived state', async ({ page }) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#workspace');
  const suffix = String(Date.now());
  const productID = await createProduct(page, `Grant shop ${suffix}`);
  const otherID = await createProduct(page, `Sibling shop ${suffix}`);
  await openConfiguration(page, productID);
  const grant = page.getByRole('region', { name: 'Delivery delegation' });
  await expect(grant).toContainText('No delivery delegation');

  const repositories = (await listProducts(page)).find((product) => product.id === productID)!.repository_ids;
  const expires = new Date(Date.now() + 24 * 3600 * 1000).toISOString();
  await put(page, `/api/v1/products/${productID}/delivery-delegation`, { delegate: 'Claude Code (agent)', source: 'e2e session',
    repository_ids: repositories, publish: true, merge: true, expires_at: expires });
  await put(page, `/api/v1/products/${otherID}/delivery-delegation`, { delegate: 'Sibling agent', source: 'e2e session',
    repository_ids: repositories, publish: true, merge: false, expires_at: expires });
  await openConfiguration(page, productID);
  await expect(grant).toContainText('Claude Code (agent)');
  await expect(grant).toContainText('local operator');
  await expect(grant).toContainText('e2e session');
  await expect(grant).toContainText('Active');
  await expect(grant).toContainText("by this browser's clock");
  await expect(grant).toContainText('Publish verified candidates');
  await expect(grant).toContainText('Cancel runs');
  await expect(grant).toContainText('Merge pull requests');
  await expect(grant).toContainText("the delegating person's GitHub permission");
  await expect(grant).toContainText('Create objectives, requirements, decomposition requests and story proposals');
  await expect(grant).toContainText('Not granted: approve plans.');
  await expect(grant).toContainText('separate from the Plan approval delegation');
  // A grant on another product covering the same repositories acts on them too.
  await expect(grant).toContainText(`Sibling shop ${suffix}`);
  await expect(grant).toContainText('Sibling agent');
  for (const role of ['textbox', 'combobox', 'switch', 'button'] as const) await expect(grant.getByRole(role)).toHaveCount(0);

  const rewrite = async (change: Record<string, unknown>) => {
    await routeProduct(page, productID, (target) => { target.delivery_delegation = { ...target.delivery_delegation, ...change }; });
    await openConfiguration(page, productID);
    await page.unroute('**/api/v1/products');
  };
  await rewrite({ expires_at: new Date(Date.now() - 60_000).toISOString() });
  await expect(grant).toContainText('Expired');
  await expect(grant).toContainText('No effect while expired.');
  await rewrite({ paused: true });
  await expect(grant).toContainText('Paused');
  // An unreadable grant is reported in this card and never shown as "no delegation"; the rest of the workspace still loads.
  await rewrite({ delegate: 42 });
  await expect(grant.getByRole('alert')).toContainText('could not be read');
  await expect(grant).not.toContainText('No delivery delegation');
  await expect(page.getByRole('region', { name: 'Plan approval delegation' })).toBeVisible();
});

test('authority card states: loading, error with Retry, long values, no overflow at 390', async ({ page }, testInfo) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#workspace');
  const productID = await createProduct(page, `Long shop ${Date.now()}`);
  const policyURL = `**/api/v1/products/${productID}/engineering-policy`;
  const policy = page.getByRole('region', { name: 'Engineering policy' });

  let release = () => {};
  const held = new Promise<void>((resolve) => { release = resolve; });
  await page.route(policyURL, async (route) => { await held; await route.fulfill({ status: 500, body: 'policy store unavailable' }); });
  await openConfiguration(page, productID);
  await expect(policy.getByRole('status')).toContainText('Loading engineering policy');
  release();
  await expect(policy.getByRole('alert')).toContainText('policy store unavailable');
  await page.unroute(policyURL);
  await policy.getByRole('button', { name: 'Retry' }).click();
  await expect(policy).toContainText('No engineering policy is configured for this product.');

  const digest = 'ab'.repeat(32);
  await page.route(policyURL, (route) => route.fulfill({ json: { product_id: productID, version: 7, digest,
    updated_at: new Date().toISOString(), updated_by: 'reviewer-'.repeat(12),
    obligations: { min_reviews: 3, reviewer_role: 'R'.repeat(200), independence: ['profile', 'provider', 'vendor_family'] } } }));
  await routeProduct(page, productID, (target) => {
    target.delivery_delegation = { delegated_by: 'person-'.repeat(10), delegated_at: new Date().toISOString(), delegate: 'D'.repeat(100),
      source: 'S'.repeat(500), repository_ids: [...target.repository_ids, 'f'.repeat(32)], publish: true, merge: false,
      approve_plans: true, expires_at: new Date(Date.now() + 3600_000).toISOString() };
  });
  await openConfiguration(page, productID);
  const grant = page.getByRole('region', { name: 'Delivery delegation' });
  await expect(policy).toContainText(`sha256:${digest.slice(0, 12)}`);
  await expect(policy).not.toContainText(digest);
  await expect(grant).toContainText('D'.repeat(100));
  await expect(grant).toContainText(`${'f'.repeat(32)} (name not visible to you)`);
  await expect(grant).toContainText('Approve plans');
  await expect(grant).toContainText('Not granted: merge.');
  const card = page.locator('.workspace-mock-card.authority');
  for (const [width, height] of [[1672, 941], [390, 844]] as const) {
    await page.setViewportSize({ width, height });
    await card.scrollIntoViewIfNeeded();
    expect(await noHorizontalScroll(page)).toBe(true);
    const cardBox = (await card.boundingBox())!;
    for (const region of [policy, grant]) {
      const box = (await region.boundingBox())!;
      expect(box.x + box.width).toBeLessThanOrEqual(cardBox.x + cardBox.width + 1);
    }
    await card.screenshot({ path: testInfo.outputPath(`authority-${width}.png`) });
    await page.screenshot({ path: testInfo.outputPath(`authority-page-${width}.png`), fullPage: true });
  }
});
