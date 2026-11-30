import { Button, Modal, Text } from '@mantine/core';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { CheckoutDeletions } from './CheckoutDeletions';
import { productsSchema } from './productEditor';

async function loadArchived() {
  const response = await fetch('/api/v1/products?archived=true');
  if (!response.ok) throw new Error(`Could not load archived products (${response.status})`);
  return productsSchema.parse(await response.json());
}

/** Lists the caller's archived products and returns one to the catalog. Live only; nothing is created or deleted. */
export function ArchivedProducts({ opened, onClose, onRestored }: {
  opened: boolean; onClose: () => void; onRestored: (productID: string) => void;
}) {
  const queryClient = useQueryClient();
  const archived = useQuery({ queryKey: ['products', 'archived'], queryFn: loadArchived, enabled: opened });
  const restore = useMutation({
    mutationFn: async (productID: string) => {
      const response = await fetch(`/api/v1/products/${productID}/restore`, { method: 'POST' });
      if (!response.ok) throw new Error((await response.text()).trim() || `Could not restore the product (${response.status})`);
      return productID;
    },
    onSuccess: async (productID) => {
      await queryClient.invalidateQueries({ queryKey: ['products'] });
      onRestored(productID);
    },
  });
  return <Modal opened={opened}
    onClose={() => { if (!restore.isPending) { restore.reset(); onClose(); } }}
    closeOnEscape={!restore.isPending} closeOnClickOutside={!restore.isPending} withCloseButton={!restore.isPending}
    title="Archived products" centered>
    {archived.isLoading ? <Text size="sm" role="status">Loading archived products…</Text>
      : archived.isError ? <Text size="sm" role="alert">{archived.error.message}</Text>
        : !archived.data?.length ? <Text size="sm">No archived products.</Text>
          : <ul className="workspace-archived-products">{archived.data.map((product) => <li key={product.id}>
            <div className="workspace-archived-product">
            <span>{product.name}</span>
            <Button size="compact-xs" variant="light" loading={restore.isPending && restore.variables === product.id}
              disabled={restore.isPending}
              onClick={() => { if (!restore.isPending) restore.mutate(product.id); }}
              aria-label={`Restore ${product.name}`}>Restore</Button>
            </div>
            <CheckoutDeletions productID={product.id} repositoryIDs={product.repository_ids} disabled={restore.isPending} />
          </li>)}</ul>}
    {restore.isError && <Text className="form-error" role="alert" mt="xs">{restore.error.message}</Text>}
    <Text size="xs" mt="sm" c="dimmed">Restoring returns the product to the list with its history and knowledge.</Text>
  </Modal>;
}
