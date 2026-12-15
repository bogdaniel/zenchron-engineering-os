import { useState } from 'react';
import { Button, Select, Switch, Text } from '@mantine/core';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { z } from 'zod';
import { loadProducts } from './productEditor';
import { projectsSchema } from './projects';
import { storyRequest } from './storiesData';

const preferences = [
  { value: 'auto', label: 'Automatic' },
  { value: 'host_confined', label: 'Host, confined' },
  { value: 'isolated_vm', label: 'Isolated VM' },
];
const guardModes = [
  { value: 'off', label: 'Off' },
  { value: 'advisory', label: 'Advisory' },
  { value: 'required', label: 'Required' },
];
const policySchema = z.object({
  can_edit: z.boolean(),
  settings: z.object({
    revision: z.number(), vm_enabled: z.boolean(), default_preference: z.string(),
    repositories: z.record(z.string(), z.string()).optional().transform((value) => value ?? {}),
    products: z.record(z.string(), z.string()).optional().transform((value) => value ?? {}),
    mutation_guard: z.string().optional().transform((value) => value || 'off'),
    updated_by: z.string().optional(), updated_at: z.string().optional(),
    history: z.array(z.object({ revision: z.number(), by: z.string(), at: z.string(), summary: z.string() })).optional()
      .transform((value) => value ?? []),
  }),
  effective: z.array(z.object({ project_id: z.string(), worker_name: z.string(), preference: z.string(),
    reason: z.string(), refusal: z.string().optional() })).optional().transform((value) => value ?? []),
});
type Draft = { vmEnabled: boolean; preference: string; products: Record<string, string>; repositories: Record<string, string>;
  mutationGuard: string };

/**
 * Execution & Verification policy (#873). It chooses where verification runs within each worker's own worker.json,
 * which stays the ceiling: a requirement a worker cannot meet fails before verification instead of falling back.
 * Disabling VMs never disables verification. A run keeps the policy it was created under. Each repository shows what
 * the saved policy resolves to on each worker that has it, and the refusal a new run would get there.
 */
