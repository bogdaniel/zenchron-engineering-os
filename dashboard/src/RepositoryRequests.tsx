import { Anchor, Button, Checkbox, Modal, Select, Text, TextInput } from '@mantine/core';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { z } from 'zod';

const requestSchema = z.object({
  id: z.string(), owner: z.string(), name: z.string(), private: z.boolean(), worker_name: z.string(), state: z.string(),
  repository_url: z.string().optional(), error: z.string().optional(), product_id: z.string().optional(),
});
const requestsSchema = z.array(requestSchema);
type RepositoryRequest = z.infer<typeof requestSchema>;
const sessionSchema = z.object({ local: z.boolean(), login: z.string() });
const workersSchema = z.array(z.object({ id: z.string(), name: z.string(), status: z.string() }));

/** What each request state means to the owner, and whether it waits on them. */
const stateLabels: Record<string, string> = {
  awaiting_authorization: 'Waiting for your GitHub authorization',
  creating: 'Creating on GitHub — if this stays, check GitHub before retrying',
  created: 'Created on GitHub; waiting for the worker',
  failed: 'Not created',
  cloning: 'Worker is cloning',
  clone_failed: 'Clone failed',
  cloned: 'Cloned; waiting for the worker to report the checkout',
  registering: 'Confirming the repository on GitHub',
  registered: 'Product registered',
  registration_failed: 'Registration failed',
};
const retryableStates = new Set(['cloning', 'clone_failed', 'registration_failed']);

async function load<T>(path: string, schema: z.ZodType<T>, label: string): Promise<T> {
  const response = await fetch(path);
  if (!response.ok) throw new Error(`Could not load ${label} (${response.status})`);
  return schema.parse(await response.json());
}

async function post(path: string, body?: unknown) {
  const response = await fetch(path, { method: 'POST', headers: body ? { 'Content-Type': 'application/json' } : undefined,
    body: body ? JSON.stringify(body) : undefined });
  if (!response.ok) throw new Error((await response.text()).trim() || `Request failed (${response.status})`);
  return response.json() as Promise<unknown>;
}

