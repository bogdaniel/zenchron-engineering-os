import { Badge, Button, Menu, Modal, Progress, Select, Switch, TextInput } from '@mantine/core';
import {
  IconBell, IconBrandOpenai, IconBuilding, IconChevronDown, IconCloud, IconDatabase, IconDots, IconExternalLink, IconEye,
  IconHistory, IconKey, IconSettings, IconShieldCheck, IconUsers,
} from '@tabler/icons-react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { z } from 'zod';
import { useEffect, useRef, useState, type MouseEvent, type ReactNode } from 'react';
import { PageHeading } from './PageHeading';
import { SystemStatusCompanionPanel } from './systemStatusCompanion';
import { GitHubCapabilitiesPanel } from './GitHubCapabilitiesPanel';
import { VerificationSettings } from './VerificationSettings';
import { PanelCard } from './PanelCard';
import { PanelHeading } from './PanelHeading';
import { useMockSystem } from './system-preview-data';
import { liveSystemSource, type SystemFacts, type SystemInfo, type SystemProfile, type SystemSource } from './systemView';
import './system.css';
import './system-preview.css';

type SystemSection = 'integrations' | 'settings';

interface SystemPageProps extends SystemFacts {
  section: SystemSection;
  designPreview?: boolean;
  canManageUpdates: boolean;
  authSessionGeneration?: number;
  onPendingChangesChange: (pending: boolean, saving: boolean, sessionGeneration?: number) => void;
}

const noActionsReason = 'Not available from the control plane';
const secretName = (value: string) => value.trim().toUpperCase().replaceAll(' ', '_');

const toggleClasses = { track: 'system-preview-switch-track', thumb: 'system-preview-switch-thumb' };
const fieldClasses = { input: 'system-preview-field-input', section: 'system-preview-field-section' };
const controllerSelectClasses = { input: 'system-preview-controller-input' };
// The budget bar fills with the mock's violet gradient, which a Progress colour prop cannot express.
const budgetProgressClasses = { root: 'system-preview-budget-progress', section: 'system-preview-budget-progress-section' };

function Toggle({ label, checked = true, onChange }: { label: string; checked?: boolean; onChange?: (checked: boolean) => void }) {
  return <Switch className="system-preview-switch" classNames={toggleClasses} size="xs" checked={checked} disabled={!onChange}
    wrapperProps={{ title: onChange ? undefined : noActionsReason }}
    onChange={(event) => onChange?.(event.currentTarget.checked)} aria-label={label} />;
}

function Status({ children, healthy = true }: { children: string; healthy?: boolean }) {
  return <Badge className="system-preview-status" variant="status" data-tone={healthy ? 'success' : 'warning'}
    leftSection={healthy && <i className="system-preview-status-dot" aria-hidden="true" />}>
    {children}
  </Badge>;
}

function StaticField({ label, value, onChange, options }: { label: string; value: string; onChange?: (value: string) => void;
  options?: (string | { value: string; label: string })[] }) {
  return <label className="system-preview-field"><span>{label}</span>{options?.length
    ? <Select classNames={fieldClasses} aria-label={label} value={value} disabled={!onChange} onChange={(next) => next && onChange?.(next)} data={options} />
    : <TextInput classNames={fieldClasses} aria-label={label} value={value} disabled={!onChange} onChange={(event) => onChange?.(event.currentTarget.value)} />}</label>;
}

function SettingsHeading({ title, icon }: { title: string; icon: ReactNode }) {
  return <PanelHeading title={<>{title}<span className="system-preview-settings-badge">Settings</span></>} icon={icon} />;
}

function AuditTable({ events, className }: { events: string[][]; className?: string }) {
  return <div className="system-preview-table-scroll"><table className={className}><thead><tr><th>Time</th><th>Actor</th><th>Action</th><th>Details</th></tr></thead>
    <tbody>{events.map(([time, actor, action, detail]) => <tr key={time}><td>{time}</td><td>{actor}</td><td>{action}</td><td>{detail}</td></tr>)}</tbody></table></div>;
}

// A controller value longer than this does not fit beside its label and is laid out below it.
const longControllerValue = 40;

const updateStatusSchema = z.object({
  running_revision: z.string(), latest_revision: z.string().optional(),
  state: z.string(), progress: z.string().optional(), worker_compatible: z.boolean(), active_runs: z.number(),
  block_reason: z.string().optional(), last_attempt: z.string().optional(),
  last_success: z.string().optional(), last_success_revision: z.string().optional(),
  last_failure: z.string().optional(), last_failed_revision: z.string().optional(), last_failure_reason: z.string().optional(),
});

