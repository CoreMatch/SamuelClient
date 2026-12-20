import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { ChevronDown, Play, RefreshCw } from 'lucide-react';
import { patternStyle } from '@ha/ui';
import GameWorkspace from './GameWorkspace';
import InstanceLibrary from './InstanceLibrary';
import VersionManager from './VersionManager';
import LaunchDiagnosticsCard from './LaunchDiagnosticsCard';
import { Button } from '../ui/button';
import { Callout } from '../ui/callout';
import { Badge } from '../ui/badge';
import { Field, NumberField, TextField } from '../ui/field';
import { Select } from '../ui/select';
import { Slider } from '../ui/progress';
import { t, translateError } from '../i18n';
import type { ShellSnapshot } from '../gameShell';
import type { LaunchDiagnostic } from '../launchDiagnostics';
import {
  DEFAULT_LAUNCH_SETTINGS,
  JAVA_STORAGE_KEY,
  detectLoader,
  identityGap,
  launchInstance,
  loadLaunchContext,
  pickJavaInstallation,
  type JavaInstallation,
  type LaunchIdentity,
  type LaunchSettings,
} from '../launch';
import { installedFromDisk, versionKey, type DiskVersion, type InstalledVersion } from '../types';
import { readVersionNicknames } from '../versionNicknames';
import type { InstanceRow } from '../instanceLibrary';
import {
  GetInstalledVersions,
  GetJavaInstallations,
  GetLauncherConfig,
  MicrosoftBeginDeviceCode,
  MicrosoftCancel,
  MicrosoftCompleteDeviceCode,
  MicrosoftSignOut,
  MinecraftProfiles,
  SelectMinecraftProfile,
  SetMinecraftProvider,
  UpdateLauncherConfig,
} from '../../wailsjs/go/main/App';
import { BrowserOpenURL, EventsOff, EventsOn } from '../../wailsjs/runtime/runtime';

interface MinecraftWorkspaceProps {
  shell: ShellSnapshot;
  onSignIn: () => void;
  onShellRefresh: () => void;
  selectedVersion: InstalledVersion | null;
  onSelectVersion: (version: InstalledVersion | null) => void;
  diagnostic: LaunchDiagnostic | null;
  onLaunchId: (launchId: string) => void;
}

interface LiveLogLine {
  source: string;
  line: string;
  ts: string;
}

interface ProfileChoice {
  id: string;
  name: string;
  is_default?: boolean;
}

const STORAGE_KEY = 'launcher_settings';

function MicrosoftSignIn({ onDone }: { onDone: () => void }) {
  const [deviceCode, setDeviceCode] = useState<{ flow: string; userCode: string; verificationUri: string } | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const flowRef = useRef(0);

  const begin = async () => {
    setError('');
    setBusy(true);
    const flow = ++flowRef.current;
    try {
      const result = await MicrosoftBeginDeviceCode();
      if (!result.success || !result.data) {
        setError(result.error || t('login.microsoft.failed'));
        setBusy(false);
        return;
      }
      const dc = result.data as { flow: string; user_code: string; verification_uri: string };
      setDeviceCode({ flow: dc.flow, userCode: dc.user_code, verificationUri: dc.verification_uri });
      const complete = await MicrosoftCompleteDeviceCode(dc.flow);
      if (flow !== flowRef.current) return;
      setDeviceCode(null);
      setBusy(false);
      if (complete.success) {
        onDone();
      } else {
        setError(complete.error || t('login.microsoft.failed'));
      }
    } catch {
      if (flow === flowRef.current) {
        setDeviceCode(null);
        setBusy(false);
        setError(t('login.microsoft.failed'));
      }
    }
  };

  const cancel = () => {
    flowRef.current++;
    if (deviceCode) void MicrosoftCancel(deviceCode.flow);
    setDeviceCode(null);
    setBusy(false);
    setError('');
  };

  if (deviceCode) {
    return (
      <div className="space-y-3 rounded-md border border-edge bg-raised p-4">
        <p className="text-sm text-ink-soft">{t('login.microsoft.codePrompt')}</p>
        <div className="rounded-md border border-edge bg-base px-4 py-3 text-center font-mono text-2xl font-semibold tracking-[0.25em] text-ink">
          {deviceCode.userCode}
        </div>
        <div className="flex flex-wrap items-center gap-2 text-sm text-ink-soft">
          <span>{deviceCode.verificationUri}</span>
          <Button variant="ghost" size="sm" onClick={() => BrowserOpenURL(deviceCode.verificationUri)}>
            {t('login.microsoft.openPage')}
          </Button>
        </div>
        <p className="text-sm text-ink-faint">{t('login.microsoft.waiting')}</p>
        <Button variant="ghost" size="sm" onClick={cancel}>{t('common.cancel')}</Button>
      </div>
    );
  }

  return (
    <div className="space-y-2">
      {error && <Callout tone="danger">{error}</Callout>}
      <Button variant="secondary" loading={busy} onClick={() => void begin()}>
        {t('workspace.signInMicrosoft')}
      </Button>
    </div>
  );
}