/** Creates a GitHub repository for a new product (#540) and follows each request until its product is registered. */
export function RepositoryRequests({ opened, onClose, onOpenProduct }: {
  opened: boolean; onClose: () => void; onOpenProduct: (productID: string) => void;
}) {
  const queryClient = useQueryClient();
  const session = useQuery({ queryKey: ['repository-requests', 'session'], enabled: opened, retry: false,
    queryFn: () => load('/api/v1/auth/session', sessionSchema, 'your session') });
  const workers = useQuery({ queryKey: ['repository-requests', 'workers'], enabled: opened, retry: false,
    queryFn: () => load('/api/v1/workers', workersSchema, 'workers') });
  const requests = useQuery({ queryKey: ['repository-requests'], enabled: opened, retry: false, refetchInterval: opened ? 5000 : false,
    queryFn: () => load('/api/v1/repository-requests', requestsSchema, 'repository requests') });
  const [name, setName] = useState('');
  const [isPrivate, setIsPrivate] = useState(true);
  const [workerID, setWorkerID] = useState<string | null>(null);
  const owner = session.data && !session.data.local ? session.data.login : '';
  const onlineWorkers = (workers.data ?? []).filter((worker) => worker.status === 'online');
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['repository-requests'] });
  // Only the latest operation's failure is shown; starting another operation clears it.
  const [operationError, setOperationError] = useState('');
  const operation = { onMutate: () => setOperationError(''), onError: (error: Error) => setOperationError(error.message) };
  const create = useMutation({
    mutationFn: () => post('/api/v1/repository-requests', { owner, name: name.trim(), private: isPrivate, worker_id: workerID }),
    ...operation,
    onSuccess: async () => { setName(''); await refresh(); },
  });
  const authorize = useMutation({
    mutationFn: async (id: string) => z.object({ url: z.string().url() }).parse(await post(`/api/v1/repository-requests/${id}/authorize`)),
    ...operation,
    onSuccess: ({ url }) => window.location.assign(url),
  });
  const retry = useMutation({
    mutationFn: (id: string) => post(`/api/v1/repository-requests/${id}/retry`),
    ...operation,
    onSuccess: refresh,
  });
  // The product list is refetched first, so the workspace never shows another cached product for the new ID.
  const openProduct = useMutation({
    mutationFn: async (productID: string) => {
      await queryClient.refetchQueries({ queryKey: ['products'], exact: true });
      return productID;
    },
    ...operation,
    onSuccess: onOpenProduct,
  });
  const busy = create.isPending || authorize.isPending || retry.isPending || openProduct.isPending;
  const action = (request: RepositoryRequest) => {
    if (request.state === 'awaiting_authorization') return <Button size="compact-xs" disabled={busy}
      loading={authorize.isPending && authorize.variables === request.id} onClick={() => authorize.mutate(request.id)}
      aria-label={`Authorize ${request.owner}/${request.name} on GitHub`}>Authorize on GitHub</Button>;
    if (retryableStates.has(request.state)) return <Button size="compact-xs" variant="light" disabled={busy}
      loading={retry.isPending && retry.variables === request.id} onClick={() => retry.mutate(request.id)}
      aria-label={`Retry ${request.owner}/${request.name}`}>Retry</Button>;
    if (request.state === 'registered' && request.product_id) return <Button size="compact-xs" variant="light" disabled={busy}
      loading={openProduct.isPending && openProduct.variables === request.product_id}
      onClick={() => openProduct.mutate(request.product_id!)} aria-label={`Open product ${request.name}`}>Open product</Button>;
    return null;
  };
  return <Modal opened={opened} onClose={() => { if (!busy) onClose(); }} closeOnEscape={!busy} closeOnClickOutside={!busy}
    title="New repository" centered size="lg">
    {session.isError ? <LoadFailure message={session.error.message} onRetry={() => void session.refetch()} />
      : session.isLoading ? <Text size="sm" role="status">Loading your session…</Text>
      : session.data?.local ? <Text size="sm" role="status">Sign in with GitHub to create a repository.</Text>
      : <form className="repository-request-form" onSubmit={(event) => { event.preventDefault(); create.mutate(); }}>
        <TextInput label="Owner" value={owner} readOnly description="Your GitHub account" />
        <TextInput label="Repository name" value={name} onChange={(event) => setName(event.currentTarget.value)} required
          maxLength={100} />
        <Select label="Clone on worker" data={onlineWorkers.map((worker) => ({ value: worker.id, label: worker.name }))}
          value={workerID} onChange={setWorkerID} required placeholder={workers.isLoading ? 'Loading workers…' : 'Choose an online worker'}
          nothingFoundMessage="No online workers" />
        {workers.isError && <LoadFailure message={workers.error.message} onRetry={() => void workers.refetch()} />}
        <Checkbox label="Private repository" checked={isPrivate} onChange={(event) => setIsPrivate(event.currentTarget.checked)} />
        <Button type="submit" disabled={busy || !owner || !name.trim() || !workerID} loading={create.isPending}>Create request</Button>
        <Text size="xs" c="dimmed">Nothing is created until you authorize on GitHub. The worker clones with its own Git
          credentials and serves repositories of the GitHub account it is signed in to.</Text>
      </form>}
    {operationError && <Text className="form-error" role="alert" mt="xs">{operationError}</Text>}
    <Text fw={600} size="sm" mt="md" component="h3">Requests</Text>
    {requests.isLoading ? <Text size="sm" role="status">Loading requests…</Text>
      : requests.isError ? <LoadFailure message={requests.error.message} onRetry={() => void requests.refetch()} />
        : !requests.data?.length ? <Text size="sm">No repository requests.</Text>
          : <ul className="repository-requests">{requests.data.map((request) => <li key={request.id}>
            <div className="repository-request-text">
              <Text size="sm" fw={600} className="repository-request-name">{request.owner}/{request.name}
                {request.private ? ' · private' : ' · public'}</Text>
              <Text size="xs">{stateLabels[request.state] ?? request.state} · {request.worker_name}</Text>
              {request.error && <Text size="xs" className="form-error">{request.error}</Text>}
              {request.repository_url && <Anchor size="xs" href={request.repository_url} target="_blank" rel="noreferrer">
                {request.repository_url}</Anchor>}
            </div>
            {action(request)}
          </li>)}</ul>}
  </Modal>;
}

/** A failed load, said plainly, with a way to try again. */
export function LoadFailure({ message, onRetry }: { message: string; onRetry: () => void }) {
  return <div className="load-failure" role="alert">
    <Text size="sm">{message}</Text>
    <Button size="compact-xs" variant="light" onClick={onRetry}>Try again</Button>
  </div>;
}
