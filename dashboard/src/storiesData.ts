import { z } from 'zod';

const entrySchema = z.object({
  id: z.string(), kind: z.string(), text: z.string(), replies_to: z.string().default(''),
  affects: z.array(z.string()).default([]), outcome: z.string().default(''),
  author: z.string(), created_at: z.string(),
  attachment: z.object({ name: z.string(), content_type: z.string(), size: z.number(), sha256: z.string() }).optional(),
});
const revisionSchema = z.object({
  revision: z.number().int(), statement: z.string(), acceptance_criteria: z.array(z.string()).default([]),
  status: z.enum(['proposed', 'conflicting', 'confirmed', 'rejected']), by: z.string(), at: z.string(),
});
const requirementSchema = z.object({
  id: z.string(), kind: z.enum(['functional', 'non_functional']), sources: z.array(z.string()),
  revisions: z.array(revisionSchema).min(1), discovery_run_id: z.string().default(''),
  // The revision in force: a confirmed one stays so while later wording is pending; 0 when none is.
  effective_revision: z.number().int().default(0),
});
const discoverySchema = z.object({
  run_id: z.string(), agent_name: z.string(), requested_by: z.string(), created_at: z.string(),
  status: z.enum(['running', 'admitted', 'failed', 'waiting_for_decision', 'decided']),
  problems: z.array(z.string()).default([]),
  decision: z.object({
    question: z.string(), options: z.array(z.string()), answer: z.string().default(''), answered_by: z.string().default(''),
  }).optional(),
});
const proposalSchema = z.object({
  id: z.string(), title: z.string(), description: z.string().default(''), rationale: z.string().default(''),
  kind: z.enum(['objective', 'task']), requirement_ids: z.array(z.string()),
  status: z.enum(['proposed', 'approved', 'rejected', 'merged']), revision: z.number().int(),
  proposed_by: z.string(), decided_by: z.string().default(''), merged_into: z.string().default(''),
  objective_id: z.string().default(''), updated_at: z.string(),
  // Absent on proposals stored before it was recorded (#788).
  created_at: z.string().default(''),
  // The requirement revision each delivered requirement was pinned at when this proposal revision was made.
  requirement_revisions: z.record(z.string(), z.number().int()).default({}),
});
export const storySchema = z.object({
  id: z.string(), product_id: z.string(), title: z.string(), created_by: z.string().default(''),
  created_at: z.string(), updated_at: z.string(), entries: z.array(entrySchema),
  requirements: z.array(requirementSchema).default([]), discoveries: z.array(discoverySchema).default([]),
  proposals: z.array(proposalSchema).default([]),
});
export type Proposal = Story['proposals'][number];
export type Story = z.infer<typeof storySchema>;
export type Requirement = Story['requirements'][number];
export type Discovery = Story['discoveries'][number];

/** The first 8 characters of an ID, enough to tell records apart on screen; show the full ID in its title (#788). */
export function shortID(id: string) {
  return id.slice(0, 8);
}

/** The confirmed revision in force, which proposals deliver; undefined when none is. */
export function confirmedRevision(item: Requirement) {
  return item.revisions.find((revision) => revision.revision === item.effective_revision);
}

/** A later proposed or conflicting revision waiting beside the confirmed one; it is not in force (#631). */
export function pendingRevision(item: Requirement) {
  const latest = item.revisions[item.revisions.length - 1];
  const inForce = confirmedRevision(item);
  return inForce && latest.revision !== inForce.revision && latest.status !== 'rejected' ? latest : undefined;
}

/** The wording to show for a requirement: the confirmed revision in force, else its latest wording. */
export function requirementStatement(item: Requirement) {
  return (confirmedRevision(item) ?? item.revisions[item.revisions.length - 1]).statement;
}

/** Reads (no body) or POSTs/PATCHes JSON, and validates the response. Errors carry the server's message. */
export async function storyRequest<T>(url: string, schema: z.ZodType<T>, body?: unknown, method = 'POST'): Promise<T> {
  const response = await fetch(url, body === undefined ? undefined : {
    method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body),
  });
  if (!response.ok) throw new Error((await response.text()).trim() || `Request failed (${response.status})`, { cause: response.status });
  return schema.parse(await response.json());
}
