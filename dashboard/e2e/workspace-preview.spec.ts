import { expect, test } from '@playwright/test';

const environment = (
  globalThis as typeof globalThis & { process?: { env?: Record<string, string | undefined> } }
).process?.env ?? {};
const dashboardPort = Number(environment.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;
test.use({ baseURL: `http://127.0.0.1:${dashboardPort}` });

test('local Product Workspace mock matches the supplied overview without protected API traffic', async ({ page }, testInfo) => {
  const apiRequests: { method: string; path: string }[] = [];
  await page.route('**/api/v1/**', async (route) => {
    const request = route.request();
    apiRequests.push({ method: request.method(), path: new URL(request.url()).pathname });
    await route.fulfill({ status: 401, contentType: 'application/json', body: '{"error":"preview fixture expected"}' });
  });
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/#workspace');

  await expect(page.getByRole('heading', { name: 'Good morning, Alex' })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Nova Platform', exact: true })).toBeVisible();
  await expect(page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Configuration' }))
    .toHaveCount(0);
  await expect(page.getByText('Product Health')).toBeVisible();
  await expect(page.getByText('Release Streams', { exact: true })).toBeVisible();
  const directoryBounds = await page.locator('.workspace-mock-directory').boundingBox();
  const detailBounds = await page.locator('.workspace-mock-detail').boundingBox();
  const lowerRowBounds = await page.locator('.workspace-mock-bottom').boundingBox();
  expect(directoryBounds && detailBounds && lowerRowBounds).toBeTruthy();
  expect(directoryBounds!.height).toBeLessThan(detailBounds!.height);
  expect(directoryBounds!.y + directoryBounds!.height).toBeLessThan(lowerRowBounds!.y);
  expect(lowerRowBounds!.x).toBe(directoryBounds!.x);
  expect(lowerRowBounds!.width).toBeGreaterThan(detailBounds!.width);
  const lowerCards = await page.locator('.workspace-mock-bottom > .workspace-mock-card').evaluateAll((cards) =>
    cards.map((card) => ({ x: card.getBoundingClientRect().x, y: card.getBoundingClientRect().y,
      width: card.getBoundingClientRect().width })));
  expect(lowerCards).toHaveLength(3);
  expect(lowerCards[0].y).toBe(lowerCards[1].y);
  expect(lowerCards[1].y).toBe(lowerCards[2].y);
  expect(lowerCards[0].x).toBeLessThan(lowerCards[1].x);
  expect(lowerCards[1].x).toBeLessThan(lowerCards[2].x);
  expect(lowerCards.every(({ width }) => width >= 400), 'the lower mock row has three equal-width cards').toBe(true);
  await expect(page.locator('.workspace-mock-list.release-list .release-progress-label'))
    .toHaveText(['100%', '72%', '0%']);
  await expect(page.getByText('Stakeholders (8)')).toBeVisible();
  await expect(page.getByRole('img', { name: 'Active initiative trend' })).toBeVisible();
  await expect(page.getByRole('img', { name: 'Delivery metrics trend' }).locator('rect')).toHaveCount(6);
  await expect(page.locator('.workspace-mock-decisions-mark')).toBeVisible();
  const overflowingMetrics = await page.locator('.workspace-mock-metric').evaluateAll((metrics) => metrics
    .filter((metric) => metric.scrollWidth > metric.clientWidth + 1 || metric.scrollHeight > metric.clientHeight + 1)
    .map((metric) => metric.className));
  expect(overflowingMetrics, 'metric values and mock trend graphics remain inside their cards').toEqual([]);
  const repositories = page.locator('.workspace-mock-card.repositories');
  for (const repository of ['zenchron/nova-platform', 'zenchron/agent-sdk', 'zenchron/platform-services', 'zenchron/devtools']) {
    await expect(repositories).toContainText(repository);
  }
  const branchBadges = repositories.locator('.workspace-mock-repo-branch');
  await expect(branchBadges).toHaveText(['Main', 'Main', 'Main', 'Main']);
  await expect(branchBadges.first()).toHaveCSS('border-radius', '8px');
  await expect(page.locator('.workspace-mock-product')).toHaveCount(5);
  await page.getByRole('button', { name: 'Filter products: All' }).click();
  await page.getByRole('menuitem', { name: 'Planning' }).click();
  await expect(page.locator('.workspace-mock-product')).toHaveCount(1);
  await expect(page.locator('.workspace-mock-product')).toContainText('Atlas Workspace');
  await page.getByRole('button', { name: 'Filter products: Planning' }).click();
  await page.getByRole('menuitem', { name: 'All', exact: true }).click();
  await expect(page.locator('.workspace-mock-product')).toHaveCount(5);
  const favorite = page.getByRole('button', { name: 'Add Nova Platform to favorites' });
  await favorite.click();
  await expect(page.getByRole('button', { name: 'Remove Nova Platform from favorites' })).toHaveAttribute('aria-pressed', 'true');
  await page.getByRole('button', { name: 'Remove Nova Platform from favorites' }).click();
  await expect(page.getByRole('button', { name: 'Add Nova Platform to favorites' })).toHaveAttribute('aria-pressed', 'false');
  await expect(page.locator('.workspace-mock-card')).toHaveCount(9);
  await expect(page.locator('.workspace-mock-roadmap-row')).toHaveCount(4);
  await expect(page.locator('.workspace-mock-objectives > div')).toHaveCount(5);
  const objectiveStatuses = page.locator('.workspace-mock-objective-status');
  await expect(objectiveStatuses.first()).toHaveCSS('border-radius', '50%');
  await expect(objectiveStatuses.first()).toHaveCSS('width', '14px');
  await expect(objectiveStatuses.first()).toHaveCSS('height', '14px');
  await expect(objectiveStatuses.first()).toHaveAttribute('aria-label', 'Completed objective');
  await expect(objectiveStatuses.nth(2)).toHaveAttribute('aria-label', 'Open objective');
  await expect(page.locator('.workspace-mock-list.people > div')).toHaveCount(4);
  await expect(page.getByRole('button', { name: 'New Workspace' })).toBeEnabled();
  const search = page.getByRole('textbox', { name: 'Search products' });
  await search.fill('Orion');
  await expect(page.locator('.workspace-mock-product')).toHaveCount(1);
  await page.getByRole('button', { name: /Orion Analytics/ }).click();
  await expect(page.getByRole('heading', { name: 'Orion Analytics', exact: true })).toBeVisible();
  await expect(page.locator('.workspace-mock-card.repositories')).not.toContainText('nova-platform');
  await expect(page.locator('.workspace-mock-card.objectives')).toContainText('Orion Analytics');
  await page.getByRole('button', { name: /All Products/ }).click();
  await expect(page.locator('.workspace-mock-product')).toHaveCount(5);

  for (const [tab, card] of [['Objectives', 'objectives'], ['Repos', 'repositories'], ['Files', 'files'],
    ['Decisions', 'decisions'], ['Templates', 'linked-workflows']] as const) {
    await page.getByRole('button', { name: tab }).click();
    await expect(page.locator(`.workspace-mock-card.${card}`)).toBeVisible();
    await expect(page.locator('div.workspace-mock-grid')).toHaveClass(new RegExp(tab.toLowerCase()));
  }
  await page.getByRole('button', { name: 'Knowledge' }).click();
  await expect(page.getByRole('button', { name: 'Knowledge' })).toHaveAttribute('aria-current', 'page');
  const knowledge = page.locator('.workspace-mock-card.knowledge');
  await expect(knowledge).toBeVisible();
  await expect(knowledge).toContainText('unavailable in this preview fixture');
  await expect(knowledge.getByRole('button', { name: /View All/ })).toHaveCount(0);
  await page.screenshot({ path: testInfo.outputPath('workspace-mock-knowledge-desktop.png'), fullPage: true });
  await page.setViewportSize({ width: 390, height: 844 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
  await page.screenshot({ path: testInfo.outputPath('workspace-mock-knowledge-mobile.png'), fullPage: true });
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.getByRole('button', { name: 'Overview' }).click();
  await page.locator('.workspace-mock-card.objectives').getByRole('button', { name: /View All/ }).click();
  await expect(page.getByRole('button', { name: 'Objectives' })).toHaveAttribute('aria-current', 'page');
  await page.getByRole('button', { name: 'Overview' }).click();
  await page.locator('.workspace-mock-card.people').getByRole('button', { name: /Manage/ }).click();
  await expect(page.getByRole('dialog', { name: 'Stakeholders' })).toBeVisible();
  await page.keyboard.press('Escape');
  await page.getByRole('button', { name: 'Timeline' }).click();
  await expect(page.locator('.workspace-mock-timeline-row')).toHaveCount(4);
  await page.getByRole('button', { name: 'Roadmap', exact: true }).click();
  const roadmapQuarter = page.getByRole('button', { name: 'Choose roadmap quarter' });
  await expect(roadmapQuarter).toHaveText('Quarterly');
  await roadmapQuarter.click();
  await page.getByRole('menuitem', { name: 'Q3 ’25' }).click();
  await expect(roadmapQuarter).toHaveText('Quarterly');
  await expect(page.locator('.workspace-mock-quarter-labels')).toContainText('Q3 ’25');
  await page.getByRole('button', { name: 'Choose delivery metrics time range' }).click();
  await page.getByRole('menuitem', { name: 'Last 4 weeks' }).click();
  await expect(page.getByText('3.8 days')).toBeVisible();
  await expect(page.getByRole('img', { name: 'Delivery trend, Nov 24 to Jan 12' }).locator('.workspace-mock-points circle')).toHaveCount(10);
  await expect(page.getByRole('img', { name: 'Delivery trend, Nov 24 to Jan 12' })).toContainText('Jan 12');
  await page.getByRole('button', { name: 'Share' }).click();
  await expect(page.getByRole('dialog', { name: 'Share Product Workspace' })).toBeVisible();
  await page.keyboard.press('Escape');
  await page.getByRole('button', { name: 'Product actions' }).click();
  await page.getByRole('menuitem', { name: 'Add another product' }).click();
  await page.getByRole('textbox', { name: 'Product name' }).fill('Local Preview Product');
  await expect(page.getByRole('dialog', { name: 'Add product' })).toContainText('stay in this preview only');
  await expect(page.getByRole('dialog', { name: 'Add product' }).getByLabel('Repositories')).toBeDisabled();
  await page.getByRole('button', { name: 'Save product', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Local Preview Product', exact: true })).toBeVisible();
  await expect(page.locator('.workspace-mock-product')).toHaveCount(6);
  const addProduct = page.getByRole('button', { name: /Add Product/ });
  await expect(addProduct).toBeEnabled();
  await expect(addProduct).toHaveCSS('background-image', /linear-gradient/);

  const gridColumns = await page.locator('div.workspace-mock-grid').evaluate((grid) =>
    getComputedStyle(grid).gridTemplateColumns.trim().split(/\s+/).length);
  expect(gridColumns).toBe(12);
  const overflowingCards = await page.locator('.workspace-mock-card').evaluateAll((cards) =>
    cards.filter((card) => card.scrollHeight > card.clientHeight + 1).map((card) => card.textContent?.trim()));
  expect(overflowingCards).toEqual([]);
  for (const [width, height, columns] of [[1024, 768, 2], [768, 1024, 1], [390, 844, 1]]) {
    await page.setViewportSize({ width, height });
    await page.reload();
    const responsiveLayout = await page.evaluate(() => ({
      width: document.documentElement.scrollWidth,
      viewport: window.innerWidth,
      columns: getComputedStyle(document.querySelector('.workspace-mock-grid')!)
        .gridTemplateColumns.trim().split(/\s+/).length,
      tabsFit: [...document.querySelectorAll('.workspace-mock-tabs button')].every((button) => {
        const tabs = document.querySelector('.workspace-mock-tabs')!.getBoundingClientRect();
        const item = button.getBoundingClientRect();
        return item.left >= tabs.left && item.right <= tabs.right + 1;
      }),
    }));
    expect(responsiveLayout.width).toBe(responsiveLayout.viewport);
    expect(responsiveLayout.columns).toBe(columns);
    expect(responsiveLayout.tabsFit).toBe(true);
    const clippedCards = await page.locator('.workspace-mock-card').evaluateAll((cards) =>
      cards.filter((card) => card.scrollHeight > card.clientHeight + 1).map((card) => card.textContent?.trim()));
    expect(clippedCards).toEqual([]);
  }
  expect(apiRequests.filter(({ path }) => path !== '/api/v1/auth/session')).toEqual([]);
  expect(apiRequests.filter(({ method }) => method !== 'GET')).toEqual([]);
});
