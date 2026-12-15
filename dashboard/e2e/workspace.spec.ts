import { expect, test, type Page } from '@playwright/test';

const novaID = 'a'.repeat(32);
const orionID = 'b'.repeat(32);
const projectID = 'c'.repeat(32);
const personaID = 'e'.repeat(32);
const createdAt = '2026-01-01T00:00:00Z';
type ProductFixture = { id: string; name: string; description: string; repository_ids: string[];
  default_workflow_id?: string; created_at: string; updated_at: string };
const nova: ProductFixture = { id: novaID, name: 'Nova Platform', description: 'Developer platform', repository_ids: [projectID],
  default_workflow_id: 'release', created_at: createdAt, updated_at: createdAt };
const orion: ProductFixture = { id: orionID, name: 'Orion Analytics', description: 'Data tools', repository_ids: [],
  created_at: createdAt, updated_at: createdAt };
const historyEntry = {
  id: '9'.repeat(32), objective_id: '1'.repeat(32), plan_revision: 3, plan_hash: 'a'.repeat(40), approved_by: 'octo-owner',
  product_configuration_revision: 2,
  workflow_id: 'release', workflow_version: 2, workflow_mode: 'automatic',
  assignments: [{ unit: 'build', agent_id: 'd'.repeat(32), profile_version: 1,
    persona_id: personaID, persona_version: 4 }], revision: 8, status: 'completed',
  created_at: createdAt, updated_at: createdAt, run_ids: ['run-1', 'run-2'], handoffs: 2, findings: 1,
};
const historyEntries = [historyEntry, ...Array.from({ length: 9 }, (_, index) => ({
  ...historyEntry, id: String(index + 10).repeat(32),
}))];
const json = (body: unknown) => ({ status: 200, contentType: 'application/json', body: JSON.stringify(body) });

/** Serves the Live workspace from fixtures and records every write the page attempts. */
async function useLiveFixtures(
  page: Page, products: ProductFixture[] = [nova, orion], objectivesUnavailable = false, historyCount = 1,
) {
  const writes: { method: string; path: string; body: unknown }[] = [];
  let configurationRevision = 2;
  await page.route('**/api/v1/**', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/auth/session', (route) => route.fulfill(json({ authenticated: true, local: true, login: 'Local workspace' })));
  await page.route('**/api/v1/planning-lessons?**', (route) => route.fulfill(json({
    repository: new URL(route.request().url()).searchParams.get('repository'), lessons: [] })));
  await page.route('**/api/v1/products**', async (route) => {
    const request = route.request();
    if (request.method() === 'GET') return route.fulfill(json(products));
    const body = request.postDataJSON() as { name: string; description: string; repository_ids: string[] };
    writes.push({ method: request.method(), path: new URL(request.url()).pathname, body });
    const saved = { ...nova, ...body };
    if (request.method() === 'PUT') configurationRevision++;
    products.splice(0, 1, saved);
    return route.fulfill(json(saved));
  });
  await page.route('**/api/v1/products/*/design-references', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/products/*/team', (route) => route.fulfill(json({ available: false, members: [],
    reason: 'This workspace has no access policy, so no operator identity is verified.',
    note: 'Repository access is not approval, publication, merge or acceptance authority; those are checked for each exact action.' })));
  await page.route('**/api/v1/products/*/environment', (route) => route.fulfill(json({
    product_id: route.request().url().includes(novaID) ? novaID : orionID,
    configuration_revision: route.request().url().includes(novaID) ? configurationRevision : 1,
    configuration_history_complete: route.request().url().includes(novaID),
    knowledge_revision: route.request().url().includes(novaID) ? 1 : 0,
    organization_knowledge_revision: 0,
    knowledge: route.request().url().includes(novaID) ? [{ id: '7'.repeat(32), revision: 1, scope: 'product',
      content: 'Exports must retain their original account scope.', product_id: novaID, objective_id: '1'.repeat(32),
      graph_id: 'f'.repeat(32), plan_hash: 'a'.repeat(64), message_id: 'finding-1', run_id: '9'.repeat(32),
      unit: 'api', created_by: 'Local workspace', created_at: createdAt }] : [],
    configuration_history: route.request().url().includes(novaID) ? [
      { revision: 1, name: 'Nova Platform', description: 'Previous product scope', repository_ids: [projectID],
        changed_at: createdAt },
        { revision: configurationRevision, name: products[0]?.name ?? 'Nova Platform',
          description: products[0]?.description ?? 'Developer platform', repository_ids: [projectID], changed_at: createdAt },
    ] : [],
    objectives: route.request().url().includes(novaID) ? [{
      graph_id: 'f'.repeat(32), graph_status: 'running', findings: 2, handoffs: 1,
      pull_request_url: 'https://github.com/zenchron/nova-platform/pull/42',
    }] : [],
    decisions: route.request().url().includes(novaID) ? [{
      graph_id: 'f'.repeat(32), message_id: 'decision-1', objective_id: '1'.repeat(32),
      question: 'Publish the revised export?', resolved_by: '',
    }] : [],
    history: route.request().url().includes(novaID) ? historyEntries.slice(0, historyCount) : [],
  })));
  await page.route('**/api/v1/projects', (route) => route.fulfill(json([{
    id: projectID, name: 'nova-platform', branch: 'main', git_remote: 'github.com/zenchron/nova-platform',
    worker_id: 'c'.repeat(32), worker_name: 'Mac Studio', last_seen: createdAt, worker_status: 'online',
  }])));
  await page.route('**/api/v1/workers', (route) => route.fulfill(json([{
    id: 'c'.repeat(32), name: 'Mac Studio', status: 'online', last_seen: createdAt,
    providers: [{ id: 'codex-cli', version: 'codex 1.0', ready: true, sandboxed_commands: true }],
  }])));
  await page.route('**/api/v1/objectives', (route) => objectivesUnavailable
    ? route.fulfill({ status: 503, contentType: 'application/json', body: '{}' })
    : route.fulfill(json([
    { id: '1'.repeat(32), title: 'Ship Platform v3.0', description: '', owner: 'Alex', product: 'Nova Platform', product_id: novaID, status: 'on_track', progress: 78, due_date: '2026-12-15', created_at: createdAt, updated_at: createdAt },
    { id: '2'.repeat(32), title: 'Launch Agent SDK', description: '', owner: 'Priya', product: 'Nova Platform', product_id: novaID, status: 'at_risk', progress: 34, due_date: '2027-02-10', created_at: '2026-01-02T00:00:00Z', updated_at: '2026-01-02T00:00:00Z' },
    { id: '4'.repeat(32), title: 'Retire legacy API', description: '', owner: '', product: 'Nova Platform', product_id: novaID, status: 'completed', progress: 100, due_date: '', created_at: createdAt, updated_at: createdAt },
    { id: '3'.repeat(32), title: 'Improve CI cycle time', description: '', owner: 'Marcus', product: 'Orion Analytics', product_id: orionID, status: 'in_progress', progress: 52, due_date: '2026-11-20', created_at: '2026-01-03T00:00:00Z', updated_at: '2026-01-03T00:00:00Z' },
  ])));
  await page.route('**/api/v1/workflows', (route) => route.fulfill(json([
    { id: 'release', name: 'Release train', description: '', status: 'draft', version: 1, nodes: [], edges: [], updated_at: createdAt },
  ])));
  await page.route('**/api/v1/agents', (route) => route.fulfill(json([{
    id: 'd'.repeat(32), name: 'Code Reviewer', description: '', provider: 'codex-cli', model: 'gpt-6.1-sol', status: 'active',
    system_prompt: '', goal_prompt: '', tools: [], persona_id: personaID, version: 1, updated_at: createdAt,
  }])));
  await page.route('**/api/v1/personas', (route) => route.fulfill(json([{
    id: personaID, name: 'Review specialist', role: 'Reviewer', responsibilities: [], instructions: '', behavior: '',
    review_specialization: 'Code review', status: 'active', version: 1, updated_at: createdAt,
  }])));
  return writes;
}

