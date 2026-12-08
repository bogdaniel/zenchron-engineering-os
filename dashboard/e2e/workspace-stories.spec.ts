import { expect, test } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;

// Runs against the isolated E2E control plane, so stories are really persisted and reread.
test('Live Product Workspace records a client story with an answered question', async ({ page }) => {
  await page.goto('/?mode=live#workspace');
  const product = await page.evaluate(async (name) => {
    const response = await fetch('/api/v1/products', { method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name, repository_ids: [] }) });
    if (response.status !== 201) throw new Error(`create product: HTTP ${response.status}`);
    return await response.json() as { id: string };
  }, `Story shop ${Date.now()}`);

  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto(`/?mode=live&product=${product.id}#workspace`);
  await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Stories' }).click();
  await expect(page.getByText('No stories yet. Start one to record a client conversation.')).toBeVisible();

  await page.getByRole('textbox', { name: 'New story title' }).fill('Client kickoff');
  await page.getByRole('button', { name: 'Create story' }).click();
  const story = page.getByRole('region', { name: 'Story Client kickoff' });
  await expect(story).toContainText('No entries yet');

  const original = 'Branded shop, ten payment methods, courier cost calculation.';
  await story.getByRole('textbox', { name: 'Entry text' }).fill(original);
  await story.getByRole('button', { name: 'Add entry' }).click();
  await expect(story.getByRole('list', { name: 'Entries in Client kickoff' })).toContainText(original);

  await story.getByRole('combobox', { name: 'Entry type' }).click();
  await page.getByRole('option', { name: 'Question' }).click();
  await story.getByRole('textbox', { name: 'Entry text' }).fill('Which payment methods are required?');
  await story.getByRole('button', { name: 'Add entry' }).click();

  await story.getByRole('combobox', { name: 'Entry type' }).click();
  await page.getByRole('option', { name: 'Answer' }).click();
  await story.getByRole('combobox', { name: 'Answers question' }).click();
  await page.getByRole('option', { name: 'Which payment methods are required?' }).click();
  await story.getByRole('textbox', { name: 'Entry text' }).fill('Cards, PayPal and bank transfer first.');
  await story.getByRole('button', { name: 'Add entry' }).click();
  await expect(story).toContainText('Answers: Which payment methods are required?');

  await page.reload();
  await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Stories' }).click();
  const entries = page.getByRole('list', { name: 'Entries in Client kickoff' }).getByRole('listitem');
  await expect(entries).toHaveCount(3);
  await expect(entries.first()).toContainText(original);

  await page.setViewportSize({ width: 390, height: 844 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
});