export default function MinecraftWorkspace({
  shell,
  onSignIn,
  onShellRefresh,
  selectedVersion,
  onSelectVersion,
  diagnostic,
  onLaunchId,
}: MinecraftWorkspaceProps) {
  const [versions, setVersions] = useState<InstalledVersion[]>([]);
  const [nicknames] = useState(readVersionNicknames);
  const [settings, setSettings] = useState<LaunchSettings>(DEFAULT_LAUNCH_SETTINGS);
  const [launchSettingsOpen, setLaunchSettingsOpen] = useState(false);
  const [javaInstallations, setJavaInstallations] = useState<JavaInstallation[]>([]);
  const [selectedJava, setSelectedJava] = useState<JavaInstallation | null>(null);
  const [tab, setTab] = useState<'instances' | 'versions'>('instances');
  const [profiles, setProfiles] = useState<ProfileChoice[]>([]);
  const [profileId, setProfileId] = useState('');
  const [profilesLoading, setProfilesLoading] = useState(false);
  const [profilesError, setProfilesError] = useState('');
  const [error, setError] = useState('');
  const [offlineNotice, setOfflineNotice] = useState('');
  const [launching, setLaunching] = useState(false);
  const [launchingRowKey, setLaunchingRowKey] = useState<string | null>(null);
  const rowLaunchPending = useRef(false);
  const launchPending = useRef(false);
  const [liveLogs, setLiveLogs] = useState<LiveLogLine[]>([]);
  const [showLogs, setShowLogs] = useState(false);

  const owner = shell.account.signed_in ? shell.account.subject ?? '' : '';
  const microsoftAvailable = shell.microsoft_available;
  const provider = microsoftAvailable && shell.minecraft_provider === 'microsoft' ? 'microsoft' : 'armorial';
  const microsoft = shell.account.microsoft ?? null;
  const game = shell.games.find(item => item.id === 'minecraft');
  const currentVersion = useMemo(() => {
    if (!selectedVersion) return null;
    return versions.find(v => versionKey(v) === versionKey(selectedVersion)) ?? null;
  }, [selectedVersion, versions]);

  const loadVersions = useCallback(async () => {
    try {
      const result = await GetInstalledVersions();
      if (result.success && Array.isArray(result.data?.versions)) {
        setVersions(installedFromDisk(result.data.versions as DiskVersion[]));
      }
    } catch {
      setVersions([]);
    }
  }, []);

  const loadJava = useCallback(async () => {
    try {
      const result = await GetJavaInstallations();
      if (result.success && Array.isArray(result.data)) {
        const data = result.data as JavaInstallation[];
        setJavaInstallations(data);
        setSelectedJava(pickJavaInstallation(data));
      }
    } catch {
      // Backend falls back to its own detection.
    }
  }, []);

  const loadSettings = useCallback(async () => {
    try {
      const result = await GetLauncherConfig();
      if (!result.success || !result.data) return;
      const cfg = result.data as {
        max_memory: number; min_memory: number; java_args: string; game_width: number; game_height: number;
      };
      let next: LaunchSettings = {
        maxMemory: cfg.max_memory, minMemory: cfg.min_memory, javaArgs: cfg.java_args ?? '',
        gameWidth: cfg.game_width, gameHeight: cfg.game_height,
      };
      const legacy = localStorage.getItem(STORAGE_KEY);
      if (legacy) {
        localStorage.removeItem(STORAGE_KEY);
        try { next = { ...next, ...JSON.parse(legacy) }; } catch { /* keep backend values */ }
        await UpdateLauncherConfig({
          java_path: '', max_memory: next.maxMemory, min_memory: next.minMemory, java_args: next.javaArgs,
          game_width: next.gameWidth, game_height: next.gameHeight, game_dir: '', java_dir: '',
          bmclapi_mirrors: '', authlib_jar: '',
        }).catch(() => undefined);
      }
      setSettings(next);
    } catch {
      // Keep defaults.
    }
  }, []);

  useEffect(() => {
    void loadVersions();
    void loadJava();
    void loadSettings();
  }, [loadVersions, loadJava, loadSettings]);

  useEffect(() => {
    EventsOn('launcher:log', (payload: { source?: string; line?: string }) => {
      if (!payload) return;
      setLiveLogs(prev => [...prev, {
        source: payload.source || 'stdout', line: payload.line || '', ts: new Date().toLocaleTimeString(),
      }]);
    });
    return () => { EventsOff('launcher:log'); };
  }, []);

  const applyChoices = useCallback((ownerArg: string, result: { profiles: ProfileChoice[]; selected?: string; persisted?: boolean }) => {
    setProfiles(result.profiles);
    const target = result.selected || '';
    setProfileId(target);
    if (target && result.profiles.length > 0 && !result.persisted) {
      // The derived default selection becomes the persisted selection so the
      // shell snapshot, Arena handoff and offline snapshot agree.
      void SelectMinecraftProfile(ownerArg, target)
        .then(() => onShellRefresh())
        .catch(() => undefined);
    }
  }, [onShellRefresh]);

  useEffect(() => {
    if (provider !== 'armorial' || !owner) {
      setProfiles([]);
      setProfileId('');
      return;
    }
    let cancelled = false;
    setProfilesLoading(true);
    setProfilesError('');
    MinecraftProfiles(owner)
      .then(result => {
        if (cancelled) return;
        applyChoices(owner, result);
      })
      .catch(err => {
        if (!cancelled) setProfilesError(String(err));
      })
      .finally(() => {
        if (!cancelled) setProfilesLoading(false);
      });
    return () => { cancelled = true; };
  }, [provider, owner, applyChoices]);

  useEffect(() => {
    if (!selectedVersion && versions.length > 0) onSelectVersion(versions[0]);
  }, [selectedVersion, versions, onSelectVersion]);

  const identity: LaunchIdentity | null = useMemo(() => {
    if (provider === 'armorial') {
      return owner && profileId ? { provider: 'armorial', owner, profileId } : null;
    }
    return microsoft ? { provider: 'microsoft', microsoftId: microsoft.id, profileId: microsoft.uuid } : null;
  }, [provider, owner, profileId, microsoft]);

  const chooseProvider = async (next: 'armorial' | 'microsoft') => {
    setError('');
    await SetMinecraftProvider(next).catch(() => undefined);
    onShellRefresh();
  };

  const chooseProfile = async (id: string) => {
    setError('');
    setProfileId(id);
    try {
      await SelectMinecraftProfile(owner, id);
      onShellRefresh();
    } catch (err) {
      setError(translateError(err instanceof Error ? err.message : String(err), 'common.unknownError'));
    }
  };

  const launchTarget = useCallback(async (target: { id: string; type: string; gameDir?: string }) => {
    if (!identity || identityGap(identity)) {
      setError(t('play.identityRequired'));
      return false;
    }
    const outcome = await launchInstance(target, identity, await loadLaunchContext());
    if (outcome.status === 'launched') {
      onLaunchId(outcome.launchId);
      setOfflineNotice(outcome.offlineSnapshot ? t('play.offlineSnapshot') : '');
      setError('');
      setShowLogs(true);
      setLiveLogs([]);
      return true;
    }
    setOfflineNotice('');
    setError(outcome.error);
    return false;
  }, [identity, onLaunchId]);

  const handlePlay = async () => {
    if (!currentVersion) {
      setError(t('workspace.minecraft.versionRequired'));
      return;
    }
    if (launchPending.current) return;
    launchPending.current = true;
    setLaunching(true);
    try {
      await launchTarget(currentVersion);
    } finally {
      launchPending.current = false;
      setLaunching(false);
    }
  };

  const handleLaunchRow = useCallback(async (row: InstanceRow): Promise<boolean> => {
    if (rowLaunchPending.current) return false;
    rowLaunchPending.current = true;
    setLaunchingRowKey(row.key);
    try {
      return await launchTarget(row);
    } finally {
      rowLaunchPending.current = false;
      setLaunchingRowKey(null);
    }
  }, [launchTarget]);

  const installedLoader = currentVersion ? detectLoader(currentVersion.id) : null;
  const running = Boolean(game?.running);

  const installedSummary = versions.length > 0
    ? t('workspace.minecraft.installed', { count: versions.length })
    : t('workspace.minecraft.notInstalled');

  const profileControl = (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center gap-2">
        <span className="text-sm font-medium text-ink-muted">{t('workspace.provider')}</span>
        <Button
          size="sm"
          variant={provider === 'armorial' ? 'primary' : 'secondary'}
          aria-pressed={provider === 'armorial'}
          onClick={() => void chooseProvider('armorial')}
        >
          {t('workspace.provider.armorial')}
        </Button>
        {microsoftAvailable && (
          <Button
            size="sm"
            variant={provider === 'microsoft' ? 'primary' : 'secondary'}
            aria-pressed={provider === 'microsoft'}
            onClick={() => void chooseProvider('microsoft')}
          >
            {t('workspace.provider.microsoft')}
          </Button>
        )}
      </div>
      {provider === 'armorial' ? (
        !owner ? (
          <div className="flex flex-wrap items-center gap-3">
            <span className="text-sm text-ink-muted">{t('workspace.minecraft.signIn')}</span>
            <Button variant="secondary" size="sm" onClick={onSignIn}>{t('workspace.signInArmorial')}</Button>
          </div>
        ) : (
          <div className="flex flex-wrap items-center gap-3">
            <select
              aria-label={t('workspace.minecraft.profile')}
              className="min-w-0 flex-1 rounded-md border border-edge bg-raised px-3 text-ink"
              disabled={profilesLoading}
              value={profileId}
              onChange={event => void chooseProfile(event.target.value)}
            >
              <option value="">{t('workspace.minecraft.chooseProfile')}</option>
              {profiles.map(profile => (
                <option key={profile.id} value={profile.id}>{profile.name}</option>
              ))}
            </select>
            <Button variant="ghost" size="sm" onClick={() => {
              if (!owner) return;
              setProfilesLoading(true);
              MinecraftProfiles(owner)
                .then(result => applyChoices(owner, result))
                .catch(err => setProfilesError(String(err)))
                .finally(() => setProfilesLoading(false));
            }}>
              <RefreshCw size={14} />{t('common.retry')}
            </Button>
          </div>
        )
      ) : microsoft ? (
        <div className="flex flex-wrap items-center gap-3">
          <Badge tone="success">{t('workspace.microsoftAccount', { name: microsoft.username })}</Badge>
          <Button variant="ghost" size="sm" onClick={() => void MicrosoftSignOut().then(onShellRefresh)}>
            {t('workspace.signOutMicrosoft')}
          </Button>
        </div>
      ) : (
        <MicrosoftSignIn onDone={onShellRefresh} />
      )}
      {profilesError && <Callout tone="danger">{profilesError}</Callout>}
    </div>
  );

  const primaryAction = (
    <>
      <select
        aria-label={t('play.version')}
        className="min-w-0 flex-1 rounded-md border border-edge bg-raised px-3 text-ink"
        value={currentVersion ? versionKey(currentVersion) : ''}
        onChange={event => {
          const chosen = versions.find(v => versionKey(v) === event.target.value) ?? null;
          onSelectVersion(chosen);
        }}
      >
        {versions.length === 0 && <option value="">{t('play.noVersions')}</option>}
        {versions.map(v => {
          const key = versionKey(v);
          return <option key={key} value={key}>{nicknames[key] || v.modpackName || v.name || v.id}</option>;
        })}
      </select>
      <Button
        size="lg"
        className="min-w-[180px]"
        loading={launching}
        disabled={launching || !currentVersion || !identity}
        onClick={() => void handlePlay()}
      >
        {!launching && <Play size={18} aria-hidden />}
        {launching ? t('workspace.launching') : t('workspace.play')}
      </Button>
      {running && <Badge tone="success">{t('workspace.running')}</Badge>}
    </>
  );

  const recovery = (
    <>
      {error && <Callout tone="danger" onDismiss={() => setError('')}>{error}</Callout>}
      {offlineNotice && <Callout tone="warning" onDismiss={() => setOfflineNotice('')}>{offlineNotice}</Callout>}
      {game?.issue && <Callout tone="danger">{game.issue}</Callout>}
      {!identity && provider === 'armorial' && owner && (
        <Callout tone="info">{t('workspace.minecraft.noProfile')}</Callout>
      )}
      {!identity && provider === 'microsoft' && !microsoft && (
        <Callout tone="info">{t('workspace.minecraft.providerMicrosoftSignIn')}</Callout>
      )}
    </>
  );

  const tools = (
    <>
      <section className="rounded-lg bg-panel p-5">
        <button
          type="button"
          aria-expanded={launchSettingsOpen}
          onClick={() => setLaunchSettingsOpen(open => !open)}
          className="flex w-full items-center justify-between text-left text-sm font-medium text-ink-muted"
        >
          {t('workspace.minecraft.launchSettings')}
          <ChevronDown className={`size-5 transition-transform ${launchSettingsOpen ? 'rotate-180' : ''}`} aria-hidden />
        </button>
        {launchSettingsOpen && (
          <div className="mt-5 grid gap-5 md:grid-cols-2">
            <Field label={t('play.java')} htmlFor="mc-java">
              <Select
                ariaLabel={t('play.java')}
                value={selectedJava ? String(selectedJava.id) : ''}
                onValueChange={value => {
                  const java = javaInstallations.find(j => String(j.id) === value) ?? null;
                  setSelectedJava(java);
                  if (java) localStorage.setItem(JAVA_STORAGE_KEY, String(java.id));
                  else localStorage.removeItem(JAVA_STORAGE_KEY);
                }}
                placeholder={t('play.noJava')}
                options={javaInstallations.map(j => ({
                  value: String(j.id),
                  label: `${j.friendly_name || `Java ${j.version}`} (${j.version})`,
                }))}
              />
            </Field>
            <Field label={t('play.loader')} htmlFor="mc-loader">
              <div id="mc-loader" className="flex h-11 items-center rounded-md border border-edge bg-raised px-4 text-base text-ink">
                {installedLoader
                  ? `${installedLoader.type === 'fabric' ? 'Fabric' : 'Forge'} ${installedLoader.version}`
                  : t('play.none')}
              </div>
            </Field>
            <div className="md:col-span-2">
              <div className="mb-2 flex items-baseline justify-between">
                <span className="text-sm text-ink-muted">{t('play.maxMemory')}</span>
                <span className="font-mono text-sm text-ink">{settings.maxMemory} MB</span>
              </div>
              <Slider
                ariaLabel={t('play.maxMemory')}
                value={settings.maxMemory}
                onValueChange={value => setSettings(prev => ({ ...prev, maxMemory: value }))}
                min={512}
                max={16384}
                step={256}
              />
            </div>
            <NumberField
              label={t('play.width')}
              value={settings.gameWidth}
              min={1}
              onChange={e => setSettings(prev => ({ ...prev, gameWidth: parseInt(e.target.value) || 854 }))}
            />
            <NumberField
              label={t('play.height')}
              value={settings.gameHeight}
              min={1}
              onChange={e => setSettings(prev => ({ ...prev, gameHeight: parseInt(e.target.value) || 480 }))}
            />
            <div className="md:col-span-2">
              <TextField
                label={t('play.jvmArgs')}
                value={settings.javaArgs}
                onChange={e => setSettings(prev => ({ ...prev, javaArgs: e.target.value }))}
                placeholder="-XX:+UseG1GC"
                className="font-mono"
              />
            </div>
          </div>
        )}
      </section>

      <div className="flex items-center gap-2">
        <Button size="sm" variant={tab === 'instances' ? 'primary' : 'secondary'} onClick={() => setTab('instances')}>
          {t('workspace.minecraft.instances')}
        </Button>
        <Button size="sm" variant={tab === 'versions' ? 'primary' : 'secondary'} onClick={() => setTab('versions')}>
          {t('workspace.minecraft.versions')}
        </Button>
      </div>

      {tab === 'instances' ? (
        <div className="space-y-4">
          <LaunchDiagnosticsCard diagnostic={diagnostic} />
          <InstanceLibrary
            selectedVersion={selectedVersion}
            onLaunchRow={handleLaunchRow}
            onSelectVersion={onSelectVersion}
            launchingKey={launchingRowKey}
            focusKey=""
            onFocusHandled={() => undefined}
            onCreateInstance={() => setTab('versions')}
            onAddGameFolder={() => undefined}
            diagnostic={diagnostic}
          />
        </div>
      ) : (
        <VersionManager onSelectVersion={onSelectVersion} />
      )}

      {showLogs && (
        <section className="rounded-lg bg-panel p-6">
          <h3 className="text-lg font-semibold text-ink">{t('play.logs')}</h3>
          <div className="mt-3 h-56 overflow-y-auto rounded-md bg-base p-4 font-mono text-sm">
            {liveLogs.length > 0 ? (
              <div className="flex flex-col gap-1.5">
                {liveLogs.map((line, index) => (
                  <div key={index} className="flex gap-3">
                    <span className="shrink-0 text-ink-faint">{line.ts}</span>
                    <span className={`shrink-0 font-semibold ${line.source === 'stderr' ? 'text-warn' : 'text-info'}`}>
                      [{line.source.toUpperCase()}]
                    </span>
                    <span className="break-all whitespace-pre-wrap text-ink-muted">{line.line}</span>
                  </div>
                ))}
              </div>
            ) : (
              <p className="py-8 text-center text-ink-faint">{t('play.noLogs')}</p>
            )}
          </div>
        </section>
      )}
    </>
  );

  return (
    <GameWorkspace
      gameId="minecraft"
      artwork={(
        <div className="flex h-40 items-end justify-between bg-gradient-to-br from-[#1b2636] via-[#24354d] to-[#3a2f2a] px-6 pb-4"
          style={patternStyle('pattern-grid-fine')}>
          <div className="text-lg font-semibold text-white">{t('workspace.minecraft')}</div>
        </div>
      )}
      installedSummary={installedSummary}
      profileControl={profileControl}
      primaryAction={primaryAction}
      recovery={recovery}
      tools={tools}
    />
  );
}
