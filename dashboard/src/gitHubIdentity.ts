import { z } from 'zod';

/** The control-plane GitHub identity an action was performed as: its role and the account GitHub attributes it to. */
export const gitHubActorSchema = z.object({ role: z.string(), actor_login: z.string().optional() });
export type GitHubActor = z.infer<typeof gitHubActorSchema>;

/** Names the account and identity, so a legacy engineering binding is visible. */
export function gitHubActorLabel(actor: GitHubActor) {
  const account = actor.actor_login ?? 'an unconfirmed account';
  const identity = actor.role === 'engineering (legacy)' ? 'engineering identity, legacy binding' : `${actor.role} identity`;
  return `${account} (${identity})`;
}
