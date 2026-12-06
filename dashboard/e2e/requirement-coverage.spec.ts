import { expect, test } from '@playwright/test';

// Isolated control plane: a confirmed requirement is delivered by an approved Objective, accepted by a person, then
// flagged when the client changes the requirement.
test('Live coverage moves from in delivery to delivered on acceptance and flags a changed requirement', async ({ page }, testInfo) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#workspace');
  const seeded = await page.evaluate(async (suffix) => {
    const send = async (path: string, body: unknown, method = 'POST') => {
      const response = await fetch(path, { method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
      if (!response.ok) throw new Error(`${path}: HTTP ${response.status} ${await response.text()}`);
      return response.json();
    };
    const product = await send('/api/v1/products', { name: `Coverage shop ${suffix}`, description: '', repository_ids: [] });
    const story = await send(`/api/v1/products/${product.id}/stories`, { title: 'Payments scope' });
    const entry = (await send(`/api/v1/stories/${story.id}/entries`, { kind: 'conversation', text: 'Cards and PayPal.' })).entries[0].id;
    const requirement = (await send(`/api/v1/stories/${story.id}/requirements`, { kind: 'functional',
      statement: 'Accept cards and PayPal', sources: [entry] })).requirements[0].id;
    await send(`/api/v1/stories/${story.id}/requirements/${requirement}`, { status: 'confirmed', expected_revision: 1 }, 'PATCH');
    const proposal = (await send(`/api/v1/stories/${story.id}/proposals`, { title: 'Payments', requirement_ids: [requirement] })).proposals[0].id;
    await send(`/api/v1/stories/${story.id}/proposals/${proposal}/approve`, { expected_revision: 1 });
    await send(`/api/v1/objectives/${proposal}`, { status: 'completed' }, 'PATCH');
    return { productID: product.id as string, storyID: story.id as string, requirementID: requirement as string, objectiveID: proposal as string };
  }, String(Date.now()));
  const openStories = async () => {
    await page.goto(`/?mode=live&product=${seeded.productID}#workspace`);
    await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Stories' }).click();
    return page.getByRole('region', { name: 'Requirements coverage' });
  };
  let coverage = await openStories();
  await expect(coverage).toContainText('Requirements coverage (0 of 1 delivered)');
  await expect(coverage.getByText('in delivery', { exact: true })).toBeVisible();

  await coverage.getByRole('link', { name: 'Payments' }).click();
  await page.getByRole('tab', { name: 'Structure', exact: true }).click();
  const structure = page.getByRole('region', { name: 'Structure' });
  await expect(structure).toContainText('Completed, not yet accepted');
  // #721: marking an item completed by hand is not a governed delivery; delivery is recorded only by a merge.
  await expect(structure).toContainText('Not delivered through a governed merge');
  await structure.getByRole('textbox', { name: 'Acceptance evidence for Payments' }).fill('Demoed card and PayPal checkout');
  // No WorkGraph delivered this item, so acceptance rests on an explicit attestation of the manual evidence.
  await structure.getByRole('checkbox', { name: 'No WorkGraph delivered this; I attest to the manual evidence' }).check();
  await structure.getByRole('button', { name: 'Accept Payments' }).click();
  await expect(structure).toContainText('Accepted by');
  await expect(structure).toContainText('manual evidence (attested)');

  coverage = await openStories();
  await expect(coverage).toContainText('Requirements coverage (1 of 1 delivered)');
  // Coverage keeps a manual attestation distinct from WorkGraph-verified delivery.
  await expect(coverage).toContainText('accepted (attested manually)');
  await page.evaluate(async ({ storyID, requirementID }) => {
    const response = await fetch(`/api/v1/stories/${storyID}/requirements/${requirementID}`, { method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ statement: 'Accept cards, PayPal and Apple Pay', expected_revision: 2 }) });
    if (!response.ok) throw new Error(await response.text());
  }, seeded);
  // The page is already on this URL, so reload to read the changed coverage.
  await page.reload();
  await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Stories' }).click();
  coverage = page.getByRole('region', { name: 'Requirements coverage' });
  await expect(coverage.getByText('changed since approval')).toBeVisible();
  // Accepted work for the old revision no longer counts as delivering the changed requirement.
  await expect(coverage).toContainText('Requirements coverage (0 of 1 delivered)');
  await expect(coverage).toContainText('approved at revision 2');
  await page.screenshot({ path: testInfo.outputPath('coverage.png'), fullPage: true });
});
