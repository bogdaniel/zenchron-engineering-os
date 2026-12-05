import { useState } from 'react';
import type { FormEvent } from 'react';
import { Badge, Button, Select, Textarea, TextInput } from '@mantine/core';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { z } from 'zod';

const kindLabels: Record<string, string> = { attachment: 'Uploaded document' };
const entryKinds = [
  { value: 'conversation', label: 'Client conversation' }, { value: 'note', label: 'Note' },
  { value: 'question', label: 'Question' }, { value: 'answer', label: 'Answer' }, { value: 'decision', label: 'Decision' },
  { value: 'assumption', label: 'Assumption' }, { value: 'attachment_ref', label: 'Attachment reference' },
] as const;
const kindLabel = { ...kindLabels, ...Object.fromEntries(entryKinds.map((kind) => [kind.value, kind.label])) } as Record<string, string>;

const entrySchema = z.object({
  id: z.string(), kind: z.string(), text: z.string(), replies_to: z.string().default(''),
  author: z.string(), created_at: z.string(),
  attachment: z.object({ name: z.string(), content_type: z.string(), size: z.number(), sha256: z.string() }).optional(),
});
const storySchema = z.object({
  id: z.string(), product_id: z.string(), title: z.string(), created_by: z.string().default(''),
  created_at: z.string(), updated_at: z.string(), entries: z.array(entrySchema),
});
type Story = z.infer<typeof storySchema>;

async function request<T>(url: string, schema: z.ZodType<T>, body?: unknown): Promise<T> {
  const response = await fetch(url, body === undefined ? undefined : {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body),
  });
  if (!response.ok) throw new Error((await response.text()).trim() || `Request failed (${response.status})`);
  return schema.parse(await response.json());
}

function StoryEntries({ story }: { story: Story }) {
  const byID = new Map(story.entries.map((entry) => [entry.id, entry]));
  if (!story.entries.length) return <p>No entries yet. Record the client's own words first.</p>;
  return <ol className="workspace-story-entries" aria-label={`Entries in ${story.title}`}>
    {story.entries.map((entry) => <li key={entry.id} className={`workspace-story-entry ${entry.kind}`}>
      <Badge variant="light" size="xs">{kindLabel[entry.kind] ?? entry.kind}</Badge>
      {entry.replies_to && <small>Answers: {byID.get(entry.replies_to)?.text.slice(0, 80) ?? entry.replies_to}</small>}
      {entry.attachment ? <a href={`/api/v1/stories/${encodeURIComponent(story.id)}/attachments/${encodeURIComponent(entry.id)}`}>
        Download {entry.attachment.name} ({Math.ceil(entry.attachment.size / 1024)} KB)</a> : <p>{entry.text}</p>}
      <small>{entry.author} · {new Date(entry.created_at).toLocaleString()}</small>
    </li>)}
  </ol>;
}

