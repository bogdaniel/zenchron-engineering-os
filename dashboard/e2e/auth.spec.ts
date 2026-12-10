import { expect, test, type Page } from '@playwright/test';

declare global {
  interface Window { __zenchronE2EEvents: string[] }
}

async function observeApplicationEvent(page: Page, name: string) {
  await page.evaluate((eventName) => {
    window.__zenchronE2EEvents ??= [];
    window.addEventListener(eventName, () => window.__zenchronE2EEvents.push(eventName));
  }, name);
  return () => expect.poll(
    () => page.evaluate((eventName) => window.__zenchronE2EEvents.includes(eventName), name),
    { timeout: 10_000 },
  ).toBe(true);
}

test('shows GitHub sign-in and keeps dashboard data gated without a session', async ({ page }) => {
  let dashboardRequests = 0;
  await page.route('**/api/v1/**', (route) => {
    if (route.request().url().endsWith('/api/v1/auth/session')) {
      return route.fulfill({ status: 401, body: 'authentication required' });
    }
    dashboardRequests += 1;
    return route.continue();
  });
  await page.goto('/#login');
  await expect(page.getByRole('heading', { name: 'Zenchron Engineering' })).toBeVisible();
  const signIn = page.getByRole('link', { name: 'Continue with GitHub' });
  await expect(signIn).toHaveAttribute('href', '/auth/github');
  expect(dashboardRequests).toBe(0);
});

test('keeps the selected Live dashboard destination through sign-in', async ({ page }) => {
  await page.route('**/api/v1/auth/session', (route) =>
    route.fulfill({ status: 401, body: 'authentication required' }));
  await page.goto('/?mode=live&objective=objective-1&tab=plan&graph_id=graph-2&token=private#objectives');
  const signIn = page.getByRole('link', { name: 'Continue with GitHub' });
  await expect(signIn).toHaveAttribute('href',
    '/auth/github?return=%2F%3Fmode%3Dlive%26objective%3Dobjective-1%26tab%3Dplan%26graph_id%3Dgraph-2%23objectives');
});

test('drops an oversized selection but keeps the valid page and mode through sign-in', async ({ page }) => {
  await page.route('**/api/v1/auth/session', (route) =>
    route.fulfill({ status: 401, body: 'authentication required' }));
  const oversizedTab = 'a'.repeat(257);
  await page.goto(`/?mode=live&tab=${oversizedTab}#agents`);
  await expect(page.getByRole('link', { name: 'Continue with GitHub' })).toHaveAttribute('href',
    '/auth/github?return=%2F%3Fmode%3Dlive%23agents');
});

