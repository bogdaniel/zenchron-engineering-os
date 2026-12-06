import { useState } from 'react';
import type { FormEvent } from 'react';
import { Button, Select, Text, TextInput } from '@mantine/core';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { loadProducts } from './productEditor';
import { projectsSchema } from './projects';
import { storyRequest } from './storiesData';

/**
 * Live form that references a document committed to one of the product's repositories at an exact commit (#558).
 * The control plane confirms the file exists at that commit on GitHub before recording anything.
 */
export function DesignReferenceForm({ productID }: { productID: string }) {
  const queryClient = useQueryClient();
  const products = useQuery({ queryKey: ['products'], queryFn: loadProducts, retry: false });
  const projects = useQuery({ queryKey: ['projects'], retry: false, queryFn: () => storyRequest('/api/v1/projects', projectsSchema) });
  const repositoryIDs = products.data?.find((product) => product.id === productID)?.repository_ids ?? [];
  const options = (projects.data ?? []).filter((project) => repositoryIDs.includes(project.id))
    .map((project) => ({ value: project.id, label: project.git_remote || project.name }));
  const [projectID, setProjectID] = useState('');
  const [path, setPath] = useState('');
  const [commit, setCommit] = useState('');
  const [title, setTitle] = useState('');
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);
  const complete = projectID && path.trim() && /^[0-9a-f]{40}$/i.test(commit.trim()) && title.trim();

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!complete || saving) return;
    setSaving(true);
    setError('');
    try {
      const response = await fetch(`/api/v1/products/${encodeURIComponent(productID)}/design-references`, { method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ project_id: projectID, path: path.trim(), commit: commit.trim().toLowerCase(), title: title.trim() }) });
      if (!response.ok) throw new Error((await response.text()).trim() || `Request failed (${response.status})`);
      setPath(''); setCommit(''); setTitle('');
      await queryClient.invalidateQueries({ queryKey: ['design-references', productID] });
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not add the design reference.');
    } finally {
      setSaving(false);
    }
  }

  return <form className="design-reference-form" aria-label="Add a design reference" onSubmit={submit}>
    <p className="story-requirements-note">Reference a document committed to a product repository at a full commit. Zenchron
      checks that the file exists there and never follows it to another commit.</p>
    <Select size="xs" label="Repository" data={options} value={projectID || null} onChange={(value) => setProjectID(value ?? '')}
      placeholder={options.length ? 'Choose a product repository' : 'No repository linked to this product'} />
    <TextInput size="xs" label="Path" placeholder="docs/design/checkout.md" value={path} maxLength={300}
      onChange={(event) => setPath(event.currentTarget.value)} />
    <TextInput size="xs" label="Commit" placeholder="40-character commit SHA" value={commit} maxLength={40}
      onChange={(event) => setCommit(event.currentTarget.value)} />
    <TextInput size="xs" label="Title" value={title} maxLength={200} onChange={(event) => setTitle(event.currentTarget.value)} />
    <Button type="submit" size="xs" loading={saving} disabled={!complete}>Add reference</Button>
    {error && <Text role="alert" className="form-error">{error}</Text>}
  </form>;
}