function AppendEntry({ story, onSaved }: { story: Story; onSaved: (story: Story) => void }) {
  const [kind, setKind] = useState('conversation');
  const [text, setText] = useState('');
  const [repliesTo, setRepliesTo] = useState('');
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);
  const questions = story.entries.filter((entry) => entry.kind === 'question')
    .map((entry) => ({ value: entry.id, label: entry.text.slice(0, 80) }));

  async function uploadFile(chosen: File) {
    setSaving(true);
    setError('');
    try {
      const type = chosen.type || (chosen.name.endsWith('.md') ? 'text/markdown' : 'text/plain');
      const response = await fetch(`/api/v1/stories/${encodeURIComponent(story.id)}/attachments`, { method: 'POST',
        headers: { 'Content-Type': type, 'X-Zenchron-File-Name': chosen.name }, body: chosen });
      if (!response.ok) throw new Error((await response.text()).trim() || `Upload failed (${response.status})`);
      onSaved(storySchema.parse(await response.json()));
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not upload the document.');
    } finally {
      setSaving(false);
    }
  }

  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!text.trim() || saving) return;
    setSaving(true);
    setError('');
    try {
      onSaved(await request(`/api/v1/stories/${encodeURIComponent(story.id)}/entries`, storySchema,
        { kind, text, replies_to: kind === 'answer' ? repliesTo : '' }));
      setText('');
      setRepliesTo('');
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not save the entry.');
    } finally {
      setSaving(false);
    }
  }

  return <form className="workspace-story-append" onSubmit={save}>
    <Select size="xs" label="Entry type" data={entryKinds.map((item) => ({ ...item }))} value={kind} allowDeselect={false}
      onChange={(value) => setKind(value ?? 'conversation')} />
    {kind === 'answer' && <Select size="xs" label="Answers question" data={questions} value={repliesTo || null} required
      disabled={!questions.length} placeholder={questions.length ? 'Choose a question' : 'Record a question first'}
      onChange={(value) => setRepliesTo(value ?? '')} />}
    <Textarea size="xs" label="Entry text" value={text} minRows={3} maxLength={20000} required
      onChange={(event) => setText(event.currentTarget.value)} />
    {error && <p role="alert" className="work-unit-failure">{error}</p>}
    <Button type="submit" size="xs" loading={saving} disabled={!text.trim() || (kind === 'answer' && !repliesTo)}>
      Add entry</Button>
    <label className="story-upload">Upload a client document (PDF, image, text, Markdown or CSV; up to 5 MiB)
      <input type="file" accept=".pdf,.png,.jpg,.jpeg,.txt,.md,.csv" disabled={saving}
        onChange={(event) => { const chosen = event.currentTarget.files?.[0]; event.currentTarget.value = ''; if (chosen) void uploadFile(chosen); }} /></label>
  </form>;
}

/** Live discovery records for one product (#621). Entries are append-only; nothing here edits client material. */
export function WorkspaceStories({ productID }: { productID: string }) {
  const queryClient = useQueryClient();
  const queryKey = ['stories', productID];
  const stories = useQuery({ queryKey, retry: false, queryFn: () =>
    request(`/api/v1/products/${encodeURIComponent(productID)}/stories`, z.array(storySchema)) });
  const [selectedID, setSelectedID] = useState('');
  const [title, setTitle] = useState('');
  const [error, setError] = useState('');
  const [creating, setCreating] = useState(false);
  const selected = stories.data?.find((story) => story.id === selectedID) ?? stories.data?.[0];

  const store = (story: Story) => {
    queryClient.setQueryData<Story[]>(queryKey, (current = []) =>
      [story, ...current.filter((item) => item.id !== story.id)]);
    setSelectedID(story.id);
  };

  async function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!title.trim() || creating) return;
    setCreating(true);
    setError('');
    try {
      store(await request(`/api/v1/products/${encodeURIComponent(productID)}/stories`, storySchema, { title }));
      setTitle('');
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not create the story.');
    } finally {
      setCreating(false);
    }
  }

  if (stories.isLoading) return <p role="status">Loading stories…</p>;
  if (stories.isError) return <div role="alert"><p>Could not load stories.</p>
    <Button size="compact-xs" variant="light" onClick={() => void stories.refetch()}>Retry</Button></div>;
  return <div className="workspace-stories">
    <div className="workspace-story-list">
      <form onSubmit={create} className="workspace-story-create">
        <TextInput size="xs" label="New story title" value={title} maxLength={200}
          placeholder="e.g. Client kickoff: branded shop" onChange={(event) => setTitle(event.currentTarget.value)} />
        <Button type="submit" size="xs" loading={creating} disabled={!title.trim()}>Create story</Button>
        {error && <p role="alert" className="work-unit-failure">{error}</p>}
      </form>
      {stories.data?.length ? <ul aria-label="Stories">{stories.data.map((story) => <li key={story.id}>
        <button type="button" aria-pressed={story.id === selected?.id} onClick={() => setSelectedID(story.id)}>
          <b>{story.title}</b><small>{story.entries.length} entries · {new Date(story.updated_at).toLocaleDateString()}</small>
        </button></li>)}</ul> : <p>No stories yet. Start one to record a client conversation.</p>}
    </div>
    {selected && <section className="workspace-story-detail" aria-label={`Story ${selected.title}`}>
      <h4>{selected.title}</h4>
      <StoryEntries story={selected} />
      <AppendEntry story={selected} onSaved={store} />
    </section>}
  </div>;
}
