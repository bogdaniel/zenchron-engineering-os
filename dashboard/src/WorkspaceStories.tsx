import { useState } from 'react';
import type { FormEvent } from 'react';
import { Badge, Button, MultiSelect, Select, Text, Textarea, TextInput } from '@mantine/core';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { z } from 'zod';
import { RequirementCoverage } from './RequirementCoverage';
import { StoryProposals } from './StoryProposals';
import { authorName } from './authorName';
import { StoryRequirements } from './StoryRequirements';
import { objectivesSchema } from './objectivesView';
import { requirementStatement, storyRequest as request, storySchema } from './storiesData';
import type { storyPreview } from './story-preview';
import type { Story } from './storiesData';

const kindLabels: Record<string, string> = { attachment: 'Uploaded document' };
const entryKinds = [
  { value: 'conversation', label: 'Client conversation' }, { value: 'note', label: 'Note' },
  { value: 'question', label: 'Question' }, { value: 'answer', label: 'Answer' }, { value: 'decision', label: 'Decision' },
  { value: 'assumption', label: 'Assumption' }, { value: 'attachment_ref', label: 'Attachment reference' },
  { value: 'change_request', label: 'Change request' },
] as const;
const kindLabel = { ...kindLabels, ...Object.fromEntries(entryKinds.map((kind) => [kind.value, kind.label])) } as Record<string, string>;

function StoryEntries({ story }: { story: Story }) {
  const byID = new Map(story.entries.map((entry) => [entry.id, entry]));
  if (!story.entries.length) return <p>No entries yet. Record the client's own words first.</p>;
  return <ol className="workspace-story-entries" aria-label={`Entries in ${story.title}`}>
    {story.entries.map((entry) => <li key={entry.id} className={`workspace-story-entry ${entry.kind}`}>
      <Badge variant="light" size="xs">{kindLabel[entry.kind] ?? entry.kind}</Badge>
      {entry.replies_to && <small>{entry.outcome ? `Decision (${entry.outcome}) on` : 'Answers'}: {byID.get(entry.replies_to)?.text.slice(0, 80) ?? entry.replies_to}</small>}
      {entry.affects.length > 0 && <small>Affects {entry.affects.length} requirement{entry.affects.length === 1 ? '' : 's'}: {entry.affects
        .map((id) => {
          const requirement = story.requirements.find((candidate) => candidate.id === id);
          return requirement ? requirementStatement(requirement).slice(0, 60) : id;
        }).join('; ')}</small>}
      {entry.attachment ? <a href={`/api/v1/stories/${encodeURIComponent(story.id)}/attachments/${encodeURIComponent(entry.id)}`}>
        Download {entry.attachment.name} ({Math.ceil(entry.attachment.size / 1024)} KB)</a> : <p>{entry.text}</p>}
      <small>{authorName(entry.author)} · {new Date(entry.created_at).toLocaleString()}</small>
    </li>)}
  </ol>;
}

