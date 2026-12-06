import { Badge, VisuallyHidden } from '@mantine/core';
import { useQuery } from '@tanstack/react-query';
import { z } from 'zod';
import { PanelCard } from './PanelCard';

const capabilitySchema = z.object({
  key: z.string(), label: z.string(), permission: z.string(), required: z.string(), granted: z.string().optional(),
  state: z.enum(['verified', 'unavailable', 'unknown']), detail: z.string(),
});
const reportSchema = z.object({
  auth_method: z.string(), repository_selection: z.string().optional(), settings_url: z.string().optional(),
  checked_at: z.string(), capabilities: z.array(capabilitySchema),
});

const stateColor = { verified: 'teal', unavailable: 'red', unknown: 'gray' } as const;
const authLabel: Record<string, string> = {
  github_app: 'GitHub App', personal_access_token: 'Personal access token', missing: 'Not configured',
};

/** GitHub permission readiness per capability (#720): what Zenchron can do on GitHub, and how to grant what is missing. */
export function GitHubCapabilitiesPanel() {
  const report = useQuery({ queryKey: ['github-capabilities'], queryFn: async () => {
    const response = await fetch('/api/v1/system/github-capabilities');
    if (!response.ok) throw new Error((await response.text()).trim() || `GitHub capabilities failed: ${response.status}`);
    return reportSchema.parse(await response.json());
  } });
  const data = report.data;
  return <PanelCard className="system-update-panel github-capabilities-panel" withBorder>
    <div className="system-update-heading"><div><h2>GitHub capabilities</h2>
      <p>What Zenchron may do on GitHub. Plans that need a missing permission are refused before any work starts.</p></div>
      <Badge className="system-update-state" variant="light">{data ? authLabel[data.auth_method] ?? data.auth_method : 'Not loaded'}</Badge></div>
    {report.isLoading && <p role="status">Loading GitHub capabilities…</p>}
    {report.error instanceof Error && <p className="system-update-error" role="alert">{report.error.message}</p>}
    {data && <>
      <ul className="github-capabilities" aria-label="GitHub capabilities">
        {data.capabilities.map((capability) => <li key={capability.key}>
          <div><b>{capability.label}</b><small>Needs {capability.permission.replaceAll('_', ' ')}: {capability.required}
            {capability.granted ? ` · granted: ${capability.granted}` : ''}</small></div>
          <Badge color={stateColor[capability.state]} variant="light">{capability.state}</Badge>
          {capability.state !== 'verified' && <p>{capability.detail}</p>}
        </li>)}
      </ul>
      <p>Checked {new Date(data.checked_at).toLocaleString()}
        {data.repository_selection ? ` · repository access: ${data.repository_selection === 'all' ? 'all repositories' : 'selected repositories'}` : ''}
        {data.settings_url && <> · <a href={data.settings_url} target="_blank" rel="noreferrer">Open the installation's GitHub settings
          <VisuallyHidden> (opens in a new tab)</VisuallyHidden></a></>}</p>
    </>}
  </PanelCard>;
}
