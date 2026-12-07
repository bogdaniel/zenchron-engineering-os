import { Badge, Button } from '@mantine/core';
import { useQuery } from '@tanstack/react-query';
import { z } from 'zod';
import { livePageHref } from './livePageHref';
import { storyRequest } from './storiesData';

const coverageSchema = z.array(z.object({
  story_id: z.string(), story_title: z.string(), requirement_id: z.string(), statement: z.string(), revision: z.number(),
  covered: z.boolean(), delivered: z.boolean(), impacted: z.boolean(),
  items: z.array(z.object({ id: z.string(), title: z.string(), kind: z.string(), status: z.string(), accepted: z.boolean(),
    acceptance_basis: z.enum(['work_graphs', 'attestation', '']).default(''),
    revision: z.number(), stale: z.boolean() })),
  change_requests: z.array(z.object({ entry_id: z.string(), text: z.string(), status: z.enum(['open', 'approved', 'rejected']),
    decided_by: z.string().default('') })).nullable().optional().transform((items) => items ?? []),
}));
export type CoverageRow = z.infer<typeof coverageSchema>[number];

/** Every confirmed requirement of the product and the work that delivers it (#630). */
export function RequirementCoverage({ productID, sample }: { productID: string; sample?: CoverageRow[] }) {
  // Mock passes illustrative rows and never reads the control plane.
  const coverage = useQuery({ queryKey: ['coverage', productID], retry: false, enabled: !sample,
    queryFn: () => storyRequest(`/api/v1/products/${encodeURIComponent(productID)}/coverage`, coverageSchema) });
  if (!sample && coverage.isLoading) return <p role="status" className="story-requirements-note">Loading requirement coverage…</p>;
  if (!sample && coverage.isError) return <div role="alert"><p className="story-requirements-note">Could not load requirement coverage.</p>
    <Button size="compact-xs" variant="light" onClick={() => void coverage.refetch()}>Retry</Button></div>;
  const rows = sample ?? coverage.data ?? [];
  const delivered = rows.filter((row) => row.delivered).length;
  return <section className="story-requirements requirement-coverage" aria-label="Requirements coverage">
    <h4>Requirements coverage ({delivered} of {rows.length} delivered)</h4>
    <p className="story-requirements-note">Delivered means every work item for the requirement was accepted by a person.
      Impacted means a work item was approved against an older revision of the requirement.</p>
    {rows.length === 0 ? <p>No confirmed requirements yet.</p> : <ul className="story-requirement-list">{rows.map((row) =>
      <li key={row.requirement_id} className="story-requirement">
        <div className="story-requirement-head">
          <Badge size="xs" variant="light" color={row.delivered ? 'teal' : row.covered ? 'violet' : 'gray'}>
            {row.delivered ? 'delivered' : row.covered ? 'in delivery' : 'not covered'}</Badge>
          {row.impacted && <Badge size="xs" variant="light" color="orange">changed since approval</Badge>}
          {row.change_requests.some((change) => change.status === 'open') &&
            <Badge size="xs" variant="light" color="yellow">change requested</Badge>}
          <small>{row.story_title} · revision {row.revision}</small>
        </div>
        <p>{row.statement}</p>
        {row.items.length > 0 && <ul aria-label={`Work delivering ${row.statement}`}>{row.items.map((item) => <li key={item.id}>
          <a href={livePageHref('objectives', { objective: item.id })}>{item.title}</a> · {item.status.replace('_', ' ')}
          {item.accepted && (item.acceptance_basis === 'work_graphs' ? ' · accepted (verified by WorkGraph)' : ' · accepted (attested manually)')}{item.stale && ` · approved at revision ${item.revision}`}</li>)}</ul>}
        {row.change_requests.length > 0 && <ul aria-label={`Change requests for ${row.statement}`}>{row.change_requests.map((change) =>
          <li key={change.entry_id}>Change request · {change.status}{change.decided_by && ` by ${change.decided_by}`} · {change.text}</li>)}</ul>}
      </li>)}</ul>}
  </section>;
}
