import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Asset, type AssetId } from '@ha/ui';
import Warfare from './components/Warfare';
import MinecraftWorkspace from './components/MinecraftWorkspace';
import ProfileView from './components/ProfileView';
import SettingsView from './components/SettingsView';
import HandoffBanner from './components/HandoffBanner';
import LoginView from './components/LoginView';
import { getMigrationOutcome } from './accountStorage';
import type { GameId, ShellSnapshot } from './gameShell';
import { findGame, shortSubject } from './gameShell';
import type { InstalledVersion, HandoffPayload, DiskVersion } from './types';
import { isPlayableVersion } from './types';
import { t } from './i18n';
import { loadLaunchContext, launchInstance, type LaunchIdentity } from './launch';
import {
  latestLaunchDiagnostic,
  mergeLaunchDiagnostic,
  mergeLaunchDiagnostics,
  parseLaunchDiagnostics,
  pickLaunchDiagnostic,
} from './launchDiagnostics';
import type { LaunchDiagnostic } from './launchDiagnostics';
import { Badge } from './ui/badge';
import { Button } from './ui/button';
import { Callout } from './ui/callout';
import { TooltipProvider } from './ui/tooltip';
import DownloadQueue from './components/DownloadQueue';
import { UpdateDialog } from './components/UpdateDialog';
import { mergeServerTasks, updateDownloadQueue } from './downloadQueue';
import type { DownloadProgressEvent, DownloadTask, ServerDownloadTask } from './downloadQueue';
import { useUpdateStatus } from './useUpdateStatus';
import {
  CancelInstall,
  DesktopLogout,
  DismissHandoff,
  GetDownloadTasks,
  GetInstalledVersions,
  GetLaunchDiagnostics,
  GetPendingHandoff,
  GetShellSnapshot,
  MinecraftProfiles,
  RetryDownload,
  SetActiveGame,
} from '../wailsjs/go/main/App';
import { EventsOn } from '../wailsjs/runtime/runtime';

type View = 'workspace' | 'account' | 'settings' | 'login';

const VERSION_STORAGE_KEY = 'selected_version';

function readStoredVersion(): InstalledVersion | null {
  try {
    const raw = localStorage.getItem(VERSION_STORAGE_KEY);
    if (!raw) return null;
    const version = JSON.parse(raw) as InstalledVersion;
    return version && typeof version.id === 'string' ? version : null;
  } catch {
    return null;
  }
}

function GameChooser({ shell, onChoose }: { shell: ShellSnapshot; onChoose: (id: GameId) => void }) {
  const entries: { id: GameId; labelKey: 'workspace.minecraft' | 'workspace.rw'; icon: AssetId }[] = [
    { id: 'minecraft', labelKey: 'workspace.minecraft', icon: 'icon-version' },
    { id: 'rw', labelKey: 'workspace.rw', icon: 'icon-play' },
  ];
  return (
    <div className="space-y-5">
      <p className="text-sm text-ink-muted">{t('workspace.chooseGameHint')}</p>
      <div className="grid gap-4 md:grid-cols-2">
        {entries.map(entry => {
          const game = findGame(shell, entry.id);
          const installed = Boolean(game?.installed);
          return (
            <button
              key={entry.id}
              type="button"
              onClick={() => onChoose(entry.id)}
              className="rounded-lg border border-edge bg-panel p-6 text-left transition-colors hover:border-edge-strong"
            >
              <span className="flex items-center gap-3">
                <Asset id={entry.icon} size={24} className="text-accent" />
                <span className="text-lg font-semibold text-ink">{t(entry.labelKey)}</span>
              </span>
              <span className="mt-3 block">
                <Badge tone={installed ? 'success' : 'neutral'}>
                  {installed ? t('workspace.game.installed') : t('workspace.game.notInstalled')}
                </Badge>
              </span>
              {game?.running && (
                <span className="mt-2 block">
                  <Badge tone="success">{t('workspace.game.running')}</Badge>
                </span>
              )}
            </button>
          );
        })}
      </div>
    </div>
  );
}