test('Product Workspace hides status text when a roadmap bar is too short to contain it', async ({ page }, testInfo) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.clock.install({ time: new Date('2026-11-27T12:00:00Z') });
  await useLiveFixtures(page);
  await page.route('**/api/v1/objectives', (route) => route.fulfill(json([{
    id: '1'.repeat(32), title: 'Short objective', description: '', owner: 'Alex', product: 'Nova Platform',
    product_id: novaID, status: 'in_progress', progress: 10, due_date: '2026-11-28',
    created_at: '2026-11-27T10:00:00Z', updated_at: '2026-11-27T10:00:00Z',
  }])));
  await page.goto('/?mode=live#workspace');

  const bar = page.locator('.workspace-mock-track > span').first();
  await expect(bar).toHaveAttribute('aria-label', /In progress · Due .* · 10%/);
  await expect(bar.locator('span')).toBeHidden();
  await page.screenshot({ path: testInfo.outputPath('workspace-short-roadmap-bar.png'), fullPage: true });
  await page.getByRole('button', { name: 'Timeline' }).click();
  await expect(page.locator('.workspace-mock-timeline-row')).toContainText('In progress');
});

for (const viewport of [{ name: 'desktop', width: 1672, height: 941 }, { name: 'mobile', width: 390, height: 844 }]) {
  test(`Live Product Workspace delivery metrics fit long descriptions (${viewport.name})`, async ({ page }, testInfo) => {
    await page.setViewportSize({ width: viewport.width, height: viewport.height });
    await useLiveFixtures(page);
    await page.goto('/?mode=live#workspace');

    const rows = page.locator('.workspace-mock-card.analytics .workspace-mock-analytics > div');
    await expect(rows).toHaveCount(5);
    const overflow = await rows.evaluateAll((items) => items.map((item) => {
      const label = item.querySelector('span')!.getBoundingClientRect();
      const value = item.querySelector('b')!.getBoundingClientRect();
      return {
        label: item.querySelector('span')?.textContent,
        widthExceeded: item.scrollWidth > item.clientWidth + 1,
        columnsOverlap: label.right > value.left + 1,
      };
    }).filter((item) => item.widthExceeded || item.columnsOverlap));
    expect(overflow).toEqual([]);
    const card = page.locator('.workspace-mock-card.analytics');
    expect(await card.evaluate((item) => item.scrollHeight <= item.clientHeight + 1)).toBe(true);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await page.screenshot({ path: testInfo.outputPath(`workspace-metrics-${viewport.name}.png`), fullPage: true });
  });
}

for (const viewport of [{ name: 'desktop', width: 1672, height: 941 }, { name: 'mobile', width: 390, height: 844 }]) {
  test(`Product Workspace keeps execution scope unknown when its objectives fail (${viewport.name})`, async ({ page }, testInfo) => {
    await page.setViewportSize({ width: viewport.width, height: viewport.height });
    await useLiveFixtures(page, [nova, orion], true);
    await page.goto('/#workspace');
    await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Objectives' }).click();

    await expect(page.getByText('Product objectives could not be loaded. WorkGraph scope is unknown.', { exact: true }))
      .toBeVisible({ timeout: 15_000 });
    await expect(page.getByText('No objective of this product has an approved plan.', { exact: false })).toHaveCount(0);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await page.screenshot({ path: testInfo.outputPath(`workspace-objective-scope-${viewport.name}.png`), fullPage: true });
  });
}

