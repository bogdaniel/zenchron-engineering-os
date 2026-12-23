import { expect, test, type Page } from '@playwright/test';

async function chooseFromWorkflowMenu(page: Page, item: string | RegExp) {
  await page.getByRole('button', { name: 'Workflow menu' }).click();
  await page.getByRole('menuitem', { name: item }).click();
}

const seededWorkflow = 'PR Review & Release Orchestration';
const fixtureOnlyText = ['PR #4827', 'RUN-10428', 'v2.4.0', 'Alex Chen', 'Weekday PR Quality Check', '$0.038'];

async function useLocalSession(page: Page) {
  await page.route('**/api/v1/auth/session', (route) => route.fulfill({
    status: 200, contentType: 'application/json',
    body: JSON.stringify({ authenticated: true, local: true, login: 'Local workspace' }),
  }));
}

test('Live workflow keeps saved node positions when loading the canvas', async ({ page }) => {
  const workflow = {
    id: 'a'.repeat(32), name: 'Arranged workflow', description: 'Preserve the saved canvas layout.',
    status: 'draft', version: 1, updated_at: '2026-11-02T10:00:00Z',
    nodes: [
      { id: 'trigger', type: 'trigger', position: { x: 100, y: 80 }, data: { label: 'Trigger', description: 'Start' } },
      { id: 'planner', type: 'planner', position: { x: 420, y: 180 }, data: { label: 'Planner', description: 'Plan' } },
    ],
    edges: [{ id: 'start-plan', source: 'trigger', target: 'planner', label: '' }],
  };
  await page.route('**/api/v1/**', (route) => route.fulfill({ json: [] }));
  await page.route('**/healthz', (route) => route.fulfill({ json: { status: 'ok' } }));
  await page.route('**/api/v1/workflows', (route) => route.fulfill({ json: [workflow] }));
  await useLocalSession(page);
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/?mode=live#workflows');
  for (const [id, x, y] of [['trigger', 100, 80], ['planner', 420, 180]] as const) {
    await expect.poll(() => page.locator(`.workflow-canvas .react-flow__node[data-id="${id}"]`).evaluate((node) => {
      const match = (node as HTMLElement).style.transform.match(/translate\(([-\d.]+)px,\s*([-\d.]+)px\)/);
      return match ? [Number(match[1]), Number(match[2])] : null;
    })).toEqual([x, y]);
  }
});

