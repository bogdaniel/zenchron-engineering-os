import { expect, test } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;

test('toggling and editing an agent preserves instruction packs and context policy (#948)', async ({ page }) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto(`http://127.0.0.1:${dashboardPort}/?mode=live#agents`);

  const seeded = await page.evaluate(async (suffix) => {
    const post = async (path: string, body: unknown) => {
      const response = await fetch(path, {
        method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body),
      });
      if (!response.ok) throw new Error(`${path}: HTTP ${response.status} ${await response.text()}`);
      return response.json();
    };
    const pack = await post('/api/v1/instruction-packs', {
      name: `go-rules-${suffix}`, content: 'Always run go vet.',
    }) as { id: string };
    const policy = await post('/api/v1/context-policies', {
      name: `tight-context-${suffix}`, exclude: ['upstream_handoffs'],
    }) as { id: string };
    const agent = await post('/api/v1/agents', {
      name: `Bound Agent ${suffix}`,
      description: 'Initial description',
      provider: 'codex-cli',
      model: 'gpt-5.4',
      status: 'active',
      system_prompt: 'Review carefully.',
      goal_prompt: 'Find real defects.',
      tools: ['git.read'],
      instruction_pack_ids: [pack.id],
      context_policy_id: policy.id,
    }) as { id: string; name: string };
    return { packID: pack.id, policyID: policy.id, agentID: agent.id, agentName: agent.name };
  }, String(Date.now()));

  await page.reload();
  await page.getByRole('button', { name: new RegExp(seeded.agentName) }).first().click();

  // Disable via the header action button; assert PUT carries both bindings intact.
  const disablePut = page.waitForResponse((response) =>
    response.request().method() === 'PUT' && response.url().endsWith(`/api/v1/agents/${seeded.agentID}`));
  await page.getByRole('button', { name: 'Disable', exact: true }).click();
  const disableResp = await disablePut;
  expect(disableResp.status()).toBe(200);
  const disablePayload = disableResp.request().postDataJSON() as {
    status: string; instruction_pack_ids?: string[]; context_policy_id?: string;
  };
  expect(disablePayload.status).toBe('disabled');
  expect(disablePayload.instruction_pack_ids).toEqual([seeded.packID]);
  expect(disablePayload.context_policy_id).toBe(seeded.policyID);

  // Re-enable via the header action button.
  const enablePut = page.waitForResponse((response) =>
    response.request().method() === 'PUT' && response.url().endsWith(`/api/v1/agents/${seeded.agentID}`));
  await page.getByRole('button', { name: 'Enable', exact: true }).click();
  const enableResp = await enablePut;
  expect(enableResp.status()).toBe(200);
  const enablePayload = enableResp.request().postDataJSON() as {
    status: string; instruction_pack_ids?: string[]; context_policy_id?: string;
  };
  expect(enablePayload.status).toBe('active');
  expect(enablePayload.instruction_pack_ids).toEqual([seeded.packID]);
  expect(enablePayload.context_policy_id).toBe(seeded.policyID);
  await expect(page.getByRole('button', { name: 'Disable', exact: true })).toBeEnabled();

  // Edit description only and save; both bindings must remain intact in the saved profile.
  await page.getByRole('button', { name: 'More agent actions' }).click();
  await page.getByRole('menuitem', { name: 'Edit profile' }).click();
  await page.getByRole('textbox', { name: 'Description' }).fill('Description updated from dashboard');
  const editPut = page.waitForResponse((response) =>
    response.request().method() === 'PUT' && response.url().endsWith(`/api/v1/agents/${seeded.agentID}`));
  await page.getByRole('button', { name: 'Save profile' }).click();
  const editResp = await editPut;
  expect(editResp.status()).toBe(200);
  const saved = await editResp.json() as {
    description: string; instruction_pack_ids?: string[]; context_policy_id?: string;
  };
  expect(saved.description).toBe('Description updated from dashboard');
  expect(saved.instruction_pack_ids).toEqual([seeded.packID]);
  expect(saved.context_policy_id).toBe(seeded.policyID);
});
