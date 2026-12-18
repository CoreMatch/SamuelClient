import { useState, useEffect } from 'react';
import { ChevronDown } from 'lucide-react';
import { Asset, patternStyle } from '@ha/ui';
import type { StoredAccount } from '../accountStorage';
import { installedFromDisk, versionKey, type DiskVersion, type InstalledVersion } from '../types';
import { readVersionNicknames } from '../versionNicknames';
import { t } from '../i18n';
// Loader ids, the Java picker and the launch request live in ../launch so an
// instance row launches through this same implementation (spec 0012 §5.1).
import {
  DEFAULT_LAUNCH_SETTINGS,
  JAVA_STORAGE_KEY,
  detectLoader,
  launchInstance,
  pickJavaInstallation,
  sessionGap,
  type JavaInstallation,
  type LaunchSettings,
} from '../launch';
import GetStartedChecklist from './GetStartedChecklist';
import { Button } from '../ui/button';
import { Select } from '../ui/select';
import { Field, NumberField, TextField } from '../ui/field';
import { Slider } from '../ui/progress';
import { Callout } from '../ui/callout';
import { Badge } from '../ui/badge';
import {
  GetJavaInstallations,
  GetInstalledVersions,
  GetLauncherConfig,
  UpdateLauncherConfig,
} from '../../wailsjs/go/main/App';
import { EventsOn, EventsOff } from '../../wailsjs/runtime/runtime';

// LiveLogLine is one line of game output streamed over the "launcher:log"
// Wails event (ADR-0004).
interface LiveLogLine {
  source: string;
  line: string;
  ts: string;
}

interface HomeViewProps {
  selectedVersion: InstalledVersion | null;
  onVersionSelect: (version: InstalledVersion | null) => void;
  currentAccount: StoredAccount | null;
  onOpenSettings: () => void;
}

const STORAGE_KEY = 'launcher_settings';

