import { Button, Text, TextInput } from '@mantine/core';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { z } from 'zod';
import { projectsSchema } from './projects';
import { LoadFailure } from './RepositoryRequests';

const deletionsSchema = z.array(z.object({
  id: z.string(), product_id: z.string(), project_id: z.string(), project_name: z.string(), worker_name: z.string(),
  state: z.string(), error: z.string().optional(),
}));
const deletionStates: Record<string, string> = {
  pending: 'Waiting for the worker', deleting: 'Worker is deleting', deleted: 'Local checkout deleted', refused: 'Not deleted',
};

async function load<T>(path: string, schema: z.ZodType<T>, label: string): Promise<T> {
  const response = await fetch(path);
  if (!response.ok) throw new Error(`Could not load ${label} (${response.status})`);
  return schema.parse(await response.json());
}

async function post(path: string, body?: unknown) {
  const response = await fetch(path, { method: 'POST', headers: body ? { 'Content-Type': 'application/json' } : undefined,
    body: body ? JSON.stringify(body) : undefined });
  if (!response.ok) throw new Error((await response.text()).trim() || `Request failed (${response.status})`);
}

/** Deletes a removed product's local checkouts, one at a time, after the owner types the checkout's name. */
export function CheckoutDeletions({ productID, repositoryIDs, disabled }: {
  productID: string; repositoryIDs: string[]; disabled: boolean;
}) {
  const queryClient = useQueryClient();
  const projects = useQuery({ queryKey: ['checkout-deletions', 'projects'], retry: false, queryFn: () => load('/api/v1/projects', projectsSchema, 'checkouts') });
  const deletions = useQuery({ queryKey: ['checkout-deletions'], refetchInterval: 5000, retry: false,
    queryFn: () => load('/api/v1/checkout-deletions', deletionsSchema, 'checkout deletions') });
  const [confirming, setConfirming] = useState<string | null>(null);
  const [typed, setTyped] = useState('');
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['checkout-deletions'] });
  const remove = useMutation({
    mutationFn: ({ projectID, name }: { projectID: string; name: string }) =>
      post('/api/v1/checkout-deletions', { product_id: productID, project_id: projectID, confirm_name: name }),
    onSuccess: async () => { setConfirming(null); setTyped(''); await refresh(); },
  });
  const retry = useMutation({ mutationFn: (id: string) => post(`/api/v1/checkout-deletions/${id}/retry`), onSuccess: refresh });
  if (!repositoryIDs.length) return null;
  if (projects.isLoading || deletions.isLoading) return <Text size="xs" role="status">Loading checkouts…</Text>;
  // A failed inventory is not the same as a checkout that is absent from it, so no delete control is offered.
  if (projects.isError || deletions.isError) return <LoadFailure message={(projects.error ?? deletions.error)!.message}
    onRetry={() => { void projects.refetch(); void deletions.refetch(); }} />;
  return <ul className="checkout-deletions">{repositoryIDs.map((projectID) => {
    const project = projects.data?.find((item) => item.id === projectID);
    const latest = deletions.data?.find((item) => item.project_id === projectID);
    const name = project?.name ?? latest?.project_name ?? 'Checkout not reported by any worker';
    const busy = disabled || remove.isPending || retry.isPending;
    return <li key={projectID}>
      <div className="checkout-deletion-row">
        <Text size="xs">{name}{project ? ` · ${project.worker_name}` : ''}</Text>
        {latest && latest.state !== 'deleted' && latest.state !== 'refused' ? <Text size="xs">{deletionStates[latest.state] ?? latest.state}</Text>
          : latest?.state === 'refused' ? <Button size="compact-xs" variant="light" disabled={busy} onClick={() => retry.mutate(latest.id)}
            aria-label={`Retry deleting ${name}`}>Retry</Button>
            : latest?.state === 'deleted' ? <Text size="xs">{deletionStates.deleted}</Text>
              : project && <Button size="compact-xs" variant="subtle" color="red" disabled={busy}
                onClick={() => { remove.reset(); setTyped(''); setConfirming(projectID); }}
                aria-label={`Delete local checkout ${name}`}>Delete local checkout…</Button>}
      </div>
      {latest?.state === 'refused' && latest.error && <Text size="xs" className="form-error">{latest.error}</Text>}
      {retry.isError && retry.variables === latest?.id && <Text size="xs" className="form-error" role="alert">{retry.error.message}</Text>}
      {confirming === projectID && project && <div className="checkout-deletion-confirm">
        <Text size="xs">This permanently deletes the folder {project.name} on {project.worker_name}, including ignored files
          such as local configuration. The worker refuses if anything is uncommitted, stashed, or not pushed. GitHub is not
          changed.</Text>
        <TextInput size="xs" label={`Type ${project.name} to confirm`} value={typed} onChange={(event) => setTyped(event.currentTarget.value)} />
        <div className="checkout-deletion-actions">
          <Button size="compact-xs" variant="default" disabled={remove.isPending} onClick={() => setConfirming(null)}>Cancel</Button>
          <Button size="compact-xs" color="red" disabled={typed !== project.name || busy} loading={remove.isPending}
            onClick={() => remove.mutate({ projectID, name: typed })}>Delete local checkout</Button>
        </div>
        {remove.isError && <Text size="xs" className="form-error" role="alert">{remove.error.message}</Text>}
      </div>}
    </li>;
  })}</ul>;
}