function SystemUpdatePanel({ designPreview, canManage }: { designPreview: boolean; canManage: boolean }) {
  const queryClient = useQueryClient();
  const status = useQuery({ queryKey: ['system-update'], enabled: !designPreview,
    queryFn: async () => {
      const response = await fetch('/api/v1/system/update');
      if (!response.ok) throw new Error((await response.text()).trim() || `Update status failed: ${response.status}`);
      return updateStatusSchema.parse(await response.json());
    },
    refetchInterval: (query) => ['checking', 'building', 'verifying', 'waiting_for_runs', 'activating'].includes(query.state.data?.state ?? '') ? 2000 : false,
  });
  const check = useMutation({ mutationFn: async () => {
    const response = await fetch('/api/v1/system/update/check', { method: 'POST' });
    if (!response.ok) throw new Error((await response.text()).trim() || `Update request failed: ${response.status}`);
  }, onSuccess: () => void queryClient.invalidateQueries({ queryKey: ['system-update'] }) });
  const sample: z.infer<typeof updateStatusSchema> | undefined = designPreview ? {
    running_revision: '872f90b', latest_revision: '872f90b', state: 'idle', worker_compatible: true, active_runs: 0,
  } : status.data;
  const unavailable = designPreview ? 'Mock status is illustrative; the installed update service is not queried.'
    : status.error instanceof Error ? status.error.message : status.isLoading ? 'Loading managed update status…' : undefined;
  const label = sample?.state.replaceAll('_', ' ') ?? 'Unavailable';
  const revision = (value?: string) => value ? value.slice(0, 12) : 'Unavailable';
  const lastSuccess = sample?.last_success
    ? `Last successful update: ${new Date(sample.last_success).toLocaleString()} · ${revision(sample.last_success_revision)}`
    : 'No successful update recorded.';
  const lastFailure = sample?.last_failure
    ? `Last failed update: ${new Date(sample.last_failure).toLocaleString()} · ${revision(sample.last_failed_revision)}`
    : 'No failed update recorded.';

  return <PanelCard className="system-update-panel" withBorder>
    <div className="system-update-heading"><div><h2>System Update</h2><p>Managed control plane, worker and dashboard release</p></div>
      <Badge className="system-update-state" variant="light">{label}</Badge></div>
    <dl className="system-update-facts">
      <div><dt>Running revision</dt><dd>{revision(sample?.running_revision)}</dd></div>
      <div><dt>Latest trusted revision</dt><dd>{revision(sample?.latest_revision)}</dd></div>
      <div><dt>Active runs</dt><dd>{sample?.active_runs ?? 'Unavailable'}</dd></div>
      <div><dt>Worker compatibility</dt><dd>{sample ? sample.worker_compatible ? 'Compatible' : 'Blocked' : 'Unavailable'}</dd></div>
    </dl>
    {sample?.progress && <p role="status">{sample.progress}</p>}
    {sample?.block_reason && <p className="system-update-error" role="alert">{sample.block_reason}</p>}
    {unavailable && <p className={status.error ? 'system-update-error' : ''} role={status.error ? 'alert' : undefined}>{unavailable}</p>}
    {check.error instanceof Error && <p className="system-update-error" role="alert">{check.error.message}</p>}
    <p className="system-update-last">{lastSuccess}</p>
    <p className="system-update-last">{lastFailure}</p>
    {sample?.last_failure_reason && <p role="alert">{sample.last_failure_reason}</p>}
    <div className="system-update-actions">
      <Button variant="default" disabled={!canManage || designPreview || !sample || check.isPending}
        title={canManage ? undefined : 'Only the local operator can request updates'}
        onClick={() => check.mutate()}>{sample?.state === 'failed' ? 'Retry' : 'Check for updates'}</Button>
    </div>
  </PanelCard>;
}

