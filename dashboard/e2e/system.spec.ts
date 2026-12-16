import { expect, test } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;

test('Live organization profile warns before reloading an unsaved draft', async ({ page }) => {
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({ json: {
    authenticated: true, local: false, login: 'admin',
  } }));
  await page.route('**/api/v1/system/organization', (route) => route.fulfill({ json: {
    settings: null, can_edit: true, products: [{ id: 'product-1', name: 'Core Product' }],
  } }));
  await page.goto(`http://127.0.0.1:${dashboardPort}/?mode=live#settings`);
  const name = page.getByRole('textbox', { name: 'Organization Name' });
  await name.fill('Unsaved organization');
  const dialogPromise = page.waitForEvent('dialog');
  const reload = page.reload();
  const dialog = await dialogPromise;
  expect(dialog.type()).toBe('beforeunload');
  await dialog.accept();
  await reload;
  await expect(name).toHaveValue('');
});

test('Live organization profile warns before leaving an unsaved draft', async ({ page }) => {
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({ json: {
    authenticated: true, local: false, login: 'admin',
  } }));
  await page.route('**/api/v1/system/organization', (route) => route.fulfill({ json: {
    settings: null, can_edit: true, products: [{ id: 'product-1', name: 'Core Product' }],
  } }));
  await page.goto('/?mode=live#overview');
  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('link', { name: 'Settings' }).click();
  const name = page.getByRole('textbox', { name: 'Organization Name' });
  await name.fill('Unsaved organization');
  const dialogs: string[] = [];
  const dismissDialogs = async (dialog: import('@playwright/test').Dialog) => {
    dialogs.push(dialog.type());
    await dialog.dismiss();
  };
  page.on('dialog', dismissDialogs);
  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('link', { name: 'Overview' }).click();
  await expect.poll(() => dialogs).toEqual(['confirm']);
  await expect(page).toHaveURL(/#settings$/);
  await expect(name).toHaveValue('Unsaved organization');
  await page.goBack();
  await expect.poll(() => dialogs).toEqual(['confirm', 'confirm']);
  await expect(page).toHaveURL(/#settings$/);
  await expect(name).toHaveValue('Unsaved organization');
  page.off('dialog', dismissDialogs);
  page.once('dialog', (dialog) => dialog.accept());
  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('link', { name: 'Overview' }).click();
  await expect(page).toHaveURL(/#overview$/);
});

test('Live organization profile keeps its draft when Forward navigation is canceled', async ({ page }) => {
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({ json: {
    authenticated: true, local: false, login: 'admin',
  } }));
  await page.route('**/api/v1/system/organization', (route) => route.fulfill({ json: {
    settings: null, can_edit: true, products: [{ id: 'product-1', name: 'Core Product' }],
  } }));
  await page.goto('/?mode=live#overview');
  const navigation = page.getByRole('navigation', { name: 'Main navigation' });
  await navigation.getByRole('link', { name: 'Settings' }).click();
  await navigation.getByRole('link', { name: 'Overview' }).click();
  await expect(page).toHaveURL(/#overview$/);
  await page.goBack();

  const name = page.getByRole('textbox', { name: 'Organization Name' });
  await name.fill('Unsaved organization');
  page.once('dialog', (dialog) => dialog.dismiss());
  await page.goForward();

  await expect(page).toHaveURL(/#settings$/);
  await expect(name).toHaveValue('Unsaved organization');
});

test('switching dashboard modes confirms and clears an unsaved Live Settings draft', async ({ page }) => {
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({ json: {
    authenticated: true, local: false, login: 'admin',
  } }));
  await page.route('**/api/v1/system/organization', (route) => route.fulfill({ json: {
    settings: null, can_edit: true, products: [{ id: 'product-1', name: 'Core Product' }],
  } }));
  await page.goto(`http://127.0.0.1:${dashboardPort}/?mode=live#settings`);
  const name = page.getByRole('textbox', { name: 'Organization Name' });
  await name.fill('Unsaved organization');
  const modeSwitch = page.getByRole('radiogroup', { name: 'Data mode' });
  page.once('dialog', (dialog) => dialog.dismiss());
  await modeSwitch.getByText('Mock', { exact: true }).click();
  await expect(page).toHaveURL(/mode=live/);
  await expect(name).toHaveValue('Unsaved organization');
  page.once('dialog', (dialog) => dialog.accept());
  await modeSwitch.getByText('Mock', { exact: true }).click();
  await expect(page).toHaveURL(/mode=mock/);
  await modeSwitch.getByText('Live', { exact: true }).click();
  await expect(page).toHaveURL(/mode=live/);
  await expect(name).toHaveValue('');
});

test('settings and integrations routes show live runtime and honest provider states', async ({ page }) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/');
  const reported = await page.evaluate(async () => {
    const heartbeat = (id: string, body: object) => fetch(`/api/v1/workers/${id}/heartbeat`, {
      method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body),
    }).then((response) => response.status);
    const statuses = [
      await heartbeat('f'.repeat(32), { name: 'cli-test-worker', providers: [{ id: 'codex-cli', version: 'codex-cli 9.9.9', ready: true }] }),
      await heartbeat('e'.repeat(32), { name: 'no-cli-test-worker' }),
    ];
    const workers: { status: string; providers?: { id: string; ready: boolean }[] }[] =
      await fetch('/api/v1/workers').then((result) => result.json());
    const ready = (id: string) => workers.filter((worker) =>
      worker.status === 'online' && worker.providers?.some((provider) => provider.id === id && provider.ready)).length;
    return { statuses, codex: ready('codex-cli'), claude: ready('claude-code') };
  });
  expect(reported.statuses).toEqual([200, 200]);
  expect(reported.codex).toBeGreaterThan(0);
  const readyCLIs = [['codex-cli', reported.codex], ['claude-code', reported.claude]].filter(([, count]) => count)
    .map(([id, count]) => `${id} on ${count}`);
  await page.reload();
  // This local E2E control plane has no configured access policy, so profile writes stay disabled.
  const writes: string[] = [];
  page.on('request', (request) => { if (request.method() !== 'GET') writes.push(`${request.method()} ${request.url()}`); });
  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('link', { name: 'Integrations' }).click();
  await expect(page.getByRole('heading', { name: 'Settings & Integrations' })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Local workers' })).toBeVisible();
  await expect(page.getByRole('navigation', { name: 'Configuration categories' })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Integrations Overview' })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Recent Audit Log' })).toBeVisible();
  await expect(page.locator('.system-preview-settings-grid > .system-preview-card')).toHaveCount(8);
  await expect(page.locator('.system-preview-card .shared-panel-heading h3').first()).toHaveCSS('font-size', '12px');
  await expect(page.locator('.system-config-nav > a.active')).toHaveCSS('font-size', '11px');
  await expect(page.locator('.system-config-nav svg')).toHaveCount(10);
  await expect(page.locator('.system-service-copy h4').first()).toHaveCSS('font-size', '12px');
  await expect(page.locator('.system-service-copy p').first()).toHaveCSS('font-size', '9px');
  await expect(page.locator('.system-preview-note').first()).toHaveCSS('font-size', '9px');
  const integrationGrid = page.locator('.system-preview-service-grid');
  const serviceCards = page.locator('.system-preview-provider');
  await expect(page.locator('.system-integration-filters button')).toContainText([
    'All (11)', 'SCM (2)', 'Work Mgmt (2)', 'Models (3)', 'Infra (3)', 'Storage (1)',
  ]);
  const configRail = await page.locator('.system-config-nav').boundingBox();
  const settingsTabs = await page.locator('.system-tabs').boundingBox();
  const integrationBounds = await integrationGrid.boundingBox();
  const settingsGrid = page.locator('.system-preview-settings-grid');
  const geometry = await serviceCards.evaluateAll((cards) => cards.map((card) => {
    const { x, y, height } = card.getBoundingClientRect();
    return { x, y, height };
  }));
  const columns = await integrationGrid.evaluate((grid) =>
    getComputedStyle(grid).gridTemplateColumns.trim().split(/\s+/).length);
  const settingsColumns = await settingsGrid.evaluate((grid) =>
    getComputedStyle(grid).gridTemplateColumns.trim().split(/\s+/).length);
  expect(columns).toBe(4);
  expect(settingsColumns).toBe(3);
  expect(settingsTabs?.y).toBeCloseTo(140, 0);
  expect(configRail?.x).toBe(263);
  expect(configRail?.y).toBeCloseTo(177, 0);
  expect(configRail?.width).toBe(176);
  expect(integrationBounds?.x).toBe(configRail!.x + configRail!.width + 10);
  expect(geometry).toHaveLength(11);
  expect(geometry[0].y).toBe(geometry[3].y);
  expect(geometry[4].y).toBeGreaterThan(geometry[0].y);
  expect(geometry[0].height, 'provider cards keep the approved height').toBeLessThanOrEqual(61);
  await expect(page.getByText('Connected', { exact: true })).toBeVisible();
  await expect(page.getByText('No GitHub repo', { exact: true })).toBeVisible();
  // Runs execute only through the coding CLIs that workers report; there is no model endpoint to configure.
  await expect(page.getByRole('heading', { name: 'Model endpoint' })).toHaveCount(0);
  await expect(page.locator('.system-page')).not.toContainText('OpenAI-compatible');
  const codex = serviceCards.filter({ has: page.getByRole('heading', { name: 'OpenAI' }) });
  await expect(codex).toContainText('CLI ready');
  await expect(codex).toContainText(
    `Codex CLI installed and signed in on ${reported.codex} online worker${reported.codex === 1 ? '' : 's'}.`);
  await expect(serviceCards.filter({ has: page.getByRole('heading', { name: 'Local workers' }) }))
    .toContainText(`Coding CLIs ready: ${readyCLIs.join(', ')}.`);

  // Services the control plane does not integrate with are never shown as connected, and nothing can be edited.
  const gitlab = serviceCards.filter({ has: page.getByRole('heading', { name: 'GitLab' }) });
  await expect(gitlab).toContainText('Not connected');
  await expect(gitlab).toContainText('Not integrated with the control plane.');
  await expect(page.getByRole('switch', { name: 'GitLab connected' })).not.toBeChecked();
  await expect(page.getByRole('switch', { name: 'GitLab connected' })).toBeDisabled();
  await expect(page.locator('.system-preview-status').filter({ hasText: /^Connected$/ })).toHaveCount(1);
  await expect(page.locator('.system-preview-add-integration')).toBeDisabled();
  await expect(page.locator('.system-preview-add-integration')).toContainText('Provider setup is not available from the control plane.');
  for (const name of ['Audit log', 'Import / Export', 'Activity & Audit', 'Discard Changes', 'Test Connections', 'Save Changes',
    'Add Policy', 'Add Secret', 'Add Rule', 'View Full Audit Log']) {
    await expect(page.getByRole('button', { name }).first(), `${name} is disabled in Live`).toBeDisabled();
  }
  await expect(page.getByRole('textbox', { name: 'Organization Name' })).toBeDisabled();
  await expect(page.getByRole('textbox', { name: 'Organization Name' })).toHaveValue('Unavailable');
  await expect(page.locator('#system-preview-budget')).toContainText('Unavailable');
  await expect(page.locator('#system-preview-budget')).toContainText('Model spend, worker compute, and storage usage are not measured.');
  await expect(page.locator('#system-preview-policy')).toContainText('Merge rules, approval gates, and repository policy are not enforced.');
  await expect(page.locator('#system-preview-secrets tbody tr')).toHaveCount(0);
  await expect(page.locator('#system-preview-notifications')).toContainText('Run alerts and review notifications are not configured.');
  await expect(page.locator('#system-preview-audit')).toContainText('Audit history is unavailable until audit storage is implemented');
  await expect(page.locator('.system-page')).not.toContainText('OPENAI_API_KEY');
  await expect(page.locator('.system-page')).not.toContainText('$13.6k');

  // The design's rail and menus work on real data: filter by category, and read a card's full status.
  await page.getByRole('button', { name: 'Model Providers' }).click();
  await expect(serviceCards).toHaveCount(3);
  await page.getByRole('link', { name: 'Connected Integrations' }).click();
  await expect(serviceCards).toHaveCount(11);
  await chooseIntegrationCategory(page, 'Other');
  await expect(serviceCards).toHaveCount(0);
  await expect(page.getByRole('status')).toContainText('No integrations are available in this category.');
  await chooseIntegrationCategory(page, 'Show all integrations');
  await expect(serviceCards).toHaveCount(11);
  await page.getByRole('button', { name: 'Local workers options' }).click();
  await expect(page.getByRole('menuitem', { name: 'Disconnect', exact: true })).toBeDisabled();
  const localWorkersOptions = page.getByRole('button', { name: 'Local workers options' });
  await page.getByRole('menuitem', { name: 'View status' }).click();
  await expect(page.getByRole('dialog', { name: 'Local workers · Connected' })).toContainText('workers reporting a recent heartbeat.');
  await page.keyboard.press('Escape');
  await expect(localWorkersOptions).toBeFocused();

  await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
  await expect.poll(() => page.evaluate(() => window.scrollY)).toBeGreaterThan(0);
  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('link', { name: 'Settings' }).click();
  await expect.poll(() => page.evaluate(() => window.scrollY)).toBe(0);
  await expect(integrationGrid).toHaveCount(0);
  const controller = page.locator('#system-preview-controller');
  await expect(controller.locator('.system-preview-controller-values').filter({ hasText: 'Dashboard auth' }))
    .toContainText('Local workspace · GitHub sign-in not configured');
  await expect(controller.locator('.system-preview-controller-values').filter({ hasText: 'State storage' })).toContainText('Versioned JSON snapshots');
  await expect(page.getByText('Roles and permissions')).toBeVisible();
  // The Live verification policy's revision changes as other specs save it (#873); its own spec asserts it.
  const livePolicy = [page.locator('#system-verification .verification-settings')];
  await expect(page).toHaveScreenshot('settings-live-desktop.png', { animations: 'disabled', mask: livePolicy });
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page).toHaveScreenshot('settings-live-mobile.png', { animations: 'disabled', mask: livePolicy });
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.getByRole('button', { name: 'Manage Roles' }).click();
  const rolesDialog = page.getByRole('dialog', { name: 'Roles' });
  await expect(rolesDialog).toBeVisible();
  await expect(rolesDialog.getByRole('button', { name: 'Close dialog' })).toBeVisible();
  await rolesDialog.getByRole('button', { name: 'Close dialog' }).click();
  await expect(rolesDialog).toBeHidden();
  await expect(page.getByRole('button', { name: 'Manage Roles' })).toBeFocused();
  await page.getByRole('button', { name: 'View Usage' }).click();
  const usageDialog = page.getByRole('dialog', { name: 'Budget usage' });
  await expect(usageDialog).toBeVisible();
  await expect(usageDialog.getByRole('button', { name: 'Close dialog' })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(usageDialog).toBeHidden();
  await expect(page.getByRole('button', { name: 'View Usage' })).toBeFocused();
  await page.getByRole('button', { name: 'Manage Secrets' }).click();
  const secretsDialog = page.getByRole('dialog', { name: 'Secrets' });
  await expect(secretsDialog.getByRole('button', { name: 'Close dialog' })).toBeVisible();
  await secretsDialog.getByRole('button', { name: 'Close dialog' }).click();
  await expect(secretsDialog).toBeHidden();
  await expect(page.getByRole('button', { name: 'Manage Secrets' })).toBeFocused();
  await expect(controller).toContainText('Local checkouts');
  await expect(controller).toContainText('Online workers');
  await expect(controller.locator('.system-preview-controller-values').filter({ hasText: 'Coding CLIs ready' }))
    .toContainText(readyCLIs.join(' · '));
  await expect(page.getByRole('switch', { name: 'Auto-scale Runners' })).toBeDisabled();
  await expect(page.getByRole('slider', { name: 'Max Concurrent Runs' })).toBeDisabled();
  const activeSetting = page.locator('.system-config-nav [aria-current="location"]');
  const sections = [
    ['Policies', '#system-preview-policy'],
    ['Permissions', '#system-preview-permissions'],
    ['Budgets', '#system-preview-budget'],
    ['Secrets', '#system-preview-secrets'],
    ['Controller Configuration', '#system-preview-controller'],
    ['Notification Rules', '#system-preview-notifications'],
  ] as const;
  for (const [label, target] of sections) {
    await page.locator('.system-config-nav button').filter({ hasText: label }).click();
    await expect(page.locator(target)).toBeInViewport();
    await expect(activeSetting).toContainText(label);
    await expect(activeSetting).toHaveAttribute('aria-current', 'location');
    await expect(activeSetting).toHaveClass(/active/);
    if (label === 'Policies') {
      // The rail stretches to the Settings column, whose height follows live state other specs change (#1002).
      const rail = await page.locator('.system-config-nav').boundingBox();
      const workspace = await page.locator('.system-workspace').boundingBox();
      expect(rail?.height, 'the rail spans the Settings column').toBeCloseTo(workspace!.height, 0);
      // So the snapshot shows the rail at its content height: its items, not that column's height.
      await expect(page.locator('.system-config-nav')).toHaveScreenshot('settings-live-policies-rail.png', {
        animations: 'disabled', stylePath: new URL('./settings-rail-content-height.css', import.meta.url).pathname,
      });
    }
    await page.locator('#system-preview-profile').evaluate((element) => element.scrollIntoView());
    await expect(activeSetting).toContainText(label);
  }
  await page.setViewportSize({ width: 390, height: 844 });
  for (const [label, target] of sections) {
    await page.locator('.system-config-nav button').filter({ hasText: label }).click();
    await expect(page.locator(target)).toBeInViewport();
    await expect(activeSetting).toContainText(label);
    await expect(activeSetting).toHaveAttribute('aria-current', 'location');
    await expect(activeSetting).toHaveClass(/active/);
    await page.locator('#system-preview-profile').evaluate((element) => element.scrollIntoView());
    await expect(activeSetting).toContainText(label);
  }
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  await page.evaluate(() => { window.location.hash = '#integrations'; });
  await expect(page.getByRole('heading', { name: 'Integrations Overview' })).toBeVisible();
  await expect(page.locator('.system-health')).toContainText('API online');
  expect(await integrationGrid.evaluate((grid) => getComputedStyle(grid).gridTemplateColumns.trim().split(/\s+/).length),
    'phone providers use one column').toBe(1);
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  expect(writes, 'Live Settings & Integrations sends no write request').toEqual([]);
});

