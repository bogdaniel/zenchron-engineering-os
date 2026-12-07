import { expect, test } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;
test.use({ baseURL: `http://127.0.0.1:${dashboardPort}`, locale: 'en-US', timezoneId: 'UTC' });

// #594: reviewed Mock baselines for the non-default states added by Objective v2 (Structure tab, Tree view, Stories).
const states = [
  { name: 'objective-structure', path: '/?mode=mock&objective=OBJ-1506&tab=structure#objectives',
    ready: (page: import('@playwright/test').Page) => page.getByRole('region', { name: 'Structure' }) },
  { name: 'objective-tree', path: '/?mode=mock#objectives', open: async (page: import('@playwright/test').Page) =>
    page.getByRole('group', { name: 'Objective views' }).getByRole('button', { name: 'Tree' }).click(),
  ready: (page: import('@playwright/test').Page) => page.getByRole('tree', { name: 'Objective backlog' }) },
  { name: 'workspace-stories', path: '/?mode=mock#workspace', open: async (page: import('@playwright/test').Page) =>
    page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Stories' }).click(),
  ready: (page: import('@playwright/test').Page) => page.getByRole('region', { name: 'Requirements coverage' }) },
  // #594 / #277: a dependency that is not completed yet, and a work graph waiting on a person's decision.
  { name: 'objective-blocked', path: '/?mode=mock&objective=OBJ-1524&tab=structure#objectives',
    ready: (page: import('@playwright/test').Page) => page.getByRole('region', { name: 'Structure' }).getByText('Blocked by', { exact: true }) },
  { name: 'objective-decision-pending', path: '/?mode=mock&objective=OBJ-1510&tab=plan#objectives',
    open: async (page: import('@playwright/test').Page) => {
      await page.locator('.work-graph').waitFor();
      // At 390 wide the WorkGraph is sectioned (#618); decisions live in their own section.
      if ((page.viewportSize()?.width ?? 0) < 600) {
        await page.getByRole('tablist', { name: 'Work graph sections' }).getByRole('tab', { name: /^Decisions/ }).click();
      }
    },
    ready: (page: import('@playwright/test').Page) => page.getByRole('form', { name: 'Decision for ui' }) },
];

for (const viewport of [{ width: 1672, height: 941 }, { width: 390, height: 844 }]) {
  for (const state of states) {
    test(`Objective v2 Mock state ${state.name} at ${viewport.width}`, async ({ page }) => {
      await page.clock.install({ time: new Date('2026-01-15T12:00:00Z') });
      const writes: string[] = [];
      page.on('request', (request) => { if (request.method() !== 'GET') writes.push(request.url()); });
      await page.setViewportSize(viewport);
      await page.goto(state.path);
      await state.open?.(page);
      await expect(state.ready(page)).toBeVisible();
      await state.ready(page).scrollIntoViewIfNeeded();
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
      await expect(page).toHaveScreenshot(`${state.name}-mock-${viewport.width}.png`, { animations: 'disabled' });
      expect(writes).toEqual([]);
    });
  }
}
