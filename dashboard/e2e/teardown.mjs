import { rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const repository = resolve(dirname(fileURLToPath(import.meta.url)), '../..');
const dashboardPort = Number(process.env.ZENCHRON_E2E_DASHBOARD_PORT) || 4173;

export default async function globalTeardown() {
  rmSync(resolve(repository, '.playwright-state'), { recursive: true, force: true });
  const worktrees = resolve(process.env.TMPDIR ?? tmpdir(), `zenchron-playwright-worktrees-${dashboardPort}`);
  rmSync(worktrees, { recursive: true, force: true });
  rmSync(`${worktrees}-npm-caches`, { recursive: true, force: true });
}