function AppendEntry({ story, onSaved }: { story: Story; onSaved: (story: Story) => void }) {
  const [kind, setKind] = useState('conversation');
  const [text, setText] = useState('');
  const [repliesTo, setRepliesTo] = useState('');
  const [affects, setAffects] = useState<string[]>([]);
  const [outcome, setOutcome] = useState('');
  const requirements = story.requirements.map((requirement) => ({ value: requirement.id,
    label: requirementStatement(requirement).slice(0, 80) }));
  const decided = new Set(story.entries.filter((entry) => entry.outcome).map((entry) => entry.replies_to));
  const openChanges = story.entries.filter((entry) => entry.kind === 'change_request' && !decided.has(entry.id))
    .map((entry) => ({ value: entry.id, label: entry.text.slice(0, 80) }));
  // A change request decided elsewhere leaves the choice; a stale reply would only be refused.
  if (kind === 'decision' && repliesTo && !openChanges.some((change) => change.value === repliesTo)) {
    setRepliesTo('');
    setOutcome('');
  }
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
        { kind, text, replies_to: kind === 'answer' || (kind === 'decision' && outcome) ? repliesTo : '',
          ...(kind === 'change_request' ? { affects } : {}), ...(kind === 'decision' && outcome ? { outcome } : {}) }));
      setText('');
      setRepliesTo('');
      setAffects([]);
      setOutcome('');
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not save the entry.');
    } finally {
      setSaving(false);
    }
  }

  return <form className="workspace-story-append" onSubmit={save}>
    <Select size="xs" label="Entry type" data={entryKinds.map((item) => ({ ...item }))} value={kind} allowDeselect={false}
      onChange={(value) => { setKind(value ?? 'conversation'); setRepliesTo(''); setOutcome(''); setAffects([]); }} />
    {kind === 'answer' && <Select size="xs" label="Answers question" data={questions} value={repliesTo || null} required
      disabled={!questions.length} placeholder={questions.length ? 'Choose a question' : 'Record a question first'}
      onChange={(value) => setRepliesTo(value ?? '')} />}
    {kind === 'change_request' && <MultiSelect size="xs" label="Affected requirements" data={requirements} value={affects}
      required placeholder={requirements.length ? 'Choose requirements' : 'Record a requirement first'} disabled={!requirements.length}
      onChange={setAffects} />}
    {kind === 'decision' && openChanges.length > 0 && <>
      <Select size="xs" label="Decides change request (optional)" data={openChanges} value={repliesTo || null} clearable
        onChange={(value) => { setRepliesTo(value ?? ''); if (!value) setOutcome(''); }} />
      {repliesTo && <Select size="xs" label="Outcome" data={[{ value: 'approved', label: 'Approved' }, { value: 'rejected', label: 'Rejected' }]}
        value={outcome || null} required onChange={(value) => setOutcome(value ?? '')} />}
    </>}
    <Textarea size="xs" label="Entry text" value={text} minRows={3} maxLength={20000} required
      onChange={(event) => setText(event.currentTarget.value)} />
    {error && <p role="alert" className="work-unit-failure">{error}</p>}
    <Button type="submit" size="xs" loading={saving} disabled={!text.trim() || (kind === 'answer' && !repliesTo) || (kind === 'change_request' && !affects.length) ||
      (kind === 'decision' && Boolean(repliesTo) && !outcome)}>
      Add entry</Button>
    <label className="story-upload">Upload a client document (PDF, image, text, Markdown or CSV; up to 5 MiB)
      <input type="file" accept=".pdf,.png,.jpg,.jpeg,.txt,.md,.csv" disabled={saving}
        onChange={(event) => { const chosen = event.currentTarget.files?.[0]; event.currentTarget.value = ''; if (chosen) void uploadFile(chosen); }} /></label>
  </form>;
}

/**
 * Discovery records for one product (#621). Entries are append-only; nothing here edits client material. Mock passes
 * illustrative `sample` data: nothing is read from or sent to the control plane and every action is disabled.
 */
