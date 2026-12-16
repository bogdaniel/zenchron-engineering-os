import { expect, test, type Page } from '@playwright/test';

const environment = (globalThis as typeof globalThis & { process: { env: Record<string, string | undefined> } }).process.env;
// Mock mode is offered only on a local address.
const localDashboardURL = `http://127.0.0.1:${Number(environment.ZENCHRON_E2E_DASHBOARD_PORT) || 4173}`;
type Policy = { settings: { revision: number } };
const readPolicy = (page: Page) => page.evaluate(async () =>
  (await fetch('/api/v1/verification-settings')).json()) as Promise<Policy>;

// Specs share one control plane: each test leaves the default policy behind, so a later spec's page (and its
// screenshots) never depends on which policy this spec saved last.
test.afterEach(async ({ page }) => {
  await page.evaluate(async () => {
    const current = await (await fetch('/api/v1/verification-settings')).json();
    const response = await fetch('/api/v1/verification-settings', { method: 'PUT', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ expected_revision: current.settings.revision, vm_enabled: true, default_preference: 'auto',
        products: {}, repositories: {} }) });
    if (!response.ok) throw new Error(`restore the default verification policy: HTTP ${response.status}`);
  });
});

// #873: the Live verification policy is saved with a revision, survives reload, refuses a stale save, never offers a VM
// while VMs are disabled, and Mock mode neither reads nor changes it.
async function openSettings(page: Page, mode: 'live' | 'mock') {
  await page.goto(mode === 'mock' ? `${localDashboardURL}/?mode=mock#settings` : '/?mode=live#settings');
  const card = page.locator('#system-verification');
  await card.scrollIntoViewIfNeeded();
  return card;
}

for (const viewport of [{ name: 'desktop', width: 1672, height: 941 }, { name: 'mobile', width: 390, height: 844 }]) {
  test(`Live verification policy saves, reloads and refuses a stale revision (${viewport.name})`, async ({ page }) => {
    await page.setViewportSize(viewport);
    const card = await openSettings(page, 'live');
    const before = await readPolicy(page);
    const section = card.getByRole('region', { name: 'Execution and verification' });
    await expect(section).toContainText(`Revision ${before.settings.revision}`);
    await section.getByRole('combobox', { name: 'Default for repositories' }).click();
    await page.getByRole('option', { name: 'Host, confined' }).click();
    await section.getByRole('button', { name: 'Save verification policy' }).click();
    await expect(section.getByRole('status')).toContainText('Verification policy saved');
    await page.reload();
    const reloaded = (await openSettings(page, 'live')).getByRole('region', { name: 'Execution and verification' });
    await expect(reloaded).toContainText(`Revision ${before.settings.revision + 1}`);
    await expect(reloaded.getByRole('combobox', { name: 'Default for repositories' })).toHaveValue('Host, confined');

    // Someone else saves meanwhile: this page's save is refused with the newer revision named, nothing overwritten.
    const current = await readPolicy(page);
    await page.evaluate(async (revision) => {
      const response = await fetch('/api/v1/verification-settings', { method: 'PUT', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ expected_revision: revision, vm_enabled: true, default_preference: 'auto' }) });
      if (!response.ok) throw new Error(`concurrent save: HTTP ${response.status}`);
    }, current.settings.revision);
    await reloaded.getByRole('switch', { name: 'Allow isolated VM verification' }).click();
    await reloaded.getByRole('button', { name: 'Save verification policy' }).click();
    await expect(reloaded.getByRole('alert')).toContainText('Reload to see the newer policy');

    // With VMs disabled the default offers no VM.
    await page.reload();
    const fresh = (await openSettings(page, 'live')).getByRole('region', { name: 'Execution and verification' });
    await fresh.getByRole('switch', { name: 'Allow isolated VM verification' }).click();
    await fresh.getByRole('combobox', { name: 'Default for repositories' }).click();
    await expect(page.getByRole('option', { name: 'Isolated VM' })).toHaveCount(0);
    await page.keyboard.press('Escape');
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  });
}

// #1024: the mutation guard mode is saved with the policy's revision, audited, and survives reload.
test('Live verification policy saves the mutation guard mode', async ({ page }) => {
  const section = (await openSettings(page, 'live')).getByRole('region', { name: 'Execution and verification' });
  const mode = section.getByRole('combobox', { name: 'Mutation guard' });
  await expect(mode).toHaveValue('Off');
  await mode.click();
  await page.getByRole('option', { name: 'Required' }).click();
  await section.getByRole('button', { name: 'Save verification policy' }).click();
  await expect(section.getByRole('status')).toContainText('Verification policy saved');
  expect((await readPolicy(page)).settings).toMatchObject({ mutation_guard: 'required' });
  await page.reload();
  const reloaded = (await openSettings(page, 'live')).getByRole('region', { name: 'Execution and verification' });
  await expect(reloaded.getByRole('combobox', { name: 'Mutation guard' })).toHaveValue('Required');
  await reloaded.getByText('Changes', { exact: true }).click();
  await expect(reloaded.locator('.verification-settings-history')).toContainText('mutation guard required');
  await reloaded.screenshot({ path: test.info().outputPath('mutation-guard.png') });
});