test('workflow graph can be edited and saved to the control plane', async ({ page }) => {
  await page.clock.install({ time: new Date('2026-12-03T12:00:00Z') });
  const controlWrites: string[] = [];
  page.on('request', (request) => {
    if (request.method() !== 'GET' && request.url().includes('/api/v1/workflows/')) {
      controlWrites.push(`${request.method()} ${request.url()}`);
    }
  });
  await page.addInitScript(() => {
    if (!crypto.randomUUID) Object.defineProperty(Crypto.prototype, 'randomUUID', {
      value: () => crypto.getRandomValues(new Uint32Array(4)).join('-'),
    });
  });
  await useLocalSession(page);
  await page.route('**/api/v1/workflows**', (route) => {
    const apiURL = new URL(route.request().url());
    apiURL.hostname = '127.0.0.1';
    apiURL.port = '8083';
    return route.fetch({
      url: apiURL.toString(),
      headers: { ...route.request().headers(), host: apiURL.host, origin: apiURL.origin },
    }).then((response) => route.fulfill({ response }));
  });
  await page.setViewportSize({ width: 1672, height: 941 });
  const workflowList = page.waitForResponse((response) => response.url().includes('/api/v1/workflows') &&
    response.request().method() === 'GET');
  await page.goto('/#workflows');
  const workflowResponse = await workflowList;
  expect(workflowResponse.status()).toBe(200);
  expect(await workflowResponse.json()).toEqual(expect.arrayContaining([
    expect.objectContaining({ id: 'pr-review-release', name: seededWorkflow }),
  ]));
  await page.getByRole('button', { name: 'Workflow menu' }).click();
  await page.getByRole('menuitem', { name: seededWorkflow }).click();
  const builderHeading = page.getByRole('heading', { name: /Workflow Builder — PR Review & Release Orchestration/ });
  await expect(builderHeading, `URL: ${page.url()} · workflow page: ${await page.locator('.workflow-page').innerText()}`).toBeVisible();
  expect(await page.locator('.workflow-component-row').first().evaluate((row) => {
    const card = row.querySelector('.workflow-component-add')!.getBoundingClientRect();
    const grip = row.querySelector('.workflow-drag-handle')!.getBoundingClientRect();
    return Math.round(card.width) === Math.round(row.getBoundingClientRect().width) && grip.right <= card.right;
  })).toBe(true);
  await expect(page.locator('.workflow-page-heading .eyebrow')).toContainText('Workflow Builder');
  await expect(page.locator('.workflow-mobile-run-preview')).toBeHidden();
  const titleBox = await page.locator('.workflow-page-heading .page-heading h2').boundingBox();
  const toolbarBox = await page.locator('.workflow-toolbar').boundingBox();
  expect(titleBox?.height).toBeLessThan(30);
  expect(titleBox && toolbarBox && Math.abs(titleBox.y - toolbarBox.y)).toBeLessThan(16);
  await expect(page.locator('.workflow-version')).toHaveText(/^v\d+ \((Draft|Active)\)/);
  const primaryNodes = page.locator([
    '.workflow-canvas .workflow-node.trigger',
    '.workflow-canvas .workflow-node.planner',
    '.workflow-canvas .workflow-node.agent-router',
    '.workflow-canvas .workflow-node.human-approval',
    '.workflow-canvas .workflow-node.merge-gate',
    '.workflow-canvas .workflow-node.publish-report',
  ].join(', '));
  await expect(primaryNodes).toHaveCount(6);
  expect(await primaryNodes.evaluateAll((nodes) => nodes.map((node) => {
    const styles = getComputedStyle(node);
    const { width, height } = styles;
    const bounds = node.getBoundingClientRect();
    const title = node.querySelector('b');
    return {
      width, height, renderedWidth: Math.round(bounds.width), renderedHeight: Math.round(bounds.height),
      titleSize: title && getComputedStyle(title).fontSize,
      titleFits: title !== null && title.getBoundingClientRect().left >= bounds.left + parseFloat(styles.paddingLeft) &&
        title.getBoundingClientRect().right <= bounds.right - parseFloat(styles.paddingRight),
    };
  }))).toEqual(Array.from({ length: 6 }, () => ({
    width: '89px', height: '94px', renderedWidth: 89, renderedHeight: 94, titleSize: '11px', titleFits: true,
  })));
  const compactNodeSizes = await Promise.all(['code-reviewer', 'test-generator', 'coverage-analyzer'].map(async (kind) => {
    const node = page.locator(`.workflow-canvas .workflow-node.${kind}`);
    await expect(node).toBeVisible();
    return node.evaluate((element) => {
      const styles = getComputedStyle(element);
      const bounds = element.getBoundingClientRect();
      const title = element.querySelector('b');
      return {
        width: styles.width,
        height: styles.height,
        renderedWidth: Math.round(bounds.width),
        renderedHeight: Math.round(bounds.height),
        titleFits: title !== null && title.getBoundingClientRect().right <= bounds.right - parseFloat(styles.paddingRight),
      };
    });
  }));
  expect(compactNodeSizes).toEqual([
    { width: '128px', height: '53px', renderedWidth: 128, renderedHeight: 53, titleFits: true },
    { width: '128px', height: '53px', renderedWidth: 128, renderedHeight: 53, titleFits: true },
    { width: '128px', height: '68px', renderedWidth: 128, renderedHeight: 68, titleFits: true },
  ]);
  await page.locator('.workflow-canvas .workflow-node.agent-router').click();
  await expect(page.getByRole('textbox', { name: 'Node Name' })).toHaveValue('Agent Router');
  // The right-aligned "Unavailable" values used to leave stale one-pixel text fringes (fixed with
  // .workflow-unavailable-value); 4 pixels of anti-aliasing noise stay allowed (approved by Bogdan).
  await expect(page).toHaveScreenshot('workflow-live-populated-desktop.png', { animations: 'disabled', maxDiffPixels: 4 });
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page.locator('.workflow-mobile-overview')).toBeVisible();
  await expect(page).toHaveScreenshot('workflow-live-populated-mobile.png', { animations: 'disabled' });
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.getByRole('button', { name: 'Workflow menu' }).click();
  await expect(page.getByRole('menuitem', { name: seededWorkflow })).toHaveAttribute('aria-current', 'true');
  await page.keyboard.press('Escape');
  await page.locator('.workflow-canvas .workflow-node.test-generator').click();
  await expect(page.getByRole('textbox', { name: 'Node Name' })).toHaveValue('Test Generator');
  await expect(page.getByRole('textbox', { name: 'Node Name' })).not.toHaveAttribute('readonly');
  await expect(page.getByRole('textbox', { name: 'Type' })).toHaveValue('Test Generator');
  await expect(page.getByRole('textbox', { name: 'Type' })).toHaveAttribute('readonly', '');
  await expect(page.getByRole('region', { name: 'Basic configuration' })).toBeVisible();
  await expect(page.locator('.workflow-properties .workflow-subheading h3')).toHaveText('Test Generator');
  const settingsTabs = page.getByRole('tablist', { name: 'Component settings' });
  const propertiesTab = settingsTabs.getByRole('tab', { name: 'Properties' });
  await expect(propertiesTab).toHaveAttribute('aria-selected', 'true');
  await expect(propertiesTab).toHaveAttribute('tabindex', '0');
  for (const tab of ['Prompt', 'Variables', 'Advanced']) {
    await expect(settingsTabs.getByRole('tab', { name: tab })).toBeDisabled();
    await expect(settingsTabs.getByRole('tab', { name: tab })).toHaveAttribute('tabindex', '-1');
    await expect(settingsTabs.getByRole('tab', { name: tab })).toHaveAttribute('title',
      'Unavailable · prompts, variables, and advanced settings are not stored by the control plane');
  }
  await propertiesTab.focus();
  await page.keyboard.press('ArrowRight');
  await expect(propertiesTab).toBeFocused();
  await expect(page.getByRole('tabpanel', { name: 'Component settings' })).toContainText(
    'Advanced settings are unavailable for this component.',
  );
  const componentSettings = page.getByRole('tabpanel', { name: 'Component settings' });
  await expect(componentSettings.locator('header')).toHaveText([
    /Routing Parameters\s*Unavailable/, /Budgets & Limits\s*Unavailable/, /Retry Rules\s*Unavailable/, /Execution Conditions\s*Unavailable/,
  ]);
  await expect(page.getByRole('button', { name: 'Add Rule' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toHaveCSS('background-color', 'rgb(21, 21, 35)');
  const runPreview = page.locator('.workflow-run-preview');
  await expect(runPreview.getByRole('status')).toContainText('Execution preview unavailable');
  await expect(runPreview.getByRole('status')).toContainText('9 components and 10 connections');
  await expect(runPreview.getByRole('tab')).toHaveCount(4);
  await expect(runPreview.getByRole('tablist')).not.toContainText('Run Preview');
  for (const tab of await runPreview.getByRole('tab').all()) {
    await expect(tab).toBeDisabled();
    await expect(tab).toHaveAttribute('tabindex', '-1');
  }
  await expect(page.getByRole('switch', { name: 'Simulate Run' })).toBeDisabled();
  await expect(page.getByRole('switch', { name: 'Simulate Run' })).toHaveAttribute('aria-checked', 'false');
  await expect(page.getByRole('region', { name: 'Simulated run timeline' })).toHaveCount(0);
  const executionFlow = page.locator('.workflow-preview-execution-flow');
  await expect(executionFlow).toContainText(/Execution Flow \(v\d+\)/);
  await expect(executionFlow).toContainText('Not run here · Select this workflow in an Objective plan to execute it through WorkGraph');
  for (const text of fixtureOnlyText) await expect(page.locator('.workflow-page')).not.toContainText(text);
  await expect(page.locator('.workflow-component-add').filter({ hasText: 'Trigger' }))
    .toContainText('Start on a pull request or event');
  await expect(page.locator('.workflow-component-icon.trigger svg')).toBeVisible();
  await expect(page.locator('.workflow-component-icon.trigger')).toHaveCSS('color', 'rgb(84, 216, 208)');
  expect((await page.locator('.workflow-component-row').first().boundingBox())?.height).toBe(34);
  expect(await page.locator('.workflow-component-copy small').first().evaluate((description) =>
    description.scrollHeight <= description.clientHeight)).toBe(true);
  const categories = page.getByRole('group', { name: 'Component categories' });
  await expect(categories.getByRole('button')).toHaveText(['All', 'Agents', 'Actions', 'Control', 'Integrations']);
  await categories.getByRole('button', { name: 'Agents' }).click();
  await expect(page.locator('.workflow-component-add b')).toHaveText([
    'Planner', 'Agent Router', 'Agent Task', 'Code Reviewer', 'Test Generator', 'Coverage Analyzer',
  ]);
  await categories.getByRole('button', { name: 'All' }).click();
  const coreToggle = page.getByRole('button', { name: 'Toggle Core' });
  const coreComponents = page.locator('#workflow-group-core');
  await expect(coreToggle).toHaveAttribute('aria-expanded', 'true');
  await coreToggle.click();
  await expect(coreToggle).toHaveAttribute('aria-expanded', 'false');
  await expect(coreComponents).toBeHidden();
  await coreToggle.click();
  await expect(coreComponents).toBeVisible();
  const palette = await page.locator('.workflow-palette').boundingBox();
  const canvasPanel = await page.locator('.workflow-canvas-wrap').boundingBox();
  const preview = await page.locator('.workflow-run-preview').boundingBox();
  const properties = await page.locator('.workflow-properties').boundingBox();
  const builder = await page.locator('.workflow-builder-layout').boundingBox();
  expect(await page.locator('.sidebar').evaluate((sidebar) => sidebar.getBoundingClientRect().width)).toBe(247);
  expect(palette?.x).toBe(263);
  expect(palette?.y).toBeGreaterThanOrEqual(201);
  expect(palette?.y).toBeLessThanOrEqual(203);
  expect(palette?.width).toBe(220);
  expect(palette?.height).toBeGreaterThanOrEqual(650);
  expect(canvasPanel?.x).toBe(palette!.x + palette!.width + 10);
  expect(canvasPanel?.width).toBeGreaterThan(800);
  expect(canvasPanel?.height).toBe(413);
  expect(properties && builder).toBeTruthy();
  expect(properties!.x + properties!.width).toBeCloseTo(builder!.x + builder!.width, 0);
  expect(properties?.y).toBe(90);
  expect(properties?.height).toBeGreaterThanOrEqual(760);
  expect(await page.locator('.workflow-properties').evaluate((panel) => panel.getBoundingClientRect().width)).toBe(288);
  expect(preview?.x).toBe(canvasPanel?.x);
  expect(await page.locator('.workflow-canvas .workflow-node small').evaluateAll((descriptions) =>
    descriptions.every((description) => description.scrollWidth <= description.clientWidth))).toBe(true);
  expect(preview?.y).toBeGreaterThanOrEqual(621);
  expect(preview?.y).toBeLessThanOrEqual(623);
  expect(preview?.height).toBeGreaterThanOrEqual(240);
  const trigger = page.locator('.workflow-canvas .workflow-node.trigger');
  await expect(trigger).toHaveCSS('width', '89px');
  await expect(page.locator('.workflow-canvas .workflow-node.code-reviewer')).toHaveCSS('width', '128px');
  await expect(page.locator('.workflow-canvas .workflow-node.code-reviewer')).toHaveCSS('height', '53px');
  await expect(trigger).toHaveCSS('border-top-color', 'rgb(84, 216, 208)');
  expect(await trigger.evaluate((node) => getComputedStyle(node, '::after').content),
    'a saved graph has not run, so no component carries a passed-step marker').toBe('none');
  await expect(page.locator('.workflow-canvas .workflow-node.trigger .workflow-node-icon')).toHaveCSS('color', 'rgb(84, 216, 208)');
  await expect(page.locator('.workflow-canvas .workflow-node.planner .workflow-node-icon')).toHaveCSS('color', 'rgb(125, 185, 255)');
  await expect(page.locator('.workflow-canvas .workflow-node.human-approval .workflow-node-icon')).toHaveCSS('color', 'rgb(67, 221, 166)');
  expect(await trigger.evaluate((node) => getComputedStyle(node).boxShadow)).toContain('84, 216, 208');
  await expect(page.locator('.workflow-canvas .react-flow__node.selected .workflow-node'))
    .toHaveCSS('outline-color', 'rgb(83, 221, 208)');
  await expect(page.locator('.workflow-canvas .workflow-preview-edge-planner .react-flow__edge-path').first())
    .toHaveCSS('stroke', 'rgb(196, 216, 255)');
  await expect(page.locator('.workflow-canvas .workflow-preview-edge-human-approval .react-flow__edge-path').first())
    .toHaveCSS('stroke', 'rgb(67, 221, 166)');
  const canvasSurface = page.locator('.workflow-canvas .react-flow');
  await expect(canvasSurface).toHaveCSS('background-image', /radial-gradient/);
  await expect(page.locator('.workflow-canvas .react-flow__background')).toHaveCount(0);
  await expect(page.locator('.workflow-canvas .react-flow__controls')).toHaveCount(0);
  await expect(page.getByRole('group', { name: 'Canvas tools' })).toBeVisible();
  const selectNodes = page.getByRole('button', { name: 'Select nodes' });
  const panCanvas = page.getByRole('button', { name: 'Pan canvas' });
  await expect(selectNodes).toHaveAttribute('aria-pressed', 'true');
  await panCanvas.click();
  await expect(panCanvas).toHaveAttribute('aria-pressed', 'true');
  await expect(selectNodes).toHaveAttribute('aria-pressed', 'false');
  await selectNodes.click();
  const minimapToggle = page.getByRole('button', { name: 'Toggle minimap' });
  await minimapToggle.click();
  await expect(minimapToggle).toHaveAttribute('aria-pressed', 'false');
  await expect(page.locator('.workflow-canvas .react-flow__minimap')).toHaveCount(0);
  await minimapToggle.click();
  await expect(page.locator('.workflow-canvas .react-flow__minimap')).toBeVisible();
  const canvasWrap = page.locator('.workflow-canvas-wrap');
  const fullscreen = page.getByRole('button', { name: 'Toggle canvas fullscreen' });
  await fullscreen.click();
  await expect.poll(() => canvasWrap.evaluate((element) => document.fullscreenElement === element)).toBe(true);
  await fullscreen.click();
  await expect.poll(() => canvasWrap.evaluate((element) => document.fullscreenElement === element)).toBe(false);
  expect(controlWrites, 'palette and fullscreen controls do not persist workflow changes').toEqual([]);
  const initialNodeCount = await page.locator('.workflow-canvas .react-flow__node').count();
  await page.getByRole('button', { name: 'Add custom block' }).click();
  await expect(page.locator('.workflow-canvas .react-flow__node')).toHaveCount(initialNodeCount + 1);
  await expect(page.getByRole('textbox', { name: 'Node Name' })).toHaveValue('Custom Block');
  await page.getByRole('button', { name: 'Component options' }).click();
  await page.getByRole('menuitem', { name: 'Delete component' }).click();
  await expect(page.locator('.workflow-canvas .react-flow__node')).toHaveCount(initialNodeCount);
  const miniMap = await page.locator('.workflow-canvas .react-flow__minimap').boundingBox();
  const attribution = page.locator('.workflow-canvas .react-flow__attribution');
  await expect(attribution).toBeVisible();
  const attributionBox = await attribution.boundingBox();
  const triggerBox = await trigger.boundingBox();
  expect(attributionBox && triggerBox && attributionBox.y).toBeLessThan(triggerBox!.y);
  const graphLabelSize = await page.evaluate(() => {
    const node = document.querySelector('.workflow-canvas .workflow-node');
    const viewport = document.querySelector('.workflow-canvas .react-flow__viewport');
    if (!node || !viewport) return 0;
    const zoom = new DOMMatrix(getComputedStyle(viewport).transform).a;
    return parseFloat(getComputedStyle(node.querySelector('b')!).fontSize) * zoom;
  });
  expect(graphLabelSize).toBeGreaterThanOrEqual(10);
  expect(miniMap?.width).toBe(128);
  expect(miniMap?.height).toBe(54);
  const allNodesInsideCanvas = () => page.locator('.workflow-canvas .react-flow').evaluate((canvas) => {
    const bounds = canvas.getBoundingClientRect();
    return [...canvas.querySelectorAll('.workflow-node')].every((node) => {
      const box = node.getBoundingClientRect();
      return box.left >= bounds.left && box.right <= bounds.right && box.top >= bounds.top && box.bottom <= bounds.bottom;
    });
  });
  await expect.poll(allNodesInsideCanvas, { message: 'the automatic layout fits the whole saved graph in the canvas' }).toBe(true);
  const nodesOverlap = await page.locator('.workflow-canvas .workflow-node').evaluateAll((nodes) => {
    const boxes = nodes.map((node) => node.getBoundingClientRect());
    return boxes.some((box, index) => boxes.slice(index + 1).some((other) =>
      box.left < other.right && other.left < box.right && box.top < other.bottom && other.top < box.bottom));
  });
  expect(nodesOverlap, 'the automatic layout uses the compact card sizes').toBe(false);
  const zoomLevel = page.getByRole('button', { name: 'Reset canvas zoom' });
  const fittedZoom = await zoomLevel.textContent();
  await page.getByRole('button', { name: 'Zoom in' }).click();
  await expect(zoomLevel).not.toHaveText(fittedZoom!);
  await page.getByRole('button', { name: 'Fit graph to canvas' }).click();
  await expect(zoomLevel).toHaveText(fittedZoom!);
  const editorStatus = await page.locator('.workflow-status').boundingBox();
  expect(canvasPanel && editorStatus && editorStatus.y + editorStatus.height)
    .toBeLessThanOrEqual(canvasPanel!.y + canvasPanel!.height);
  await chooseFromWorkflowMenu(page, 'Auto layout');
  await expect(page.locator('.workflow-status')).toContainText('Layout updated');
  const branchNodes = await Promise.all(['code-reviewer', 'test-generator', 'coverage-analyzer']
    .map((kind) => page.locator(`.workflow-canvas .workflow-node.${kind}`).boundingBox()));
  expect(branchNodes.every(Boolean)).toBe(true);
  expect(branchNodes[0]!.y).toBeLessThan(branchNodes[1]!.y);
  expect(branchNodes[1]!.y).toBeLessThan(branchNodes[2]!.y);
  await page.setViewportSize({ width: 1522, height: 856 });
  const workflowTitle = page.locator('.workflow-page-heading .page-heading h2');
  await expect(workflowTitle).toHaveCSS('font-size', '22px');
  expect((await workflowTitle.boundingBox())?.height).toBeLessThan(30);
  await page.setViewportSize({ width: 1672, height: 941 });
  const runButton = page.getByRole('button', { name: 'Run', exact: true });
  await expect(runButton).toBeDisabled();
  await expect(runButton).toHaveAttribute('title', 'Choose this workflow in Objectives → Plan to execute it through WorkGraph');
  await expect(page.getByRole('button', { name: 'Publish', exact: true })).toBeDisabled();
  await expect(page.getByRole('button', { name: 'Publish', exact: true })).toHaveAttribute('title', 'Workflow publishing is not connected');
  await page.getByRole('button', { name: 'Validate', exact: true }).click();
  await expect(page.locator('.workflow-status')).toContainText('design-only and cannot execute');
  const paletteSearch = page.getByRole('textbox', { name: 'Search blocks' });
  await paletteSearch.fill('coverage');
  await expect(page.locator('.workflow-component-row')).toHaveCount(1);
  await expect(page.locator('.workflow-component-row')).toContainText('Coverage Analyzer');
  await paletteSearch.fill('no matching block');
  await expect(page.locator('.workflow-palette-empty')).toHaveText('No blocks match your search.');
  await paletteSearch.fill('');
  await expect(page.locator('.workflow-component-list button').filter({ hasText: 'Trigger' })).toBeVisible();
  const addAgentTask = page.locator('.workflow-component-add').filter({ hasText: 'Agent Task' });
  await addAgentTask.click();
  await expect(page.locator('.workflow-canvas .workflow-node')).toHaveCount(10);
  const agentTaskNode = page.locator('.workflow-canvas .workflow-node.agent-task');
  await expect(agentTaskNode).toHaveCSS('width', '89px');
  await expect(agentTaskNode).toHaveCSS('height', '94px');
  expect(await agentTaskNode.locator('b').evaluate((title) => title.scrollWidth <= title.clientWidth))
    .toBe(true);
  await page.getByRole('textbox', { name: 'Acceptance criteria (one per line)' }).fill('Acceptance survives save');
  await expect(page.locator('.workflow-status')).toContainText('Block added · save to keep it');
  const saveRequest = page.waitForRequest((request) => request.method() === 'PUT' && request.url().includes('/api/v1/workflows/'));
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.getByText(/Saved v\d+/)).toBeVisible();
  const savedGraph = (await saveRequest).postDataJSON() as {
    name: string; nodes: { type: string; data: { acceptance: string[] } }[]; edges: unknown[];
  };
  expect(savedGraph.name).toBe(seededWorkflow);
  expect(savedGraph.nodes).toHaveLength(10);
  expect(savedGraph.nodes.filter((node) => node.type === 'agent-task')).toHaveLength(1);
  expect(savedGraph.nodes.find((node) => node.type === 'agent-task')?.data.acceptance)
    .toEqual(['Acceptance survives save']);
  expect(savedGraph.edges).toHaveLength(10);
  await page.locator('.workflow-canvas .workflow-node').filter({ hasText: 'Trigger' }).click();
  await expect(page.getByRole('textbox', { name: 'Node Name' })).toHaveValue('Trigger');
  await page.getByRole('textbox', { name: 'Node Name' }).fill('PR Trigger');
  await expect(page.locator('.workflow-canvas .workflow-node.trigger b')).toHaveText('PR Trigger');
  await page.getByRole('textbox', { name: 'Node Name' }).fill('Trigger');
  await page.locator('.workflow-canvas .workflow-node').filter({ hasText: 'Agent Task' }).click();
  await expect(page.locator('.workflow-properties .workflow-subheading h3')).toHaveText('Agent Task');
  await page.getByRole('button', { name: 'Component options' }).click();
  await page.getByRole('menuitem', { name: 'Delete component' }).click();
  await expect(page.locator('.workflow-canvas .workflow-node')).toHaveCount(9);
  await expect(page.getByText('Select a node on the canvas to edit it.')).toBeVisible();
  const workflowName = 'E2E workflow for section screenshots';
  await chooseFromWorkflowMenu(page, 'New workflow…');
  const createDialog = page.getByRole('dialog', { name: 'New Workflow' });
  await createDialog.getByLabel('Workflow name').fill(workflowName);
  await createDialog.getByLabel('Description').fill('Created from the workflow builder.');
  await createDialog.getByRole('button', { name: 'Create workflow' }).click();
  await expect(page.getByRole('heading', { name: `Workflow Builder — ${workflowName}` })).toBeVisible();
  await expect(page.locator('.workflow-version')).toHaveText(/^v1 \(Draft\)/);
  await expect(page.locator('.workflow-status')).toContainText(`Created ${workflowName}`);
  await expect(page.locator('.workflow-canvas .workflow-node')).toHaveCount(4);

  const sectionTab = (name: string) => page.getByRole('navigation', { name: 'Workflow sections' }).getByRole('button', { name, exact: true });
  const sectionNote = page.locator('.workflow-section-concept');
  const emptyStates = page.locator('.workflow-section-empty');
  await sectionTab('Settings').click();
  await expect(page.locator('.workflow-section-preview-title h2')).toHaveText('Workflow Settings');
  await expect(page).toHaveScreenshot('workflow-settings-live-desktop.png', { animations: 'disabled' });
  await expect(page.locator('.workflow-section-preview-title p'))
    .toHaveText('Only workflow name, description, status, and graph are persisted; other workflow settings are unavailable.');
  await expect(page.locator('.workflow-section-meta')).toContainText('v1');
  await expect(page.locator('.workflow-section-meta')).toContainText('4 Nodes');
  await expect(page.locator('.workflow-section-meta')).toContainText('Execution via Objectives');
  await expect(sectionNote).toHaveText('SAVED DEFINITION · EXECUTION VIA OBJECTIVE WORKGRAPH');
  await expect(page.getByLabel('Workflow name')).toHaveValue(workflowName);
  await expect(page.getByLabel('Description')).toHaveValue('Created from the workflow builder.');
  await expect(page.getByLabel('Status')).toHaveValue('draft');
  const recoveryHeading = page.getByRole('heading', { name: 'Execution & Recovery' });
  await recoveryHeading.scrollIntoViewIfNeeded();
  await expect(recoveryHeading).toBeInViewport();
  await expect(page).toHaveScreenshot('workflow-settings-live-execution-recovery-desktop.png', { animations: 'disabled' });
  for (const field of ['Repository', 'Target branch', 'Maximum run duration', 'Concurrent runs', 'Maximum retries', 'Retry backoff']) {
    await expect(page.getByLabel(field)).toHaveText('Unavailable');
  }
  await expect(emptyStates).toHaveText([/^Unavailable · the control plane stores/, 'No notification rules are stored for this workflow.']);
  await expect(page.getByRole('button', { name: 'Archive Workflow' })).toBeDisabled();
  await expect(page.getByRole('button', { name: 'View Audit Log' })).toBeDisabled();
  const renamedWorkflow = `${workflowName} renamed`;
  await page.getByLabel('Workflow name').fill(renamedWorkflow);
  await page.getByLabel('Status').selectOption('active');
  const settingsRequest = page.waitForRequest((request) => request.method() === 'PUT' && request.url().includes('/api/v1/workflows/'));
  await page.getByRole('button', { name: 'Save Settings' }).click();
  await expect(sectionNote).toHaveText('Saved v2');
  expect((await settingsRequest).postDataJSON()).toMatchObject({
    name: renamedWorkflow, description: 'Created from the workflow builder.', status: 'active',
  });
  await expect(page.getByRole('heading', { name: `Workflow Builder — ${renamedWorkflow}` })).toBeVisible();

  await sectionTab('Runs').click();
  await expect(page).toHaveScreenshot('workflow-runs-live-desktop.png', { animations: 'disabled' });
  await expect(page.locator('.workflow-section-preview-title p')).toHaveText(
    'Workflow-linked run history is unavailable: WorkGraph runs cannot be reliably associated with this workflow and version. Run and review executions from the Objective WorkGraph.',
  );
  await expect(page.locator('.workflow-run-metric b')).toHaveText(['Unavailable', 'Unavailable', 'Unavailable', 'Unavailable']);
  await expect(page.locator('.workflow-table-row')).toHaveCount(0);
  await expect(emptyStates).toHaveText(
    /^Workflow-linked run history is unavailable: WorkGraph runs cannot be reliably associated with this workflow and version\. Run and review executions from the Objective WorkGraph\./
  );
  await expect(page.locator('.workflow-run-facts b')).toHaveText(['Unavailable', 'Unavailable', 'Unavailable']);
  const runDetailTabs = page.getByRole('tablist', { name: 'Run detail views' });
  for (const tab of await runDetailTabs.getByRole('tab').all()) {
    await expect(tab).toBeDisabled();
    await expect(tab).toHaveAttribute('tabindex', '-1');
  }
  for (const control of ['Run Workflow', 'View all →', /Export logs/, 'Review Approval']) {
    await expect(page.getByRole('button', { name: control })).toBeDisabled();
  }
  await expect(page.getByRole('button', { name: 'Run Workflow' })).toHaveAttribute('title', /WorkGraph runs cannot be reliably associated/);
  await sectionTab('Versions').click();
  await expect(page).toHaveScreenshot('workflow-versions-live-desktop.png', {
    animations: 'disabled',
    mask: [page.locator('.workflow-version-row small').last()],
    maskColor: await page.locator('.workflow-version-row').evaluate((row) => getComputedStyle(row).backgroundColor),
  });
  await expect(page.getByRole('heading', { name: 'Current saved revision' })).toBeVisible();
  await expect(page.locator('.workflow-section-preview-title p'))
    .toHaveText('Unavailable · earlier versions are recorded but cannot be browsed, compared, or restored here yet');
  await expect(page.locator('.workflow-version-row')).toHaveCount(1);
  await expect(page.locator('.workflow-version-row')).toContainText('v2');
  await expect(page.locator('.workflow-version-row')).toContainText('ACTIVE');
  await expect(page.locator('.workflow-version-row')).toContainText(/Saved .*\d{4}/);
  await expect(page.locator('.workflow-compare-graph')).toHaveCount(0);
  await expect(emptyStates).toHaveText(/earlier versions are recorded but cannot be browsed/);
  for (const control of ['Publish Draft', 'Restore Draft', 'Publish']) {
    await expect(page.getByRole('button', { name: control, exact: true })).toBeDisabled();
  }
  await sectionTab('Schedules').click();
  await expect(page).toHaveScreenshot('workflow-schedules-live-desktop.png', { animations: 'disabled' });
  await expect(page.locator('.workflow-section-preview-title p'))
    .toHaveText('Unavailable · workflow schedules and triggers are not connected');
  await expect(page.locator('.workflow-schedule-row')).toHaveCount(0);
  await expect(page.locator('.workflow-calendar-day')).toHaveCount(0);
  await expect(emptyStates).toHaveText([/schedules and triggers are not connected/, 'No runs are scheduled.']);
  await expect(page.locator('.workflow-schedule-calendar output')).toHaveText(['Unavailable', 'Unavailable', 'Unavailable', 'Unavailable']);
  for (const control of ['New Schedule', 'Save Schedule']) await expect(page.getByRole('button', { name: control })).toBeDisabled();
  await sectionTab('Permissions').click();
  await expect(page).toHaveScreenshot('workflow-permissions-live-desktop.png', { animations: 'disabled' });
  await expect(page.locator('.workflow-section-preview-title p'))
    .toHaveText('Unavailable · access follows the dashboard session; per-workflow roles are not stored');
  await expect(page.locator('.workflow-collaborator')).toHaveCount(0);
  await expect(page.getByRole('switch')).toHaveCount(0);
  await expect(emptyStates).toHaveText([
    /per-workflow roles are not stored/, 'No workflow-level grants are stored.', 'No protection rules are stored for this workflow.',
  ]);
  await expect(page.getByLabel('Minimum reviewers')).toHaveText('Unavailable');
  for (const control of ['Invite Member', 'Save Permissions']) await expect(page.getByRole('button', { name: control })).toBeDisabled();
  for (const text of fixtureOnlyText) await expect(page.locator('.workflow-page')).not.toContainText(text);
  await sectionTab('Builder').click();
  await page.getByRole('button', { name: 'Workflow menu' }).click();
  await expect(page.getByRole('menuitem', { name: renamedWorkflow })).toHaveAttribute('aria-current', 'true');
  await page.getByRole('menuitem', { name: seededWorkflow }).click();
  await expect(page.getByRole('heading', { name: `Workflow Builder — ${seededWorkflow}` })).toBeVisible();
  await expect(page.locator('.workflow-canvas .workflow-node')).toHaveCount(10);
  await expect(page.getByRole('textbox', { name: 'Node Name' })).toHaveValue('Agent Task');
  const dragHandle = page.getByRole('button', { name: 'Drag Agent Task to canvas' });
  const source = await dragHandle.boundingBox();
  const canvas = await page.locator('.workflow-canvas').boundingBox();
  expect(source).not.toBeNull();
  expect(canvas).not.toBeNull();
  const dropPoint = { x: canvas!.x + canvas!.width / 2, y: canvas!.y + canvas!.height / 2 };
  await page.mouse.move(source!.x + source!.width / 2, source!.y + source!.height / 2);
  await page.mouse.down();
  await page.mouse.move(dropPoint.x, dropPoint.y, { steps: 8 });
  await page.mouse.up();
  const droppedNodes = page.locator('.workflow-canvas .workflow-node').filter({ hasText: 'Agent Task' });
  await expect(droppedNodes).toHaveCount(2);
  const droppedBounds = await droppedNodes.last().boundingBox();
  expect(droppedBounds).not.toBeNull();
  const droppedX = Math.round(droppedBounds!.x + droppedBounds!.width / 2);
  const droppedY = Math.round(droppedBounds!.y + droppedBounds!.height / 2);
  expect(droppedX).toBeGreaterThan(dropPoint.x - 30);
  expect(droppedX).toBeLessThan(dropPoint.x + 30);
  expect(droppedY).toBeGreaterThan(dropPoint.y - 30);
  expect(droppedY).toBeLessThan(dropPoint.y + 30);
  await expect(page.locator('.workflow-canvas .workflow-node')).toHaveCount(11);
  await expect(page.locator('.workflow-properties .workflow-subheading h3')).toHaveText('Agent Task');
  const splitter = page.getByRole('separator');
  await expect(splitter).toHaveAttribute('tabindex', '0');
  const separatorBox = await splitter.boundingBox();
  const previewBeforeResize = await page.locator('.workflow-run-preview').boundingBox();
  expect(separatorBox).not.toBeNull();
  expect(previewBeforeResize).not.toBeNull();
  await page.mouse.move(separatorBox!.x + separatorBox!.width / 2, separatorBox!.y + separatorBox!.height / 2);
  await page.mouse.down();
  await page.mouse.move(separatorBox!.x + separatorBox!.width / 2, separatorBox!.y - 32, { steps: 5 });
  await page.mouse.up();
  await expect.poll(async () => (await page.locator('.workflow-run-preview').boundingBox())?.height ?? 0)
    .toBeGreaterThan(previewBeforeResize!.height + 20);
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page.locator('.workflow-mobile-header')).toBeVisible();
  await expect(page.getByRole('navigation', { name: 'Workflow mobile sections' })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Workflow Orchestration' })).toBeVisible();
  await expect(page.locator('.workflow-mobile-eyebrow')).toHaveText('Workflow');
  await expect(page.locator('.workflow-mobile-description')).toHaveText(seededWorkflow);
  await expect(page.locator('.workflow-mobile-status')).toHaveText(/^(Draft|Active)$/);
  await expect(page.locator('.topbar')).toBeHidden();
  await expect(page.locator('.workflow-editor')).toBeHidden();
  await expect(page.locator('.workflow-properties')).toBeHidden();
  await expect(page.locator('.workflow-toolbar')).toBeHidden();
  await expect(page.getByRole('navigation', { name: 'Workflow sections' })).toBeHidden();
  await expect(page.locator('.workflow-mobile-overview .workflow-overview-canvas')).toBeVisible();
  await expect(page.locator('.workflow-mobile-overview .panel-heading')).toBeHidden();
  await expect(page.locator('.workflow-mobile-run-preview')).toBeVisible();
  const mobileNodes = page.locator('.workflow-mobile-overview .workflow-node');
  await expect(mobileNodes).toHaveCount(6);
  expect(await mobileNodes.locator('b').allTextContents()).toEqual(['Trigger', 'Plan', 'Build', 'Test', 'Review', 'Design-only']);
  await expect(page.locator('.workflow-mobile-overview .workflow-overview-canvas'))
    .toHaveAttribute('aria-label', /6 stages summarize 10 components/);
  await expect(page.locator('.workflow-mobile-overview .react-flow__edge-path').first()).toHaveAttribute('marker-end', /url/);
  expect(await mobileNodes.evaluateAll((nodes) => {
    const canvas = nodes[0].closest('.workflow-overview-canvas')!.getBoundingClientRect();
    const boxes = nodes.map((node) => node.getBoundingClientRect());
    return boxes.every((box, index) => box.left >= canvas.left && box.right <= canvas.right &&
      box.top >= canvas.top && box.bottom <= canvas.bottom && boxes.slice(index + 1).every((other) =>
        box.right <= other.left || box.left >= other.right || box.bottom <= other.top || box.top >= other.bottom));
  })).toBe(true);
  const runSummary = page.locator('.workflow-mobile-run-summary');
  await expect(runSummary).toContainText('10 components · 10 connections · execute from an Objective plan');
  await expect(runSummary.locator('.workflow-mobile-idle')).toHaveText('Not run here');
  expect(await runSummary.locator('.workflow-mobile-idle').evaluate((badge) => badge.scrollWidth <= badge.clientWidth),
    'the run state badge is not clipped').toBe(true);
  await expect(page.locator('.workflow-mobile-run-progress')).toHaveCount(0);
  await expect(page.locator('.workflow-mobile-run-task')).toHaveCount(6);
  await expect(page.locator('.workflow-mobile-run-task small')).toHaveText(Array.from({ length: 6 }, () => 'Not run'));
  await expect(page.locator('.workflow-mobile-run-task.complete, .workflow-mobile-run-task.active')).toHaveCount(0);
  const approvalsCard = page.locator('.workflow-mobile-run-approvals');
  await expect(approvalsCard.locator('.workflow-mobile-approval-row')).toHaveText(/Human Approval\s*Not requested/);
  await expect(approvalsCard.getByRole('button')).toHaveCount(0);
  await approvalsCard.evaluate((element) => element.scrollIntoView({ block: 'center' }));
  const approvals = await approvalsCard.boundingBox();
  const mobileNavigation = await page.locator('.sidebar nav').boundingBox();
  if (!approvals || !mobileNavigation) throw new Error('Mobile approval or navigation bounds are unavailable');
  expect(approvals.y + approvals.height).toBeLessThanOrEqual(mobileNavigation.y);
  const mobileGraphLabelSize = await page.locator('.workflow-mobile-overview .workflow-overview-canvas .workflow-node b').first()
    .evaluate((label) => {
      const viewport = label.closest('.react-flow__viewport');
      return viewport && parseFloat(getComputedStyle(label).fontSize) * new DOMMatrix(getComputedStyle(viewport).transform).a;
    });
  expect(mobileGraphLabelSize).toBeGreaterThanOrEqual(7);
  const mobileSections = page.getByRole('navigation', { name: 'Workflow mobile sections' });
  const mobileOverview = mobileSections.getByRole('button', { name: 'Overview', exact: true });
  await expect(mobileOverview).toHaveAttribute('aria-current', 'page');
  await mobileOverview.focus();
  await page.keyboard.press('Tab');
  const mobileRuns = mobileSections.getByRole('button', { name: 'Runs', exact: true });
  await expect(mobileRuns).toBeFocused();
  expect(await mobileRuns.evaluate((button) => button.matches(':focus-visible'))).toBe(true);
  await page.keyboard.press('Enter');
  await expect(mobileRuns).toHaveAttribute('aria-current', 'page');
  await page.keyboard.press('Tab');
  await page.keyboard.press('Tab');
  await page.keyboard.press('Enter');
  await expect(mobileSections.getByRole('button', { name: 'Approvals', exact: true })).toHaveAttribute('aria-current', 'page');
  await expect(page.locator('#workflow-mobile-run-approvals')).toBeInViewport();
  for (const text of ['Run #8821', '78%', 'Platform Lead', 'Ship AI code review v2']) {
    await expect(page.locator('.workflow-page')).not.toContainText(text);
  }
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth),
    'the Live phone layout has no horizontal scroll').toBe(true);
});

