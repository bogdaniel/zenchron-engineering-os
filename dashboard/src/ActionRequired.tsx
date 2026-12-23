import { Button } from '@mantine/core';
import { IconAlertTriangle } from '@tabler/icons-react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { z } from 'zod';
import { PanelCard } from './PanelCard';
import { PanelHeading } from './PanelHeading';
import { livePageHref } from './livePageHref';

const actionsSchema = z.array(z.object({
  id: z.string(), kind: z.enum(['plan_approval', 'work_graph_decision', 'publication_authorization', 'post_merge_verification']), objective_id: z.string(),
  objective_title: z.string(), plan_revision: z.number(), graph_id: z.string().optional(), unit_key: z.string().optional(),
  stage: z.string(), unit_title: z.string().optional(), run_id: z.string().optional(), subject: z.string(),
  reason: z.string(), options: z.array(z.string()).nullish().transform((items) => items ?? []),
  can_act: z.boolean(), action_blocker: z.string().optional(),
}));
export type ActionRequiredItem = z.infer<typeof actionsSchema>[number];

export function actionHref(action: ActionRequiredItem) {
  return livePageHref('objectives', {
    objective: action.objective_id, tab: 'plan',
    ...(action.kind === 'plan_approval' ? { plan_revision: String(action.plan_revision) } : {}),
    ...(action.graph_id ? { graph_id: action.graph_id } : {}),
    ...(action.kind === 'work_graph_decision' && action.graph_id ? { decision: action.id } : {}),
    ...(action.kind === 'publication_authorization' && action.graph_id
      ? { publication_graph: action.graph_id } : {}),
  });
}

export function useActionRequired(enabled = true) {
  const queryClient = useQueryClient();
  return useQuery({ queryKey: ['action-required'], queryFn: async () => {
    const response = await fetch('/api/v1/action-required');
    if (!response.ok) {
      if (response.status === 401) await queryClient.invalidateQueries({ queryKey: ['auth-session'] });
      throw new Error(`Human actions unavailable (${response.status})`);
    }
    return actionsSchema.parse(await response.json());
  }, enabled, retry: false, refetchInterval: 5_000 });
}

/** The Live queue projects current plan approvals, typed decisions, exact reviewed-candidate publication actions, and
 * governed merges whose required checks failed or never reported on the merge commit. */
export function ActionRequired() {
  const actions = useActionRequired();
  const pending = actions.data ?? [];
  if (actions.isSuccess && pending.length === 0) return null;

  return <section className="action-required-region" aria-label="Action Required">
    <PanelCard className="panel action-required-panel" withBorder>
    <PanelHeading icon={<IconAlertTriangle size={16} aria-hidden="true" />} title="Action Required"
      description="Plan approvals, decisions, candidates, and unverified merges waiting on a person"
      actions={pending.length ? `${pending.length} waiting` : undefined} />
    {actions.isLoading ? <p role="status">Checking for human actions…</p>
      : actions.isError ? <div role="alert"><p>{actions.error.message}</p>
        <Button size="xs" variant="default" onClick={() => void actions.refetch()}>Retry</Button></div>
        : <ul className="action-required-list">{pending.map((action) => <li key={action.id}>
          <a href={actionHref(action)}>
            <b>{action.objective_title}</b>
            <span>Plan revision {action.plan_revision} · {action.stage}{action.unit_title ? `: ${action.unit_title}` : ''}</span>
            <span>{action.kind === 'plan_approval' ? 'Plan subject'
              : action.kind === 'publication_authorization' ? 'Candidate to authorize'
                : action.kind === 'post_merge_verification' ? 'Merge to verify'
                  : `Decision ${action.id}`} · {action.subject || 'Subject not recorded'}</span>
            <span>Waiting reason: {action.reason || 'Not recorded'}</span>
            {action.kind === 'plan_approval' && <span>{action.can_act
              ? 'Available action: review the plan and approve it in Objective Workspace'
              : `Action unavailable: ${action.action_blocker || 'Not authorized'}`}</span>}
            {action.kind === 'publication_authorization' && <span>{action.can_act
              ? 'Available action: authorize PR creation for this exact candidate'
              : `Action unavailable: ${action.action_blocker || 'Not authorized'}`}</span>}
            {action.kind === 'post_merge_verification' && <span>Available action: none in Zenchron.
              {' '}{action.action_blocker || 'Zenchron takes no automatic action.'}</span>}
            {action.kind === 'work_graph_decision' && <>
              <span>{action.options.length ? `Options: ${action.options.join(' · ')}` : 'Options not recorded'}</span>
              <span>{action.can_act ? 'Available action: resolve this decision in Objective Workspace'
                : `Action unavailable: ${action.action_blocker || 'Not authorized'}`}</span>
            </>}
            <span>WorkUnit {action.unit_key || (action.kind === 'plan_approval' ? 'not started' : 'not recorded')} ·
              {' '}Run {action.run_id || (action.kind === 'plan_approval' ? 'not started' : 'not recorded')}</span>
          </a>
        </li>)}</ul>}
    </PanelCard>
  </section>;
}
