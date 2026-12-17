import { useEffect, useState } from 'react';
import { useForm } from '@mantine/form';
import { Button, Modal, MultiSelect, NumberInput, Select, Text, TextInput, Textarea } from '@mantine/core';
import { z } from 'zod';
import type { Project } from './projects';
import { loadWorkflows } from './workflowModel';
import { useQuery } from '@tanstack/react-query';

// Append-only workflow binding changes, oldest first (#626); shared by work items and product defaults.
export const workflowHistorySchema = z.array(z.object({ by: z.string().default(''), at: z.string(),
  from: z.string().default(''), to: z.string().default(''), version: z.number().int().nonnegative().default(0) })).default([]);

export const productSchema = z.object({
  id: z.string(),
  name: z.string(),
  description: z.string(),
  configuration_revision: z.number().int().nonnegative().optional(),
  default_workflow_id: z.string().optional(),
  workflow_history: workflowHistorySchema,
  monthly_budget_cents: z.number().int().nonnegative().optional(),
  repository_ids: z.array(z.string()),
  // Plan-approval delegation (#629); absent means every plan is approved by hand.
  delegation: z.object({ delegated_by: z.string(), delegated_at: z.string(), paused: z.boolean().default(false),
    workflow_ids: z.array(z.string()), agent_ids: z.array(z.string()), repository_ids: z.array(z.string()),
    max_parallel: z.number().int(), max_plans_per_item: z.number().int(), max_runs_per_month: z.number().int(),
    advance_backlog: z.boolean().default(false), max_active_items: z.number().int().optional() }).optional(),
  created_at: z.string(),
  updated_at: z.string(),
});
export const productsSchema = z.array(productSchema);
export const productInputSchema = z.object({
  name: z.string().trim().min(1, 'Add a product name').max(100),
  description: z.string().max(2000),
  default_workflow_id: z.string(),
  monthly_budget_cents: z.number().int().min(0).max(1_000_000_000, 'Budget must be at most $10,000,000'),
  repository_ids: z.array(z.string()),
  expected_revision: z.number().int().positive().optional(),
});
export type Product = z.infer<typeof productSchema>;
export type ProductInput = z.infer<typeof productInputSchema>;

export async function loadProducts() {
  const response = await fetch('/api/v1/products');
  if (!response.ok) throw new Error(`Could not load products (${response.status})`);
  return productsSchema.parse(await response.json());
}

type ProductEditorProps = {
  opened: boolean;
  live: boolean;
  product: Pick<Product, 'id' | 'name' | 'description' | 'repository_ids' | 'default_workflow_id'
    | 'monthly_budget_cents' | 'workflow_history' | 'configuration_revision'> | undefined;
  projects: Project[] | undefined;
  /** Why repositories cannot be linked here; the picker is disabled while it is set. */
  repositoryNote?: string;
  onClose: () => void;
  onSave: (input: ProductInput) => void;
  onClearError?: () => void;
  isSaving: boolean;
  error: string;
};