test('Product Workspace matches its desktop frame and filters products', async ({ page }) => {
  await page.setViewportSize({ width: 1672, height: 856 });
  await useLiveFixtures(page);
  await page.goto('/#workspace');
  await expect(page.locator('.workspace-mock-directory').getByRole('heading', { name: 'Product Workspace' })).toBeVisible();
  const productName = page.locator('.workspace-mock-heading h1');
  await expect(productName).toHaveText('Nova Platform');
  await expect(productName).toHaveCSS('font-size', '23px');
  await expect(page.locator('.workspace-mock-product-copy b').first()).toHaveCSS('font-size', '12px');
  const firstMetric = page.locator('.workspace-mock-metric').first();
  const [metricIcon, metricLabel] = await Promise.all([
    firstMetric.locator('.metric-top > svg').boundingBox(),
    firstMetric.locator('.metric-top > span').boundingBox(),
  ]);
  expect(metricIcon && metricLabel).toBeTruthy();
  expect(metricIcon!.x + metricIcon!.width).toBeLessThan(metricLabel!.x);
  expect(metricLabel!.x - metricIcon!.x - metricIcon!.width).toBeCloseTo(5, 0);
  const repositoryRows = page.locator('.workspace-mock-card.repositories .workspace-mock-list > div');
  await expect(repositoryRows).toHaveCount(1);
  await expect(repositoryRows).toContainText('nova-platform · Mac Studio · online');
  await expect(repositoryRows.locator('.workspace-mock-repo-branch')).toHaveText('main');
  await expect(page.getByRole('heading', { name: 'Product Roadmap' })).toBeVisible();
  await expect(page.locator('.workspace-mock-roadmap-row')).toHaveCount(2);
  await expect(page.locator('.workspace-mock-quarter-labels > span'))
    .toHaveText(['', 'Q4 ’26', 'Q1 ’27', 'Q2 ’27', 'Q3 ’27', 'Q4 ’27']);
  await expect(page.locator('.workspace-mock-track > span.green')).toHaveText('On track');
  await expect(page.locator('.workspace-mock-track > span.amber')).toHaveText('At risk');

  const layout = await page.evaluate(() => {
    const bounds = (selector: string) => document.querySelector(selector)?.getBoundingClientRect().toJSON();
    return {
      directory: bounds('.workspace-mock-directory'),
      detail: bounds('.workspace-mock-heading'),
      metrics: bounds('.workspace-mock-metrics'),
      tabs: bounds('.workspace-mock-tabs'),
      content: bounds('div.workspace-mock-grid'),
      bottom: bounds('.workspace-mock-bottom'),
    };
  });
  // The frame stays aligned; Live objective configuration can grow the content row.
  expect(layout.directory?.x).toBe(263);
  expect(layout.directory?.y).toBe(100);
  expect(layout.directory?.width).toBe(250);
  expect(layout.detail?.x).toBe(529);
  expect(layout.metrics?.y).toBe(192);
  expect(layout.tabs?.y).toBe(283);
  expect(layout.content?.y).toBe(334);
  expect(layout.bottom?.y).toBe((layout.content?.bottom ?? 0) + 12);
  await expect(page.getByRole('combobox', { name: 'Objective repository' })).toBeVisible();
  await expect(page.getByRole('combobox', { name: 'Objective workflow' })).toBeVisible();
  const objectivesCard = page.locator('.workspace-mock-card.objectives');
  const configurationBounds = await objectivesCard.locator('.workspace-mock-objective-create').boundingBox();
  const cardBounds = await objectivesCard.boundingBox();
  expect(configurationBounds && cardBounds).toBeTruthy();
  expect(configurationBounds!.y + configurationBounds!.height).toBeLessThanOrEqual(cardBounds!.y + cardBounds!.height);
  const clippedCards = await page.locator('.workspace-mock-card').evaluateAll((cards) =>
    cards.filter((card) => card.scrollHeight > card.clientHeight + 1).map((card) => card.textContent?.trim()));
  expect(clippedCards).toEqual([]);

  await page.getByRole('textbox', { name: 'Search products' }).fill('Orion');
  await expect(page.locator('.workspace-mock-product')).toContainText('Orion Analytics');
  await expect(page.locator('.workspace-mock-product')).toHaveCount(1);
  await page.locator('.workspace-mock-product').click();
  await expect(productName).toHaveText('Orion Analytics');
  await expect(page.locator('.workspace-mock-roadmap-row')).toHaveCount(1);
  await expect(page.locator('.workspace-mock-roadmap-row')).toContainText('Improve CI cycle time');
  await page.getByRole('button', { name: 'Share' }).click();
  const shareURL = new URL(await page.getByRole('textbox', { name: 'Workspace link' }).inputValue());
  expect(shareURL.searchParams.get('product')).toBe(orionID);
  await page.goto(shareURL.toString());
  await expect(productName).toHaveText('Orion Analytics');
  await page.getByRole('textbox', { name: 'Search products' }).fill('no match');
  await expect(page.locator('.workspace-mock-directory')).toContainText('No products match your search.');
  await page.getByRole('button', { name: /All Products \(2\)/ }).click();
  await page.getByRole('button', { name: 'Filter products: All' }).click();
  await page.getByRole('menuitem', { name: 'No repos' }).click();
  await expect(page.locator('.workspace-mock-product')).toHaveText(/Orion Analytics.*0 linked repositories.*No repos/);

  await page.setViewportSize({ width: 1672, height: 749 });
  await expect(page.getByRole('button', { name: 'Add Product', exact: true })).toHaveCount(1);
  expect(await page.locator('.sidebar').evaluate((element) => element.getBoundingClientRect().width)).toBe(247);
  expect(await page.locator('.workspace-mock-directory').evaluate((element) => element.getBoundingClientRect().x)).toBe(263);
});