export function SystemPage({ section, designPreview = false, canManageUpdates, authSessionGeneration,
  onPendingChangesChange, ...facts }: SystemPageProps) {
  const mock = useMockSystem();
  const queryClient = useQueryClient();
  const organizationSchema = z.object({
    settings: z.object({ revision: z.number(), name: z.string(), slug: z.string(), timezone: z.string(),
      default_product_id: z.string(), updated_at: z.string() }).nullable(),
    can_edit: z.boolean(),
    products: z.array(z.object({ id: z.string(), name: z.string() })),
  });
  const organization = useQuery({
    queryKey: ['system-organization'],
    enabled: !designPreview,
    queryFn: async () => {
      const response = await fetch('/api/v1/system/organization');
      if (!response.ok) throw new Error((await response.text()).trim() || `Organization settings failed: ${response.status}`);
      return organizationSchema.parse(await response.json());
    },
  });
  const [profileDraft, setProfileDraft] = useState<SystemProfile | null>(null);
  const [profileDraftRevision, setProfileDraftRevision] = useState<number | null>(null);
  const [profileConflict, setProfileConflict] = useState(false);
  const [profileNotice, setProfileNotice] = useState('');
  const notifyPendingChanges = (pending: boolean, saving: boolean) => {
    if (!designPreview) {
      const session = queryClient.getQueryData<{ authenticated?: boolean; sessionGeneration?: number }>(['auth-session']);
      const currentGeneration = queryClient.getQueryData<number>(['auth-session-generation']) ?? authSessionGeneration;
      if (session?.authenticated !== true || session.sessionGeneration !== authSessionGeneration ||
        currentGeneration !== authSessionGeneration) return;
    }
    onPendingChangesChange(pending, saving, authSessionGeneration);
  };
  const profileSave = useMutation({
    mutationFn: async (profile: SystemProfile) => {
      const response = await fetch('/api/v1/system/organization', {
        method: 'PUT', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          expected_revision: profileDraftRevision ?? organization.data?.settings?.revision ?? 0,
          name: profile.name, slug: profile.slug, timezone: profile.timezone, default_product_id: profile.product,
        }),
      });
      if (response.status === 409) {
        setProfileConflict(true);
        void queryClient.invalidateQueries({ queryKey: ['system-organization'] });
      }
      if (!response.ok) throw new Error((await response.text()).trim() || `Save failed: ${response.status}`);
      return organizationSchema.shape.settings.unwrap().parse(await response.json());
    },
    onMutate: () => ({ sessionGeneration: authSessionGeneration }),
    onSuccess: async (saved, _profile, context) => {
      const session = queryClient.getQueryData<{ authenticated?: boolean; sessionGeneration?: number }>(['auth-session']);
      const currentGeneration = queryClient.getQueryData<number>(['auth-session-generation']) ?? authSessionGeneration;
      if (session?.authenticated !== true || context?.sessionGeneration === undefined ||
        session.sessionGeneration !== context.sessionGeneration || currentGeneration !== context.sessionGeneration) {
        window.dispatchEvent(new Event('zenchron:stale-organization-save-ignored'));
        return;
      }
      queryClient.setQueryData(['system-organization'], (current: z.infer<typeof organizationSchema> | undefined) =>
        current ? { ...current, settings: saved } : current);
      setProfileDraft(null);
      setProfileDraftRevision(null);
      setProfileConflict(false);
      setProfileNotice('Organization profile saved.');
      notifyPendingChanges(false, false);
      await queryClient.invalidateQueries({ queryKey: ['system-organization'] });
    },
    onSettled: () => window.dispatchEvent(new Event('zenchron:organization-save-settled')),
  });
  const previousSessionGeneration = useRef(authSessionGeneration);
  useEffect(() => {
    if (previousSessionGeneration.current === authSessionGeneration) return;
    previousSessionGeneration.current = authSessionGeneration;
    profileSave.reset();
    setProfileDraft(null);
    setProfileDraftRevision(null);
    setProfileNotice('');
    notifyPendingChanges(false, false);
  }, [authSessionGeneration, notifyPendingChanges, profileSave]);
  const liveSource = liveSystemSource(facts);
  const storedProfile = organization.data?.settings;
  const liveProfile: SystemProfile = storedProfile
    ? { name: storedProfile.name, slug: storedProfile.slug, timezone: storedProfile.timezone,
      product: storedProfile.default_product_id }
    : organization.data?.can_edit ? { name: '', slug: '', timezone: '', product: '' }
      : { name: 'Unavailable', slug: 'Unavailable', timezone: 'Unavailable', product: 'Unavailable' };
  useEffect(() => {
    if (!profileDraft || JSON.stringify(profileDraft) !== JSON.stringify(liveProfile)) return;
    setProfileDraft(null);
    setProfileDraftRevision(null);
    setProfileConflict(false);
    onPendingChangesChange(false, false);
  }, [liveProfile, onPendingChangesChange, profileDraft]);
  const source: SystemSource = designPreview ? mock : {
    ...liveSource,
    profile: profileDraft ?? liveProfile,
    profileOptions: {
      timezone: organization.data?.can_edit || storedProfile ? [] : liveSource.profileOptions.timezone,
      product: storedProfile ? (organization.data?.products ?? []).map(({ id, name }) => ({ value: id, label: name }))
        : organization.data?.can_edit ? organization.data.products.map(({ id, name }) => ({ value: id, label: name }))
          : liveSource.profileOptions.product,
    },
    notes: { ...liveSource.notes, profile: organization.error instanceof Error
      ? 'Organization profile could not be loaded.'
      : organization.data?.can_edit
        ? storedProfile ? 'Organization profile values are persisted by the control plane.'
          : 'No organization profile is configured yet. Save the first profile to persist these values.'
        : storedProfile ? 'Only an administrator listed in the configured access policy can edit organization profile values.'
          : liveSource.notes.profile },
    changesPending: !profileSave.isPending && profileDraft !== null && JSON.stringify(profileDraft) !== JSON.stringify(liveProfile),
    notice: profileSave.isPending ? 'Saving organization profile…'
      : profileSave.error instanceof Error ? profileSave.error.message : profileNotice,
    noticeIsError: profileSave.isError,
    profileActions: organization.data?.can_edit && !profileSave.isPending ? {
      setProfile: (change) => {
        profileSave.reset(); setProfileNotice('');
        setProfileDraftRevision((current) => current ?? organization.data?.settings?.revision ?? 0);
        const nextProfile = { ...(profileDraft ?? liveProfile), ...change };
        setProfileDraft(nextProfile);
        notifyPendingChanges(JSON.stringify(nextProfile) !== JSON.stringify(liveProfile), false);
      },
      save: () => { if (profileDraft) profileSave.mutate(profileDraft); },
      discard: () => {
        profileSave.reset(); setProfileDraft(null); setProfileDraftRevision(null); setProfileNotice('');
        setProfileConflict(false);
        notifyPendingChanges(false, false);
        void queryClient.invalidateQueries({ queryKey: ['system-organization'] });
      },
    } : undefined,
  };
  const pendingChanges = profileSave.isPending || source.changesPending;
  useEffect(() => notifyPendingChanges(source.changesPending, profileSave.isPending),
    [authSessionGeneration, designPreview, onPendingChangesChange, profileSave.isPending, source.changesPending]);
  useEffect(() => {
    if (designPreview || !pendingChanges) return;
    const warnBeforeUnload = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      event.returnValue = '';
    };
    window.addEventListener('beforeunload', warnBeforeUnload);
    return () => window.removeEventListener('beforeunload', warnBeforeUnload);
  }, [designPreview, pendingChanges]);
  const [auditOpen, setAuditOpen] = useState(false);
  const { audit } = source;
  const hasAudit = audit.events.length > 0;
  const auditReason = hasAudit ? undefined : source.notes.audit;
  const downloadAudit = () => {
    if (!audit.exportFile) return;
    const blob = new Blob([JSON.stringify(audit.exportFile.content, null, 2)], { type: 'application/json' });
    const link = document.createElement('a');
    link.href = URL.createObjectURL(blob); link.download = audit.exportFile.name; link.click();
    window.setTimeout(() => URL.revokeObjectURL(link.href), 1000);
  };

  return (
    <section className="system-page">
      <div className="system-heading">
        <div className="system-page-title">
          <IconSettings size={25} aria-hidden="true" />
          <PageHeading title="Settings & Integrations" description={source.description} />
        </div>
        <div className="system-page-actions">
          <Button className="system-quiet-button" variant="surface" disabled={!hasAudit} title={auditReason} onClick={() => setAuditOpen(true)}><IconHistory size={14} /> Audit log</Button>
          <Button className="system-quiet-button" variant="surface" disabled={!audit.exportFile} title={audit.exportFile ? undefined : auditReason}
            onClick={downloadAudit}><IconDatabase size={14} /> Import / Export</Button>
          <Badge className="system-health" variant="light"><i />{source.health}</Badge>
        </div>
      </div>

      <nav className="system-tabs" aria-label="Settings and integrations">
        <a className={section === 'integrations' ? 'active' : ''} href="#integrations">
          <IconSettings size={16} /> Integrations
        </a>
        <a className={section === 'settings' ? 'active' : ''} href="#settings">
          <IconShieldCheck size={16} /> Settings
        </a>
        <button type="button" disabled={!hasAudit} title={auditReason} onClick={() => setAuditOpen(true)} aria-label="Activity & Audit">
          <IconHistory size={16} /> Activity &amp; audit
        </button>
      </nav>

      <Modal opened={auditOpen} onClose={() => setAuditOpen(false)} title={audit.dialogTitle}
        closeButtonProps={{ 'aria-label': 'Close dialog' }} centered size="lg">
        <AuditTable events={audit.events} className="system-preview-audit-table" />
      </Modal>

      <SystemWorkspace section={section} source={source} designPreview={designPreview} onShowAudit={() => setAuditOpen(true)}
        profileConflict={profileConflict} canUseProfileRevision={organization.isSuccess && !organization.isFetching}
        currentProfile={storedProfile}
        onUseProfileRevision={() => {
          if (!storedProfile) return;
          setProfileDraftRevision(storedProfile.revision);
          setProfileConflict(false);
          profileSave.reset();
          setProfileNotice('Your edits are retained. Review them against the saved profile before saving again.');
        }} />
      {section === 'integrations' && !designPreview && <GitHubCapabilitiesPanel />}
      {section === 'settings' && <>
        {!designPreview && canManageUpdates && (facts.githubLogin
          ? <SystemStatusCompanionPanel />
          : <ManagedOAuthSetupPanel />)}
        <SystemUpdatePanel designPreview={designPreview} canManage={canManageUpdates} />
      </>}
    </section>
  );
}