test('Settings section rail supports keyboard navigation in Mock and Live', async ({ page }) => {
  const sections = [
    { name: 'Policies', target: '#system-preview-policy' },
    { name: 'Permissions', target: '#system-preview-permissions' },
    { name: 'Budgets', target: '#system-preview-budget' },
    { name: 'Secrets', target: '#system-preview-secrets' },
    { name: 'Controller Configuration', target: '#system-preview-controller' },
    { name: 'Notification Rules', target: '#system-preview-notifications' },
  ];
  await page.route('**/api/v1/**', async (route) => {
    const path = new URL(route.request().url()).pathname;
    if (path === '/api/v1/auth/session') {
      await route.fulfill({ json: { authenticated: true, local: true, login: 'Settings E2E' } });
      return;
    }
    if (path === '/api/v1/system/organization') {
      await route.fulfill({ json: { settings: null, can_edit: false, products: [] } });
      return;
    }
    await route.fulfill({ status: 401, contentType: 'application/json', body: '{"error":"fixture expected"}' });
  });

  for (const mode of ['mock', 'live']) {
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto(`/?mode=${mode}#settings`);
    const sectionRail = page.locator('.system-config-nav');
    const activeSection = page.locator('.system-config-nav [aria-current="location"]');

    await sectionRail.locator('button').filter({ hasText: sections[0].name }).focus();
    for (const { name, target } of sections.slice(1)) {
      await page.keyboard.press('Tab');
      await expect(sectionRail.locator('button').filter({ hasText: name })).toBeFocused();
      await page.keyboard.press('Enter');
      await expect(page.locator(target)).toBeInViewport();
      await expect(activeSection).toContainText(name);
    }

    for (const { name, target } of sections.slice(0, -1).reverse()) {
      await page.keyboard.press('Shift+Tab');
      await expect(sectionRail.locator('button').filter({ hasText: name })).toBeFocused();
      await page.keyboard.press('Enter');
      await expect(page.locator(target)).toBeInViewport();
      await expect(activeSection).toContainText(name);
    }
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  }
});

