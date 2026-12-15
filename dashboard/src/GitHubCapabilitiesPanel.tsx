import { Badge, VisuallyHidden } from '@mantine/core';
import { useQuery } from '@tanstack/react-query';
import { z } from 'zod';
import { PanelCard } from './PanelCard';

const capabilitySchema = z.object({
  key: z.string(), label: z.string(), permission: z.string(), required: z.string(), granted: z.string().optional(),
  state: z.enum(['verified', 'unavailable', 'unknown']), detail: z.string(),
});
const identitySchema = z.object({
  role: z.enum(['engineering', 'review', 'integration']),
  state: z.enum(['available', 'unavailable', 'unknown', 'unconfigured']),
  auth_method: z.string(), actor_login: z.string().optional(), installation_id: z.string().optional(),
  repository_selection: z.string().optional(), settings_url: z.string().optional(),
  repositories: z.array(z.string()), repositories_complete: z.boolean(), unreachable_projects: z.array(z.string()),
  capabilities: z.array(capabilitySchema), failures: z.array(z.string()), fix: z.string().optional(),
  configure_command: z.string(),
});
const reportSchema = z.object({
  auth_method: z.string(), repository_selection: z.string().optional(), settings_url: z.string().optional(),
  checked_at: z.string(), capabilities: z.array(capabilitySchema), identities: z.array(identitySchema).optional(),
});
type Capability = z.infer<typeof capabilitySchema>;
type Identity = z.infer<typeof identitySchema>;

const stateColor = { verified: 'teal', unavailable: 'red', unknown: 'gray' } as const;
const identityState = {
  available: { color: 'teal', label: 'Available' }, unavailable: { color: 'red', label: 'Unavailable' },
  unknown: { color: 'gray', label: 'Unknown' }, unconfigured: { color: 'yellow', label: 'Not configured' },
} as const;
const authLabel: Record<string, string> = {
  github_app: 'GitHub App', personal_access_token: 'Personal access token', missing: 'Not configured',
};
const roleTitle = { engineering: 'Engineering', review: 'Review', integration: 'Integration' } as const;
const roleDescription = {
  engineering: 'Publishes pull requests and synchronizes issues.',
  review: 'Publishes reviews; never merges and never receives worker credentials.',
  integration: 'Merges exact, governed candidates.',
} as const;

/** GitHub permission readiness per capability (#720) and per control-plane identity: what Zenchron can do on GitHub,
 * as whom, where, and how to grant what is missing. */
export function GitHubCapabilitiesPanel() {
  const report = useQuery({ queryKey: ['github-capabilities'], queryFn: async () => {
    const response = await fetch('/api/v1/system/github-capabilities');
    if (!response.ok) throw new Error((await response.text()).trim() || `GitHub capabilities failed: ${response.status}`);
    return reportSchema.parse(await response.json());
  } });
  const data = report.data;
  return <PanelCard className="system-update-panel github-capabilities-panel" withBorder>
    <div className="system-update-heading"><div><h2>GitHub capabilities</h2>
      <p>What Zenchron may do on GitHub, and as which identity. Plans that need a missing permission are refused before any work starts.</p></div>
      <Badge className="system-update-state" variant="light">{data ? authLabel[data.auth_method] ?? data.auth_method : 'Not loaded'}</Badge></div>
    {report.isLoading && <p role="status">Loading GitHub capabilities…</p>}
    {report.error instanceof Error && <p className="system-update-error" role="alert">{report.error.message}</p>}
    {data && <>
      {data.identities
        ? data.identities.map((identity) => <IdentitySection key={identity.role} identity={identity} />)
        : <CapabilityList capabilities={data.capabilities} label="GitHub capabilities" />}
      <p>Checked {new Date(data.checked_at).toLocaleString()}
        {!data.identities && data.repository_selection ? ` · repository access: ${selectionLabel(data.repository_selection)}` : ''}
        {!data.identities && data.settings_url && <> · <SettingsLink url={data.settings_url} /></>}</p>
    </>}
  </PanelCard>;
}

function IdentitySection({ identity }: { identity: Identity }) {
  const title = roleTitle[identity.role];
  const headingID = `github-identity-${identity.role}`;
  const state = identityState[identity.state];
  return <section className="github-identity" aria-labelledby={headingID}>
    <div className="github-identity-heading"><div><h3 id={headingID}>{title} identity</h3><p>{roleDescription[identity.role]}</p></div>
      <Badge className="system-update-state" color={state.color} variant="light">{state.label}</Badge></div>
    <dl className="github-identity-facts">
      <div><dt>Actor</dt><dd>{identity.actor_login ?? 'Not confirmed'}</dd></div>
      <div><dt>Authentication</dt><dd>{authLabel[identity.auth_method] ?? identity.auth_method}</dd></div>
      <div><dt>Repository access</dt><dd>{identity.repository_selection ? selectionLabel(identity.repository_selection) : 'Not reported'}
        {identity.settings_url && <> · <SettingsLink url={identity.settings_url} /></>}</dd></div>
    </dl>
    <CapabilityList capabilities={identity.capabilities}
      label={identity.role === 'engineering' ? 'GitHub capabilities' : `${title} GitHub App permissions`}
      unconfigured={identity.role !== 'engineering' && identity.state === 'unconfigured'} />
    {identity.repositories.length > 0 && <details className="github-identity-repositories">
      <summary>Accessible repositories ({identity.repositories.length}{identity.repositories_complete ? '' : ', first 1,000 only'})</summary>
      <ul aria-label={`Repositories the ${identity.role} identity reaches`}>
        {identity.repositories.map((repository) => <li key={repository}>{repository}</li>)}</ul>
    </details>}
    {identity.unreachable_projects.length > 0 && <div className="github-identity-unreachable">
      <h4 id={`${headingID}-unreachable`}>Registered projects it cannot reach</h4>
      <ul aria-labelledby={`${headingID}-unreachable`}>
        {identity.unreachable_projects.map((project) => <li key={project}>{project}</li>)}</ul>
    </div>}
    {identity.failures.map((failure) => <p key={failure} className="system-update-error">{failure}</p>)}
    {identity.state !== 'available' && identity.fix && <div className="github-identity-fix">
      <p><b>Fix:</b> {identity.fix}</p>
      <p>Configure command: <code>{identity.configure_command}</code></p>
    </div>}
  </section>;
}

/** An unconfigured review or integration role lists what it would need as not configured, not as missing access;
 * engineering keeps its unknown state and reason (#720). */
function CapabilityList({ capabilities, label, unconfigured = false }:
  { capabilities: Capability[]; label: string; unconfigured?: boolean }) {
  return <ul className="github-capabilities" aria-label={label}>
    {capabilities.map((capability) => <li key={capability.key}>
      <div><b>{capability.label}</b><small>Needs {capability.permission.replaceAll('_', ' ')}: {capability.required}
        {capability.granted ? ` · granted: ${capability.granted}` : ''}</small></div>
      {unconfigured
        ? <Badge color="yellow" variant="light">not configured</Badge>
        : <Badge color={stateColor[capability.state]} variant="light">{capability.state}</Badge>}
      {!unconfigured && capability.state !== 'verified' && <p>{capability.detail}</p>}
    </li>)}
  </ul>;
}

function SettingsLink({ url }: { url: string }) {
  return <a href={url} target="_blank" rel="noreferrer">Open the installation's GitHub settings
    <VisuallyHidden> (opens in a new tab)</VisuallyHidden></a>;
}

function selectionLabel(selection: string) {
  return selection === 'all' ? 'all repositories' : 'selected repositories';
}