export default function HomeView({
  selectedVersion,
  onVersionSelect,
  currentAccount,
  onOpenSettings,
}: HomeViewProps) {
  const [versions, setVersions] = useState<InstalledVersion[]>([]);
  const [nicknames] = useState(readVersionNicknames);
  const [currentVersion, setCurrentVersion] = useState<InstalledVersion | null>(null);
  const [settings, setSettings] = useState<LaunchSettings>(DEFAULT_LAUNCH_SETTINGS);
  const [launching, setLaunching] = useState(false);
  const [launchSettingsOpen, setLaunchSettingsOpen] = useState(false);
  const [error, setError] = useState('');
  const [liveLogs, setLiveLogs] = useState<LiveLogLine[]>([]);
  const [showLogs, setShowLogs] = useState(false);
  const [javaInstallations, setJavaInstallations] = useState<JavaInstallation[]>([]);
  const [selectedJava, setSelectedJava] = useState<JavaInstallation | null>(null);
  // First-run checklist state: the game has launched at least once.
  const [hasLaunched, setHasLaunched] = useState(() => localStorage.getItem('has_launched_game') === '1');

  useEffect(() => {
    loadVersions();
    loadSettings();
    loadJavaInstallations();
  }, []);

  // ADR-0004: live launch logs are pushed by the backend as "launcher:log"
  // events ({source: "stdout"|"stderr", line: string}); subscribe once and
  // unsubscribe on unmount. No HTTP polling involved.
  useEffect(() => {
    EventsOn('launcher:log', (payload: { source?: string; line?: string }) => {
      if (!payload) return;
      setLiveLogs(prev => [
        ...prev,
        {
          source: payload.source || 'stdout',
          line: payload.line || '',
          ts: new Date().toLocaleTimeString(),
        },
      ]);
    });
    return () => {
      EventsOff('launcher:log');
    };
  }, []);

  const loadJavaInstallations = async () => {
    try {
      const result = await GetJavaInstallations();
      if (result.success && Array.isArray(result.data)) {
        const data = result.data as JavaInstallation[];
        setJavaInstallations(data);
        // The user's last choice wins over the auto-detected default.
        setSelectedJava(pickJavaInstallation(data));
      }
    } catch (err) {
      console.error('Failed to load Java installations:', err);
    }
  };

  useEffect(() => {
    if (currentVersion) {
      onVersionSelect(currentVersion);
    }
  }, [currentVersion, onVersionSelect]);

  const loadVersions = async () => {
    try {
      let local: InstalledVersion[] = [];
      try {
        const stored = JSON.parse(localStorage.getItem('installed_versions') ?? '[]');
        if (Array.isArray(stored)) local = stored;
      } catch {
        // A stale manual list should not prevent disk discovery.
      }

      try {
        const result = await GetInstalledVersions();
        if (result.success && Array.isArray(result.data?.versions)) {
          const fromDisk = installedFromDisk(result.data.versions as DiskVersion[]);
          const diskIds = new Set(fromDisk.map(v => v.id));
          applyVersions([...local.filter(v => !v.gameDir && !diskIds.has(v.id)), ...fromDisk]);
          return;
        }
      } catch (e) {
        console.error('Failed to query installed versions from backend:', e);
      }
      applyVersions(local.filter(v => !v.gameDir));
    } catch (err) {
      console.error('Failed to load versions:', err);
    }
  };

  const applyVersions = (list: InstalledVersion[]) => {
    setVersions(list);
    if (!selectedVersion) return;
    const restored = list.find(v => selectedVersion.gameDir
      ? versionKey(v) === versionKey(selectedVersion)
      : v.id === selectedVersion.id);
    setCurrentVersion(restored ?? null);
    if (!restored) onVersionSelect(null);
  };

  const loadSettings = async () => {
    try {
      const result = await GetLauncherConfig();
      if (!result.success || !result.data) return;
      const cfg = result.data as {
        max_memory: number;
        min_memory: number;
        java_args: string;
        game_width: number;
        game_height: number;
      };
      let next: LaunchSettings = {
        maxMemory: cfg.max_memory,
        minMemory: cfg.min_memory,
        javaArgs: cfg.java_args ?? '',
        gameWidth: cfg.game_width,
        gameHeight: cfg.game_height,
      };
      // One-time adoption of settings saved before the SQLite migration.
      const legacy = localStorage.getItem(STORAGE_KEY);
      if (legacy) {
        localStorage.removeItem(STORAGE_KEY);
        try {
          next = { ...next, ...JSON.parse(legacy) };
        } catch {
          // Corrupt legacy copy: keep the backend values.
        }
        await persistSettings(next);
      }
      setSettings(next);
    } catch (err) {
      console.error('Failed to load settings:', err);
    }
  };

  const persistSettings = async (next: LaunchSettings) => {
    try {
      const result = await UpdateLauncherConfig({
        java_path: '',
        max_memory: next.maxMemory,
        min_memory: next.minMemory,
        java_args: next.javaArgs,
        game_width: next.gameWidth,
        game_height: next.gameHeight,
        game_dir: '',
        java_dir: '',
        bmclapi_mirrors: '',
        authlib_jar: '',
      });
      if (!result.success) {
        setError(t('play.settingsSaveFailed', { error: result.error || 'unknown error' }));
      }
    } catch {
      setError(t('play.settingsSaveFailed', { error: 'unexpected failure' }));
    }
  };

  const saveSettings = (newSettings: LaunchSettings) => {
    setSettings(newSettings);
  };

  const handleVersionChange = (key: string) => {
    const version = versions.find(v => versionKey(v) === key);
    setCurrentVersion(version || null);
  };

  const handleSettingChange = (key: keyof LaunchSettings, value: number | string) => {
    saveSettings({
      ...settings,
      [key]: value,
    });
  };

  const handleLaunch = async () => {
    if (!currentVersion || !currentAccount) {
      setError(t('play.selectVersionAccount'));
      return;
    }
    // Tokens are hydrated from the token file (ADR-0008); a session without
    // them must re-authenticate instead of launching.
    if (sessionGap(currentAccount)) {
      setError(t('profile.sessionExpired'));
      return;
    }

    setLaunching(true);
    setError('');
    setShowLogs(true);
    setLiveLogs([]);

    // ADR-0004: the launch request (including access/client tokens) goes
    // through the in-process Wails binding, not a local HTTP socket. Live
    // game output arrives separately over "launcher:log" events.
    const outcome = await launchInstance(currentVersion, currentAccount, {
      javaPath: selectedJava?.path ?? '',
      settings,
    });

    if (outcome.status === 'launched') {
      localStorage.setItem('has_launched_game', '1');
      setHasLaunched(true);
    } else {
      setError(outcome.error);
    }
    setLaunching(false);
  };

  const installedLoader = currentVersion ? detectLoader(currentVersion.id) : null;

  return (
    <div className="flex flex-col gap-8">
      <GetStartedChecklist
        hasAccount={!!currentAccount}
        installedCount={versions.length}
        hasLaunched={hasLaunched}
      />

      {error && (
        <Callout tone="danger" onDismiss={() => setError('')}>
          {error}
        </Callout>
      )}

      <section className="rounded-lg bg-panel p-8" style={patternStyle('pattern-grid-fine')}>
        <div className="flex flex-col gap-6">
          <Field label={t('play.version')} htmlFor="play-version">
            <Select
              ariaLabel={t('play.version')}
              value={currentVersion ? versionKey(currentVersion) : ''}
              onValueChange={handleVersionChange}
              placeholder={t('play.noVersions')}
              options={versions.map(v => {
                const key = versionKey(v);
                return { value: key, label: nicknames[key] || v.modpackName || v.id };
              })}
            />
          </Field>

          <Field label={t('play.loader')} htmlFor="play-loader">
            <div
              id="play-loader"
              className="flex h-11 w-full items-center rounded-md border border-edge bg-raised px-4 text-base text-ink"
            >
              {installedLoader
                ? `${installedLoader.type === 'fabric' ? 'Fabric' : 'Forge'} ${installedLoader.version}`
                : t('play.none')}
            </div>
          </Field>

          <Field label={t('play.java')} htmlFor="play-java">
            <Select
              ariaLabel={t('play.java')}
              value={selectedJava ? String(selectedJava.id) : ''}
              onValueChange={value => {
                const java = javaInstallations.find(j => String(j.id) === value);
                setSelectedJava(java || null);
                if (java) {
                  localStorage.setItem(JAVA_STORAGE_KEY, String(java.id));
                } else {
                  localStorage.removeItem(JAVA_STORAGE_KEY);
                }
              }}
              placeholder={t('play.noJava')}
              options={javaInstallations.map(j => ({
                value: String(j.id),
                label: `${j.friendly_name || `Java ${j.version}`} (${j.version})`,
              }))}
            />
            {currentVersion?.modpackName && (
              <p className="text-sm text-ink-muted">
                {t('packs.javaAutomatic')}
              </p>
            )}
          </Field>
        </div>

        <div className="mt-8 flex items-center justify-between border-t border-edge pt-8">
          <span className="text-sm font-medium text-ink-muted">{t('play.account')}</span>
          {currentAccount ? (
            <span className="flex items-center gap-3">
              <span className="text-base font-medium text-ink">{currentAccount.username}</span>
              <Badge tone="success">{t(currentAccount.authType === 'offline' ? 'profile.offline' : currentAccount.authType === 'microsoft' ? 'profile.microsoft' : 'play.hrpauth')}</Badge>
            </span>
          ) : (
            <span className="text-sm text-danger">{t('play.noAccount')}</span>
          )}
        </div>

        <div className="mt-8 border-t border-edge pt-8">
          <button
            type="button"
            aria-expanded={launchSettingsOpen}
            aria-controls="play-launch-settings"
            onClick={() => setLaunchSettingsOpen(open => !open)}
            className="flex w-full items-center justify-between rounded-md text-left text-sm font-medium text-ink-muted focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-edge-strong"
          >
            {t('play.launchSettings')}
            <ChevronDown
              aria-hidden="true"
              className={`size-5 transition-transform ${launchSettingsOpen ? 'rotate-180' : ''}`}
            />
          </button>

          <div
            id="play-launch-settings"
            hidden={!launchSettingsOpen}
            className="mt-5 flex flex-col gap-6"
          >
            <Callout tone="info">
              <span>{t('play.temporarySettingsNotice')}</span>
              <Button
                type="button"
                variant="ghost"
                size="sm"
                className="ml-1 h-auto px-1 py-0 underline"
                onClick={onOpenSettings}
              >
                {t('play.permanentSettings')}
              </Button>
            </Callout>

            <div>
              <div className="mb-3 flex items-baseline justify-between">
                <span className="text-sm text-ink-muted">{t('play.maxMemory')}</span>
                <span className="font-mono text-base text-ink">{settings.maxMemory} MB</span>
              </div>
              <Slider
                ariaLabel={t('play.maxMemory')}
                value={settings.maxMemory}
                onValueChange={value => handleSettingChange('maxMemory', value)}
                min={512}
                max={16384}
                step={256}
              />
            </div>

            <div className="grid grid-cols-2 gap-6">
              <NumberField
                label={t('play.width')}
                value={settings.gameWidth}
                min={1}
                onChange={e => handleSettingChange('gameWidth', parseInt(e.target.value) || 854)}
              />
              <NumberField
                label={t('play.height')}
                value={settings.gameHeight}
                min={1}
                onChange={e => handleSettingChange('gameHeight', parseInt(e.target.value) || 480)}
              />
            </div>

            <TextField
              label={t('play.jvmArgs')}
              value={settings.javaArgs}
              onChange={e => handleSettingChange('javaArgs', e.target.value)}
              placeholder="-XX:+UseG1GC"
              className="font-mono"
            />
          </div>
        </div>

        <div className="mt-8 flex items-center gap-4">
          <Button variant="secondary" size="lg" onClick={onOpenSettings} className="h-14">
            {t('nav.settings')}
          </Button>
          <Button
            size="lg"
            className="h-14 flex-1 text-lg"
            onClick={handleLaunch}
            disabled={launching || !currentVersion || !currentAccount}
            loading={launching}
          >
            {!launching && <Asset id="icon-launch" size={20} />}
            {launching ? t('play.launching') : t('play.play')}
          </Button>
        </div>
      </section>

      {showLogs && (
        <section className="rounded-lg bg-panel p-8">
          <h3 className="text-xl font-semibold text-ink">{t('play.logs')}</h3>
          <div className="mt-4 h-64 overflow-y-auto rounded-md bg-base p-5 font-mono text-sm">
            {liveLogs.length > 0 ? (
              // ADR-0004: live game output streamed over "launcher:log".
              <div className="flex flex-col gap-1.5">
                {liveLogs.map((l, i) => (
                  <div key={i} className="flex gap-3">
                    <span className="shrink-0 text-ink-faint">{l.ts}</span>
                    <span
                      className={`shrink-0 font-semibold ${l.source === 'stderr' ? 'text-warn' : 'text-info'}`}
                    >
                      [{l.source.toUpperCase()}]
                    </span>
                    <span className="break-all whitespace-pre-wrap text-ink-muted">{l.line}</span>
                  </div>
                ))}
              </div>
            ) : (
              <p className="py-10 text-center text-ink-faint">{t('play.noLogs')}</p>
            )}
          </div>
        </section>
      )}
    </div>
  );
}
