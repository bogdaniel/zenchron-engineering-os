import { Button, Text } from '@mantine/core';
import { useQuery } from '@tanstack/react-query';
import { z } from 'zod';
import { StateBadge } from './WorkGraphView';

const backlogSchema = z.array(z.object({
  item_id: z.string(), title: z.string(), kind: z.string(), state: z.string(), reason: z.string(),
  plan_revision: z.number().optional(), graph_id: z.string().optional(),
}));

const stateLabels: Record<string, string> = {
  eligible: 'Eligible', active: 'Active', blocked: 'Blocked', deferred: 'Deferred', needs_person: 'Needs a person',
  completed: 'Completed',
};

async function loadBacklog(productID: string) {
  const response = await fetch(`/api/v1/products/${encodeURIComponent(productID)}/backlog`);
  if (response.status === 404 || response.status === 403) throw new Error('You cannot see this product\'s backlog.');
  if (!response.ok) throw new Error((await response.text()).trim() || `Request failed (${response.status})`);
  return backlogSchema.parse(await response.json());
}

/**
 * Live approved-backlog view (#59): each leaf item under a delegation that advances the backlog, in the order Zenchron
 * selects work, with the durable reason it is eligible, active, blocked, deferred or waiting for a person.
 */
export function ProductBacklog({ productID }: { productID: string }) {
  const backlog = useQuery({ queryKey: ['product-backlog', productID], queryFn: () => loadBacklog(productID),
    retry: false, refetchInterval: 10_000 });
  if (backlog.isLoading) return <p role="status">Loading the approved backlog…</p>;
  if (backlog.isError) return <div role="alert" className="product-backlog-error">
    <Text size="xs">{backlog.error.message}</Text>
    <Button size="xs" variant="light" onClick={() => void backlog.refetch()}>Retry</Button>
  </div>;
  const entries = backlog.data ?? [];
  return <section className="product-backlog" aria-label="Approved backlog">
    <Text size="sm" fw={600}>Approved backlog</Text>
    {entries.length === 0
      ? <p className="story-requirements-note">No leaf work item is in scope yet.</p>
      : <ol className="product-backlog-list">
        {entries.map((entry) => <li key={entry.item_id}>
          <span className="product-backlog-title"><b>{entry.title}</b><small>{entry.kind}</small></span>
          <StateBadge state={stateLabels[entry.state] ?? entry.state} />
          <span className="product-backlog-reason">{entry.reason}</span>
        </li>)}
      </ol>}
  </section>;
}