test('Mock verification policy never calls the control plane', async ({ page }) => {
  const calls: string[] = [];
  page.on('request', (request) => { if (request.url().includes('/api/v1/verification-settings')) calls.push(request.method()); });
  const card = await openSettings(page, 'mock');
  await expect(card).toContainText('Mock mode: the verification policy is read and changed in Live mode only.');
  expect(calls).toEqual([]);
});

// #873: a product default is saved with the policy and survives reload.
test('Live verification policy saves a product default', async ({ page }) => {
  await page.goto('/?mode=live#settings');
  const productName = await page.evaluate(async () => {
    const name = `zz Verified product ${Date.now()}`;
    const response = await fetch('/api/v1/products', { method: 'POST', headers: { 'Content-Type': 'application/json' },
      // No repositories: other specs share this control plane and expect their own products for them.
      body: JSON.stringify({ name, description: '', repository_ids: [] }) });
    if (!response.ok) throw new Error(`create product: HTTP ${response.status}`);
    return name;
  });
  // The same URL is only a hash navigation; reload so the page reads the product created above.
  await page.reload();
  const section = (await openSettings(page, 'live')).getByRole('region', { name: 'Execution and verification' });
  await section.getByText(/^Product defaults/).click();
  const select = section.getByRole('combobox', { name: `Verification default for ${productName}` });
  await select.click();
  await page.getByRole('option', { name: 'Host, confined' }).click();
  await section.getByRole('button', { name: 'Save verification policy' }).click();
  await expect(section.getByRole('status')).toContainText('Verification policy saved');
  await page.reload();
  const reloaded = (await openSettings(page, 'live')).getByRole('region', { name: 'Execution and verification' });
  await reloaded.getByText(/^Product defaults/).click();
  await expect(reloaded.getByRole('combobox', { name: `Verification default for ${productName}` })).toHaveValue('Host, confined');
});

// #873: before any run, each repository shows what the saved policy resolves to on its worker, and the refusal a new
// run would get there. Stubbed, so nothing is written to the shared control plane.
for (const viewport of [{ name: 'desktop', width: 1672, height: 941 }, { name: 'mobile', width: 390, height: 844 }]) {
  test(`Live verification shows each repository's effective policy and refusal (${viewport.name})`, async ({ page }) => {
    const project = (id: string, remote: string) => ({ id, name: remote.split('/').pop(), branch: 'main', git_remote: remote,
      worker_id: 'w'.repeat(32), worker_name: 'studio-mac', last_seen: '2026-12-12T09:00:00Z', worker_status: 'online' });
    await page.route('**/api/v1/**', (route) => route.fulfill({ json: [] }));
    await page.route('**/api/v1/auth/session', (route) => route.fulfill({ json: { authenticated: true, local: true, login: 'E2E' } }));
    await page.route('**/api/v1/projects', (route) => route.fulfill({ json: [project('a'.repeat(32), 'github.com/acme/api'),
      project('b'.repeat(32), 'github.com/acme/listener-service-with-a-long-repository-name')] }));
    await page.route('**/api/v1/verification-settings', (route) => route.fulfill({ json: {
      can_edit: true,
      settings: { revision: 4, vm_enabled: true, default_preference: 'auto', repositories: { ['b'.repeat(32)]: 'isolated_vm' } },
      effective: [
        { project_id: 'a'.repeat(32), worker_name: 'studio-mac', preference: 'auto', reason: 'organization default auto' },
        { project_id: 'b'.repeat(32), worker_name: 'studio-mac', preference: 'isolated_vm', reason: 'repository isolated_vm',
          refusal: 'Refused before dispatch: the verification policy requires isolated_vm (repository isolated_vm), but ' +
            'worker studio-mac can verify this repository only in: host_confined.' },
      ] } }));
    await page.setViewportSize(viewport);
    const section = (await openSettings(page, 'live')).getByRole('region', { name: 'Execution and verification' });
    const repositories = section.getByRole('list', { name: 'Repository verification' });
    await expect(repositories).toContainText('Saved policy on studio-mac: Automatic (organization default auto)');
    // A would-be refusal is a visible label, not an alert: rows are state, not events to announce on load.
    await expect(repositories.getByRole('alert')).toHaveCount(0);
    const refusal = repositories.getByText(/^Refused · /);
    await expect(refusal).toHaveCount(1);
    await expect(refusal).toContainText('Saved policy on studio-mac: Isolated VM (repository isolated_vm)');
    await expect(refusal).toContainText('can verify this repository only in: host_confined');
    await section.screenshot({ path: test.info().outputPath(`effective-${viewport.name}.png`) });
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  });
}