test('keeps the dashboard shell visible until a failed session check can be retried', async ({ page }) => {
  let sessionChecks = 0;
  let protectedRequests = 0;
  await page.route('**/api/v1/**', (route) => {
    if (route.request().url().endsWith('/api/v1/auth/session')) {
      sessionChecks += 1;
      return route.fulfill({ status: sessionChecks === 1 ? 503 : 200, contentType: 'application/json',
        body: JSON.stringify({ authenticated: true, local: true, login: 'Local workspace' }) });
    }
    protectedRequests += 1;
    return route.fulfill({ status: 200, contentType: 'application/json', body: '[]' });
  });
  await page.goto('/');
  await expect(page.getByRole('navigation', { name: 'Main navigation' })).toBeVisible();
  await expect(page.getByRole('region', { name: 'Session check unavailable' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Retry session check' })).toBeVisible();
  expect(protectedRequests).toBe(0);

  await page.getByRole('button', { name: 'Retry session check' }).click();
  await expect(page.locator('.session-preview-card')).toHaveCount(0);
  await expect(page.locator('.metric-grid')).toBeVisible();
  await expect(page.locator('.topbar').getByText('Local workspace').first()).toBeVisible();
  await expect(page.locator('.topbar').getByText('Administrator')).toHaveCount(0);
  expect(sessionChecks).toBe(2);
  expect(protectedRequests).toBeGreaterThan(0);
});

test('local dashboard has a direct sign-in screen and explains when OAuth is unconfigured', async ({ page, baseURL }) => {
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({ status: 200, contentType: 'application/json',
    body: JSON.stringify({ authenticated: true, local: true, login: 'Local workspace' }) }));
  // The local origin on the suite's own port, so this never tests another checkout's server.
  const local = new URL(baseURL!);
  local.hostname = '127.0.0.1';
  await page.goto(`${local.origin}/`);
  await page.getByRole('link', { name: 'Sign in' }).click();
  await expect(page).toHaveURL(`${local.origin}/#login`);
  await expect(page.getByRole('heading', { name: 'Zenchron Engineering' })).toBeVisible();
  await expect(page.getByText(/GitHub sign-in is optional and is not configured for this installation/)).toBeVisible();
  await expect(page.getByText('zenchron-engineering auth setup', { exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Continue with GitHub' })).toHaveCount(0);
});

test('local workspace explains that menu status does not need a Dashboard grant', async ({ page, baseURL }) => {
  let grantRequests = 0;
  await page.route('**/api/v1/**', (route) => {
    const url = new URL(route.request().url());
    if (url.pathname === '/api/v1/auth/session') {
      return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({
        authenticated: true, local: true, login: 'Local workspace',
      }) });
    }
    if (url.pathname.startsWith('/api/v1/system/status/credentials')) grantRequests += 1;
    if (url.pathname === '/api/v1/system/update') {
      return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({
        running_revision: 'local', latest_revision: 'local', state: 'idle', worker_compatible: true, active_runs: 0,
      }) });
    }
    return route.fulfill({ status: 200, contentType: 'application/json', body: '[]' });
  });
  const local = new URL(baseURL!);
  local.hostname = '127.0.0.1';
  await page.goto(`${local.origin}/?mode=live#settings`);
  await expect(page.getByRole('heading', { name: 'Local workspace and GitHub sign-in' })).toBeVisible();
  await expect(page.getByText('zenchron-engineering auth setup', { exact: true })).toBeVisible();
  await expect(page.getByText(/managed updater uses separate GitHub credentials for protected-main verification/)).toBeVisible();
  await expect(page.getByText('Menu bar status already uses the managed local credential; pairing is not needed for local status.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Pair this Mac' })).toHaveCount(0);
  expect(grantRequests).toBe(0);
});

test('local settings creates and revokes a one-time menu companion grant', async ({ page, baseURL }) => {
  const grants = ['existing-1', 'existing-2'].map((id) => ({ id, user: 'admin',
    created_at: '2026-11-22T00:00:00Z', expires_at: '2027-11-22T00:00:00Z' }));
  await page.route('**/api/v1/**', async (route) => {
    const request = route.request();
    const url = new URL(request.url());
    if (url.pathname === '/api/v1/auth/session') {
      return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({
        authenticated: true, local: false, login: 'admin', admin: true,
      }) });
    }
    if (url.pathname === '/api/v1/system/status/credentials' && request.method() === 'GET') {
      return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ grants }) });
    }
    if (url.pathname === '/api/v1/system/status/credentials' && request.method() === 'POST') {
      grants.push({ id: 'new-device', user: 'Local workspace', created_at: new Date().toISOString(),
        expires_at: new Date(Date.now() + 86400000).toISOString() });
      return route.fulfill({ status: 201, contentType: 'application/json', body: JSON.stringify({ credential: 'one-time-status-grant' }) });
    }
    if (url.pathname === '/api/v1/system/status/credentials/new-device' && request.method() === 'DELETE') {
      grants.splice(2, 1);
      return route.fulfill({ status: 204, body: '' });
    }
    if (url.pathname === '/api/v1/verification-settings') {
      return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ can_edit: true,
        settings: { revision: 0, vm_enabled: true, default_preference: 'auto' } }) });
    }
    return route.fulfill({ status: 200, contentType: 'application/json', body: '[]' });
  });
  const local = new URL(baseURL!);
  local.hostname = '127.0.0.1';
  await page.context().grantPermissions(['clipboard-read', 'clipboard-write'], { origin: local.origin });
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto(`${local.origin}/?mode=live#settings`);
  const pairButton = page.getByRole('button', { name: 'Pair this Mac' });
  const panel = page.locator('.system-companion-panel');
  const companionHeading = panel.locator('.system-update-heading h2');
  const updateHeading = page.locator('.system-update-panel:not(.system-companion-panel) .system-update-heading h2');
  expect(await companionHeading.evaluate((element) => getComputedStyle(element).fontSize))
    .toBe(await updateHeading.evaluate((element) => getComputedStyle(element).fontSize));
  const pairButtonBounds = await pairButton.boundingBox();
  const panelBounds = await panel.boundingBox();
  expect(pairButtonBounds?.width).toBeLessThan((panelBounds?.width ?? 0) / 2);
  expect(pairButtonBounds!.x + pairButtonBounds!.width).toBeGreaterThan(panelBounds!.x + panelBounds!.width / 2);
  await pairButton.click();
  await expect(page.getByText('one-time-status-grant')).toBeVisible();
  await expect(page.getByText(/Copy it, then choose Pair with Dashboard/i)).toBeVisible();
  const credentialBounds = await page.locator('.system-companion-credential').boundingBox();
  expect(credentialBounds?.width).toBeLessThan((panelBounds?.width ?? 0) / 2);
  await page.setViewportSize({ width: 390, height: 844 });
  const mobilePanelBounds = await panel.boundingBox();
  expect(mobilePanelBounds?.width).toBeLessThanOrEqual(390);
  await page.getByRole('button', { name: 'Copy for Menu Bar' }).click();
  await expect(page.getByText(/Credential copied/i)).toBeVisible();
  await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe('one-time-status-grant');
  await page.evaluate(() => {
    Object.defineProperty(navigator, 'clipboard', { configurable: true,
      value: { writeText: async () => { throw new Error('clipboard denied'); } } });
    document.execCommand = () => true;
  });
  await page.getByRole('button', { name: 'Copy for Menu Bar' }).click();
  await expect(page.getByText(/Credential copied/i)).toBeVisible();
  await page.evaluate(() => { document.execCommand = () => false; });
  await page.getByRole('button', { name: 'Copy for Menu Bar' }).click();
  await expect(page.getByRole('alert')).toHaveText('Clipboard access failed; select the credential and press ⌘C.');
  await page.getByRole('button', { name: 'Revoke' }).last().click();
  await expect(page.getByText(/expires/i)).toHaveCount(2);
});