test('Live Stories search matches a title or entry text through the control plane', async ({ page }) => {
  await page.goto('/?mode=live#workspace');
  const product = await page.evaluate(async (name) => {
    const post = async (path: string, body: unknown) => {
      const response = await fetch(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
      if (response.status !== 201) throw new Error(`${path}: HTTP ${response.status}`);
      return await response.json() as { id: string };
    };
    const created = await post('/api/v1/products', { name, repository_ids: [] });
    await post(`/api/v1/products/${created.id}/stories`, { title: 'Client kickoff' });
    const payments = await post(`/api/v1/products/${created.id}/stories`, { title: 'Payments' });
    await post(`/api/v1/stories/${payments.id}/entries`, { kind: 'note', text: 'Courier cost calculation' });
    return created;
  }, `Search shop ${Date.now()}`);

  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto(`/?mode=live&product=${product.id}#workspace`);
  await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Stories' }).click();
  const stories = page.getByRole('list', { name: 'Stories' }).getByRole('listitem');
  await expect(stories).toHaveCount(2);
  const searched = page.waitForRequest((request) => request.url().includes('/stories?q=courier'));
  await page.getByRole('searchbox', { name: 'Search stories' }).fill('courier');
  await searched;
  await expect(stories).toHaveCount(1);
  await expect(stories.first()).toContainText('Payments');
  await page.getByRole('searchbox', { name: 'Search stories' }).fill('refund');
  await expect(page.getByText('No stories match this search.')).toBeVisible();
  await page.getByRole('searchbox', { name: 'Search stories' }).fill('');
  await expect(stories).toHaveCount(2);
});

test('Live story discovery runs on a real worker and only a person confirms its requirement', async ({ page }, testInfo) => {
  test.setTimeout(120_000);
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#workspace');
  // The isolated worker runs the fake Codex CLI, which answers discovery with one requirement citing the first
  // conversation entry. This proves the pipeline, not a model's extraction quality.
  const productID = await page.evaluate(async (suffix) => {
    const post = async (path: string, body: unknown) => {
      const response = await fetch(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
      if (response.status !== 201) throw new Error(`${path}: HTTP ${response.status}`);
      return response.json();
    };
    await post('/api/v1/agents', { name: `Story reader ${suffix}`, provider: 'codex-cli', model: 'default', tools: ['git.read'],
      system_prompt: 'Read only.', goal_prompt: 'Extract requirements.' });
    const projects = await fetch('/api/v1/projects').then((response) => response.json());
    const product = await post('/api/v1/products', { name: `Discovery shop ${suffix}`, description: '',
      repository_ids: projects.map((project: { id: string }) => project.id) });
    return product.id as string;
  }, String(Date.now()));
  await page.goto(`/?mode=live&product=${productID}#workspace`);
  await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Stories' }).click();
  await page.getByRole('textbox', { name: 'New story title' }).fill('E-commerce kickoff');
  await page.getByRole('button', { name: 'Create story' }).click();
  const story = page.getByRole('region', { name: 'Story E-commerce kickoff' });
  await story.getByRole('textbox', { name: 'Entry text' }).fill('We need ten payment methods and courier cost calculation.');
  await story.getByRole('button', { name: 'Add entry' }).click();

  const requirements = page.getByRole('region', { name: 'Requirements of E-commerce kickoff' });
  await requirements.getByRole('combobox', { name: 'Discovery agent (read-only)' }).click();
  await page.getByRole('option', { name: /Story reader/ }).click();
  await requirements.getByRole('combobox', { name: 'Product checkout' }).click();
  await page.getByRole('listbox').getByRole('option').first().click();
  await requirements.getByRole('button', { name: 'Run AI discovery' }).click();

  await expect(requirements.getByRole('paragraph').filter({ hasText: 'Support ten payment methods' })).toBeVisible({ timeout: 90_000 });
  await expect(requirements.getByText('proposed', { exact: true })).toBeVisible();
  await expect(story.getByRole('list', { name: 'Entries in E-commerce kickoff' })).toContainText('Which ten payment methods?');
  await requirements.getByRole('button', { name: 'Confirm requirement: Support ten payment methods' }).click();
  await expect(requirements.getByText('confirmed', { exact: true })).toBeVisible();
  await expect(requirements).toContainText('Proposed by AI (Story reader');
  await expect(requirements).toContainText('confirmed by local');
  await expect(requirements.getByRole('button', { name: /Confirm requirement/ })).toHaveCount(0);
  await page.screenshot({ path: testInfo.outputPath('story-discovery-desktop.png'), fullPage: true });
  await page.setViewportSize({ width: 390, height: 844 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  await page.screenshot({ path: testInfo.outputPath('story-discovery-mobile.png'), fullPage: true });
});

test('Live discovery waits for a person decision and resumes with the answer', async ({ page }, testInfo) => {
  test.setTimeout(120_000);
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#workspace');
  // The fake Codex CLI asks for a decision when the story says so, and proposes a requirement once the resumed
  // pass carries the person's answer.
  const productID = await page.evaluate(async (suffix) => {
    const post = async (path: string, body: unknown) => {
      const response = await fetch(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
      if (response.status !== 201) throw new Error(`${path}: HTTP ${response.status}`);
      return response.json();
    };
    await post('/api/v1/agents', { name: `Decision reader ${suffix}`, provider: 'codex-cli', model: 'default', tools: ['git.read'],
      system_prompt: 'Read only.', goal_prompt: 'Extract requirements.' });
    const projects = await fetch('/api/v1/projects').then((response) => response.json());
    const product = await post('/api/v1/products', { name: `Decision shop ${suffix}`, description: '',
      repository_ids: projects.map((project: { id: string }) => project.id) });
    return product.id as string;
  }, String(Date.now()));
  await page.goto(`/?mode=live&product=${productID}#workspace`);
  await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Stories' }).click();
  await page.getByRole('textbox', { name: 'New story title' }).fill('Shipping kickoff');
  await page.getByRole('button', { name: 'Create story' }).click();
  const story = page.getByRole('region', { name: 'Story Shipping kickoff' });
  await story.getByRole('textbox', { name: 'Entry text' }).fill('E2E: ask for a decision. We ship somewhere.');
  await story.getByRole('button', { name: 'Add entry' }).click();

  const requirements = page.getByRole('region', { name: 'Requirements of Shipping kickoff' });
  await requirements.getByRole('combobox', { name: 'Discovery agent (read-only)' }).click();
  await page.getByRole('option', { name: /Decision reader/ }).click();
  await requirements.getByRole('combobox', { name: 'Product checkout' }).click();
  await page.getByRole('listbox').getByRole('option').first().click();
  await requirements.getByRole('button', { name: 'Run AI discovery' }).click();

  const decision = requirements.getByRole('group', { name: 'Decision needed: E2E: which shipping region?' });
  await expect(decision).toBeVisible({ timeout: 90_000 });
  await expect(requirements.getByText('waiting for decision', { exact: true })).toBeVisible();
  await expect(requirements.getByRole('button', { name: 'Waiting for your decision' })).toBeDisabled();
  await expect(decision.getByRole('button', { name: 'Worldwide' })).toBeVisible();
  await page.screenshot({ path: testInfo.outputPath('story-decision-desktop.png'), fullPage: true });
  await page.setViewportSize({ width: 390, height: 844 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  await page.screenshot({ path: testInfo.outputPath('story-decision-mobile.png'), fullPage: true });
  await page.setViewportSize({ width: 1672, height: 941 });

  await decision.getByRole('button', { name: 'EU only' }).click();
  await expect(requirements).toContainText('decided by local: EU only');
  await expect(story.getByRole('list', { name: 'Entries in Shipping kickoff' })).toContainText('Decision: EU only');
  await expect(requirements.getByRole('paragraph').filter({ hasText: 'Support ten payment methods' })).toBeVisible({ timeout: 90_000 });
  await expect(requirements.getByRole('group', { name: /Decision needed/ })).toHaveCount(0);
});

test('Live proposals split, merge and approve into a traceable Objective', async ({ page }, testInfo) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#workspace');
  const productID = await page.evaluate(async (suffix) => {
    const send = async (path: string, body: unknown, method = 'POST') => {
      const response = await fetch(path, { method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
      if (!response.ok) throw new Error(`${path}: HTTP ${response.status} ${await response.text()}`);
      return response.json();
    };
    const product = await send('/api/v1/products', { name: `Proposal shop ${suffix}`, description: '', repository_ids: [] });
    const story = await send(`/api/v1/products/${product.id}/stories`, { title: 'Checkout scope' });
    const entry = (await send(`/api/v1/stories/${story.id}/entries`, { kind: 'conversation',
      text: 'Cards and PayPal at checkout; courier rates per order.' })).entries[0].id;
    for (const statement of ['Accept cards and PayPal', 'Quote courier rates per order']) {
      const saved = await send(`/api/v1/stories/${story.id}/requirements`, { kind: 'functional', statement, sources: [entry] });
      const added = saved.requirements[saved.requirements.length - 1];
      await send(`/api/v1/stories/${story.id}/requirements/${added.id}`, { status: 'confirmed', expected_revision: 1 }, 'PATCH');
    }
    return product.id as string;
  }, String(Date.now()));
  await page.goto(`/?mode=live&product=${productID}#workspace`);
  await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Stories' }).click();
  const proposals = page.getByRole('region', { name: 'Objective proposals of Checkout scope' });

  await proposals.getByRole('textbox', { name: 'Proposal title' }).fill('Checkout');
  await proposals.getByRole('combobox', { name: 'Delivers confirmed requirements' }).click();
  await page.getByRole('option', { name: 'Accept cards and PayPal' }).click();
  await page.getByRole('option', { name: 'Quote courier rates per order' }).click();
  await page.keyboard.press('Escape');
  await proposals.getByRole('button', { name: 'Propose' }).click();
  await expect(proposals.getByRole('list', { name: 'Requirements delivered by Checkout' }).getByRole('listitem')).toHaveCount(2);

  await proposals.getByRole('combobox', { name: 'Requirements to split from Checkout' }).click();
  await page.getByRole('option', { name: 'Quote courier rates per order' }).click();
  await page.keyboard.press('Escape');
  await proposals.getByRole('button', { name: 'Split proposal: Checkout' }).click();
  await expect(proposals.getByRole('list', { name: 'Requirements delivered by Checkout (split)' })).toContainText('Quote courier rates');
  await expect(proposals.getByRole('list', { name: 'Requirements delivered by Checkout', exact: true }).getByRole('listitem')).toHaveCount(1);

  await proposals.getByRole('combobox', { name: 'Merge Checkout (split) into' }).click();
  await page.getByRole('option', { name: 'Checkout', exact: true }).click();
  await proposals.getByRole('button', { name: 'Merge proposal: Checkout (split)' }).click();
  await expect(proposals.getByText('merged', { exact: true })).toBeVisible();
  await expect(proposals.getByRole('list', { name: 'Requirements delivered by Checkout', exact: true }).getByRole('listitem')).toHaveCount(2);

  await proposals.getByRole('radio', { name: 'Create new item' }).check();
  await proposals.getByRole('button', { name: 'Approve proposal: Checkout (Create new Objective)' }).click();
  await expect(proposals.getByText('approved', { exact: true })).toBeVisible();
  await page.screenshot({ path: testInfo.outputPath('story-proposals-desktop.png'), fullPage: true });
  await proposals.getByRole('link', { name: 'Open the approved objective' }).click();
  await page.getByRole('tab', { name: 'Structure', exact: true }).click();
  const structure = page.getByRole('region', { name: 'Structure' });
  await expect(structure).toContainText('Requirements (2)');
  await expect(structure).toContainText('Delivers 2 confirmed story requirements');
});

// #622: an agent's pending wording of a confirmed requirement does not take it out of the proposal form.
test('Live proposal form keeps a confirmed requirement while an agent revision is pending', async ({ page }) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#workspace');
  const productID = await page.evaluate(async (suffix) => {
    const send = async (path: string, body: unknown, method = 'POST') => {
      const response = await fetch(path, { method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
      if (!response.ok) throw new Error(`${path}: HTTP ${response.status} ${await response.text()}`);
      return response.json();
    };
    const product = await send('/api/v1/products', { name: `Pending revision shop ${suffix}`, description: '', repository_ids: [] });
    const story = await send(`/api/v1/products/${product.id}/stories`, { title: 'Shipping scope' });
    const entry = (await send(`/api/v1/stories/${story.id}/entries`, { kind: 'conversation', text: 'We ship within the EU.' })).entries[0].id;
    const saved = await send(`/api/v1/stories/${story.id}/requirements`,
      { kind: 'functional', statement: 'Orders ship within the EU', sources: [entry] });
    await send(`/api/v1/stories/${story.id}/requirements/${saved.requirements[0].id}`, { status: 'confirmed', expected_revision: 1 }, 'PATCH');
    return product.id as string;
  }, String(Date.now()));
  // The real response, with a follow-up discovery pass's pending wording appended; effective_revision is the server's.
  const stories = await page.evaluate(async (id) => (await fetch(`/api/v1/products/${id}/stories`)).json(), productID);
  const requirement = stories[0].requirements[0];
  expect(requirement.effective_revision).toBe(2);
  requirement.revisions.push({ revision: 3, statement: 'Orders ship within the EU and the UK', acceptance_criteria: [],
    status: 'proposed', by: 'agent:Analyst', at: new Date().toISOString() });
  await page.route(`**/api/v1/products/${productID}/stories`, (route) => route.fulfill({ json: stories }));
  await page.goto(`/?mode=live&product=${productID}#workspace`);
  await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Stories' }).click();

  const requirements = page.getByRole('region', { name: 'Requirements of Shipping scope' });
  // #631: the header names the revision in force; the pending status shows only in its own block.
  await expect(requirements.getByText('confirmed', { exact: true })).toBeVisible();
  await expect(requirements.getByText('proposed', { exact: true })).toHaveCount(0);
  // #631: the confirmed revision in force stays beside the pending one, each with its revision, wording and authority.
  const inForce = requirements.getByRole('region', { name: 'Revision 2, in force' });
  await expect(inForce).toContainText('In force · revision 2 · confirmed by');
  await expect(inForce.getByText('Orders ship within the EU', { exact: true })).toBeVisible();
  const pending = requirements.getByRole('region', { name: 'Revision 3, proposed, not in force' });
  await expect(pending).toContainText('Proposed, not in force · revision 3 · proposed by AI (Analyst)');
  await expect(pending.getByText('Orders ship within the EU and the UK', { exact: true })).toBeVisible();
  const proposals = page.getByRole('region', { name: 'Objective proposals of Shipping scope' });
  await proposals.getByRole('combobox', { name: 'Delivers confirmed requirements' }).click();
  await expect(page.getByRole('option', { name: 'Orders ship within the EU and the UK' })).toHaveCount(0);
  await page.getByRole('option', { name: 'Orders ship within the EU', exact: true }).click();
  await page.keyboard.press('Escape');
  await proposals.getByRole('textbox', { name: 'Proposal title' }).fill('Shipping');
  await expect(proposals.getByRole('button', { name: 'Propose' })).toBeEnabled();
});

// #631 owner review: a proposal whose requirement has wording pending beside the confirmed one cannot be approved,
// and on phones its actions wrap with each select on its own line.
test('Live proposal approval waits for a pending requirement revision at 390', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto('/?mode=live#workspace');
  const productID = await page.evaluate(async (suffix) => {
    const send = async (path: string, body: unknown, method = 'POST') => {
      const response = await fetch(path, { method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
      if (!response.ok) throw new Error(`${path}: HTTP ${response.status} ${await response.text()}`);
      return response.json();
    };
    const product = await send('/api/v1/products', { name: `Pending approval shop ${suffix}`, description: '', repository_ids: [] });
    const story = await send(`/api/v1/products/${product.id}/stories`, { title: 'Payments scope' });
    const entry = (await send(`/api/v1/stories/${story.id}/entries`, { kind: 'conversation', text: 'Cards at checkout.' })).entries[0].id;
    const path = `/api/v1/stories/${story.id}/requirements`;
    await send(path, { kind: 'functional', statement: 'Accept cards at checkout', sources: [entry] });
    const saved = await send(path, { kind: 'functional', statement: 'Checkout responds within 2 seconds', sources: [entry] });
    for (const requirement of saved.requirements) {
      await send(`${path}/${requirement.id}`, { status: 'confirmed', expected_revision: 1 }, 'PATCH');
    }
    const proposals = `/api/v1/stories/${story.id}/proposals`;
    await send(proposals, { title: 'Checkout payments', requirement_ids: [saved.requirements[0].id] });
    await send(proposals, { title: 'Performance budget', requirement_ids: [saved.requirements[1].id] });
    return product.id as string;
  }, String(Date.now()));
  const stories = await page.evaluate(async (id) => (await fetch(`/api/v1/products/${id}/stories`)).json(), productID);
  stories[0].requirements[0].revisions.push({ revision: 3, statement: 'Accept cards and bank transfer at checkout',
    acceptance_criteria: [], status: 'conflicting', by: 'agent:Analyst', at: new Date().toISOString() });
  await page.route(`**/api/v1/products/${productID}/stories`, (route) => route.fulfill({ json: stories }));
  await page.goto(`/?mode=live&product=${productID}#workspace`);
  await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Stories' }).click();
  await page.getByRole('list', { name: 'Stories' }).getByRole('button').first().click();

  const proposals = page.getByRole('region', { name: 'Objective proposals of Payments scope' });
  const blockedApprove = proposals.getByRole('button', { name: 'Approve proposal: Checkout payments' });
  await expect(blockedApprove).toBeDisabled();
  const blockedReason = 'Approval waits for “Accept cards at checkout”: confirm or reject its pending revision, '
    + 'or remove it from this proposal.';
  await expect(proposals.getByRole('status').filter({ hasText: blockedReason })).toBeVisible();
  await expect(blockedApprove).toHaveAccessibleDescription(blockedReason);
  await proposals.getByRole('radiogroup', { name: 'Approve Performance budget as' }).getByRole('radio', { name: 'Create new item' }).check();
  await expect(proposals.getByRole('button', { name: 'Approve proposal: Performance budget' })).toBeEnabled();
  const merge = await proposals.getByLabel('Merge Checkout payments into').boundingBox();
  const card = await proposals.getByRole('listitem').filter({ hasText: 'Approval waits' }).boundingBox();
  expect(merge!.width).toBeGreaterThan(card!.width - 40);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
});

test('a delegated proposal names the agent and the delegation', async ({ page }) => {
  await page.goto('/?mode=live#workspace');
  const productID = await page.evaluate(async (suffix) => {
    const send = async (path: string, body: unknown, method = 'POST') => {
      const response = await fetch(path, { method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
      if (!response.ok) throw new Error(`${path}: HTTP ${response.status} ${await response.text()}`);
      return response.json();
    };
    const product = await send('/api/v1/products', { name: `Delegated shop ${suffix}`, description: '', repository_ids: [] });
    const story = await send(`/api/v1/products/${product.id}/stories`, { title: 'Delegated scope' });
    const entry = (await send(`/api/v1/stories/${story.id}/entries`, { kind: 'conversation', text: 'Gift cards.' })).entries[0].id;
    const saved = await send(`/api/v1/stories/${story.id}/requirements`, { kind: 'functional', statement: 'Gift cards', sources: [entry] });
    const requirement = saved.requirements[0].id;
    await send(`/api/v1/stories/${story.id}/requirements/${requirement}`, { status: 'confirmed', expected_revision: 1 }, 'PATCH');
    await send(`/api/v1/stories/${story.id}/proposals`, { title: 'Gift cards', requirement_ids: [requirement] });
    return product.id as string;
  }, String(Date.now()));
  // A delegation needs a repository this control plane cannot dispatch to here, so the stored actor is set on the read;
  // the API recording delegate:<name> is covered by TestStoryAndWorkItemCreationRecordTheDelegate.
  const stories = await page.evaluate(async (id) => (await fetch(`/api/v1/products/${id}/stories`)).json(), productID);
  expect(stories[0].proposals[0].proposed_by).toBe('local');
  stories[0].proposals[0].proposed_by = 'delegate:Claude Code (agent)';
  await page.route(`**/api/v1/products/${productID}/stories`, (route) => route.fulfill({ json: stories }));
  await page.goto(`/?mode=live&product=${productID}#workspace`);
  await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Stories' }).click();
  const proposals = page.getByRole('region', { name: 'Objective proposals of Delegated scope' });
  await expect(proposals).toContainText('Claude Code (agent) (agent, delegated) · created');
});

test('a second Story adds its requirements to an existing Objective', async ({ page }) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#workspace');
  const productID = await page.evaluate(async (suffix) => {
    const send = async (path: string, body: unknown, method = 'POST') => {
      const response = await fetch(path, { method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
      if (!response.ok) throw new Error(`${path}: HTTP ${response.status} ${await response.text()}`);
      return response.json();
    };
    const product = await send('/api/v1/products', { name: `Shared outcome shop ${suffix}`, description: '', repository_ids: [] });
    const proposalFor = async (title: string, statement: string) => {
      const story = await send(`/api/v1/products/${product.id}/stories`, { title });
      const entry = (await send(`/api/v1/stories/${story.id}/entries`, { kind: 'conversation', text: statement })).entries[0].id;
      const saved = await send(`/api/v1/stories/${story.id}/requirements`, { kind: 'functional', statement, sources: [entry] });
      const requirement = saved.requirements[0].id;
      await send(`/api/v1/stories/${story.id}/requirements/${requirement}`, { status: 'confirmed', expected_revision: 1 }, 'PATCH');
      const proposed = await send(`/api/v1/stories/${story.id}/proposals`, { title: 'Payments', requirement_ids: [requirement] });
      return { story: story.id, proposal: proposed.proposals[0].id };
    };
    const first = await proposalFor('Kickoff', 'Accept card payments');
    await send(`/api/v1/stories/${first.story}/proposals/${first.proposal}/approve`, { expected_revision: 1 });
    await proposalFor('Follow-up call', 'Accept PayPal payments');
    return product.id as string;
  }, String(Date.now()));
  await page.goto(`/?mode=live&product=${productID}#workspace`);
  await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Stories' }).click();
  await page.getByRole('button', { name: /Follow-up call/ }).click();
  const proposals = page.getByRole('region', { name: 'Objective proposals of Follow-up call' });
  await proposals.getByRole('radio', { name: 'Add to existing Objective' }).check();
  await proposals.getByRole('combobox', { name: 'Existing Objective for Payments' }).click();
  await page.getByRole('option', { name: /^Payments · / }).click();
  // Wait for the approval itself (slow CI runners outlast the 5 s assertion while it is in flight).
  const approval = page.waitForResponse((response) => /\/proposals\/[0-9a-f]+\/approve$/.test(new URL(response.url()).pathname)
    && response.request().method() === 'POST');
  await proposals.getByRole('button', { name: 'Approve proposal: Payments' }).click();
  expect((await approval).ok()).toBe(true);
  await expect(proposals.getByText('approved', { exact: true })).toBeVisible();
  await proposals.getByRole('link', { name: 'Open the work item it was added to' }).click();
  await page.getByRole('tab', { name: 'Structure', exact: true }).click();
  await expect(page.getByRole('region', { name: 'Structure' })).toContainText('Requirements (2)');
});

test('Live story uploads a client document and serves it back to the product', async ({ page }) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#workspace');
  const productID = await page.evaluate(async (name) => {
    const response = await fetch('/api/v1/products', { method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name, repository_ids: [] }) });
    return (await response.json()).id as string;
  }, `Upload shop ${Date.now()}`);
  await page.goto(`/?mode=live&product=${productID}#workspace`);
  await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Stories' }).click();
  await page.getByRole('textbox', { name: 'New story title' }).fill('Brief');
  await page.getByRole('button', { name: 'Create story' }).click();
  await page.getByLabel(/Upload a client document/).setInputFiles(
    decodeURIComponent(new URL('./fixture-files/brief.txt', import.meta.url).pathname));
  const link = page.getByRole('link', { name: /Download brief\.txt/ });
  await expect(link).toBeVisible();
  const body = await page.evaluate(async (href) => (await fetch(href)).text(), await link.getAttribute('href') ?? '');
  expect(body).toBe('Ten payment methods and courier rates.');
});


test('Mock Stories show illustrative records with every action disabled and no API calls', async ({ page }) => {
  const requests: string[] = [];
  page.on('request', (request) => { if (/\/api\/v1\/(stories|products\/[^/]+\/(stories|coverage))/.test(request.url())) requests.push(request.url()); });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(`http://127.0.0.1:${dashboardPort}/#workspace`);
  await page.getByRole('navigation', { name: 'Product sections' }).getByRole('button', { name: 'Stories' }).click();
  await expect(page.getByRole('note')).toContainText('Illustrative sample data');
  await expect(page.getByRole('region', { name: 'Requirements coverage' })).toContainText('Accept cards, PayPal and bank transfer at launch');
  await expect(page.getByText('Which payment methods are required at launch?').first()).toBeVisible();
  await expect(page.getByRole('button', { name: 'Create story' })).toBeDisabled();
  await expect(page.getByRole('combobox', { name: 'Discovery agent (read-only)' })).toHaveCount(0);
  // #631: a conflicting rewording is shown beside the confirmed revision in force, never in its place.
  await expect(page.getByRole('region', { name: 'Revision 1, in force' })).toContainText('Accept cards, PayPal and bank transfer at launch');
  await expect(page.getByRole('region', { name: 'Revision 2, conflicting, not in force' }))
    .toContainText('Accept cards, PayPal, bank transfer and Klarna at launch');
  await expect(page.getByRole('list', { name: 'Requirements delivered by Checkout payments' }))
    .toContainText('Accept cards, PayPal and bank transfer at launch · revision 2 conflicting, not in force');
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  expect(requests).toEqual([]);
});
