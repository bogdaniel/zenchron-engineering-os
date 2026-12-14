/**
 * Which agent profile providers a worker kind can execute (#256 K6). It mirrors workerapi.ExecutableProvider, the
 * control plane's single rule: the coding CLIs, and native harness endpoints an operator declares as local:<name>.
 * Whether one is installed, ready and capable is each worker's report, not this.
 */
export const cliProviders = ['codex-cli', 'claude-code'];

const nativeProviderPattern = /^local:[a-z0-9][a-z0-9-]{0,39}$/;

export const isNativeProvider = (provider: string) => nativeProviderPattern.test(provider);

export const executableProvider = (provider: string) => cliProviders.includes(provider) || isNativeProvider(provider);

type ReportedProvider = { id: string; version?: string; ready: boolean; reason?: string; no_file_edits?: boolean };

/** Groups the native endpoints online workers report by id, for the System view. */
export function localEndpoints(workers: { providers?: ReportedProvider[] }[]) {
  const byID = new Map<string, { id: string; version: string; readyWorkers: number; workers: number; reason?: string;
    noFileEdits: boolean }>();
  for (const worker of workers) {
    for (const provider of worker.providers ?? []) {
      if (!isNativeProvider(provider.id)) continue;
      const entry = byID.get(provider.id) ?? { id: provider.id, version: provider.version ?? '', readyWorkers: 0,
        workers: 0, noFileEdits: false };
      entry.workers += 1;
      if (provider.ready) entry.readyWorkers += 1;
      else entry.reason ??= provider.reason;
      entry.noFileEdits ||= provider.no_file_edits === true;
      byID.set(provider.id, entry);
    }
  }
  return [...byID.values()].sort((a, b) => a.id.localeCompare(b.id));
}
