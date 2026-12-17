import { expect, test } from '@playwright/test';

const dashboardPort = Number((globalThis as typeof globalThis & {
  process?: { env?: Record<string, string | undefined> };
}).process?.env?.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;

test('saving and validating a workflow in Workflow Builder preserves producer path ownership (#949)', async ({ page }) => {
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto(`http://127.0.0.1:${dashboardPort}/?mode=live#workflows`);

  const seeded = await page.evaluate(async (suffix) => {
    const send = async (method: string, path: string, body: unknown) => {
      const response = await fetch(path, {
        method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body),
      });
      if (!response.ok) throw new Error(`${method} ${path}: HTTP ${response.status} ${await response.text()}`);
      return response.json();
    };
    const producer = await send('POST', '/api/v1/agents', {
      name: `Producer ${suffix}`, description: 'Implements features', provider: 'codex-cli', model: 'gpt-5.4',
      status: 'active', system_prompt: 'Write clean code.', goal_prompt: 'Implement changes.',
      tools: ['code.write', 'git.read', 'tests.run'],
    }) as { id: string };
    const reviewer = await send('POST', '/api/v1/agents', {
      name: `Reviewer ${suffix}`, description: 'Reviews diffs', provider: 'claude-code', model: 'claude-sonnet-4-6',
      status: 'active', system_prompt: 'Review diffs.', goal_prompt: 'Find defects.',
      tools: ['git.read', 'git.diff'],
    }) as { id: string };
    const created = await send('POST', '/api/v1/workflows', {
      name: `Parallel Producers ${suffix}`, description: 'Before edit', scope: 'engineering',
    }) as { id: string; name: string };
    const graph = {
      name: created.name,
      description: 'Before edit',
      status: 'active',
      nodes: [
        { id: 'trigger', type: 'trigger', position: { x: 0, y: 100 }, data: { label: 'Trigger', description: 'Start' } },
        { id: 'prod-api', type: 'agent-task', position: { x: 240, y: 20 }, data: {
          label: 'API Producer', description: 'Build API', agent_id: producer.id, owns: ['api/'],
        } },
        { id: 'prod-ui', type: 'agent-task', position: { x: 240, y: 180 }, data: {
          label: 'UI Producer', description: 'Build UI', agent_id: producer.id, owns: ['ui/'],
        } },
        { id: 'rev-api', type: 'code-reviewer', position: { x: 480, y: 20 }, data: {
          label: 'Review API', description: 'Check API', agent_id: reviewer.id,
        } },
        { id: 'rev-ui', type: 'code-reviewer', position: { x: 480, y: 180 }, data: {
          label: 'Review UI', description: 'Check UI', agent_id: reviewer.id,
        } },
        { id: 'integrate', type: 'integrate', position: { x: 720, y: 100 }, data: {
          label: 'Integrate', description: 'Combine branches',
        } },
        { id: 'rev-final', type: 'code-reviewer', position: { x: 960, y: 100 }, data: {
          label: 'Final Review', description: 'Check integrated diff', agent_id: reviewer.id,
        } },
      ],
      edges: [
        { id: 'e1', source: 'trigger', target: 'prod-api', label: '' },
        { id: 'e2', source: 'trigger', target: 'prod-ui', label: '' },
        { id: 'e3', source: 'prod-api', target: 'rev-api', label: '' },
        { id: 'e4', source: 'prod-ui', target: 'rev-ui', label: '' },
        { id: 'e5', source: 'rev-api', target: 'integrate', label: '' },
        { id: 'e6', source: 'rev-ui', target: 'integrate', label: '' },
        { id: 'e7', source: 'integrate', target: 'rev-final', label: '' },
      ],
    };
    const saved = await send('PUT', `/api/v1/workflows/${created.id}`, graph) as { id: string; name: string; version: number };
    return saved;
  }, String(Date.now()));

  await page.reload();
  await page.getByRole('button', { name: 'Workflow menu' }).click();
  await page.getByRole('menuitem', { name: seeded.name }).click();

  // Make an unrelated description edit on the selected node and save.
  await page.getByRole('textbox', { name: 'Description' }).fill('After unrelated description edit');
  const saveRespPromise = page.waitForResponse((response) =>
    response.request().method() === 'PUT' && response.url().endsWith(`/api/v1/workflows/${seeded.id}`));
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  const saveResp = await saveRespPromise;
  expect(saveResp.status()).toBe(200);
  const afterSave = await saveResp.json() as {
    nodes: { id: string; data: { description: string; owns?: string[] } }[];
  };
  expect(afterSave.nodes.find((n) => n.id === 'prod-api')?.data.owns).toEqual(['api/']);
  expect(afterSave.nodes.find((n) => n.id === 'prod-ui')?.data.owns).toEqual(['ui/']);

  // Reload and click Validate to prove compiled workflow still passes concurrent producer ownership checks.
  await page.reload();
  await page.getByRole('button', { name: 'Workflow menu' }).click();
  await page.getByRole('menuitem', { name: seeded.name }).click();
  const validatePromise = page.waitForResponse((response) =>
    response.request().method() === 'POST' && response.url().endsWith(`/api/v1/workflows/${seeded.id}/validate`));
  await page.getByRole('button', { name: 'Validate', exact: true }).click();
  const validateResp = await validatePromise;
  expect(validateResp.status()).toBe(200);
  const validation = await validateResp.json() as { problems: string[] };
  expect(validation.problems).toEqual([]);
});