test('Live workflows can create the first workflow and report failed loads and saves', async ({ page }) => {
  await page.addInitScript(() => {
    if (!crypto.randomUUID) Object.defineProperty(Crypto.prototype, 'randomUUID', {
      value: () => crypto.getRandomValues(new Uint32Array(4)).join('-'),
    });
  });
  await useLocalSession(page);
  const saved = {
    id: 'a'.repeat(32), name: 'Release checks', description: 'Gate a release.', status: 'draft', version: 3,
    updated_at: '2026-11-02T10:00:00Z',
    nodes: [
      { id: 'trigger', type: 'trigger', position: { x: 0, y: 0 }, data: { label: 'Trigger', description: 'Start this workflow' } },
      { id: 'gate', type: 'merge-gate', position: { x: 0, y: 0 }, data: { label: 'Merge Gate', description: 'Apply policy checks' } },
    ],
    edges: [{ id: 'e-trigger-gate', source: 'trigger', target: 'gate', label: '' }],
  };
  let list: { status: number; body: string } = { status: 500, body: 'store unavailable' };
  const writes: string[] = [];
  const firstWorkflow = {
    id: 'b'.repeat(32), name: 'First workflow', description: 'Created from an empty Live workspace.',
    status: 'draft', version: 1, updated_at: '2026-11-16T10:00:00Z',
    nodes: [
      { id: 'trigger', type: 'trigger', position: { x: 0, y: 0 }, data: { label: 'Trigger', description: 'Start' } },
      { id: 'planner', type: 'planner', position: { x: 200, y: 0 }, data: { label: 'Planner', description: 'Plan' } },
    ],
    edges: [{ id: 'start-plan', source: 'trigger', target: 'planner', label: '' }],
  };
  await page.route('**/api/v1/workflows**', (route) => {
    const request = route.request();
    if (request.method() === 'GET') return route.fulfill({ ...list, contentType: 'application/json' });
    if (request.method() === 'POST' && request.url().endsWith('/validate')) {
      const draft = request.postDataJSON();
      const missingTrigger = !draft.nodes.some((node: { type: string }) => node.type === 'trigger');
      return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({
        valid: !missingTrigger, workflow_id: saved.id, workflow_version: saved.version,
        problems: missingTrigger ? ['Add a Trigger and connect every edge to an existing node'] : [],
      }) });
    }
    writes.push(`${request.method()} ${new URL(request.url()).pathname}`);
    if (request.method() === 'POST' && request.postDataJSON().name === firstWorkflow.name) {
      list = { status: 200, body: JSON.stringify([firstWorkflow]) };
      return route.fulfill({ status: 201, contentType: 'application/json', body: JSON.stringify(firstWorkflow) });
    }
    if (request.method() === 'PUT' && request.url().includes(firstWorkflow.id)) {
      const updated = { ...firstWorkflow, ...request.postDataJSON(), version: 2 };
      list = { status: 200, body: JSON.stringify([updated]) };
      return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(updated) });
    }
    return route.fulfill({ status: 400, body: request.method() === 'POST'
      ? 'workflow name or description is invalid' : 'workflow graph is invalid' });
  });
  await page.setViewportSize({ width: 1672, height: 941 });
  await page.goto('/#workflows');
  await expect(page.locator('.workflow-page').getByRole('alert')).toHaveText('Workflow list failed: 500', { timeout: 30_000 });
  await expect(page.locator('.workflow-canvas')).toHaveCount(0);
  await expect(page.locator('.workflow-page')).not.toContainText(seededWorkflow);

  list = { status: 200, body: '[]' };
  await page.reload();
  await expect(page.locator('.workflow-page').getByRole('heading', { name: 'No workflows available' })).toBeVisible();
  await expect(page.locator('.workflow-page').getByRole('status')).toHaveText(
    'Create the first workflow to define reusable delivery steps.');
  await expect(page.locator('.workflow-canvas')).toHaveCount(0);
  const firstCreate = page.waitForRequest((request) => request.method() === 'POST' &&
    request.url().endsWith('/api/v1/workflows'));
  await page.getByRole('button', { name: 'Create first workflow' }).click();
  const firstDialog = page.getByRole('dialog', { name: 'New Workflow' });
  await firstDialog.getByLabel('Workflow name').fill(firstWorkflow.name);
  await firstDialog.getByLabel('Description').fill(firstWorkflow.description);
  await firstDialog.getByRole('button', { name: 'Create workflow' }).click();
  expect((await firstCreate).postDataJSON()).toMatchObject({
    name: firstWorkflow.name, description: firstWorkflow.description,
  });
  await expect(page.getByRole('heading', { name: 'Workflow Builder — First workflow' })).toBeVisible();
  await page.locator('.workflow-canvas .workflow-node.trigger').click();
  await page.getByRole('textbox', { name: 'Node Name' }).fill('Objective started');
  const firstSave = page.waitForRequest((request) => request.method() === 'PUT' &&
    request.url().includes(firstWorkflow.id));
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  const savedFirstWorkflow = (await firstSave).postDataJSON();
  expect(savedFirstWorkflow.name).toBe(firstWorkflow.name);
  expect(savedFirstWorkflow.nodes).toContainEqual(expect.objectContaining({
    id: 'trigger', data: expect.objectContaining({ label: 'Objective started' }),
  }));
  await expect(page.locator('.workflow-version')).toHaveText(/^v2 \(Draft\)/);
  writes.length = 0;

  list = { status: 200, body: JSON.stringify([saved]) };
  await page.reload();
  await expect(page.getByRole('heading', { name: 'Workflow Builder — Release checks' })).toBeVisible();
  await expect(page.locator('.workflow-version')).toHaveText(/^v3 \(Draft\)/);
  await expect(page.locator('.workflow-canvas .workflow-node')).toHaveCount(2);
  await expect(page.getByText('Select a node on the canvas to edit it.'), 'a graph without an Agent Router opens unselected').toBeVisible();
  await expect(page.locator('.workflow-canvas .workflow-preview-edge-merge-gate')).toHaveCount(1);
  await page.locator('.workflow-canvas .workflow-node.merge-gate').click();
  await expect(page.locator('.workflow-basic-fields p[role="status"]')).toContainText('Design-only node');
  for (const text of fixtureOnlyText) await expect(page.locator('.workflow-page')).not.toContainText(text);

  await page.locator('.workflow-canvas .workflow-node.merge-gate').click();
  await page.getByRole('button', { name: 'Component options' }).click();
  await page.getByRole('menuitem', { name: 'Delete component' }).click();
  await expect(page.locator('.workflow-canvas .workflow-node')).toHaveCount(1);
  await expect(page.locator('.workflow-canvas .react-flow__edge')).toHaveCount(0);
  await page.locator('.workflow-canvas .workflow-node.trigger').click();
  await page.getByRole('button', { name: 'Component options' }).click();
  await page.getByRole('menuitem', { name: 'Delete component' }).click();
  await page.getByRole('button', { name: 'Validate', exact: true }).click();
  await expect(page.locator('.workflow-status')).toContainText('Add a Trigger and connect every edge to an existing node');
  await expect(page.locator('.workflow-status')).toHaveClass(/workflow-status-error/);
  expect(writes).toEqual([]);

  await page.getByRole('button', { name: 'Save', exact: true }).click();
  const status = page.locator('.workflow-status');
  await expect(status).toContainText('workflow graph is invalid');
  await expect(status).toHaveClass(/workflow-status-error/);
  await expect(status.locator('span')).toHaveCSS('white-space', 'normal');
  await expect(page.locator('.workflow-version')).toHaveText(/^v3 \(Draft\)/);
  expect(writes).toEqual([`PUT /api/v1/workflows/${saved.id}`]);

  await chooseFromWorkflowMenu(page, 'New workflow…');
  const createDialog = page.getByRole('dialog', { name: 'New Workflow' });
  await createDialog.getByLabel('Workflow name').fill('Rejected');
  await createDialog.getByRole('button', { name: 'Create workflow' }).click();
  await expect(createDialog.getByRole('alert')).toHaveText('workflow name or description is invalid');
  await expect(createDialog).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Workflow Builder — Release checks' })).toBeVisible();
  expect(writes).toEqual([`PUT /api/v1/workflows/${saved.id}`, 'POST /api/v1/workflows']);
});
