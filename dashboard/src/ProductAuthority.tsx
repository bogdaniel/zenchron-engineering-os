import { Button, Text } from '@mantine/core';
import { useQuery } from '@tanstack/react-query';
import { z } from 'zod';
import { loadProducts } from './productEditor';
import type { Product } from './productEditor';
import { projectsSchema } from './projects';
import { storyRequest } from './storiesData';

// GET /api/v1/products/{id}/engineering-policy: `configured: false` until a first version is saved.
const engineeringPolicySchema = z.union([
  z.object({ configured: z.literal(false) }),
  z.object({ version: z.number().int().positive(), digest: z.string(), updated_at: z.string(), updated_by: z.string().optional(),
    obligations: z.object({ min_reviews: z.number().int().min(0), reviewer_role: z.string().optional(),
      independence: z.array(z.string()).default([]), deterministic_routing: z.boolean().optional() }) }),
]);
type EngineeringPolicy = Exclude<z.infer<typeof engineeringPolicySchema>, { configured: false }>;

// product.delivery_delegation (#632), parsed here so one unreadable grant fails this card, not the whole workspace.
const deliveryGrantSchema = z.object({ delegated_by: z.string(), delegated_at: z.string(), delegate: z.string(), source: z.string(),
  repository_ids: z.array(z.string()), publish: z.boolean(), merge: z.boolean(), approve_plans: z.boolean().default(false),
  expires_at: z.iso.datetime({ offset: true }), paused: z.boolean().default(false) });
type DeliveryGrant = z.infer<typeof deliveryGrantSchema>;

// Mirrors deliveryDelegation.covers: a paused grant, or one at or past expires_at, has no effect.
function grantState(grant: DeliveryGrant) {
  if (grant.paused) return 'Paused';
  return Date.parse(grant.expires_at) <= Date.now() ? 'Expired' : 'Active';
}

const when = (value: string) => new Date(value).toLocaleString();

/** Read-only view of who may review and who may deliver for a product, as the control plane enforces it (#1030). */
export function ProductAuthority({ productID }: { productID: string }) {
  const products = useQuery({ queryKey: ['products'], queryFn: loadProducts, retry: false });
  const projects = useQuery({ queryKey: ['projects'], retry: false, queryFn: () => storyRequest('/api/v1/projects', projectsSchema) });
  const policy = useQuery({ queryKey: ['engineering-policy', productID], retry: false,
    queryFn: () => storyRequest(`/api/v1/products/${encodeURIComponent(productID)}/engineering-policy`, engineeringPolicySchema) });
  const product = products.data?.find((item) => item.id === productID);
  const names = new Map((projects.data ?? []).map((project) => [project.id, project.git_remote || project.name]));

  return <div className="product-authority">
    <section aria-label="Engineering policy">
      <Text fw={600} size="xs">Engineering policy</Text>
      {policy.isLoading && <p role="status">Loading engineering policy…</p>}
      {policy.isError && <Failure message={policy.error.message} onRetry={() => void policy.refetch()} />}
      {policy.data && ('configured' in policy.data
        ? <p className="story-requirements-note">No engineering policy is configured for this product.</p>
        : <PolicyFacts policy={policy.data} />)}
    </section>
    <section aria-label="Delivery delegation">
      <Text fw={600} size="xs">Delivery delegation</Text>
      {products.isLoading && <p role="status">Loading delivery delegation…</p>}
      {products.isError && <Failure message={products.error.message} onRetry={() => void products.refetch()} />}
      {products.data && !product && <p role="alert">This product is no longer available.</p>}
      {product && <GrantFacts product={product} others={products.data!.filter((item) => item.id !== productID)} names={names} />}
    </section>
  </div>;
}

function Failure({ message, onRetry }: { message: string; onRetry: () => void }) {
  return <div className="objective-github-actions">
    <Text role="alert" className="form-error">{message}</Text>
    <Button size="xs" variant="light" onClick={onRetry}>Retry</Button>
  </div>;
}