test('Settings reflects an authenticated GitHub session', async ({ page }) => {
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({
    status: 200,
    contentType: 'application/json',
    body: JSON.stringify({ authenticated: true, local: false, login: 'engineer' }),
  }));
  await page.goto('/');
  await page.getByRole('link', { name: 'Settings' }).click();
  await expect(page.getByText('GitHub OAuth', { exact: true })).toBeVisible();
  await expect(page.getByText('Allowlisted GitHub users')).toBeVisible();
  await expect(page.getByText('GitHub OAuth identifies users; organization roles and permissions are not enforced.')).toBeVisible();
  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('link', { name: 'Integrations' }).click();
  await expect(page.getByText('Authenticated API for workspace state and worker commands.')).toBeVisible();
  await expect(page.locator('#system-preview-controller')).toContainText('Remote API access requires HTTPS and the configured worker bearer token.');
  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('link', { name: 'Settings' }).click();
  await expect(page.locator('#system-preview-controller .system-preview-controller-values').filter({ hasText: 'Dashboard auth' }))
    .toContainText('GitHub OAuth');
});

test('GitHub integration status reflects control-plane write credential configuration', async ({ page }) => {
  let configured = true;
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({ json: {
    authenticated: true, local: true, login: 'Local workspace', github_write_configured: configured,
  } }));
  await page.route('**/api/v1/projects', (route) => route.fulfill({ json: [{
    id: 'project', name: 'Repository', branch: 'main', git_remote: 'github.com/acme/repository',
    worker_id: 'worker', worker_name: 'Local worker', last_seen: new Date().toISOString(), worker_status: 'online',
  }] }));
  await page.goto('/#integrations');
  const card = page.locator('.system-preview-provider').filter({ has: page.getByRole('heading', { name: 'GitHub' }) });
  await expect(card).toContainText('Credential configured');
  await expect(card).toContainText('Reviews, issue comments, issue updates, and merge');

  configured = false;
  await page.reload();
  await expect(card).toContainText('Read-only sync');
  await expect(card).toContainText('need a configured control-plane credential');
});