test('Live Product Workspace shows real data, honest gaps, and saves product edits', async ({ page }, testInfo) => {
  expect(new Set(historyEntries.map(({ id }) => id)).size).toBe(historyEntries.length);
  await page.setViewportSize({ width: 1672, height: 941 });
  const writes = await useLiveFixtures(page, [nova, orion], false, 10);
  await page.goto('/#workspace');

  await expect(page.locator('.workspace-mock-meta')).toContainText('Healthy');
  await expect(page.locator('.workspace-mock-meta')).toContainText('1 of 1 repositories online');
  const metrics = page.locator('.workspace-mock-metric');
  await expect(metrics.filter({ hasText: 'Product Health' })).toContainText('1 of 1');
  await expect(metrics.filter({ hasText: 'Open Objectives' }).locator('strong')).toHaveText('2');
  await expect(metrics.filter({ hasText: 'Delivery Metrics' }).locator('strong')).toHaveText('1');
  await expect(metrics.filter({ hasText: 'Pending Decisions' }).locator('strong')).toHaveText('1');
  await expect(page.getByRole('img', { name: 'Active initiative trend' })).toHaveCount(0);
  await expect(page.getByRole('img', { name: 'Delivery metrics trend' })).toHaveCount(0);

  await expect(page.getByRole('heading', { name: 'Open Objectives (2)' })).toBeVisible();
  await expect(page.locator('.workspace-mock-objectives > div').first()).toContainText('Ship Platform v3.0 · On track · Alex');
  await expect(page.getByRole('heading', { name: 'Available Workflows (1)' })).toBeVisible();
  await expect(page.locator('.workspace-mock-card.linked-workflows')).toContainText('Release train');
  await expect(page.locator('.workspace-mock-card.files')).toContainText('No design references yet');
  // #560: the local E2E workspace has no access policy, so no identity is verified or listed.
  await expect(page.locator('.workspace-mock-card.people')).toContainText('no operator identity is verified');
  await expect(page.locator('.workspace-mock-card.release')).toContainText('Unavailable: release streams');
  await expect(page.locator('.workspace-mock-card.decisions')).toContainText('Publish the revised export?');
  await expect(page.locator('.workspace-mock-card.knowledge')).toContainText('Exports must retain their original account scope.');
  await expect(page.locator('.workspace-mock-card.analytics')).toContainText('WorkGraphs1 current');
  await expect(page.locator('.workspace-mock-card.analytics')).toContainText('Findings2 recorded');
  const configurationHistory = page.locator('.workspace-mock-card.configuration-history');
  await expect(configurationHistory).toContainText('Configuration History (2)');
  await expect(configurationHistory.locator('.configuration-history-list > div')).toHaveCount(2);
  await expect(configurationHistory).toContainText('Revision 1');
  await expect(configurationHistory).toContainText('Previous product scope');
  await expect(configurationHistory).toContainText('Actor unrecorded');
  await expect(configurationHistory).toContainText('Current');
  await expect(page.locator('.workspace-mock-card.decisions').getByRole('link', { name: 'Publish the revised export?' }))
    .toHaveAttribute('href', `/?objective=${'1'.repeat(32)}&tab=plan&graph_id=${'f'.repeat(32)}&decision=decision-1&mode=live#objectives`);
  const workGraph = page.locator('.workspace-mock-card.history');
  await expect(workGraph.locator('.history-list > div')).toHaveCount(5);
  await workGraph.getByRole('button', { name: 'View All' }).click();
  await expect(workGraph.locator('.history-list > div')).toHaveCount(10);
  await expect(workGraph).toContainText('Plan r3 · aaaaaaaa · Approved by octo-owner · Product config r2 · Graph r8 · release v2 · automatic');
  await expect(workGraph).toContainText('Runs: run-1, run-2 · Handoffs 2 · Findings 1');
  await expect(workGraph.getByRole('link', { name: 'Ship Platform v3.0' }).first())
    .toHaveAttribute('href', `/?objective=${'1'.repeat(32)}&tab=plan&graph_id=${'9'.repeat(32)}&mode=live#objectives`);
  await expect(workGraph).toContainText(`build: ${'d'.repeat(32)} profile v1 · persona v4`);
  await expect(workGraph.locator('.history-list > div').last()).toBeVisible();
  expect(await workGraph.evaluate((card) => card.scrollHeight <= card.clientHeight + 1)).toBe(true);
  await page.screenshot({ path: testInfo.outputPath('workspace-history-desktop.png'), fullPage: true });
  await page.setViewportSize({ width: 390, height: 844 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
  await expect(configurationHistory).toContainText('Configuration History (2)');
  expect(await workGraph.evaluate((card) => card.scrollHeight <= card.clientHeight + 1)).toBe(true);
  await page.screenshot({ path: testInfo.outputPath('workspace-history-mobile.png'), fullPage: true });
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Configuration' }).click();
  await expect(configurationHistory).toBeVisible();
  await page.screenshot({ path: testInfo.outputPath('workspace-configuration-desktop.png'), fullPage: true });
  await page.setViewportSize({ width: 390, height: 844 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
  const sectionTabs = page.getByRole('navigation', { name: 'Product sections' });
  await expect(sectionTabs.getByRole('button', { name: 'Configuration' })).toBeVisible();
  expect(await sectionTabs.evaluate((tabs) => [...tabs.querySelectorAll('button')].every((button, index, buttons) =>
    buttons.slice(index + 1).every((other) => button.getBoundingClientRect().right <= other.getBoundingClientRect().left ||
      other.getBoundingClientRect().right <= button.getBoundingClientRect().left ||
      button.getBoundingClientRect().bottom <= other.getBoundingClientRect().top ||
      other.getBoundingClientRect().bottom <= button.getBoundingClientRect().top)))).toBe(true);
  await page.screenshot({ path: testInfo.outputPath('workspace-configuration-mobile.png'), fullPage: true });
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Overview' }).click();
  await page.screenshot({ path: testInfo.outputPath('workspace-environment-desktop.png'), fullPage: true });
  await page.setViewportSize({ width: 390, height: 844 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
  await page.screenshot({ path: testInfo.outputPath('workspace-environment-mobile.png'), fullPage: true });
  await page.setViewportSize({ width: 1672, height: 941 });
  await expect(page.getByRole('img', { name: /Delivery trend/ })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Choose delivery metrics time range' })).toBeDisabled();
  await expect(page.getByRole('button', { name: 'Choose delivery metrics time range' }))
    .toHaveAttribute('title', 'No time-series delivery data is recorded.');
  await expect(page.getByRole('button', { name: 'Add Nova Platform to favorites' })).toBeDisabled();
  await expect(page.getByRole('button', { name: 'Add Nova Platform to favorites' }))
    .toHaveAttribute('title', 'Favorites are not stored by the control plane');
  for (const fixtureValue of ['zenchron/agent-sdk', 'Alex Chen', 'AI Agent SDK', '99.4%', 'Stable (v3.x)']) {
    await expect(page.locator('.workspace-mock')).not.toContainText(fixtureValue);
  }

  const sections = page.getByRole('navigation', { name: 'Product sections' });
  await sections.getByRole('button', { name: 'Objectives' }).click();
  await expect(page.getByRole('heading', { name: 'Objectives (3)' })).toBeVisible();
  await expect(page.getByRole('img', { name: 'Completed objective' })).toHaveCount(1);
  await page.getByRole('button', { name: 'Timeline' }).click();
  await expect(page.locator('.workspace-mock-timeline-row').first()).toContainText('On track · Due Dec 15, 2026 · 78%');
  await page.getByRole('button', { name: 'Roadmap', exact: true }).click();
  await page.getByRole('button', { name: 'Choose roadmap quarter' }).click();
  await page.getByRole('menuitem', { name: 'Q1 ’27' }).click();
  await expect(page.locator('.workspace-mock-quarter-labels > span').nth(1)).toHaveText('Q1 ’27');
  await expect(page.locator('.workspace-mock-roadmap-row')).toHaveCount(1);
  await expect(page.locator('.workspace-mock-roadmap-row')).toContainText('Launch Agent SDK');
  await sections.getByRole('button', { name: 'Templates' }).click();
  await expect(page.getByRole('heading', { name: 'Workflows and Agent Profiles (2)' })).toBeVisible();
  await expect(page.locator('.workspace-mock-card.linked-workflows')).toContainText('Code ReviewerReview specialist · codex-cli · gpt-6.1-solcodex-cli ready');
  await expect(page.locator('.workspace-mock-card.linked-workflows').getByRole('link', { name: 'Code Reviewer' }))
    .toHaveAttribute('href', `/?profile=${'d'.repeat(32)}&mode=live#agents`);
  await page.screenshot({ path: testInfo.outputPath('workspace-profiles-desktop.png'), fullPage: true });
  await sections.getByRole('button', { name: 'Overview' }).click();
  await page.locator('.workspace-mock-card.people').getByRole('button', { name: /Manage/ }).click();
  await expect(page.getByRole('dialog', { name: 'Stakeholders' })).toContainText('change only through access administration');
  await page.keyboard.press('Escape');
  expect(writes, 'reading the workspace sends no write').toEqual([]);

  await page.getByRole('button', { name: 'Product actions' }).click();
  await page.getByRole('menuitem', { name: 'Edit product' }).click();
  const dialog = page.getByRole('dialog', { name: 'Edit product' });
  await expect(dialog.getByLabel('Product name')).toHaveValue('Nova Platform');
  // Blank passes the browser's required check, so the schema's own validation has to reject it.
  await dialog.getByLabel('Product name').fill('   ');
  await dialog.getByRole('button', { name: 'Save product' }).click();
  await expect(dialog).toContainText('Add a product name');
  expect(writes).toEqual([]);
  await dialog.getByLabel('Product name').fill('Nova Core');
  await dialog.getByLabel('Monthly budget (USD)').fill('75');
  await dialog.getByRole('button', { name: 'Save product' }).click();
  await expect(page.locator('.workspace-mock-heading h1')).toHaveText('Nova Core');
  const deliveryMetrics = page.locator('.workspace-mock-card.analytics');
  await expect(deliveryMetrics).toContainText('Spent this monthUnknown of $75.00 budget, reporting only; no dated runs this month, 2 linked run records unavailable');
  await expect(configurationHistory).toContainText('Revision 3');
  await expect(configurationHistory).toContainText('Nova Core');
  expect(writes).toEqual([{ method: 'PUT', path: `/api/v1/products/${novaID}`,
    body: { name: 'Nova Core', description: 'Developer platform', repository_ids: [projectID],
      default_workflow_id: 'release', monthly_budget_cents: 7500, expected_revision: 1 } }]);

  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page.locator('.workspace-mock-directory')).toBeHidden();
  await page.getByRole('button', { name: 'Product actions' }).click();
  await page.getByRole('menuitem', { name: 'Orion Analytics' }).click();
  await expect(page.locator('.workspace-mock-heading h1')).toHaveText('Orion Analytics');
  await expect(page.locator('.workspace-mock-card.repositories')).toContainText('No repositories linked yet.');
  await expect(page.locator('.workspace-mock-card.history')).toContainText('No WorkGraph history is recorded for this product.');
  await expect(page.locator('.workspace-mock-card.history')).not.toContainText('run-1');
  await expect(page.locator('.workspace-mock-card.configuration-history'))
    .toContainText('No product configuration history is recorded.');
  await expect(page.locator('.workspace-mock-card.configuration-history')).not.toContainText('Previous product scope');
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
});

test('Product Workspace focuses durable cards for each operator role', async ({ page }, testInfo) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  await useLiveFixtures(page);
  await page.goto('/?mode=live#workspace');
  const focus = page.getByRole('combobox', { name: 'Workspace focus' });
  const tabs = page.getByRole('navigation', { name: 'Product sections' });
  const card = (name: string) => page.locator(`.workspace-mock-card.${name}`);

  await focus.selectOption('Product owner');
  await expect(card('objectives')).toBeVisible();
  await expect(card('decisions')).toBeVisible();
  await expect(tabs.getByRole('button', { name: 'Configuration' })).toBeVisible();
  await expect(card('repositories')).toBeHidden();
  await focus.selectOption('Engineer');
  await expect(tabs.getByRole('button').allTextContents()).resolves.toEqual([
    'Overview', 'Objectives', 'Repos', 'Knowledge', 'Configuration', 'Templates',
  ]);
  await expect(card('repositories')).toBeVisible();
  await expect(card('linked-workflows')).toBeVisible();
  await expect(card('decisions')).toBeHidden();

  await focus.selectOption('Designer');
  await expect(tabs.getByRole('button').allTextContents()).resolves.toEqual([
    'Overview', 'Objectives', 'Files', 'Knowledge', 'Configuration',
  ]);
  await expect(card('files')).toContainText('No design references yet');
  await expect(card('decisions')).toBeHidden();

  await focus.selectOption('Security reviewer');
  await expect(focus).toHaveValue('Security reviewer');
  await expect(tabs.getByRole('button').allTextContents()).resolves.toEqual([
    'Objectives', 'Decisions', 'Knowledge', 'Configuration',
  ]);
  await expect(page.getByRole('heading', { name: 'Objectives (3)' })).toBeVisible();
  await tabs.getByRole('button', { name: 'Decisions' }).click();
  await expect(page.locator('.workspace-mock-grid')).toBeHidden();
  await expect(card('decisions').getByRole('link', { name: 'Publish the revised export?' })).toBeVisible();
  await expect(card('people')).toBeHidden();
  await page.screenshot({ path: testInfo.outputPath('workspace-security-reviewer-desktop.png'), fullPage: true });

  await focus.selectOption('Platform operator');
  await expect(tabs.getByRole('button').allTextContents()).resolves.toEqual([
    'Overview', 'Repos', 'Templates', 'Decisions', 'Knowledge', 'Configuration',
  ]);
  await tabs.getByRole('button', { name: 'Overview' }).click();
  await expect(card('linked-workflows')).toBeVisible();
  await expect(card('analytics')).toBeVisible();
  await expect(card('files')).toBeHidden();

  await page.setViewportSize({ width: 1672, height: 941 });
  await focus.selectOption('All sections');
  const desktopTabLayout = await tabs.evaluate((element) => {
    const buttons = [...element.querySelectorAll('button')];
    return {
      count: buttons.length,
      overflowing: buttons.filter((button) => button.scrollWidth > button.clientWidth).length,
    };
  });
  expect(desktopTabLayout).toEqual({ count: 10, overflowing: 0 });

  await page.setViewportSize({ width: 390, height: 844 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
  await page.screenshot({ path: testInfo.outputPath('workspace-platform-operator-mobile.png'), fullPage: true });
  await focus.selectOption('All sections');
  const mobileTabLayout = await tabs.evaluate((element) => {
    const buttons = [...element.querySelectorAll('button')];
    return {
      count: buttons.length,
      overflowing: buttons.filter((button) => button.scrollWidth > button.clientWidth).length,
    };
  });
  expect(mobileTabLayout).toEqual({ count: 10, overflowing: 0 });
  await page.screenshot({ path: testInfo.outputPath('workspace-all-sections-mobile.png'), fullPage: true });

  await page.setViewportSize({ width: 310, height: 844 });
  const narrowTabLayout = await tabs.evaluate((element) => {
    const buttons = [...element.querySelectorAll('button')];
    const bounds = buttons.map((button) => button.getBoundingClientRect());
    return {
      count: buttons.length,
      overflowing: buttons.filter((button) => button.scrollWidth > button.clientWidth).length,
      undersized: buttons.filter((button) => button.clientHeight < 24 || button.clientWidth < 24).length,
      overlapping: bounds.some((left, index) => bounds.slice(index + 1).some((right) =>
        Math.abs(left.top - right.top) < 1 && left.right > right.left)),
    };
  });
  expect(narrowTabLayout).toEqual({ count: 10, overflowing: 0, undersized: 0, overlapping: false });

});

test('Live Product Workspace removes a product by archiving it, and reports a refusal', async ({ page }) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  const products = [{ ...nova }, { ...orion }];
  await useLiveFixtures(page, products);
  const archives: string[] = [];
  let refuse = true;
  await page.route('**/api/v1/products/*/archive', async (route) => {
    archives.push(new URL(route.request().url()).pathname);
    if (refuse) {
      await route.fulfill({ status: 409, body: '1 of this product\'s work graphs are still running; cancel or finish them before removing the product' });
      return;
    }
    products.splice(0, 1);
    await route.fulfill({ status: 204 });
  });
  await page.goto('/#workspace');
  await expect(page.locator('.workspace-mock-heading h1')).toHaveText('Nova Platform');

  await page.getByRole('button', { name: 'Product actions' }).click();
  await page.getByRole('menuitem', { name: 'Remove product…' }).click();
  const dialog = page.getByRole('dialog', { name: 'Remove product' });
  await expect(dialog).toContainText('Remove Nova Platform from the product list?');
  await expect(dialog).toContainText('Linked local checkouts and GitHub repositories are not touched or deleted.');
  await dialog.getByRole('button', { name: 'Remove product' }).click();
  await expect(dialog.getByRole('alert')).toContainText('still running');
  await expect(dialog).toBeVisible();

  refuse = false;
  await dialog.getByRole('button', { name: 'Remove product' }).click();
  await expect(dialog).toBeHidden();
  await expect(page.locator('.workspace-mock-product')).toHaveCount(1);
  await expect(page.locator('.workspace-mock-heading h1')).toHaveText('Orion Analytics');
  expect(archives).toEqual([`/api/v1/products/${novaID}/archive`, `/api/v1/products/${novaID}/archive`]);

  // Archived products can be restored, which returns them to the catalog.
  const archivedNova = { ...nova };
  await page.route((url) => url.pathname === '/api/v1/products' && url.searchParams.get('archived') === 'true',
    (route) => route.fulfill({ contentType: 'application/json', body: JSON.stringify([archivedNova]) }));
  const restores: string[] = [];
  await page.route('**/api/v1/products/*/restore', async (route) => {
    restores.push(new URL(route.request().url()).pathname);
    products.unshift(archivedNova);
    await route.fulfill({ status: 204 });
  });
  await page.getByRole('button', { name: 'Product actions' }).click();
  await page.getByRole('menuitem', { name: 'Archived products…' }).click();
  const archivedDialog = page.getByRole('dialog', { name: 'Archived products' });
  await expect(archivedDialog).toContainText('Nova Platform');
  await archivedDialog.getByRole('button', { name: 'Restore Nova Platform' }).click();
  await expect(archivedDialog).toBeHidden();
  await expect(page.locator('.workspace-mock-heading h1')).toHaveText('Nova Platform');
  await expect(page.locator('.workspace-mock-product')).toHaveCount(2);
  expect(restores).toEqual([`/api/v1/products/${novaID}/restore`]);
});

test('Archived products prevents a second restore and dismissal during a pending restore', async ({ page }) => {
  const products = [{ ...orion }];
  await useLiveFixtures(page, products);
  await page.route((url) => url.pathname === '/api/v1/products' && url.searchParams.get('archived') === 'true',
    (route) => route.fulfill({ contentType: 'application/json', body: JSON.stringify([nova, { ...orion, id: 'a'.repeat(32), name: 'Old Orion' }]) }));
  let completeRestore: (() => void) | undefined;
  const gate = new Promise<void>((resolve) => { completeRestore = resolve; });
  const requests: string[] = [];
  await page.route('**/api/v1/products/*/restore', async (route) => {
    requests.push(new URL(route.request().url()).pathname);
    await gate;
    products.unshift({ ...nova });
    await route.fulfill({ status: 204 });
  });
  await page.goto('/#workspace');
  await page.getByRole('button', { name: 'Product actions' }).click();
  await page.getByRole('menuitem', { name: 'Archived products…' }).click();
  const dialog = page.getByRole('dialog', { name: 'Archived products' });
  await dialog.getByRole('button', { name: 'Restore Nova Platform' }).click();
  await expect(dialog.getByRole('button', { name: 'Restore Old Orion' })).toBeDisabled();
  await page.keyboard.press('Escape');
  await expect(dialog).toBeVisible();
  expect(requests).toEqual([`/api/v1/products/${novaID}/restore`]);
  completeRestore?.();
  await expect(dialog).toBeHidden();
  await expect(page.locator('.workspace-mock-heading h1')).toHaveText('Nova Platform');
});

test('Live Product Workspace saves a default workflow and carries it into objective creation', async ({ page }) => {
  const productWithoutDefault = { ...nova, workflow_history: [
    { by: 'octo-owner', at: createdAt, to: 'release', version: 2 },
    { by: 'octo-owner', at: '2026-02-01T00:00:00Z', from: 'release' }] };
  delete productWithoutDefault.default_workflow_id;
  const writes = await useLiveFixtures(page, [productWithoutDefault, orion]);
  await page.goto('/?mode=live#workspace');
  await page.getByRole('button', { name: 'Product actions' }).click();
  await page.getByRole('menuitem', { name: 'Edit product' }).click();

  const dialog = page.getByRole('dialog', { name: 'Edit product' });
  const history = dialog.getByRole('list', { name: 'Default workflow history (2)' }).getByRole('listitem');
  await expect(history).toHaveText([/octo-owner: No default → Release train \(version 2\)$/,
    /octo-owner: Release train → No default$/]);
  await dialog.getByRole('combobox', { name: 'Default workflow for new objectives' }).click();
  await page.getByRole('option', { name: 'Release train' }).click();
  await dialog.getByRole('button', { name: 'Save product' }).click();
  expect(writes).toEqual([{ method: 'PUT', path: `/api/v1/products/${novaID}`,
    body: { name: 'Nova Platform', description: 'Developer platform', repository_ids: [projectID],
      default_workflow_id: 'release', monthly_budget_cents: 0, expected_revision: 1 } }]);

  await page.getByRole('link', { name: 'Create objective for Nova Platform' }).click();
  await expect(page).toHaveURL(/workflow=release/);
});

test('Mock Product Workspace shows illustrative default workflow history without writes', async ({ page }, testInfo) => {
  const writes: string[] = [];
  await page.route('**/api/v1/**', (route) => {
    if (route.request().method() !== 'GET') writes.push(route.request().url());
    return route.fallback();
  });
  const localURL = new URL(testInfo.project.use.baseURL!);
  localURL.hostname = '127.0.0.1';
  localURL.hash = '#workspace';
  await page.goto(localURL.toString());
  await page.getByRole('button', { name: 'Product actions' }).click();
  await page.getByRole('menuitem', { name: 'Edit product' }).click();
  const dialog = page.getByRole('dialog', { name: 'Edit product' });
  await expect(dialog.getByRole('list', { name: 'Default workflow history (2)' }).getByRole('listitem')).toHaveText([
    /Elena Marin: No default → Standard delivery \(version 3\)$/,
    /Ravi Kumar: Standard delivery → Reviewed delivery \(version 1\)$/]);
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  expect(writes).toEqual([]);
});

test('Live Product Workspace rejects another product’s execution projection', async ({ page }) => {
  await useLiveFixtures(page);
  await page.route('**/api/v1/products/*/design-references', (route) => route.fulfill(json([])));
  await page.route('**/api/v1/products/*/team', (route) => route.fulfill(json({ available: false, members: [],
    reason: 'This workspace has no access policy, so no operator identity is verified.',
    note: 'Repository access is not approval, publication, merge or acceptance authority; those are checked for each exact action.' })));
  await page.route('**/api/v1/products/*/environment', (route) => route.fulfill(json({
    product_id: orionID, objectives: [{ graph_id: 'f'.repeat(32), pull_request_url: 'https://github.com/example/other/pull/1' }],
    decisions: [{ objective_id: '3'.repeat(32), question: 'Other product decision' }],
  })));
  await page.goto('/#workspace');
  await expect(page.getByRole('alert').filter({ hasText: 'Product execution evidence unavailable.' }).first())
    .toBeVisible({ timeout: 20_000 });
  await expect(page.locator('.workspace-mock-metric.delivery strong')).toHaveText('Unavailable');
  await expect(page.locator('.workspace-mock')).not.toContainText('Other product decision');
});

test('Live Product Workspace shows readable history with a warning when archived work cannot be read', async ({ page }) => {
  await useLiveFixtures(page);
  const warning = 'Some archived work of this product could not be read, so its history and decisions may be incomplete.';
  await page.route('**/api/v1/products/*/environment', (route) => route.fulfill(json({
    product_id: novaID, objectives: [], decisions: [], history: [historyEntry], history_warning: warning,
  })));
  await page.goto('/#workspace');
  const history = page.locator('.workspace-mock-card.history');
  await expect(history.getByRole('alert')).toHaveText(warning, { timeout: 20_000 });
  await expect(history.locator('.history-list > div')).toHaveCount(1);
  await expect(history).toContainText('Plan r3 · aaaaaaaa · Approved by octo-owner');
  await expect(page.getByText('Product execution evidence unavailable.')).toHaveCount(0);
});

test('Product Workspace links runs to Reviews and resolves decisions through its governed API action', async ({ page }, testInfo) => {
  await useLiveFixtures(page);
  await page.setViewportSize({ width: 1672, height: 941 });
  const graphID = 'f'.repeat(32);
  const objectiveID = '1'.repeat(32);
  const graph: {
    id: string; objective_id: string; objective_title: string; plan_revision: number; revision: number;
    status: string; project_name: string; base_branch: string; max_parallel: number; created_at: string; updated_at: string;
    units: { key: string; kind: string; title: string; instructions: string; acceptance: string[]; depends_on: string[];
      capabilities: string[]; agent_id: string; agent_name: string; state: string; reason: string; run_ids: string[] }[];
    messages: { id: string; type: string; from: string; to: string[]; run_id?: string; attempt?: number; title?: string; body: string;
      notes: string[]; created_at: string; resolves?: string; by?: string }[];
  } = {
    id: graphID, objective_id: objectiveID, objective_title: 'Ship Platform v3.0', plan_revision: 2,
    revision: 3, status: 'blocked', project_name: 'nova-platform', base_branch: 'main', max_parallel: 2,
    created_at: createdAt, updated_at: createdAt,
    units: [{ key: 'api', kind: 'produce', title: 'Update export', instructions: 'Implement the API change.',
      acceptance: [], depends_on: [], capabilities: ['code.write'], agent_id: 'd'.repeat(32),
      agent_name: 'Code Reviewer', state: 'blocked', reason: 'Waiting for the operator decision.',
      run_ids: ['9'.repeat(32), '8'.repeat(32)] }],
    messages: [
      { id: 'decision-1', type: 'decision_request', from: 'api', to: [], run_id: '9'.repeat(32), attempt: 1,
        body: 'Publish the revised export?', notes: ['publish', 'hold'], created_at: createdAt },
      { id: 'finding-1', type: 'finding', from: 'review', to: ['api'], run_id: '9'.repeat(32),
        title: 'Account scope must remain stable', body: 'The export must preserve its original account scope.',
        notes: [], created_at: createdAt },
    ],
  };
  let action: { method: string; path: string; body: unknown; status?: number } | undefined;
  let knowledgeAction: { method: string; path: string; body: unknown; status?: number } | undefined;
  await page.route('**/api/v1/work-graphs', (route) => route.fulfill(json([graph])));
  await page.route('**/api/v1/agent-runs', (route) => route.fulfill(json([{
    id: '9'.repeat(32), agent_id: 'd'.repeat(32), agent_name: 'Code Reviewer', project_id: projectID,
    project_name: 'nova-platform', worker_id: 'c'.repeat(32), worker_name: 'Mac Studio', branch: 'feature/export',
    prompt: 'Update export', status: 'succeeded', attempts: 1, created_at: createdAt, updated_at: createdAt,
    graph_id: graphID, unit_key: 'api', usage: { input_tokens: 1234, output_tokens: 567, cost_usd: 0.05 },
  }, {
    // #1000: a run whose provider did not report its input count makes the token sums a lower bound, not its cost.
    id: '8'.repeat(32), agent_id: 'd'.repeat(32), agent_name: 'Code Reviewer', project_id: projectID,
    project_name: 'nova-platform', worker_id: 'c'.repeat(32), worker_name: 'Mac Studio', branch: 'feature/export',
    prompt: 'Update export', status: 'succeeded', attempts: 1, created_at: createdAt, updated_at: createdAt,
    graph_id: graphID, unit_key: 'api', usage: { input_tokens: null, output_tokens: 3 },
  }])));
  await page.route('**/api/v1/work-graphs/*/decisions/*', async (route) => {
    action = { method: route.request().method(), path: new URL(route.request().url()).pathname,
      body: route.request().postDataJSON() };
    graph.messages = [...graph.messages, { id: 'decision-2', type: 'decision_resolution', from: 'local operator', to: ['api'],
      resolves: 'decision-1', by: 'Local workspace', body: 'publish', notes: [], created_at: createdAt }];
    graph.status = 'running';
    await route.fulfill(json(graph));
    action.status = 200;
  });
  await page.route('**/api/v1/products/*/knowledge', async (route) => {
    knowledgeAction = { method: route.request().method(), path: new URL(route.request().url()).pathname,
      body: route.request().postDataJSON() };
    await route.fulfill({ status: 201, contentType: 'application/json', body: JSON.stringify({ id: '8'.repeat(32) }) });
    knowledgeAction.status = 201;
  });

  await page.goto('/?mode=live#workspace');
  await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Objectives' }).click();
  const execution = page.getByRole('region', { name: 'Work graph for Ship Platform v3.0' });
  const runID = '9'.repeat(32);
  await expect(page.getByRole('status', { name: 'Provider usage for Ship Platform v3.0' }))
    .toHaveText('Provider-reported usage (2 of 2 runs): at least 1,234 input / 570 output tokens'
      + ' · $0.05 provider-reported cost for 1 run');
  await expect(execution.getByRole('link', { name: `Open run ${runID} in Reviews` }))
    .toHaveAttribute('href', `/?run=${runID}&mode=live#reviews`);
  const capture = page.getByRole('region', { name: 'Curate findings from Ship Platform v3.0' });
  await capture.getByRole('button', { name: 'Curate as product knowledge' }).click();
  await capture.getByRole('textbox', { name: 'Curated knowledge for finding finding-1' })
    .fill('Keep the original account scope when building exports.');
  const refreshedEnvironment = page.waitForResponse((response) => response.url().includes(`/api/v1/products/${novaID}/environment`));
  await capture.getByRole('button', { name: 'Save knowledge' }).click();
  await refreshedEnvironment;
  await expect.poll(() => knowledgeAction).toEqual({
    method: 'POST', path: `/api/v1/products/${novaID}/knowledge`,
    body: { content: 'Keep the original account scope when building exports.', graph_id: graphID, message_id: 'finding-1' },
    status: 201,
  });
  await page.screenshot({ path: testInfo.outputPath('workspace-run-links-desktop.png'), fullPage: true });
  await page.setViewportSize({ width: 390, height: 844 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
  await page.screenshot({ path: testInfo.outputPath('workspace-run-links-mobile.png'), fullPage: true });
  await page.setViewportSize({ width: 1672, height: 941 });
  const decision = execution.getByRole('form', { name: 'Decision for api' });
  await expect(decision).toContainText('Publish the revised export?');
  await decision.getByRole('button', { name: 'publish' }).click();
  await decision.getByRole('button', { name: 'Resolve decision' }).click();
  await expect.poll(() => action).toEqual({
    method: 'POST', path: `/api/v1/work-graphs/${graphID}/decisions/decision-1`,
    body: { resolution: 'publish' }, status: 200,
  });
});

test('Product Workspace reports server denial for organization knowledge promotion', async ({ page }, testInfo) => {
  await useLiveFixtures(page);
  await page.route('**/api/v1/products/*/knowledge/*/promote', (route) => route.fulfill({
    status: 403, contentType: 'text/plain', body: 'organization knowledge promotion requires an authorized actor',
  }));
  await page.goto('/?mode=live#workspace');
  await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Knowledge' }).click();
  await expect(page.locator('.workspace-mock-card.knowledge').getByRole('button', { name: /View All/ })).toHaveCount(0);
  await page.screenshot({ path: testInfo.outputPath('workspace-knowledge-desktop.png'), fullPage: true });
  await page.setViewportSize({ width: 390, height: 844 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
  await page.screenshot({ path: testInfo.outputPath('workspace-knowledge-mobile.png'), fullPage: true });
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.getByRole('button', { name: 'Promote to organization knowledge' }).click();
  await expect(page.getByRole('alert')).toContainText('requires an authorized actor');
});

test('local Live product navigation stays Live when opening objective creation', async ({ page }, testInfo) => {
  await useLiveFixtures(page);
  const localURL = new URL(testInfo.project.use.baseURL!);
  localURL.hostname = '127.0.0.1';
  localURL.search = '?mode=live';
  localURL.hash = '#workspace';
  await page.goto(localURL.toString());
  await expect(page.getByRole('link', { name: 'Create objective for Nova Platform' })).toBeVisible();
  await page.getByRole('link', { name: 'Create objective for Nova Platform' }).click();
  await expect(page).toHaveURL(/mode=live.*#objectives$/);
  await expect(page).toHaveURL(/workflow=release/);
  await expect(page.getByRole('dialog', { name: 'New objective' }).getByRole('combobox', { name: 'Product' }))
    .toHaveValue('Nova Platform');
});

test('Live Product Workspace explains unavailable profile configuration', async ({ page }, testInfo) => {
  await useLiveFixtures(page);
  await page.route('**/api/v1/personas', (route) => route.fulfill(json([])));
  await page.goto('/#workspace');
  await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Templates' }).click();
  await expect(page.locator('.workspace-mock-card.linked-workflows')).toContainText('Persona unavailable');

  await page.route('**/api/v1/agents', (route) => route.fulfill(json([{
    id: 'd'.repeat(32), name: 'Code Reviewer', description: '', provider: 'codex-cli', model: 'gpt-6.1-sol',
    status: 'active', system_prompt: '', goal_prompt: '', tools: [], version: 1, updated_at: createdAt,
  }])));
  await page.route('**/api/v1/workers', (route) => route.fulfill(json([])));
  await page.reload();
  await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Templates' }).click();
  await expect(page.locator('.workspace-mock-card.linked-workflows')).toContainText('Code ReviewerNo persona · codex-cli · gpt-6.1-solNo online worker');
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page.locator('.workspace-mock-card.linked-workflows')).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
  await page.screenshot({ path: testInfo.outputPath('workspace-profiles-mobile.png'), fullPage: true });
});

test('Live Product Workspace reports failed and empty product lists without fixtures', async ({ page }) => {
  await useLiveFixtures(page, []);
  await page.goto('/#workspace');
  await expect(page.getByText('No products yet. Add a product to group repositories.')).toBeVisible();
  await expect(page.locator('.workspace-mock-heading h1')).toHaveText('No product selected');
  await expect(page.locator('.workspace-mock-product')).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Choose roadmap quarter' })).toBeDisabled();

  await page.route('**/api/v1/products**', (route) => route.fulfill({ status: 500, body: 'store offline' }));
  await page.route('**/api/v1/workflows', (route) => route.fulfill({ status: 500, body: 'store offline' }));
  await page.reload();
  // TanStack Query retries a failed read three times with backoff before it reports the error.
  await expect(page.getByRole('alert').filter({ hasText: 'Product list unavailable.' })).toBeVisible({ timeout: 20_000 });
  await expect(page.getByRole('alert').filter({ hasText: 'Workflow definitions unavailable.' })).toBeVisible({ timeout: 20_000 });
  await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Templates' }).click();
  await expect(page.locator('.workspace-mock-card.linked-workflows')).toContainText('Code Reviewer');
  await expect(page.locator('.workspace-mock-product')).toHaveCount(0);
  await expect(page.locator('.workspace-mock')).not.toContainText('Nova Platform');
});

test('Live Stakeholders reference only verified identities from the access policy', async ({ page }) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#workspace');
  const productID = await page.evaluate(async () => (await (await fetch('/api/v1/products', { method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ name: `Team product ${Date.now()}`, description: '', repository_ids: [] }) })).json()).id as string);
  await page.goto(`/?mode=live&product=${productID}#workspace`);
  const card = page.locator('.workspace-mock-card.people');
  // The E2E control plane runs as an unauthenticated local workspace: no identity is verified, so none is listed.
  await expect(card).toContainText('This workspace has no access policy, so no operator identity is verified.');
});

test('Live design reference form sends a pinned reference and reports the verification result', async ({ page }) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#workspace');
  const productID = await page.evaluate(async () => {
    const projects = await fetch('/api/v1/projects').then((response) => response.json());
    return (await (await fetch('/api/v1/products', { method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name: `Design product ${Date.now()}`, description: '',
        repository_ids: projects.map((project: { id: string }) => project.id) }) })).json()).id as string;
  });
  const posted: unknown[] = [];
  await page.route(`**/api/v1/products/${productID}/design-references`, async (route) => {
    if (route.request().method() === 'GET') {
      // #558: a reference linked to a recorded story decision says so.
      return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify([{ id: 'b'.repeat(32),
        title: 'Payment flow', project_id: 'c'.repeat(32), repository: 'github.com/acme/shop', path: 'docs/design/payment.md',
        commit: 'd'.repeat(40), added_by: 'octo-owner', added_at: '2026-01-01T00:00:00Z', available: true,
        checked_at: '2026-01-01T00:00:00Z', decision_story_id: 'e'.repeat(32), decision_entry_id: 'f'.repeat(32) }]) });
    }
    if (route.request().method() !== 'POST') return route.fallback();
    posted.push(route.request().postDataJSON());
    // The isolated control plane cannot reach GitHub; the form must show the server's refusal, not pretend success.
    return route.fulfill({ status: 409, body: 'no file exists at that path and commit' });
  });
  await page.goto(`/?mode=live&product=${productID}#workspace`);
  await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Files' }).click();
  await expect(page.getByText('docs/design/payment.md @ ddddddd · linked to a recorded decision').first()).toBeVisible();
  const form = page.getByRole('form', { name: 'Add a design reference' });
  await expect(form.getByRole('button', { name: 'Add reference' })).toBeDisabled();
  await form.getByRole('combobox', { name: 'Repository' }).click();
  await page.getByRole('listbox').getByRole('option').first().click();
  await form.getByRole('textbox', { name: 'Path' }).fill('docs/design/checkout.md');
  await form.getByRole('textbox', { name: 'Commit' }).fill('A'.repeat(40));
  await form.getByRole('textbox', { name: 'Title' }).fill('Checkout flow');
  await form.getByRole('button', { name: 'Add reference' }).click();
  await expect(form.getByRole('alert')).toHaveText('no file exists at that path and commit');
  expect(posted).toEqual([{ project_id: expect.any(String), path: 'docs/design/checkout.md', commit: 'a'.repeat(40), title: 'Checkout flow' }]);
});