test('reports failed sign-out and keeps the session available to retry', async ({ page }) => {
  let logoutRequests = 0;
  await page.route('**/api/v1/**', async (route) => {
    const path = new URL(route.request().url()).pathname;
    if (path === '/api/v1/auth/session') {
      return route.fulfill({ status: 200, contentType: 'application/json',
        body: JSON.stringify({ authenticated: true, local: false, login: 'Engineer' }) });
    }
    if (path === '/api/v1/auth/logout') {
      logoutRequests += 1;
      if (logoutRequests === 1) return route.fulfill({ status: 503, body: 'session revocation unavailable' });
      return route.abort('failed');
    }
    return route.fulfill({ status: 200, contentType: 'application/json', body: '[]' });
  });

  await page.goto('/');
  const signOut = page.getByRole('button', { name: 'Sign out' });
  await expect(signOut).toBeVisible();
  await signOut.click();
  const error = page.getByRole('alert').filter({ hasText: 'Sign-out could not be confirmed.' });
  await expect(error).toHaveText('Sign-out could not be confirmed. Please try again.');
  await expect(signOut).toBeVisible();

  await page.setViewportSize({ width: 390, height: 844 });
  await expect(error).toBeVisible();
  await expect(signOut).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);

  await signOut.click();
  await expect(error).toHaveText('Sign-out could not be confirmed. Please try again.');
  await expect(signOut).toBeVisible();
  expect(logoutRequests).toBe(2);
});

