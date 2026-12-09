// Where the E2E worker keeps run worktrees: outside the home directory, which holds this repository (#798).
// Playwright's configuration and its teardown both use this, so teardown removes what the worker created.
export function e2eWorktreesRoot(environment, dashboardPort) {
  const temporary = (environment.TMPDIR || '/tmp').replace(/\/+$/, '');
  return `${temporary}/zenchron-playwright-worktrees-${dashboardPort}`;
}
