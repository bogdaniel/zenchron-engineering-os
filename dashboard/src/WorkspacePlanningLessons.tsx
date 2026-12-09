import { useState } from 'react';
import type { FormEvent } from 'react';
import { Badge, Button, Select, Textarea } from '@mantine/core';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { z } from 'zod';
import { authorName } from './authorName';
import './workspace-intelligence.css';

// GET /api/v1/planning-lessons (#822, #840): advisory lessons from recorded failures and reviews. They change no rule.
const lessonSchema = z.object({
  id: z.string(), line: z.string(), latest_at: z.string().optional(),
  status: z.enum(['active', 'stale', 'superseded', 'suppressed', 'corrected']),
  override: z.object({ action: z.string(), advice: z.string().optional(), reason: z.string(), by: z.string(),
    at: z.string() }).optional(),
});
export const lessonsSchema = z.object({ repository: z.string(),
  lessons: z.array(lessonSchema).nullish().transform((v) => v ?? []) });
export type PlanningLessons = z.infer<typeof lessonsSchema>;
type Lesson = PlanningLessons['lessons'][number];
type Action = 'suppress' | 'correct' | 'restore';

async function loadLessons(repository: string): Promise<PlanningLessons> {
  const response = await fetch(`/api/v1/planning-lessons?${new URLSearchParams({ repository })}`);
  if (!response.ok) throw new Error(`${response.status}: ${(await response.text()).trim() || 'lessons request failed'}`);
  const parsed = lessonsSchema.safeParse(await response.json());
  if (!parsed.success) throw new Error('the control plane answered with an unexpected shape');
  return parsed.data;
}

function LessonOverride({ repository, lesson }: { repository: string; lesson: Lesson }) {
  const queryClient = useQueryClient();
  const actions: Action[] = lesson.status === 'suppressed' || lesson.status === 'corrected' ? ['restore'] : ['suppress', 'correct'];
  const [action, setAction] = useState<Action | null>(null);
  const [reason, setReason] = useState('');
  const [advice, setAdvice] = useState('');
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!action || !reason.trim() || (action === 'correct' && !advice.trim()) || saving) return;
    setSaving(true);
    setError('');
    try {
      const response = await fetch('/api/v1/planning-lessons/overrides', { method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ repository, lesson: lesson.id, action, reason: reason.trim(),
          ...(action === 'correct' ? { advice: advice.trim() } : {}) }) });
      if (!response.ok) throw new Error(`${response.status}: ${(await response.text()).trim() || 'override refused'}`);
      await queryClient.invalidateQueries({ queryKey: ['planning-lessons', repository] });
      setAction(null);
      setReason('');
      setAdvice('');
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not record the override.');
    } finally {
      setSaving(false);
    }
  }
  if (!action) return <div className="planning-lesson-actions">{actions.map((item) =>
    <Button key={item} size="compact-xs" variant="subtle" onClick={() => setAction(item)}>
      {item === 'suppress' ? 'Suppress' : item === 'correct' ? 'Correct' : 'Restore'}</Button>)}</div>;
  return <form className="planning-lesson-form" aria-label={`${action} lesson ${lesson.id}`} onSubmit={(event) => void submit(event)}>
    {action === 'correct' && <Textarea aria-label="Corrected advice" value={advice} maxLength={400} minRows={2}
      onChange={(event) => setAdvice(event.currentTarget.value)} />}
    <Textarea aria-label="Reason" value={reason} maxLength={400} minRows={2} onChange={(event) => setReason(event.currentTarget.value)} />
    <small>Needs an administrator where access is enforced. The original lesson and its evidence stay recorded.</small>
    {error && <p role="alert" className="work-unit-failure">{error}</p>}
    <div><Button type="submit" size="compact-xs" loading={saving}
      disabled={!reason.trim() || (action === 'correct' && !advice.trim())}>Record {action}</Button>
      <Button size="compact-xs" variant="subtle" onClick={() => setAction(null)}>Cancel</Button></div>
  </form>;
}

export function LessonList({ lessons, editable }: { lessons: PlanningLessons; editable: boolean }) {
  if (lessons.lessons.length === 0) return <p>No recurring failures or review lessons are recorded for this repository yet.</p>;
  return <>{editable && <small className="planning-lessons-note">Suppress, correct and restore need an administrator
    where access is enforced; others see the refusal.</small>}<ul className="planning-lessons" aria-label={`Planning lessons for ${lessons.repository}`}>{lessons.lessons.map((lesson) =>
    <li key={lesson.id}>
      <div><Badge variant="light" size="sm">{lesson.status}</Badge> <span>{lesson.line}</span></div>
      <small>{lesson.latest_at ? `Latest occurrence ${new Date(lesson.latest_at).toLocaleString()}` : 'Occurrence time not recorded'}</small>
      {lesson.override && <small>{lesson.override.action} by {authorName(lesson.override.by)} · {new Date(lesson.override.at).toLocaleString()}
        {' · '}{lesson.override.reason}{lesson.override.advice ? ` · advice: ${lesson.override.advice}` : ''}</small>}
      {editable && <LessonOverride repository={lessons.repository} lesson={lesson} />}
    </li>)}</ul></>;
}

/** Lessons Zenchron gives planners for one of the product's repositories, with administrator overrides. */
export function WorkspacePlanningLessons({ repositories, sample }: { repositories: string[]; sample?: PlanningLessons }) {
  const [chosen, setChosen] = useState<string | null>(null);
  const repository = chosen && repositories.includes(chosen) ? chosen : repositories[0] ?? '';
  const query = useQuery({ queryKey: ['planning-lessons', repository], queryFn: () => loadLessons(repository),
    enabled: !sample && Boolean(repository), retry: false });
  if (sample) return <LessonList lessons={sample} editable={false} />;
  if (!repository) return <p>This product has no repository with a Git remote, so no lessons apply.</p>;
  return <div className="workspace-planning-lessons">
    {repositories.length > 1 && <Select label="Repository" data={repositories} value={repository}
      onChange={setChosen} allowDeselect={false} />}
    {query.isLoading ? <p role="status">Loading planning lessons…</p>
      : query.isError ? <p role="alert">Could not load planning lessons: {query.error.message}</p>
        : query.data && <LessonList lessons={query.data} editable />}
  </div>;
}