function PolicyFacts({ policy }: { policy: EngineeringPolicy }) {
  const { min_reviews, reviewer_role, independence, deterministic_routing } = policy.obligations;
  return <>
    <dl className="product-authority-facts">
      <dt>Version</dt><dd>Version {policy.version} · sha256:{policy.digest.slice(0, 12)}</dd>
      <dt>Changed</dt><dd>{policy.updated_by || 'Editor not recorded'} · {when(policy.updated_at)}</dd>
      <dt>Reviews</dt><dd>{min_reviews === 0 ? 'No review obligation: plans are not checked for reviews.'
        : `${min_reviews} ${min_reviews === 1 ? 'review' : 'reviews'} of each produce unit`}</dd>
      {reviewer_role && <><dt>Reviewer role</dt><dd>{reviewer_role}</dd></>}
      {min_reviews > 0 && <><dt>Independent in</dt>
        <dd>{independence.length ? independence.map((dimension) => dimension.replaceAll('_', ' ')).join(', ') : 'profile only'}</dd></>}
      <dt>Routing</dt><dd>{deterministic_routing ? 'Deterministic routing: first eligible profile by name' : 'Learned routing'}</dd>
    </dl>
    <p className="story-requirements-note">Plans already approved keep executing as approved; proposals are checked against the
      current version at approval. Earlier versions are not kept.</p>
  </>;
}

function GrantFacts({ product, others, names }: { product: Product; others: Product[]; names: Map<string, string> }) {
  // deliveryGrant accepts a grant from any product the caller sees that lists the repository, so name those too.
  const covering = others.filter((other) => other.delivery_delegation !== undefined).flatMap((other) => {
    const parsed = deliveryGrantSchema.safeParse(other.delivery_delegation);
    if (!parsed.success) return [{ id: other.id, text: `${other.name}: grant could not be read, so its repositories are unknown` }];
    if (!parsed.data.repository_ids.some((id) => product.repository_ids.includes(id))) return [];
    const grant = parsed.data;
    return [{ id: other.id, text: `${other.name}: ${grant.delegate} · ${grant.merge ? 'publish and merge' : 'publish'} · ${grantState(grant)}` }];
  });
  const siblings = covering.length > 0 && <div>
    <p className="story-requirements-note">Grants on other products also act on these repositories:</p>
    <ul className="product-authority-list">{covering.map((item) => <li key={item.id}>{item.text}</li>)}</ul>
  </div>;
  if (product.delivery_delegation === undefined) {
    return <><p className="story-requirements-note">No delivery delegation: publication and merges are authorized by a
      signed-in person.</p>{siblings}</>;
  }
  const parsed = deliveryGrantSchema.safeParse(product.delivery_delegation);
  if (!parsed.success) return <><p role="alert" className="form-error">This product's delivery delegation could not be read.</p>{siblings}</>;
  const grant = parsed.data;
  const state = grantState(grant);
  const missing = [!grant.merge && 'merge', !grant.approve_plans && 'approve plans'].filter(Boolean);
  return <>
    <dl className="product-authority-facts">
      <dt>Delegate</dt><dd>{grant.delegate}</dd>
      <dt>Granted by</dt><dd>{grant.delegated_by} · {when(grant.delegated_at)}</dd>
      <dt>Source</dt><dd>{grant.source || 'Not recorded'}</dd>
      <dt>State</dt><dd>{state} · expires {when(grant.expires_at)} (by this browser's clock)</dd>
      <dt>Repositories</dt><dd><ul className="product-authority-list">{grant.repository_ids.map((id) =>
        <li key={id}>{names.get(id) ?? `${id} (name not visible to you)`}</li>)}</ul></dd>
    </dl>
    {state !== 'Active' && <p className="story-requirements-note">No effect while {state.toLowerCase()}.</p>}
    <Text size="xs" fw={600}>The delegate may, in these repositories:</Text>
    <ul className="product-authority-list">
      <li>Publish verified candidates</li>
      <li>Cancel runs, and record work graph changes and run evidence</li>
      {grant.merge && <li>Merge pull requests, still only when every governed merge check passes (verified candidate,
        current independent reviews, CI and no outstanding change request, among others), with the delegating person's GitHub
        permission</li>}
    </ul>
    <Text size="xs" fw={600}>and, in this product:</Text>
    <ul className="product-authority-list">
      <li>Create objectives, requirements, decomposition requests and story proposals</li>
      {grant.approve_plans && <li>Approve plans through the ordinary approval path</li>}
    </ul>
    {missing.length > 0 && <p className="story-requirements-note">Not granted: {missing.join(', ')}.</p>}
    <p className="story-requirements-note">This grant is separate from the Plan approval delegation; neither one grants the
      other. Only the current grant is kept.</p>
    {siblings}
  </>;
}