function ManagedOAuthSetupPanel() {
  return <PanelCard className="system-update-panel" withBorder>
    <h2>Local workspace and GitHub sign-in</h2>
    <p>You are using the managed Local workspace. GitHub sign-in is optional and is not configured yet.</p>
    <p>To enable sign-in and Dashboard pairing, create a <a href="https://github.com/settings/developers" target="_blank" rel="noreferrer">GitHub OAuth App</a> with callback URL
      {' '}<code>http://127.0.0.1:8080/auth/github/callback</code>, then run this command in Terminal:</p>
    <p><code>zenchron-engineering auth setup</code></p>
    <p>Local workspace use does not require GitHub sign-in. The managed updater uses separate GitHub credentials for
      protected-main verification; this setup will not configure them.</p>
    <p>Menu bar status already uses the managed local credential; pairing is not needed for local status.</p>
  </PanelCard>;
}

function SystemWorkspace({ section, source, onShowAudit, profileConflict, canUseProfileRevision, currentProfile, onUseProfileRevision,
  designPreview }: {
  designPreview: boolean;
  section: SystemSection;
  source: SystemSource;
  onShowAudit: () => void;
  profileConflict: boolean;
  canUseProfileRevision: boolean;
  currentProfile: { revision: number; name: string; slug: string; timezone: string; default_product_id: string } | null | undefined;
  onUseProfileRevision: () => void;
}) {
  const { actions, profileActions, profile, controller, audit } = source;
  const [category, setCategory] = useState('All');
  const [selectedSettingsSection, setSelectedSettingsSection] = useState('profile');
  const [revealed, setRevealed] = useState<Record<string, boolean>>({});
  const [addOpen, setAddOpen] = useState(false);
  const [newProvider, setNewProvider] = useState('');
  const [secretOpen, setSecretOpen] = useState(false);
  const [newSecretName, setNewSecretName] = useState('');
  const [newSecretType, setNewSecretType] = useState('API Key');
  const [info, setInfo] = useState<SystemInfo | null>(null);
  const infoReturnFocus = useRef<HTMLElement | null>(null);
  const locked = actions ? undefined : noActionsReason;
  const profileValidationError = profileActions
    ? !profile.name.trim() ? 'Organization name is required.'
      : !/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(profile.slug) ? 'Use a lowercase slug with letters, numbers, and internal hyphens.'
        : !profile.timezone || !validTimezone(profile.timezone) ? 'Enter a valid IANA timezone.'
          : !profile.product ? 'Select a default product.' : ''
    : '';
  const note = (key: keyof SystemSource['notes']) => source.notes[key] && <p className="system-preview-note">{source.notes[key]}</p>;
  const visibleProviders = source.providers.filter((provider) => category === 'All' || provider.category === category);
  const providerExists = source.providers.some((provider) => provider.name.toLowerCase() === newProvider.trim().toLowerCase());
  const secretExists = source.secrets.some(([name]) => name === secretName(newSecretName));
  const showCategory = (value: string) => {
    setCategory(value);
    window.location.hash = '#integrations';
    document.querySelector('.system-preview-service-grid')?.scrollIntoView({ behavior: 'smooth', block: 'start' });
  };
  const showSettingsPanel = (id: string, selected: string) => {
    setSelectedSettingsSection(selected);
    window.location.hash = '#settings';
    requestAnimationFrame(() => document.getElementById(id)?.scrollIntoView({ behavior: 'smooth', block: 'center' }));
  };
  const showInfo = (value: SystemInfo | null) => {
    infoReturnFocus.current = null;
    setInfo(value);
  };
  const showMenuInfo = (event: MouseEvent<HTMLElement>, value: SystemInfo) => {
    const targetId = event.currentTarget.closest('[role="menu"]')?.getAttribute('aria-labelledby');
    const target = targetId ? document.getElementById(targetId) : null;
    infoReturnFocus.current = target instanceof HTMLElement ? target : null;
    setInfo(value);
  };
  const restoreInfoFocus = () => {
    infoReturnFocus.current?.focus();
    infoReturnFocus.current = null;
  };
  const addProvider = () => {
    const name = newProvider.trim();
    if (!actions || !name || providerExists) return;
    actions.addProvider(name);
    setCategory('All'); setNewProvider(''); setAddOpen(false);
  };
  const addSecret = () => {
    const name = secretName(newSecretName);
    if (!actions || !name || secretExists) return;
    actions.addSecret(name, newSecretType);
    setNewSecretName(''); setNewSecretType('API Key'); setSecretOpen(false);
  };

  return <div className="system-workspace system-preview-workspace">
    <Modal opened={addOpen} onClose={() => setAddOpen(false)} title="Add integration · preview only" centered>
      <TextInput label="Integration name" value={newProvider} onChange={(event) => setNewProvider(event.currentTarget.value)}
        onKeyDown={(event) => { if (event.key === 'Enter') { event.preventDefault(); addProvider(); } }} />
      <Button mt="md" disabled={!newProvider.trim() || providerExists} onClick={addProvider}>Add to preview</Button>
    </Modal>
    <Modal opened={secretOpen} onClose={() => setSecretOpen(false)} title="Add secret · preview only" centered>
      <TextInput label="Secret name" value={newSecretName} onChange={(event) => setNewSecretName(event.currentTarget.value)} />
      <Select mt="sm" label="Secret type" value={newSecretType} onChange={(value) => value && setNewSecretType(value)}
        data={['API Key', 'Service Account']} />
      <Button mt="md" disabled={!newSecretName.trim() || secretExists} onClick={addSecret}>Add secret to preview</Button>
    </Modal>
    <Modal opened={info !== null} onClose={() => setInfo(null)} onExitTransitionEnd={restoreInfoFocus} title={info?.title}
      closeButtonProps={{ 'aria-label': 'Close dialog' }} centered>
      <p>{info?.body}</p>
    </Modal>
    <nav className="system-config-nav" aria-label="Configuration categories">
      <b>Configuration</b><small>INTEGRATIONS</small>
      <a className={section === 'integrations' ? 'active' : ''} href="#integrations" onClick={() => setCategory('All')} aria-current={section === 'integrations' ? 'page' : undefined}>
        <IconDatabase size={12} />Connected Integrations</a>
      <button type="button" onClick={() => showCategory('Models')}><IconBrandOpenai size={12} />Model Providers</button>
      <button type="button" onClick={() => showCategory('Infra')}><IconCloud size={12} />Runners &amp; Infrastructure</button>
      <button type="button" onClick={() => showCategory('Storage')}><IconDatabase size={12} />Storage &amp; Evidence</button>
      <small>SETTINGS</small>
      <a className={section === 'settings' && selectedSettingsSection === 'profile' ? 'active' : ''} href="#settings"
        onClick={() => showSettingsPanel('system-preview-profile', 'profile')}
        aria-current={section === 'settings' && selectedSettingsSection === 'profile' ? 'location' : undefined}>
        <IconBuilding size={12} />Organization Profile</a>
      <button className={section === 'settings' && selectedSettingsSection === 'policies' ? 'active' : ''}
        aria-current={section === 'settings' && selectedSettingsSection === 'policies' ? 'location' : undefined}
        type="button" onClick={() => showSettingsPanel('system-preview-policy', 'policies')}><IconShieldCheck size={12} />Policies</button>
      <button className={section === 'settings' && selectedSettingsSection === 'permissions' ? 'active' : ''}
        aria-current={section === 'settings' && selectedSettingsSection === 'permissions' ? 'location' : undefined}
        type="button" onClick={() => showSettingsPanel('system-preview-permissions', 'permissions')}><IconUsers size={12} />Permissions</button>
      <button className={section === 'settings' && selectedSettingsSection === 'budgets' ? 'active' : ''}
        aria-current={section === 'settings' && selectedSettingsSection === 'budgets' ? 'location' : undefined}
        type="button" onClick={() => showSettingsPanel('system-preview-budget', 'budgets')}><span className="system-preview-dollar">$</span>Budgets</button>
      <button className={section === 'settings' && selectedSettingsSection === 'secrets' ? 'active' : ''}
        aria-current={section === 'settings' && selectedSettingsSection === 'secrets' ? 'location' : undefined}
        type="button" onClick={() => showSettingsPanel('system-preview-secrets', 'secrets')}><IconKey size={12} />Secrets</button>
      <button className={section === 'settings' && selectedSettingsSection === 'controller' ? 'active' : ''}
        aria-current={section === 'settings' && selectedSettingsSection === 'controller' ? 'location' : undefined}
        type="button" onClick={() => showSettingsPanel('system-preview-controller', 'controller')}><IconSettings size={12} />Controller Configuration</button>
      <button className={section === 'settings' && selectedSettingsSection === 'notifications' ? 'active' : ''}
        aria-current={section === 'settings' && selectedSettingsSection === 'notifications' ? 'location' : undefined}
        type="button" onClick={() => showSettingsPanel('system-preview-notifications', 'notifications')}><IconBell size={12} />Notification Rules</button>
    </nav>

    <div className="system-workspace-main">
      {section === 'integrations' && <>
      <div className="system-integration-header system-preview-integration-header">
        <PanelHeading className="system-section-heading" title="Integrations Overview"
          description="Connect your engineering tools, model providers, infrastructure, and data backends." />
        <div className="system-integration-filters" aria-label="Integration categories">
          {source.categories.map(([name, count]) => <button className={category === name ? 'active' : ''} key={name} type="button"
            aria-pressed={category === name} onClick={() => setCategory(name)}>
            {name} <b>({count})</b>
          </button>)}
          <Menu position="bottom-end"><Menu.Target><button className="system-preview-category-more" type="button" aria-label="More integration categories"><IconChevronDown size={12} /></button></Menu.Target>
            <Menu.Dropdown><Menu.Item onClick={() => setCategory('Other')}>Other</Menu.Item><Menu.Item onClick={() => setCategory('All')}>Show all integrations</Menu.Item></Menu.Dropdown>
          </Menu>
        </div>
      </div>

      <div className="system-service-grid system-preview-service-grid">
        {!visibleProviders.length && <div className="shared-panel-surface system-provider-empty" role="status">
          No integrations are available in this category.
        </div>}
        {visibleProviders.map((provider) => {
          const link = provider.secret && revealed[provider.name] ? provider.secret : provider.link;
          return <PanelCard className="system-service-card system-preview-provider" key={provider.name} withBorder>
            <span className={`system-preview-provider-icon ${provider.color}`}>{provider.icon}</span>
            <div className="system-service-copy">
              <h4>{provider.name}</h4><p>{provider.detail}</p>
              <div className="system-preview-provider-link-row"><small className="system-preview-provider-link" title={link}><IconExternalLink size={10} />{link}</small>
                {provider.secret && <button type="button" aria-label={`${revealed[provider.name] ? 'Hide' : 'Reveal'} ${provider.name} preview key`}
                  onClick={() => setRevealed((current) => ({ ...current, [provider.name]: !current[provider.name] }))}><IconEye size={12} /></button>}
                <Menu position="bottom-end"><Menu.Target><button type="button" aria-label={`${provider.name} options`}><IconDots size={13} /></button></Menu.Target>
                  <Menu.Dropdown>
                    <Menu.Item onClick={(event) => showMenuInfo(event, { title: `${provider.name} · ${provider.status}`, body: `${provider.detail}. ${link}` })}>View status</Menu.Item>
                    <Menu.Item disabled={!actions} title={locked} onClick={() => actions?.setConnected(provider.name, !provider.healthy)}>
                      {provider.healthy ? 'Disconnect' : 'Connect'}{source.localSuffix}</Menu.Item>
                  </Menu.Dropdown>
                </Menu></div>
            </div>
            <div className="system-preview-provider-control"><Status healthy={provider.healthy}>{provider.status}</Status>
              <Toggle label={`${provider.name} connected`} checked={provider.healthy}
                onChange={actions && ((value) => actions.setConnected(provider.name, value))} /></div>
          </PanelCard>;
        })}
        <button className="shared-panel-surface system-add-integration system-preview-add-integration" type="button"
          disabled={!actions} title={locked} onClick={() => setAddOpen(true)}>
          <span>＋</span><div><b>Add Integration</b><small>{source.notes.integrations ?? 'Connect another tool, model provider, runner, or storage backend.'}</small></div>
        </button>
      </div>
      </>}

      <div className="system-preview-settings-grid">
        <PanelCard id="system-preview-profile" className="system-preview-card system-preview-profile" withBorder>
          <SettingsHeading title="Organization Profile" icon={<IconBuilding size={15} />} />
          <div className="system-preview-profile-fields">
            <StaticField label="Organization Name" value={profile.name}
              onChange={profileActions ? (name) => profileActions.setProfile({ name }) : actions && ((name) => actions.setProfile({ name }))} />
            <StaticField label="Organization Slug" value={profile.slug}
              onChange={profileActions ? (slug) => profileActions.setProfile({ slug }) : actions && ((slug) => actions.setProfile({ slug }))} />
            <StaticField label="Timezone" value={profile.timezone} options={source.profileOptions.timezone}
              onChange={profileActions ? (timezone) => profileActions.setProfile({ timezone }) : actions && ((timezone) => actions.setProfile({ timezone }))} />
            <StaticField label="Default Product" value={profile.product} options={source.profileOptions.product}
              onChange={profileActions ? (product) => profileActions.setProfile({ product }) : actions && ((product) => actions.setProfile({ product }))} />
          </div>
          {profileValidationError && <p className="system-preview-note" role="alert">{profileValidationError}</p>}
          {profileConflict && <div role="alert" aria-label="Organization profile conflict" className="system-preview-note">
            <p>These saved values changed while you were editing. Your draft is retained below; review the current profile before retrying.</p>
            {currentProfile && <dl>
              <dt>Saved revision</dt><dd>{currentProfile.revision}</dd>
              <dt>Organization Name</dt><dd>{currentProfile.name}</dd>
              <dt>Organization Slug</dt><dd>{currentProfile.slug}</dd>
              <dt>Timezone</dt><dd>{currentProfile.timezone}</dd>
              <dt>Default Product</dt><dd>{currentProfile.default_product_id}</dd>
            </dl>}
            <button type="button" disabled={!canUseProfileRevision || !currentProfile}
              onClick={onUseProfileRevision}>Keep my edits and use revision {currentProfile?.revision ?? '…'}</button>
            <button type="button" onClick={() => {
              if (!window.confirm('Discard your organization profile edits and load the saved values?')) return;
              profileActions?.discard();
            }}>Discard edits and load saved values</button>
          </div>}
          {source.notes.profile === 'Organization profile could not be loaded.'
            ? <p className="system-preview-note" role="alert">{source.notes.profile}</p> : note('profile')}
        </PanelCard>
        <PanelCard id="system-preview-policy" className="system-preview-card system-preview-policy" withBorder>
          <SettingsHeading title="Policies" icon={<IconShieldCheck size={15} />} />
          <div className="system-preview-policies">{source.policies.map((policy) => <span key={policy}>{policy}
            <button type="button" aria-label={`Remove ${policy}`} disabled={!actions} onClick={() => actions?.removePolicy(policy)}>×</button></span>)}</div>
          {note('policy')}
          <button className="system-preview-add-policy" disabled={!actions || !source.addablePolicies.length} title={locked}
            onClick={() => actions?.addPolicy(source.addablePolicies[0])}>＋ Add Policy</button>
        </PanelCard>
        <PanelCard id="system-preview-permissions" className="system-preview-card system-preview-permissions" withBorder>
          <SettingsHeading title="Permissions" icon={<IconUsers size={15} />} />
          <button className="system-preview-card-action" type="button" onClick={() => showInfo(source.info.roles)}>Manage Roles →</button>
          <div className="system-preview-table-scroll"><table><thead><tr><th>Role</th><th>Members</th><th>Access</th><th aria-label="Actions" /></tr></thead><tbody>
            {source.roles.map(([role, members, access]) => <tr key={role}><td>{role}</td><td>{members}</td><td>{access}</td>
              <td><Menu position="bottom-end"><Menu.Target><button type="button" aria-label={`${role} role options`}><IconDots size={13} /></button></Menu.Target>
                <Menu.Dropdown><Menu.Item onClick={(event) => showMenuInfo(event, source.roleInfo(role))}>View details</Menu.Item></Menu.Dropdown>
              </Menu></td></tr>)}
          </tbody></table></div>
          {note('permissions')}
        </PanelCard>

        <PanelCard id="system-preview-budget" className="system-preview-card system-preview-budget" withBorder>
          <SettingsHeading title="Budgets" icon={<span className="system-preview-dollar">$</span>} />
          <button className="system-preview-card-action" type="button" onClick={() => showInfo(source.info.usage)}>View Usage →</button>
          <div className="system-preview-budget-value"><strong>{source.budget.spent}</strong><span>{source.budget.limit}</span><b>{source.budget.share}</b></div>
          <Progress classNames={budgetProgressClasses} value={source.budget.percent} />
          <div className="system-preview-budget-rows">
            {source.budget.rows.map(([label, value]) => <span key={label}>{label} <b>{value}</b></span>)}
          </div>
          {note('budget')}
        </PanelCard>
        <PanelCard id="system-preview-secrets" className="system-preview-card system-preview-secrets" withBorder>
          <SettingsHeading title="Secrets" icon={<IconKey size={15} />} />
          <button className="system-preview-card-action" type="button" onClick={() => showInfo(source.info.secrets)}>Manage Secrets →</button>
          <div className="system-preview-table-scroll"><table><thead><tr><th>Name</th><th>Type</th><th>Last Rotated</th><th>Status</th><th aria-label="Actions" /></tr></thead><tbody>
            {source.secrets.map(([name, type, date]) => <tr key={name}><td><IconKey size={11} />{name}</td><td>{type}</td><td>{date}</td><td><Status>Active</Status></td>
              <td><Menu position="bottom-end"><Menu.Target><button type="button" aria-label={`${name} secret options`}><IconDots size={13} /></button></Menu.Target>
                <Menu.Dropdown><Menu.Item disabled={!actions} onClick={() => actions?.rotateSecret(name)}>Rotate preview secret</Menu.Item>
                  <Menu.Item color="red" disabled={!actions} onClick={() => actions?.removeSecret(name)}>Remove from preview</Menu.Item></Menu.Dropdown>
              </Menu></td></tr>)}
          </tbody></table></div>
          {note('secrets')}
          <button className="system-preview-add-policy" disabled={!actions} title={locked} onClick={() => setSecretOpen(true)}>＋ Add Secret</button>
        </PanelCard>
        <PanelCard id="system-preview-controller" className="system-preview-card system-preview-controller" withBorder>
          <SettingsHeading title="Controller Configuration" icon={<IconSettings size={15} />} />
          <div className="system-preview-controller-values"><span>Agent Controller</span><Select className="system-preview-controller-select" classNames={controllerSelectClasses} aria-label="Agent Controller version" value={controller.version}
            disabled={!actions} onChange={(version) => { if (version) actions?.setController({ version }); }} data={source.controllerOptions.version} />
            <Status healthy={source.controllerStatus.healthy}>{source.controllerStatus.label}</Status></div>
          <div className="system-preview-slider"><label htmlFor="preview-max-runs">Max Concurrent Runs</label><b>{controller.maxRuns ?? '—'}</b>
            <input id="preview-max-runs" aria-label="Max Concurrent Runs" type="range" min="1" max="20" value={controller.maxRuns ?? 1}
              disabled={!actions} title={locked} onChange={(event) => actions?.setController({ maxRuns: Number(event.currentTarget.value) })} /></div>
          <div className="system-preview-controller-values"><span>Default Run Timeout</span><Select className="system-preview-controller-select" classNames={controllerSelectClasses} aria-label="Default Run Timeout" value={controller.timeout}
            disabled={!actions} onChange={(timeout) => { if (timeout) actions?.setController({ timeout }); }} data={source.controllerOptions.timeout} /></div>
          {source.controllerFacts.map(([label, value]) => <div key={label}
            className={`system-preview-controller-values${value.length > longControllerValue ? ' is-long' : ''}`}><span>{label}</span><b>{value}</b></div>)}
          <div className="system-preview-toggles">{['Auto-scale Runners', 'Capture Evidence by Default'].map((name) => <span key={name}>
            <Toggle label={name} checked={source.switches[name]} onChange={actions && ((value) => actions.setSwitch(name, value))} />{name}</span>)}</div>
          {note('controller')}
        </PanelCard>

        {section === 'settings' && <PanelCard id="system-verification" className="system-preview-card" withBorder>
          <SettingsHeading title="Execution & Verification" icon={<IconShieldCheck size={15} />} />
          <VerificationSettings designPreview={designPreview} />
        </PanelCard>}

        <PanelCard id="system-preview-notifications" className="system-preview-card system-preview-notifications" withBorder>
          <SettingsHeading title="Notification Rules" icon={<IconBell size={15} />} />
          <button className="system-preview-card-action system-preview-add-rule" type="button" disabled={!actions} title={locked}
            onClick={() => actions?.addRule()}>＋ Add Rule</button>
          <div className="system-preview-table-scroll"><table><thead><tr><th>Event</th><th>Channel</th><th>Recipients</th><th>Status</th><th aria-label="Actions" /></tr></thead><tbody>
            {source.notificationRules.map((rule) => <tr key={rule.label}><td>◉ {rule.event}</td><td>{rule.channel === 'Slack' ? '◉' : '✉'} {rule.channel}</td><td>{rule.recipient}</td>
              <td><Toggle label={rule.label} checked={source.switches[rule.label] ?? true} onChange={actions && ((value) => actions.setSwitch(rule.label, value))} /></td>
              <td><Menu position="bottom-end"><Menu.Target><button type="button" aria-label={`${rule.label} options`}><IconDots size={13} /></button></Menu.Target>
                <Menu.Dropdown><Menu.Item onClick={(event) => showMenuInfo(event, { title: rule.event, body: `${rule.channel} notifications go to ${rule.recipient}.` })}>View rule</Menu.Item>
                  <Menu.Item color="red" disabled={!actions} onClick={() => actions?.removeRule(rule.label)}>Remove rule</Menu.Item></Menu.Dropdown>
              </Menu></td></tr>)}
          </tbody></table></div>
          {note('notifications')}
        </PanelCard>
        <PanelCard id="system-preview-audit" className="system-preview-card system-preview-audit" withBorder>
          <PanelHeading title="Recent Audit Log" icon={<IconDatabase size={15} />} />
          <button className="system-preview-card-action" type="button" disabled={!audit.events.length} onClick={onShowAudit}>View Full Audit Log →</button>
          <span className="system-preview-audit-range" title={audit.rangeTitle}>{audit.range}</span>
          <AuditTable events={audit.events} />
          {note('audit')}
        </PanelCard>
      </div>
      <div className="system-preview-actions">
        {source.notice && <span role={source.noticeIsError ? 'alert' : 'status'}>{source.notice}</span>}
        <button type="button" disabled={!source.changesPending} onClick={() => { actions?.discard(); profileActions?.discard(); }}>Discard Changes</button>
        <button type="button" disabled={!source.connectionTest} title={source.connectionTest ? undefined : locked}
          onClick={() => showInfo(source.connectionTest ?? null)}>Test Connections</button>
        <button type="button" className="primary" disabled={!source.changesPending || Boolean(profileValidationError)}
          onClick={() => { actions?.save(); profileActions?.save(); }}>✓ Save Changes</button>
      </div>
    </div>
  </div>;
}

function validTimezone(value: string) {
  try { new Intl.DateTimeFormat('en', { timeZone: value }); return true; }
  catch { return false; }
}