export function ProductEditor({
  opened, live, product, projects, repositoryNote, onClose, onSave, onClearError, isSaving, error,
}: ProductEditorProps) {
  const workflows = useQuery({ queryKey: ['workflows'], queryFn: loadWorkflows, enabled: opened && live });
  const [baseRevision, setBaseRevision] = useState<number | undefined>(undefined);
  const form = useForm<ProductInput>({
    initialValues: { name: '', description: '', repository_ids: [], default_workflow_id: '', monthly_budget_cents: 0 },
    validate: (values) => {
      const result = productInputSchema.safeParse(values);
      return result.success
        ? {}
        : Object.fromEntries(result.error.issues.map((issue) => [String(issue.path[0]), issue.message]));
    },
  });

  function loadProductValues() {
    form.setValues({
      name: product?.name ?? '',
      description: product?.description ?? '',
      repository_ids: product?.repository_ids ?? [],
      default_workflow_id: product?.default_workflow_id ?? '',
      monthly_budget_cents: product?.monthly_budget_cents ?? 0,
    });
    setBaseRevision(product ? (product.configuration_revision ?? 1) : undefined);
  }

  useEffect(() => {
    if (!opened) return;
    loadProductValues();
  }, [opened, product?.id]);

  const workflowName = (id: string) => id
    ? workflows.data?.find((workflow) => workflow.id === id)?.name ?? id : 'No default';
  const history = product?.workflow_history ?? [];

  const repositoryOptions = [
    ...(projects?.map((project) => ({ value: project.id, label: `${project.name} · ${project.worker_name}` })) ?? []),
    ...form.values.repository_ids.filter((id) => !projects?.some((project) => project.id === id)).map((id) => ({
      value: id,
      label: `Unavailable repository · ${id.slice(0, 8)}`,
    })),
  ];

  return (
    <Modal opened={opened} onClose={onClose} title={product ? 'Edit product' : 'Add product'} centered>
      <form onSubmit={form.onSubmit((values) => onSave(productInputSchema.parse({
        ...values,
        ...(product && baseRevision !== undefined ? { expected_revision: baseRevision } : {}),
      })))}>
        <TextInput label="Product name" required {...form.getInputProps('name')} />
        <Textarea label="Description" mt="sm" autosize minRows={2} maxRows={4}
          {...form.getInputProps('description')} />
        {live && <>
          <Select label="Default workflow for new objectives" placeholder="Choose when proposing a plan"
            data={workflows.data?.map((workflow) => ({ value: workflow.id, label: workflow.name })) ?? []}
            clearable mt="sm" value={form.values.default_workflow_id || null}
            onChange={(value) => form.setFieldValue('default_workflow_id', value ?? '')}
            disabled={workflows.isLoading || workflows.isError} />
          {workflows.isError && <Text className="form-error" role="alert">Workflow definitions could not be loaded.</Text>}
        </>}
        {history.length > 0 && <>
          <Text id="default-workflow-history" size="sm" fw={500} mt="sm">Default workflow history ({history.length})</Text>
          <ol aria-labelledby="default-workflow-history">{history.map((change, index) =>
            <li key={`${change.at}-${index}`}><Text size="sm">{new Date(change.at).toLocaleDateString()} · {change.by || 'Local workspace'}:{' '}
              {workflowName(change.from)} → {workflowName(change.to)}{change.version > 0 && ` (version ${change.version})`}</Text></li>)}
          </ol>
        </>}
        {live && <>
          <NumberInput label="Monthly budget (USD)" mt="sm" min={0} max={10_000_000} decimalScale={2}
            placeholder="No budget"
            description="Reporting only: shown against provider-reported cost, never enforced."
            value={form.values.monthly_budget_cents ? form.values.monthly_budget_cents / 100 : ''}
            onChange={(value) => form.setFieldValue('monthly_budget_cents',
              typeof value === 'number' ? Math.round(value * 100) : 0)}
            error={form.errors.monthly_budget_cents} />
        </>}
        <MultiSelect
          label="Repositories"
          description={repositoryNote ?? 'Only repository names and worker IDs are shared with the control plane.'}
          disabled={Boolean(repositoryNote)}
          data={repositoryOptions}
          searchable
          clearable
          mt="sm"
          {...form.getInputProps('repository_ids')}
        />
        {error && <div className="form-error" role="alert">
          <Text>{error}</Text>
          {product && baseRevision !== undefined && (product.configuration_revision ?? 1) > baseRevision && (
            <Button size="compact-xs" variant="light" type="button" mt="xs" onClick={() => {
              loadProductValues();
              onClearError?.();
            }}>Reload latest (rev {product.configuration_revision})</Button>
          )}
        </div>}
        <div className="workspace-form-actions">
          <Button variant="subtle" type="button" onClick={onClose}>Cancel</Button>
          <Button className="workspace-mock-add" type="submit" loading={isSaving}>Save product</Button>
        </div>
      </form>
    </Modal>
  );
}
