import { Button, Code, Group, Stack, Text } from '@mantine/core';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { PanelCard } from './PanelCard';

interface StatusGrant { id: string; user: string; created_at: string; expires_at: string }

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const response = await fetch(path, init);
  if (!response.ok) throw new Error((await response.text()).trim() || `Request failed: ${response.status}`);
  return response.status === 204 ? undefined as T : response.json() as Promise<T>;
}

export function SystemStatusCompanionPanel() {
  const client = useQueryClient();
  const [credential, setCredential] = useState('');
  const [copyError, setCopyError] = useState('');
  const [copyStatus, setCopyStatus] = useState('');
  const grants = useQuery({ queryKey: ['menu-status-grants'],
    queryFn: () => request<{ grants: StatusGrant[] }>('/api/v1/system/status/credentials') });
  const pair = useMutation({ mutationFn: () => request<{ credential: string }>('/api/v1/system/status/credentials', { method: 'POST' }),
    onSuccess: async (result) => { setCredential(result.credential); await client.invalidateQueries({ queryKey: ['menu-status-grants'] }); } });
  const revoke = useMutation({ mutationFn: (id: string) => request<void>(`/api/v1/system/status/credentials/${encodeURIComponent(id)}`, { method: 'DELETE' }),
    onSuccess: async () => { setCredential(''); await client.invalidateQueries({ queryKey: ['menu-status-grants'] }); } });

  async function copyCredential() {
    setCopyError('');
    setCopyStatus('');
    try {
      if (!navigator.clipboard?.writeText) throw new Error('Clipboard API is unavailable');
      await navigator.clipboard.writeText(credential);
    } catch {
      const fallback = document.createElement('textarea');
      fallback.value = credential;
      fallback.style.position = 'fixed';
      fallback.style.opacity = '0';
      let copied = false;
      try {
        document.body.append(fallback);
        fallback.select();
        copied = document.execCommand('copy');
      } catch {
        setCopyError('Clipboard access failed; select the credential and press ⌘C.');
        return;
      } finally {
        fallback.remove();
      }
      if (!copied) {
        setCopyError('Clipboard access failed; select the credential and press ⌘C.');
        return;
      }
    }
    setCopyStatus('Credential copied. Paste it into the menu-bar pairing window.');
  }

  return <PanelCard className="system-update-panel system-companion-panel" withBorder>
    <div className="system-update-heading"><div><h2>Menu Bar Companion</h2>
      <p>Pair this Mac to show local status. Under an access policy, only an administrator can create a grant.</p>
    </div></div>
    {grants.data?.grants.length ? <Stack className="system-companion-grants" gap="xs">
      {grants.data.grants.map((grant) => (
        <Group className="system-companion-grant" key={grant.id} justify="space-between" wrap="nowrap">
          <Text size="sm">{grant.user} · expires {new Date(grant.expires_at).toLocaleDateString()}</Text>
          <Button size="xs" variant="default" onClick={() => revoke.mutate(grant.id)} loading={revoke.isPending}>
            Revoke
          </Button>
        </Group>
      ))}
    </Stack> : grants.data && <Text className="system-companion-empty" size="sm">No Macs are paired.</Text>}
    {credential && <div className="system-companion-credential-card" role="status">
      <div><Text size="sm">One-time pairing credential</Text>
        <Code className="system-companion-credential">{credential}</Code>
        <Text size="xs">Copy it, then choose Pair with Dashboard… in Zenchron Menu Bar and paste it.</Text>
      </div>
      <Button className="system-companion-copy" size="xs" variant="default" onClick={() => void copyCredential()}>Copy for Menu Bar</Button>
      {copyStatus && <Text className="system-companion-copy-status" role="status">{copyStatus}</Text>}
      {copyError && <Text className="system-companion-copy-error" c="red" role="alert">{copyError}</Text>}
    </div>}
    {grants.error instanceof Error && <Text c="red" role="alert">{grants.error.message}</Text>}
    {pair.error instanceof Error && <Text c="red" role="alert">{pair.error.message}</Text>}
    {revoke.error instanceof Error && <Text c="red" role="alert">{revoke.error.message}</Text>}
    <div className="system-companion-actions">
      <Button variant="default" style={{ width: 'fit-content' }} onClick={() => pair.mutate()} loading={pair.isPending}
        disabled={pair.isPending}>Pair this Mac</Button>
    </div>
  </PanelCard>;
}