test('Live organization profile saves confirmed revisions and preserves edits after failure', async ({ page }) => {
  let settings: { revision: number; name: string; slug: string; timezone: string; default_product_id: string; updated_at: string } | null = null;
  let rejectNextSave = false;
  let holdNextSave = false;
  let notifySaveStarted: () => void = () => {};
  let releaseSave: () => void = () => {};
  const saveStarted = new Promise<void>((resolve) => { notifySaveStarted = resolve; });
  const saveGate = new Promise<void>((resolve) => { releaseSave = resolve; });
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({ json: {
    authenticated: true, local: false, login: 'admin',
  } }));
  await page.route('**/api/v1/system/organization', async (route) => {
    if (route.request().method() === 'GET') return route.fulfill({ json: {
      settings, can_edit: true, products: [{ id: 'product-1', name: 'Core Product' }],
    } });
    if (rejectNextSave) {
      rejectNextSave = false;
      return route.fulfill({ status: 500, body: 'could not persist organization settings' });
    }
    if (holdNextSave) {
      holdNextSave = false;
      notifySaveStarted();
      await saveGate;
    }
    const body = route.request().postDataJSON() as {
      expected_revision: number; name: string; slug: string; timezone: string; default_product_id: string;
    };
    expect(body.expected_revision).toBe(settings?.revision ?? 0);
    settings = { revision: body.expected_revision + 1, name: body.name, slug: body.slug, timezone: body.timezone,
      default_product_id: body.default_product_id, updated_at: new Date().toISOString() };
    return route.fulfill({ json: settings });
  });

  await page.setViewportSize({ width: 1672, height: 941 });
  await page.clock.install({ time: new Date('2026-12-03T09:00:00Z') });
  await page.goto(`http://127.0.0.1:${dashboardPort}/?mode=live#settings`);
  await page.getByRole('textbox', { name: 'Organization Name' }).fill('Zenchron Engineering');
  await page.getByRole('textbox', { name: 'Organization Slug' }).fill('zenchron-engineering');
  await page.getByRole('textbox', { name: 'Timezone' }).fill('Mars/Olympus');
  await expect(page.getByRole('alert')).toContainText('Enter a valid IANA timezone.');
  await expect(page.getByRole('button', { name: /Save Changes/ })).toBeDisabled();
  await page.getByRole('textbox', { name: 'Timezone' }).fill('Europe/Bucharest');
  await page.getByRole('combobox', { name: 'Default Product' }).click();
  await page.getByRole('option', { name: 'Core Product' }).click();
  await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
  await page.mouse.move(5, 5);
  const organizationProfile = page.locator('#system-preview-profile');
  await expect(organizationProfile).toHaveScreenshot(
    'settings-organization-admin-desktop.png', { animations: 'disabled' });
  await page.setViewportSize({ width: 390, height: 844 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  await organizationProfile.evaluate((element) => element.scrollIntoView({ block: 'center' }));
  await expect(organizationProfile).toHaveScreenshot(
    'settings-organization-admin-mobile.png', { animations: 'disabled' });
  await page.setViewportSize({ width: 1672, height: 941 });
  const saveButton = page.getByRole('button', { name: /Save Changes/ });
  holdNextSave = true;
  await saveButton.click();
  await saveStarted;
  await expect(page.getByRole('status')).toContainText('Saving organization profile…');
  let saveNavigationMessage = '';
  page.once('dialog', async (dialog) => {
    saveNavigationMessage = dialog.message();
    await dialog.accept();
  });
  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('link', { name: 'Overview' }).click();
  expect(saveNavigationMessage).toBe('Settings are saving. Wait for the save to finish before navigating.');
  await expect(page).toHaveURL(/#settings$/);
  let saveModeMessage = '';
  page.once('dialog', async (dialog) => {
    saveModeMessage = dialog.message();
    await dialog.accept();
  });
  await page.getByRole('radiogroup', { name: 'Data mode' }).getByText('Mock', { exact: true }).click();
  expect(saveModeMessage).toBe('Settings are saving. Wait for the save to finish before switching modes.');
  await expect(page).toHaveURL(/mode=live#settings$/);
  await expect(page.getByRole('textbox', { name: 'Organization Name' })).toBeDisabled();
  await expect(saveButton).toBeDisabled();
  releaseSave();
  await expect(page.getByRole('status')).toContainText('Organization profile saved.');
  expect(settings).toMatchObject({ revision: 1, name: 'Zenchron Engineering', slug: 'zenchron-engineering',
    timezone: 'Europe/Bucharest', default_product_id: 'product-1' });

  await page.reload();
  await expect(page.getByRole('textbox', { name: 'Organization Name' })).toHaveValue('Zenchron Engineering');
  await expect(page.getByRole('textbox', { name: 'Organization Slug' })).toHaveValue('zenchron-engineering');
  await expect(page.getByRole('textbox', { name: 'Timezone' })).toHaveValue('Europe/Bucharest');
  await expect(page.getByRole('combobox', { name: 'Default Product' })).toHaveValue('Core Product');

  await page.getByRole('textbox', { name: 'Organization Name' }).fill('Uncommitted name');
  rejectNextSave = true;
  await page.getByRole('button', { name: /Save Changes/ }).click();
  await expect(page.getByRole('alert')).toContainText('could not persist organization settings');
  await expect(page.getByRole('textbox', { name: 'Organization Name' })).toHaveValue('Uncommitted name');
  await expect(page.getByRole('textbox', { name: 'Organization Name' })).toBeEnabled();
  await expect(page.getByRole('button', { name: /Save Changes/ })).toBeEnabled();
});

// #708 (as #657): a Mantine menu opened while the page re-renders can lose its anchor and show no items; reopen it until
// the item is clickable instead of waiting out the test timeout.
async function chooseIntegrationCategory(page: import('@playwright/test').Page, name: string) {
  await expect(async () => {
    await page.keyboard.press('Escape');
    await page.getByRole('button', { name: 'More integration categories' }).click();
    await page.getByRole('menuitem', { name }).click({ timeout: 3000 });
  }).toPass({ timeout: 30000 });
}