export function VerificationSettings({ designPreview }: { designPreview: boolean }) {
  const queryClient = useQueryClient();
  const policy = useQuery({ queryKey: ['verification-settings'], enabled: !designPreview, retry: false,
    queryFn: () => storyRequest('/api/v1/verification-settings', policySchema) });
  const projects = useQuery({ queryKey: ['projects'], enabled: !designPreview, retry: false,
    queryFn: () => storyRequest('/api/v1/projects', projectsSchema) });
  const products = useQuery({ queryKey: ['verification-products'], enabled: !designPreview, retry: false, queryFn: loadProducts });
  const [draft, setDraft] = useState<Draft | null>(null);
  const [message, setMessage] = useState<{ text: string; error: boolean } | null>(null);
  const [saving, setSaving] = useState(false);

  if (designPreview) {
    return <p className="story-requirements-note">Mock mode: the verification policy is read and changed in Live mode only.</p>;
  }
  if (policy.isLoading) return <p role="status">Loading the verification policy…</p>;
  if (policy.isError || !policy.data) {
    return <div role="alert" className="product-backlog-error"><Text size="xs">{policy.error?.message ?? 'Unavailable.'}</Text>
      <Button size="xs" variant="light" onClick={() => void policy.refetch()}>Retry</Button></div>;
  }
  const { settings, can_edit: canEdit, effective } = policy.data;
  const label = (value: string) => preferences.find((option) => option.value === value)?.label ?? value;
  const current: Draft = draft ?? { vmEnabled: settings.vm_enabled, preference: settings.default_preference,
    products: settings.products, repositories: settings.repositories, mutationGuard: settings.mutation_guard };
  const withoutVM = (values: Record<string, string>) => Object.fromEntries(Object.entries(values)
    .filter(([, value]) => value !== 'isolated_vm'));
  const options = preferences.filter((option) => current.vmEnabled || option.value !== 'isolated_vm');
  const update = (change: Partial<Draft>) => { setMessage(null); setDraft({ ...current, ...change }); };

  async function save() {
    setSaving(true);
    try {
      const response = await fetch('/api/v1/verification-settings', { method: 'PUT', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ expected_revision: settings.revision, vm_enabled: current.vmEnabled,
          default_preference: current.preference, products: current.products, repositories: current.repositories,
          mutation_guard: current.mutationGuard }) });
      if (!response.ok) {
        const text = (await response.text()).trim();
        throw new Error(response.status === 409 ? `${text} Reload to see the newer policy.` : text || `Save failed (${response.status})`);
      }
      setDraft(null);
      setMessage({ text: 'Verification policy saved. It applies to runs that have not started.', error: false });
      await queryClient.invalidateQueries({ queryKey: ['verification-settings'] });
    } catch (cause) {
      setMessage({ text: cause instanceof Error ? cause.message : 'Could not save the verification policy.', error: true });
    } finally {
      setSaving(false);
    }
  }

  return <section className="verification-settings" aria-label="Execution and verification">
    <p className="story-requirements-note">Revision {settings.revision}
      {settings.updated_by ? ` · changed by ${settings.updated_by}` : ' · default policy, never changed'}.
      {canEdit ? '' : ' Read-only: the local operator or a configured administrator may change it.'}</p>
    <Switch size="xs" label="Allow isolated VM verification" checked={current.vmEnabled} disabled={!canEdit}
      description={'Off verifies on the host, confined, and refuses VM requirements. Workers without host confinement '
        + '(Linux today) then fail verification instead of running it unconfined.'}
      onChange={(event) => update({ vmEnabled: event.currentTarget.checked, preference:
        !event.currentTarget.checked && current.preference === 'isolated_vm' ? 'auto' : current.preference,
        products: event.currentTarget.checked ? current.products : withoutVM(current.products),
        repositories: event.currentTarget.checked ? current.repositories : withoutVM(current.repositories) })} />
    <Select size="xs" label="Default for repositories" data={options} value={current.preference} disabled={!canEdit}
      allowDeselect={false} onChange={(value) => value && update({ preference: value })} />
    <Select size="xs" label="Mutation guard" data={guardModes} value={current.mutationGuard} disabled={!canEdit}
      allowDeselect={false} onChange={(value) => value && update({ mutationGuard: value })}
      description={'For a risky change, inverts up to three changed if guards and reruns the host verify groups on each. '
        + 'Advisory records the outcome; Required fails verification unless every mutant is detected.'} />
    {products.isError ? <p role="alert">Products could not be loaded: {products.error.message}</p>
      : (products.data ?? []).length > 0 && <details className="verification-settings-products">
        <summary>Product defaults ({Object.keys(current.products).length} set of {(products.data ?? []).length})</summary>
        <ul className="verification-settings-repositories" aria-label="Product verification defaults">
        {(products.data ?? []).map((product) => <li key={product.id}>
          <span>{product.name}</span>
          <Select size="xs" aria-label={`Verification default for ${product.name}`} disabled={!canEdit} allowDeselect={false}
            value={current.products[product.id] ?? 'inherit'} data={[{ value: 'inherit', label: 'Organization default' }, ...options]}
            onChange={(value) => {
              if (!value) return;
              const next = { ...current.products };
              if (value === 'inherit') delete next[product.id]; else next[product.id] = value;
              update({ products: next });
            }} />
        </li>)}
        </ul>
      </details>}
    <p className="story-requirements-note">A repository inherits its product's default; in several products, the most
      isolated default applies.</p>
    {projects.isError ? <p role="alert">Repositories could not be loaded: {projects.error.message}</p>
      : (projects.data ?? []).length === 0 ? <p className="story-requirements-note">No repository is connected yet.</p>
        : <ul className="verification-settings-repositories" aria-label="Repository verification">
          {(projects.data ?? []).map((project) => <li key={project.id}>
            <span>{project.git_remote || project.name}</span>
            <Select size="xs" aria-label={`Verification for ${project.git_remote || project.name}`} disabled={!canEdit}
              allowDeselect={false} value={current.repositories[project.id] ?? 'inherit'}
              data={[{ value: 'inherit', label: 'Inherit default' }, ...options]}
              onChange={(value) => {
                if (!value) return;
                const repositories = { ...current.repositories };
                if (value === 'inherit') delete repositories[project.id]; else repositories[project.id] = value;
                update({ repositories });
              }} />
            {effective.filter((item) => item.project_id === project.id && item.worker_name === project.worker_name)
              .map((item) => <Text key={item.worker_name} size="xs" className="verification-settings-effective"
                c={item.refusal ? 'yellow' : undefined}>
                {item.refusal ? 'Refused · ' : ''}Saved policy on {item.worker_name}: {label(item.preference)} ({item.reason})
                {item.refusal ? ` · ${item.refusal}` : ''}</Text>)}
          </li>)}
        </ul>}
    {canEdit && <div className="objective-github-actions">
      <Button size="xs" loading={saving} disabled={!draft} onClick={() => void save()}>Save verification policy</Button>
      <Button size="xs" variant="light" disabled={!draft || saving} onClick={() => { setDraft(null); setMessage(null); }}>Discard</Button>
    </div>}
    {message && <Text size="xs" role={message.error ? 'alert' : 'status'}>{message.text}</Text>}
    {settings.history.length > 0 && <details className="verification-settings-history"><summary>Changes</summary>
      <ul>{[...settings.history].reverse().map((change) => <li key={change.revision}>
        Revision {change.revision} · {change.by} · {new Date(change.at).toLocaleString()} · {change.summary}</li>)}</ul>
    </details>}
  </section>;
}