export default function App() {
  const [shell, setShell] = useState<ShellSnapshot | null>(null);
  const [shellError, setShellError] = useState('');
  const [view, setView] = useState<View>('workspace');
  const [currentGame, setCurrentGame] = useState<GameId | null>(null);
  const gameInitialized = useRef(false);
  const [selectedVersion, setSelectedVersion] = useState<InstalledVersion | null>(readStoredVersion);
  const [handoff, setHandoff] = useState<HandoffPayload | null>(null);
  const [handoffNotice, setHandoffNotice] = useState('');
  const [joiningMatch, setJoiningMatch] = useState(false);
  const [joinError, setJoinError] = useState('');
  const [downloadTasks, setDownloadTasks] = useState<DownloadTask[]>([]);
  const [launchDiagnostics, setLaunchDiagnostics] = useState<LaunchDiagnostic[]>([]);
  const [lastLaunchId, setLastLaunchId] = useState('');
  const [storageError] = useState(() => {
    const outcome = getMigrationOutcome();
    return outcome.done ? '' : outcome.storageError;
  });
  const update = useUpdateStatus();
  const launchPending = useRef(false);
  const autoAttempt = useRef('');

  const refreshShell = useCallback(() => {
    GetShellSnapshot()
      .then(result => {
        if (result.success && result.data) {
          setShell(result.data as ShellSnapshot);
          setShellError('');
        } else {
          setShellError(result.error || t('common.unknownError'));
        }
      })
      .catch(err => setShellError(String(err)));
  }, []);

  useEffect(() => {
    refreshShell();
    return EventsOn('game:snapshot', (payload: unknown) => {
      if (payload && typeof payload === 'object') setShell(payload as ShellSnapshot);
    });
  }, [refreshShell]);

  useEffect(() => {
    if (!shell || gameInitialized.current) return;
    gameInitialized.current = true;
    if (shell.active_game === 'minecraft' || shell.active_game === 'rw') {
      setCurrentGame(shell.active_game);
      return;
    }
    const installed = shell.games.filter(game => game.installed);
    if (installed.length === 1) {
      setCurrentGame(installed[0].id);
    } else {
      setCurrentGame(null);
    }
  }, [shell]);

  useEffect(() => {
    GetLaunchDiagnostics()
      .then(result => {
        if (!result.success) return;
        const records = parseLaunchDiagnostics(result.data);
        if (records.length > 0) setLaunchDiagnostics(current => mergeLaunchDiagnostics(current, records));
      })
      .catch(() => {});
    return EventsOn('launcher:diagnostics', (payload: unknown) => {
      setLaunchDiagnostics(current => mergeLaunchDiagnostic(current, payload));
    });
  }, []);

  const refreshDownloadTasks = useCallback(() => {
    GetDownloadTasks()
      .then(result => {
        const rows = result.success && Array.isArray(result.data) ? result.data as ServerDownloadTask[] : [];
        setDownloadTasks(current => mergeServerTasks(current, rows));
      })
      .catch(() => {});
  }, []);

  useEffect(() => {
    refreshDownloadTasks();
    return EventsOn('download:progress', (payload: DownloadProgressEvent) => {
      setDownloadTasks(current => updateDownloadQueue(current, payload));
      if (payload.stage === 'completed' || payload.stage === 'failed' || payload.stage === 'cancelled') {
        refreshDownloadTasks();
      }
    });
  }, [refreshDownloadTasks]);

  useEffect(() => {
    GetPendingHandoff()
      .then(result => {
        if (result.success && result.data?.status === 'pending' && result.data.handoff) {
          setHandoff(result.data.handoff as HandoffPayload);
        }
      })
      .catch(() => {});
    return EventsOn('interop:handoff', (payload: { status?: string; handoff?: HandoffPayload; message?: string }) => {
      if (!payload || !payload.status) return;
      if (payload.status === 'pending') {
        if (payload.handoff) {
          setHandoff(payload.handoff);
          setJoinError('');
          setHandoffNotice('');
          if (payload.handoff.version === 2) setCurrentGame('minecraft');
        }
        return;
      }
      if (payload.status === 'dismissed') {
        setHandoff(null);
        setJoinError('');
        return;
      }
      setHandoff(null);
      setJoinError('');
      if (payload.message) setHandoffNotice(payload.message);
    });
  }, []);

  const joinHandoff = useCallback(async (owner: string) => {
    if (!handoff || launchPending.current) return;
    const bedWars = handoff.version === 2;
    if (bedWars && Date.parse(handoff.expires_at) <= Date.now()) {
      setJoinError(t('handoff.bedWarsExpired'));
      return;
    }
    if (!owner) {
      setView('login');
      return;
    }
    launchPending.current = true;
    setJoiningMatch(true);
    setJoinError('');
    try {
      let profileId = '';
      if (bedWars) {
        const assigned = handoff.match.profile_uuid?.replace(/-/g, '').toLowerCase() ?? '';
        const choices = assigned ? await MinecraftProfiles(owner) : null;
        if (!choices?.profiles.some(profile => profile.id === assigned)) {
          setJoinError(t('handoff.accountMismatch'));
          return;
        }
        profileId = assigned;
      } else {
        const choices = await MinecraftProfiles(owner);
        profileId = choices.selected;
        if (!profileId) {
          setJoinError(t('handoff.accountMismatch'));
          return;
        }
      }
      const identity: LaunchIdentity = { provider: 'armorial', owner, profileId };
      let complete: DiskVersion[] = [];
      try {
        const versionsResult = await GetInstalledVersions();
        if (versionsResult.success && Array.isArray(versionsResult.data?.versions)) {
          complete = (versionsResult.data.versions as DiskVersion[]).filter(isPlayableVersion);
        }
      } catch {
        // reported below
      }
      const hint = handoff.match.join_target.game_version;
      const selectedCopy = selectedVersion && complete.find(v =>
        v.id === selectedVersion.id && (!selectedVersion.gameDir || v.game_dir === selectedVersion.gameDir));
      const matching = (hint && selectedCopy?.id === hint && selectedCopy) ||
        (hint && complete.find(v => v.id === hint));
      const chosen = bedWars ? matching : matching || selectedCopy || complete[0];
      if (!chosen) {
        setJoinError(bedWars ? t('handoff.requireVersion', { version: hint ?? '' }) : t('handoff.noVersion'));
        return;
      }
      const context = await loadLaunchContext();
      const outcome = await launchInstance(
        { id: chosen.id, type: chosen.type, gameDir: chosen.game_dir ?? '' },
        identity,
        {
          javaPath: context.javaPath,
          settings: context.settings,
          handoffId: handoff.handoff_id,
          joinServer: handoff.match.join_target.host,
          joinPort: handoff.match.join_target.port,
        },
      );
      if (outcome.status === 'launched') {
        setLastLaunchId(outcome.launchId);
        if (!bedWars) await DismissHandoff().catch(() => {});
        setHandoff(null);
        setView('workspace');
        setCurrentGame('minecraft');
        refreshShell();
      } else {
        setJoinError(t('handoff.launchFailed', { error: outcome.error }));
      }
    } catch {
      setJoinError(t('handoff.launchFailed', { error: 'unexpected failure' }));
    } finally {
      launchPending.current = false;
      setJoiningMatch(false);
    }
  }, [handoff, selectedVersion, refreshShell]);

  const owner = shell?.account.signed_in ? shell.account.subject ?? '' : '';

  useEffect(() => {
    if (!shell || handoff?.version !== 2) return;
    const attempt = [handoff.handoff_id, owner, selectedVersion?.id ?? ''].join(':');
    if (autoAttempt.current === attempt) return;
    autoAttempt.current = attempt;
    queueMicrotask(() => {
      void joinHandoff(owner);
    });
  }, [shell, owner, handoff, selectedVersion, joinHandoff]);

  const handleHandoffJoin = () => {
    if (!owner) {
      setView('login');
      return;
    }
    void joinHandoff(owner);
  };

  const handleHandoffDismiss = () => {
    DismissHandoff().catch(() => {});
    setHandoff(null);
    setHandoffNotice('');
    setJoinError('');
  };

  const selectGame = (id: GameId) => {
    setCurrentGame(id);
    setView('workspace');
    void SetActiveGame(id).catch(() => undefined);
  };

  const handleLoginSuccess = () => {
    refreshShell();
    setView('workspace');
    if (!currentGame && shell) {
      const installed = shell.games.filter(game => game.installed);
      if (installed.length === 1) setCurrentGame(installed[0].id);
    }
  };

  const handleSignOut = async () => {
    try {
      await DesktopLogout();
    } catch {
      // The Go layer surfaces incomplete cleanup through the shell snapshot.
    }
    refreshShell();
    setView('workspace');
  };

  const handleVersionSelect = (version: InstalledVersion | null) => {
    setSelectedVersion(version);
    try {
      if (version) localStorage.setItem(VERSION_STORAGE_KEY, JSON.stringify(version));
      else localStorage.removeItem(VERSION_STORAGE_KEY);
    } catch {
      // Storage unavailable: the selection still works for this session.
    }
  };

  const diagnostic = useMemo(
    () => pickLaunchDiagnostic(launchDiagnostics, lastLaunchId) ?? latestLaunchDiagnostic(launchDiagnostics),
    [launchDiagnostics, lastLaunchId],
  );

  const title = view === 'login'
    ? t('login.title')
    : view === 'account'
      ? t('nav.account')
      : view === 'settings'
        ? t('nav.settings')
        : currentGame === 'minecraft'
          ? t('workspace.minecraft')
          : currentGame === 'rw'
            ? t('workspace.rw')
            : t('workspace.chooseGame');

  const updateDialog = (
    <UpdateDialog
      status={update.status}
      open={update.visible}
      onInstall={() => { void update.install(); }}
      onDismiss={update.dismiss}
      onRetry={() => { void update.retry(); }}
    />
  );

  if (update.blocking) {
    return (
      <TooltipProvider>
        <div className="grid h-screen place-items-center bg-base p-4 text-ink">{updateDialog}</div>
      </TooltipProvider>
    );
  }

  const renderView = () => {
    if (view === 'login') {
      return <LoginView onLoginSuccess={handleLoginSuccess} />;
    }
    if (!shell) {
      return <p className="text-sm text-ink-muted">{t('workspace.loading')}</p>;
    }
    if (view === 'account') {
      return (
        <ProfileView
          shell={shell}
          onSignIn={() => setView('login')}
          onSignOut={handleSignOut}
          onShellRefresh={refreshShell}
        />
      );
    }
    if (view === 'settings') {
      return <SettingsView />;
    }
    if (currentGame === 'minecraft') {
      return (
        <MinecraftWorkspace
          shell={shell}
          onSignIn={() => setView('login')}
          onShellRefresh={refreshShell}
          selectedVersion={selectedVersion}
          onSelectVersion={handleVersionSelect}
          diagnostic={diagnostic}
          onLaunchId={setLastLaunchId}
        />
      );
    }
    if (currentGame === 'rw') {
      return <Warfare shell={shell} onSignIn={() => setView('login')} onShellRefresh={refreshShell} />;
    }
    return <GameChooser shell={shell} onChoose={selectGame} />;
  };

  const gameButton = (id: GameId, labelKey: 'workspace.minecraft' | 'workspace.rw', icon: AssetId) => {
    const game = shell ? findGame(shell, id) : undefined;
    const active = view === 'workspace' && currentGame === id;
    return (
      <button
        key={id}
        type="button"
        aria-current={active ? 'page' : undefined}
        onClick={() => selectGame(id)}
        className={`flex w-full items-center gap-3 rounded-md px-3.5 py-2.5 text-left text-base font-medium transition-colors duration-150 ease-standard ${
          active ? 'bg-white/7 text-ink' : 'text-ink-muted hover:bg-white/4 hover:text-ink'
        }`}
      >
        <Asset id={icon} size={20} className={active ? 'text-accent' : ''} />
        <span className="flex min-w-0 flex-1 flex-col items-start gap-1">
          <span className="max-w-full truncate">{t(labelKey)}</span>
          {game?.running
            ? <Badge tone="success">{t('workspace.game.running')}</Badge>
            : game?.installed
              ? <Badge tone="neutral">{t('workspace.game.installed')}</Badge>
              : <Badge tone="neutral">{t('workspace.game.notInstalled')}</Badge>}
        </span>
      </button>
    );
  };

  return (
    <TooltipProvider>
      <div className="flex h-screen overflow-hidden bg-base text-ink">
        <aside className="flex w-[248px] shrink-0 flex-col border-r border-edge bg-panel">
          <div className="px-6 pb-6 pt-8">
            <div className="flex items-center gap-3">
              <Asset id="brand-samuel" size={32} className="text-accent" title="Samuel" />
              <span className="text-base font-semibold text-ink">Samuel</span>
            </div>
          </div>

          <nav className="flex flex-col gap-1.5 px-4" aria-label="Games">
            {gameButton('minecraft', 'workspace.minecraft', 'icon-version')}
            {gameButton('rw', 'workspace.rw', 'icon-play')}
          </nav>

          <nav className="mt-4 flex flex-col gap-1.5 border-t border-edge px-4 pt-4" aria-label="Primary">
            <button
              type="button"
              aria-current={view === 'account' ? 'page' : undefined}
              onClick={() => { setView('account'); }}
              className={`flex h-10 w-full items-center gap-3 rounded-md px-3.5 text-base font-medium transition-colors duration-150 ease-standard ${
                view === 'account' ? 'bg-white/7 text-ink' : 'text-ink-muted hover:bg-white/4 hover:text-ink'
              }`}
            >
              <Asset id="mode-avatar" size={20} className={view === 'account' ? 'text-accent' : ''} />
              {t('nav.account')}
            </button>
            <button
              type="button"
              aria-current={view === 'settings' ? 'page' : undefined}
              onClick={() => { setView('settings'); }}
              className={`flex h-10 w-full items-center gap-3 rounded-md px-3.5 text-base font-medium transition-colors duration-150 ease-standard ${
                view === 'settings' ? 'bg-white/7 text-ink' : 'text-ink-muted hover:bg-white/4 hover:text-ink'
              }`}
            >
              <Asset id="icon-settings" size={20} className={view === 'settings' ? 'text-accent' : ''} />
              {t('nav.settings')}
            </button>
          </nav>

          <DownloadQueue
            tasks={downloadTasks}
            onCancel={taskId => { void CancelInstall(taskId).catch(() => {}); }}
            onRetry={taskId => { void RetryDownload(taskId).then(refreshDownloadTasks).catch(() => {}); }}
            onDismiss={taskId => setDownloadTasks(current => current.filter(task => (task.taskId || task.versionId) !== taskId))}
          />

          <div className="mt-auto p-4">
            {shell?.account.signed_in ? (
              <button
                type="button"
                onClick={() => setView('account')}
                className="flex w-full items-center gap-3 rounded-md border border-edge bg-raised p-3 text-left transition-colors duration-150 hover:border-edge-strong"
              >
                <Asset id="mode-avatar" size={36} className="text-ink-muted" />
                <span className="min-w-0 flex-1">
                  <span className="block truncate text-base font-medium text-ink">{t('workspace.accountOwner')}</span>
                  <span className="block truncate font-mono text-xs text-ink-muted">{shortSubject(shell.account.subject)}</span>
                  <Badge tone="success" className="mt-1">{t('profile.hrpauth')}</Badge>
                </span>
              </button>
            ) : (
              <Button variant="secondary" className="w-full" onClick={() => setView('login')}>
                {t('nav.signIn')}
              </Button>
            )}
            {shell?.account.cleanup_error && (
              <Callout tone="warning">{t('workspace.accountCleanup', { error: shell.account.cleanup_error })}</Callout>
            )}
            <p className="mt-3 text-[10px] leading-snug text-ink-faint">{t('app.disclaimer')}</p>
          </div>
        </aside>

        <main className="flex-1 overflow-y-auto">
          <div className="mx-auto w-full max-w-[980px] px-14 py-12">
            <header className="mb-10">
              <h1 className="text-display font-semibold tracking-tight text-ink">{title}</h1>
            </header>
            {storageError && (
              <div className="mb-4">
                <Callout tone="danger">{t('app.storageUnavailable', { error: storageError })}</Callout>
              </div>
            )}
            {shellError && (
              <div className="mb-4">
                <Callout tone="danger" onDismiss={() => setShellError('')}>{shellError}</Callout>
              </div>
            )}
            <HandoffBanner
              handoff={handoff}
              notice={handoffNotice}
              hasAccount={Boolean(owner)}
              joining={joiningMatch}
              error={joinError}
              onJoin={handleHandoffJoin}
              onLogin={() => setView('login')}
              onDismiss={handleHandoffDismiss}
            />
            {renderView()}
          </div>
        </main>
      </div>
      {updateDialog}
    </TooltipProvider>
  );
}
