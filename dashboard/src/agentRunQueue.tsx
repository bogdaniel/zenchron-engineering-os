import { useState } from 'react';
import { Button, Select, Text, Textarea, TextInput } from '@mantine/core';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { z } from 'zod';
import { executableProvider } from './executionProviders';

const providerSchema = z.object({
  id: z.string(), version: z.string().optional(), ready: z.boolean(),
  // Why an installed CLI is not ready, and whether it can run commands such as tests inside its sandbox.
  reason: z.string().optional(), sandboxed_commands: z.boolean().optional(),
  // A provider that cannot change repository files where it runs, such as a native endpoint not declared tool-capable.
  no_file_edits: z.boolean().optional(),
});

/** One worker's coding CLI as Settings lists it: version, readiness, and what limits it. */
export function describeProvider(provider: z.infer<typeof providerSchema>) {
  const name = provider.version || provider.id;
  if (!provider.ready) return `${name} not ready${provider.reason ? ` (${provider.reason})` : ''}`;
  const limits = [provider.sandboxed_commands === false && 'cannot run commands', provider.no_file_edits && 'cannot change files']
    .filter(Boolean);
  return limits.length ? `${name} ready, ${limits.join(', ')}` : `${name} ready`;
}
export const workerProvidersSchema = z.array(providerSchema).optional();
const issueOptionSchema = z.object({ number: z.number(), title: z.string() });
const issueOptionsSchema = z.array(issueOptionSchema);

export type RunWorker = { id: string; name: string; status?: 'online' | 'offline'; providers?: z.infer<typeof providerSchema>[] };

/**
 * Says whether the worker behind a project can execute the selected agent profile's provider. Only the coding
 * CLIs execute runs, and a run cannot start until its worker reports the CLI ready, so queueing needs `ready`.
 */
export function runReadiness(provider: string | undefined, worker: RunWorker | undefined) {
  if (!provider || !executableProvider(provider)) {
    return { ready: false, label: 'cannot run',
      note: 'Only Codex CLI (codex-cli), Claude Code (claude-code) and local:<name> endpoint profiles can run.' };
  }
  const status = worker?.providers?.find((item) => item.id === provider);
  if (status?.ready) {
    return { ready: true, label: `${provider} ready`,
      note: `${worker?.name} reports ${status.version || provider} installed and signed in.`
        + (status.sandboxed_commands === false
          ? ' It can edit files but cannot run commands or tests there: its command sandbox is not available on that worker.' : '') };
  }
  if (status?.reason === 'sandbox self-test failed') {
    return { ready: false, label: `${provider} not ready`,
      note: `${worker?.name} has ${provider} signed in, but its sandbox did not confine a test command on that machine, so agents cannot run there.` };
  }
  if (status?.reason === 'sandbox verification pending') {
    return { ready: false, label: `${provider} not ready`,
      note: `${worker?.name} has ${provider} signed in, but its sandbox check is incomplete; the worker will retry before allowing runs.` };
  }
  if (status?.reason === 'not signed in') {
    return { ready: false, label: `${provider} not ready`,
      note: `${worker?.name} has ${provider} installed but reports it is not signed in under the worker process environment.` };
  }
  if (status?.reason === 'auth status unavailable') {
    return { ready: false, label: `${provider} not ready`,
      note: `${worker?.name} could not confirm ${provider} authentication under the worker process environment; check the CLI auth state and process environment.` };
  }
  return { ready: false, label: `${provider} not ready`,
    note: `${worker?.name ?? 'This worker'} does not report ${provider} installed and signed in; sign in on the worker and restart it.` };
}

async function loadIssueOptions(projectID: string) {
  const response = await fetch(`/api/v1/projects/${projectID}/issues`);
  if (!response.ok) throw new Error(`GitHub issues are unavailable (${response.status})`);
  return {
    items: issueOptionsSchema.parse(await response.json()),
    complete: response.headers.get('X-Zenchron-Complete') !== 'false',
  };
}

/** Lets a run start from an open GitHub issue of the selected project. Choosing none keeps a prompt-only run. */
export function RunIssueSelect({ projectID, value, onChange }: {
  projectID: string; value: number | null; onChange: (issue: number | null) => void;
}) {
  const issues = useQuery({
    queryKey: ['run-issue-options', projectID], queryFn: () => loadIssueOptions(projectID), enabled: projectID !== '',
    retry: false,
  });
  const queryClient = useQueryClient();
  const [drafting, setDrafting] = useState(false);
  const [title, setTitle] = useState('');
  const [body, setBody] = useState('');
  const createIssue = useMutation({
    mutationFn: async () => {
      const response = await fetch(`/api/v1/projects/${projectID}/issues`, {
        method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ title: title.trim(), body: body.trim() }),
      });
      if (!response.ok) throw new Error((await response.text()).trim() || `Could not create the issue (${response.status})`);
      return issueOptionSchema.parse(await response.json());
    },
    onSuccess: (issue) => {
      // GitHub's issue list can lag behind creation, so the new issue is added to the cached list directly.
      queryClient.setQueryData<Awaited<ReturnType<typeof loadIssueOptions>>>(['run-issue-options', projectID],
        (current) => ({
          items: [issue, ...(current?.items ?? []).filter((item) => item.number !== issue.number)],
          complete: current?.complete ?? true,
        }));
      onChange(issue.number);
      setTitle('');
      setBody('');
      setDrafting(false);
    },
  });
  const options = (issues.data?.items ?? []).map((issue) => ({ value: String(issue.number), label: `#${issue.number} ${issue.title}` }));
  return <>
    <Select label="GitHub issue (optional)" data={options} value={value === null ? null : String(value)}
      onChange={(selected) => onChange(selected === null ? null : Number(selected))}
      placeholder={issues.isLoading ? 'Loading open issues…' : options.length ? 'Choose an open issue' : 'No open issues'}
      disabled={!options.length} searchable clearable nothingFoundMessage="No matching issue" />
    {issues.isError && <Text className="agents-issue-note" role="status">
      GitHub issues are unavailable for this project; the run can still start from a task prompt.
    </Text>}
    {issues.data?.complete === false && <Text className="agents-issue-note" role="status">
      The issue list is incomplete. Choose from the newest 100 issues or open GitHub to find another issue.
    </Text>}
    {value !== null && <Text className="agents-issue-note" role="status">
      The agent receives the issue text and the pull request will close issue #{value}.
    </Text>}
    {projectID !== '' && !drafting && <Button variant="subtle" size="compact-xs" type="button" onClick={() => setDrafting(true)}>
      Create a new issue
    </Button>}
    {drafting && <fieldset className="agents-issue-draft">
      <legend>New GitHub issue</legend>
      <TextInput label="Issue title" maxLength={256} value={title} onChange={(event) => setTitle(event.currentTarget.value)} />
      <Textarea label="Issue description" minRows={3} maxLength={20_000} value={body}
        onChange={(event) => setBody(event.currentTarget.value)}
        description="State the problem, the expected behavior, and acceptance criteria." />
      {createIssue.isError && <Text className="agents-error" role="alert">{createIssue.error.message}</Text>}
      <div className="agents-modal-actions">
        <Button variant="subtle" type="button" onClick={() => setDrafting(false)}>Discard</Button>
        <Button variant="default" type="button" disabled={!title.trim()} loading={createIssue.isPending}
          onClick={() => createIssue.mutate()}>Create issue</Button>
      </div>
    </fieldset>}
  </>;
}