test('successful sign-out stops protected dashboard polling', async ({ page, baseURL }) => {
  let protectedRequests = 0;
  let updateRequests = 0;
  let sessionChecks = 0;
  let markSessionCheckStarted: () => void = () => {};
  let releaseSessionCheck: () => void = () => {};
  const sessionCheckStarted = new Promise<void>((resolve) => { markSessionCheckStarted = resolve; });
  const sessionCheckReleased = new Promise<void>((resolve) => { releaseSessionCheck = resolve; });
  await page.clock.install();
  await page.route('**/api/v1/**', async (route) => {
    const path = new URL(route.request().url()).pathname;
    if (path === '/api/v1/auth/session') {
      sessionChecks += 1;
      markSessionCheckStarted();
      await sessionCheckReleased;
      return route.fulfill({ status: sessionChecks === 1 ? 200 : 401, contentType: 'application/json',
        body: JSON.stringify({ authenticated: true, local: false, login: 'Engineer' }) });
    }
    if (path === '/api/v1/auth/logout') return route.fulfill({ status: 204, body: '' });
    if (path === '/api/v1/system/update') {
      updateRequests += 1;
      return route.fulfill({ json: {
        running_revision: 'local', state: 'idle', worker_compatible: true, active_runs: 0,
      } });
    }
    protectedRequests += 1;
    return route.fulfill({ status: 200, contentType: 'application/json', body: '[]' });
  });

  const local = new URL(baseURL!);
  local.hostname = '127.0.0.1';
  await page.goto(`${local.origin}/?mode=live#overview`);
  await sessionCheckStarted;
  await page.clock.runFor(1_000);
  expect(updateRequests).toBe(0);
  releaseSessionCheck();
  await expect(page.getByRole('button', { name: 'Sign out' })).toBeVisible();
  await expect(page.locator('.metric-grid')).toBeVisible();
  await expect.poll(() => protectedRequests).toBeGreaterThan(0);
  await expect.poll(() => updateRequests).toBeGreaterThan(0);
  const updatesBeforeRefresh = updateRequests;
  await page.clock.runFor(60_000);
  await expect.poll(() => updateRequests).toBeGreaterThan(updatesBeforeRefresh);
  await page.getByRole('button', { name: 'Sign out' }).click();
  await expect(page.getByRole('heading', { name: 'Zenchron Engineering' })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Continue with GitHub' })).toHaveAttribute('href',
    '/auth/github?return=%2F%3Fmode%3Dlive%23overview');
  expect(sessionChecks).toBe(1);

  const requestsAfterLogout = protectedRequests;
  const updatesAfterLogout = updateRequests;
  await page.clock.runFor(60_000);
  expect(protectedRequests).toBe(requestsAfterLogout);
  expect(updateRequests).toBe(updatesAfterLogout);
});

test('managed updater polling pauses when session verification fails', async ({ page, baseURL }) => {
  let sessionChecks = 0;
  let updateRequests = 0;
  await page.clock.install();
  await page.route('**/api/v1/**', async (route) => {
    const path = new URL(route.request().url()).pathname;
    if (path === '/api/v1/auth/session') {
      sessionChecks += 1;
      return route.fulfill(sessionChecks === 1
        ? { json: { authenticated: true, local: false, login: 'Engineer' } }
        : { status: 503, body: 'session check unavailable' });
    }
    if (path === '/api/v1/system/update') {
      updateRequests += 1;
      return route.fulfill({ json: {
        running_revision: 'local', state: 'idle', worker_compatible: true, active_runs: 0,
      } });
    }
    return route.fulfill({ status: 200, contentType: 'application/json', body: '[]' });
  });

  const local = new URL(baseURL!);
  local.hostname = '127.0.0.1';
  await page.goto(`${local.origin}/?mode=live#overview`);
  await expect(page.getByRole('button', { name: 'Sign out' })).toBeVisible();
  await expect.poll(() => updateRequests).toBeGreaterThan(0);
  await page.evaluate(() => window.dispatchEvent(new Event('visibilitychange')));
  await expect(page.getByRole('heading', { name: 'Session check unavailable' })).toBeVisible();
  const updatesAfterFailedCheck = updateRequests;
  await page.clock.runFor(60_000);
  expect(updateRequests).toBe(updatesAfterFailedCheck);
});