export function WorkspaceStories({ productID, sample }: { productID: string; sample?: typeof storyPreview }) {
  const queryClient = useQueryClient();
  const [search, setSearch] = useState('');
  const query = search.trim();
  const queryKey = ['stories', productID, query];
  // While a discovery pass runs, reread so its admitted result appears without a manual reload.
  const stories = useQuery({ queryKey, retry: false, enabled: !sample,
    placeholderData: (previous) => previous,
    refetchInterval: (query) => query.state.data?.some((story) => story.discoveries.some((pass) => pass.status === 'running')) ? 3_000 : false,
    queryFn: () =>
    request(`/api/v1/products/${encodeURIComponent(productID)}/stories${query ? `?q=${encodeURIComponent(query)}` : ''}`,
      z.array(storySchema)) });
  const [selectedID, setSelectedID] = useState('');
  // Existing work items a proposal can add its requirements to instead of creating one (#623).
  const workItems = useQuery({ queryKey: ['product-work-items', productID], retry: false, enabled: !sample,
    queryFn: async () => (await request('/api/v1/objectives', objectivesSchema, undefined, 'GET'))
      .filter((item) => item.product_id === productID) });
  const [title, setTitle] = useState('');
  const [error, setError] = useState('');
  const [creating, setCreating] = useState(false);
  // Mock filters its sample locally, the same way the control plane matches a title or entry text.
  const lowered = query.toLowerCase();
  const list = sample ? sample.stories.filter((story) => !lowered || [story.title, ...story.entries.map((entry) => entry.text)]
    .some((text) => text.toLowerCase().includes(lowered))) : stories.data;
  const selected = list?.find((story) => story.id === selectedID) ?? list?.[0];

  const store = (story: Story) => {
    queryClient.setQueryData<Story[]>(['stories', productID, ''], (current = []) =>
      [story, ...current.filter((item) => item.id !== story.id)]);
    // Filtered listings are reread, since the change may make a story match or stop matching.
    void queryClient.invalidateQueries({ queryKey: ['stories', productID], predicate: (cached) => cached.queryKey[2] !== '' });
    setSelectedID(story.id);
    // Coverage is derived from the stories (requirements, change requests), so it is read again after any change.
    void queryClient.invalidateQueries({ queryKey: ['coverage', story.product_id] });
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

  if (!sample && stories.isLoading) return <p role="status" className="story-requirements-note">Loading stories…</p>;
  if (!sample && stories.isError) return <div role="alert"><Text className="form-error">Could not load stories.</Text>
    <Button size="compact-xs" variant="light" onClick={() => void stories.refetch()}>Retry</Button></div>;
  return <>
    {sample && <p className="story-requirements-note" role="note">Illustrative sample data. Recording entries, discovery,
      confirmation and proposals are available in Live.</p>}
    <RequirementCoverage productID={productID} sample={sample?.coverage} />
    <div className="workspace-stories">
    <div className="workspace-story-list">
      <fieldset className="story-actions" disabled={Boolean(sample)}>
      <form onSubmit={create} className="workspace-story-create">
        <TextInput size="xs" label="New story title" value={title} maxLength={200}
          placeholder="e.g. Client kickoff: branded shop" onChange={(event) => setTitle(event.currentTarget.value)} />
        <Button type="submit" size="xs" loading={creating} disabled={!title.trim()}>Create story</Button>
        {error && <p role="alert" className="work-unit-failure">{error}</p>}
      </form>
      </fieldset>
      <TextInput size="xs" type="search" label="Search stories" value={search} maxLength={200}
        placeholder="Title or entry text" onChange={(event) => setSearch(event.currentTarget.value)} />
      {list?.length ? <ul aria-label="Stories">{list.map((story) => <li key={story.id}>
        <button type="button" aria-pressed={story.id === selected?.id} onClick={() => setSelectedID(story.id)}>
          <b>{story.title}</b><small>{story.entries.length} entries · {new Date(story.updated_at).toLocaleDateString()}</small>
        </button></li>)}</ul> : <p>{query ? 'No stories match this search.' : 'No stories yet. Start one to record a client conversation.'}</p>}
    </div>
    {selected && <section className="workspace-story-detail" aria-label={`Story ${selected.title}`}>
      <h4>{selected.title}</h4>
      <StoryEntries story={selected} />
      <fieldset className="story-actions" disabled={Boolean(sample)}>
        <AppendEntry story={selected} onSaved={store} />
        <StoryRequirements story={selected} onSaved={store} sample={Boolean(sample)} />
        {workItems.isError && <div role="alert" className="story-requirements-note">Could not load this product's work
          items, so proposals can only create new ones. <Button size="compact-xs" variant="light"
          onClick={() => void workItems.refetch()}>Retry</Button></div>}
        <StoryProposals story={selected} onSaved={store} workItems={workItems.data ?? []} />
      </fieldset>
    </section>}
  </div>
  </>;
}