test('a session refresh that finishes after sign-out cannot restore the old session', async ({ page }) => {
  let sessionChecks = 0;
  let markRefreshStarted: () => void = () => {};
  let releaseRefresh: () => void = () => {};
  const refreshStarted = new Promise<void>((resolve) => { markRefreshStarted = resolve; });
  const refreshReleased = new Promise<void>((resolve) => { releaseRefresh = resolve; });
  await page.route('**/api/v1/**', async (route) => {
    const path = new URL(route.request().url()).pathname;
    if (path === '/api/v1/auth/session') {
      sessionChecks += 1;
      if (sessionChecks === 1) return route.fulfill({ json: {
        authenticated: true, local: false, login: 'Previous account',
      } });
      markRefreshStarted();
      await refreshReleased;
      return route.fulfill({ json: { authenticated: true, local: false, login: 'Previous account' } });
    }
    if (path === '/api/v1/auth/logout') return route.fulfill({ status: 204, body: '' });
    if (path === '/api/v1/action-required') return route.fulfill({ status: 401, body: 'session expired' });
    return route.fulfill({ status: 200, contentType: 'application/json', body: '[]' });
  });

  await page.goto('/?mode=live#overview');
  await expect(page.getByRole('button', { name: 'Sign out' })).toBeVisible();
  await refreshStarted;
  const logoutResponse = page.waitForResponse((response) => response.request().method() === 'POST' &&
    response.url().endsWith('/api/v1/auth/logout'));
  await page.getByRole('button', { name: 'Sign out' }).click();
  await logoutResponse;
  await expect(page.getByRole('link', { name: 'Continue with GitHub' })).toBeVisible();

  const staleRefreshPromise = page.waitForResponse((response) => response.url().endsWith('/api/v1/auth/session'));
  const waitForSessionApplied = await observeApplicationEvent(page, 'zenchron:auth-session-applied');
  releaseRefresh();
  const staleRefresh = await staleRefreshPromise;
  await staleRefresh.finished();
  await waitForSessionApplied();
  await expect(page.getByRole('link', { name: 'Continue with GitHub' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Sign out' })).toHaveCount(0);
  expect(sessionChecks).toBe(2);
});

test('a settings save finishing after sign-out cannot show protected settings or refetch them', async ({ page }) => {
  let signedOut = false;
  let markSaveStarted: () => void = () => {};
  let releaseSave: () => void = () => {};
  let protectedReadsAfterSignOut = 0;
  const saveStarted = new Promise<void>((resolve) => { markSaveStarted = resolve; });
  const saveReleased = new Promise<void>((resolve) => { releaseSave = resolve; });
  const savedProfile = { revision: 1, name: 'Previous account profile', slug: 'previous-account', timezone: 'UTC',
    default_product_id: 'product-1', updated_at: '2026-12-03T00:00:00Z' };
  await page.route('**/api/v1/**', async (route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname;
    if (path === '/api/v1/auth/session') return route.fulfill({ json: {
      authenticated: true, local: false, login: 'Previous account',
    } });
    if (path === '/api/v1/auth/logout') {
      signedOut = true;
      return route.fulfill({ status: 204, body: '' });
    }
    if (path === '/api/v1/system/organization' && request.method() === 'GET') {
      if (signedOut) protectedReadsAfterSignOut += 1;
      return route.fulfill({ json: { settings: savedProfile, can_edit: true,
        products: [{ id: 'product-1', name: 'Core Product' }] } });
    }
    if (path === '/api/v1/system/organization' && request.method() === 'PUT') {
      markSaveStarted();
      await saveReleased;
      return route.fulfill({ json: { ...savedProfile, name: 'Saved after sign-out' } });
    }
    return route.fulfill({ status: 200, contentType: 'application/json', body: '[]' });
  });

  await page.goto('/?mode=live#settings');
  await page.getByRole('textbox', { name: 'Organization Name' }).fill('Saved after sign-out');
  await page.getByRole('button', { name: /Save Changes/ }).click();
  await saveStarted;
  const savedResponse = page.waitForResponse((response) => response.request().method() === 'PUT' &&
    response.url().endsWith('/api/v1/system/organization'));
  const waitForSaveSettled = await observeApplicationEvent(page, 'zenchron:organization-save-settled');
  const waitForStaleSaveIgnored = await observeApplicationEvent(page, 'zenchron:stale-organization-save-ignored');
  await page.getByRole('button', { name: 'Sign out' }).click();
  await expect(page.getByRole('heading', { name: 'Zenchron Engineering' })).toBeVisible();

  releaseSave();
  const completedSave = await savedResponse;
  await completedSave.finished();
  await waitForSaveSettled();
  await waitForStaleSaveIgnored();
  await expect(page.getByRole('heading', { name: 'Zenchron Engineering' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Sign out' })).toHaveCount(0);
  await expect(page.getByRole('textbox', { name: 'Organization Name' })).toHaveCount(0);
  expect(protectedReadsAfterSignOut).toBe(0);
});

test('a late organization save cannot overwrite a new account draft', async ({ page }) => {
  let sessionChecks = 0;
  let account = 'Previous account';
  let markSaveStarted: () => void = () => {};
  let releaseSave: () => void = () => {};
  let markNewProfileLoaded: () => void = () => {};
  const saveStarted = new Promise<void>((resolve) => { markSaveStarted = resolve; });
  const saveReleased = new Promise<void>((resolve) => { releaseSave = resolve; });
  const newProfileLoaded = new Promise<void>((resolve) => { markNewProfileLoaded = resolve; });
  const previousProfile = { revision: 1, name: 'Previous account profile', slug: 'previous-account', timezone: 'UTC',
    default_product_id: 'product-1', updated_at: '2026-12-03T00:00:00Z' };
  const nextProfile = { revision: 4, name: 'Next account profile', slug: 'next-account', timezone: 'Europe/Bucharest',
    default_product_id: 'product-1', updated_at: '2026-12-03T00:00:00Z' };
  await page.route('**/api/v1/**', async (route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname;
    if (path === '/api/v1/auth/session') {
      sessionChecks += 1;
      return route.fulfill({ json: { authenticated: true, local: false,
        login: sessionChecks === 1 ? 'Previous account' : 'Next account' } });
    }
    if (path === '/api/v1/system/organization' && request.method() === 'GET') {
      if (account === 'Next account') markNewProfileLoaded();
      return route.fulfill({ json: { settings: account === 'Next account' ? nextProfile : previousProfile,
        can_edit: true, products: [{ id: 'product-1', name: 'Core Product' }] } });
    }
    if (path === '/api/v1/system/organization' && request.method() === 'PUT') {
      markSaveStarted();
      await saveReleased;
      return route.fulfill({ json: { ...previousProfile, name: 'Saved for previous account' } });
    }
    return route.fulfill({ status: 200, contentType: 'application/json', body: '[]' });
  });

  await page.goto('/?mode=live#settings');
  const name = page.getByRole('textbox', { name: 'Organization Name' });
  await name.fill('Previous account edit');
  await page.getByRole('button', { name: /Save Changes/ }).click();
  await saveStarted;

  account = 'Next account';
  await page.evaluate(() => window.dispatchEvent(new Event('visibilitychange')));
  await expect.poll(() => sessionChecks).toBe(2);
  await newProfileLoaded;
  await expect(name).toHaveValue('Next account profile');
  await name.fill('Next account draft');

  const savedResponse = page.waitForResponse((response) => response.request().method() === 'PUT' &&
    response.url().endsWith('/api/v1/system/organization'));
  const waitForSaveSettled = await observeApplicationEvent(page, 'zenchron:organization-save-settled');
  releaseSave();
  const response = await savedResponse;
  await response.finished();
  await waitForSaveSettled();
  await expect(name).toHaveValue('Next account draft');
  await expect(page.getByText('Organization profile saved.', { exact: true })).toHaveCount(0);

  page.once('dialog', (dialog) => dialog.dismiss());
  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('link', { name: 'Overview' }).click();
  await expect(page).toHaveURL(/#settings$/);
  await page.getByRole('button', { name: 'Discard Changes' }).click();
  await expect(name).toHaveValue('Next account profile');
});

test('a session check failure ends pending-settings navigation protection', async ({ page }) => {
  let sessionChecks = 0;
  let organizationReads = 0;
  let markSaveStarted: () => void = () => {};
  let releaseSave: () => void = () => {};
  const saveStarted = new Promise<void>((resolve) => { markSaveStarted = resolve; });
  const saveReleased = new Promise<void>((resolve) => { releaseSave = resolve; });
  const savedProfile = { revision: 1, name: 'Previous account profile', slug: 'previous-account', timezone: 'UTC',
    default_product_id: 'product-1', updated_at: '2026-12-03T00:00:00Z' };
  await page.route('**/api/v1/**', async (route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname;
    if (path === '/api/v1/auth/session') {
      sessionChecks += 1;
      if (sessionChecks === 2) return route.fulfill({ status: 503, body: 'session check unavailable' });
      return route.fulfill({ json: { authenticated: true, local: false, login: 'Previous account' } });
    }
    if (path === '/api/v1/system/organization' && request.method() === 'GET') {
      organizationReads++;
      if (organizationReads > 1) return route.fulfill({ status: 503, body: 'organization read unavailable' });
      return route.fulfill({ json: { settings: savedProfile, can_edit: true,
        products: [{ id: 'product-1', name: 'Core Product' }] } });
    }
    if (path === '/api/v1/system/organization' && request.method() === 'PUT') {
      markSaveStarted();
      await saveReleased;
      return route.fulfill({ json: { ...savedProfile, name: 'Saved after session check failed' } });
    }
    return route.fulfill({ status: 200, contentType: 'application/json', body: '[]' });
  });

  await page.goto('/?mode=live#settings');
  await page.getByRole('textbox', { name: 'Organization Name' }).fill('Save in progress');
  await page.getByRole('button', { name: /Save Changes/ }).click();
  await saveStarted;
  const unavailableSession = page.waitForResponse((response) => response.url().endsWith('/api/v1/auth/session') &&
    response.status() === 503);
  await page.evaluate(() => window.dispatchEvent(new Event('visibilitychange')));
  const failedSession = await unavailableSession;
  await failedSession.finished();
  await expect(page.getByRole('heading', { name: 'Session check unavailable' })).toBeVisible();

  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('link', { name: 'Overview' }).click();
  await expect(page).toHaveURL(/#overview$/);
  const pendingSave = page.waitForResponse((response) => response.request().method() === 'PUT' &&
    response.url().endsWith('/api/v1/system/organization'));
  const waitForSaveSettled = await observeApplicationEvent(page, 'zenchron:organization-save-settled');
  releaseSave();
  const savedResponse = await pendingSave;
  await savedResponse.finished();
  await waitForSaveSettled();
  await expect(page.getByRole('heading', { name: 'Session check unavailable' })).toBeVisible();
  await expect(page.getByText('Organization profile saved.', { exact: true })).toHaveCount(0);

  const sessionRetry = page.waitForResponse((response) => response.url().endsWith('/api/v1/auth/session'));
  await page.getByRole('button', { name: 'Retry session check' }).click();
  const recoveredSession = await sessionRetry;
  await recoveredSession.finished();
  const failedOrganizationRead = page.waitForResponse((response) =>
    response.url().endsWith('/api/v1/system/organization') && response.request().method() === 'GET' && response.status() === 503);
  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('link', { name: 'Settings' }).click();
  await expect(page.getByRole('textbox', { name: 'Organization Name' })).toHaveValue('Unavailable');
  await failedOrganizationRead;
  await expect(page.getByRole('textbox', { name: 'Organization Name' })).not.toHaveValue('Saved after session check failed');
});

test('an unauthenticated session response clears protected data and polling', async ({ page }) => {
  let sessionChecks = 0;
  let protectedRequests = 0;
  await page.clock.install();
  await page.route('**/api/v1/**', (route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname;
    if (path === '/api/v1/auth/session') {
      sessionChecks += 1;
      return route.fulfill({ json: sessionChecks === 1
        ? { authenticated: true, local: false, login: 'Previous account' }
        : { authenticated: false, local: false, login: '' } });
    }
    if (path === '/api/v1/system/organization' && request.method() === 'GET') return route.fulfill({ json: {
      settings: { revision: 1, name: 'Protected organization', slug: 'protected-organization', timezone: 'UTC',
        default_product_id: '', updated_at: '2026-01-15T12:00:00Z' }, can_edit: false, products: [],
    } });
    protectedRequests += 1;
    return route.fulfill({ status: 200, contentType: 'application/json', body: '[]' });
  });

  await page.goto('/?mode=live#settings');
  await expect(page.getByRole('button', { name: 'Sign out' })).toBeVisible();
  await expect(page.getByRole('textbox', { name: 'Organization Name' })).toHaveValue('Protected organization');
  const sessionRefresh = page.waitForResponse((response) => response.url().endsWith('/api/v1/auth/session'));
  await page.evaluate(() => window.dispatchEvent(new Event('visibilitychange')));
  const response = await sessionRefresh;
  await response.finished();
  await page.waitForLoadState('networkidle');
  await expect(page.getByRole('link', { name: 'Continue with GitHub' })).toBeVisible();
  await expect(page.getByRole('textbox', { name: 'Organization Name' })).toHaveCount(0);
  await expect(page.getByText('Protected organization', { exact: true })).toHaveCount(0);
  expect(sessionChecks).toBe(2);
  const readsAfterExpiry = protectedRequests;
  await page.clock.fastForward(10_000);
  expect(protectedRequests).toBe(readsAfterExpiry);
});
