import { useCallback, useEffect, useState } from 'react';
import { FolderOpen, Play, RefreshCw } from 'lucide-react';
import {
  ChooseWarfareDirectory,
  LaunchWarfare,
  SaveWarfareProfile,
  SelectWarfareProfile,
  WarfareProfiles,
  WarfareState,
} from '../../wailsjs/go/main/App';
import type { rw } from '../../wailsjs/go/models';
import GameWorkspace from './GameWorkspace';
import { Button } from '../ui/button';
import { Callout } from '../ui/callout';
import { Badge } from '../ui/badge';
import { t } from '../i18n';
import type { ShellSnapshot } from '../gameShell';
import valley from './warfare-valley.png';

interface WarfareProps {
  shell: ShellSnapshot;
  onSignIn: () => void;
  onShellRefresh: () => void;
}

export default function Warfare({ shell, onSignIn, onShellRefresh }: WarfareProps) {
  const [game, setGame] = useState<rw.State>();
  const [profiles, setProfiles] = useState<rw.Profile[]>([]);
  const [id, setId] = useState('');
  const [name, setName] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const owner = shell.account.signed_in ? shell.account.subject ?? '' : '';
  const selected = profiles.find(profile => profile.id === id);
  const running = Boolean(game?.running);

  const run = async (action: () => Promise<void>) => {
    setBusy(true);
    setError('');
    try {
      await action();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  const loadProfiles = useCallback(async (preferred?: string) => {
    if (!owner) {
      setProfiles([]);
      setId('');
      return;
    }
    const list = await WarfareProfiles(owner);
    setProfiles(list);
    const state = await WarfareState();
    setGame(state);
    const target = preferred || state.selected || list.find(profile => profile.is_default)?.id;
    setId(list.find(profile => profile.id === target)?.id ?? '');
  }, [owner]);

  const load = useCallback(async () => {
    const state = await WarfareState();
    setGame(state);
    await loadProfiles();
  }, [loadProfiles]);

  useEffect(() => { void run(load); }, [load]);

  useEffect(() => {
    if (!running && !game?.operation_state) return;
    if (game?.operation_state && game.operation_state !== 'preparing' && !running) return;
    const timer = window.setInterval(() => {
      WarfareState().then(setGame).catch(err => setError(String(err)));
    }, 2000);
    return () => window.clearInterval(timer);
  }, [running, game?.operation_state]);

  const launch = () => {
    if (!owner || !id) return;
    void run(async () => {
      await LaunchWarfare(owner, id);
      setGame(await WarfareState());
      onShellRefresh();
    });
  };

  const choose = (automatic: boolean) => {
    void run(async () => {
      await ChooseWarfareDirectory(automatic);
      setGame(await WarfareState());
      onShellRefresh();
    });
  };

  const save = (profile: string) => {
    void run(async () => {
      const saved = await SaveWarfareProfile(owner, profile, name);
      setName('');
      await SelectWarfareProfile(owner, saved);
      await loadProfiles(saved);
      onShellRefresh();
    });
  };

  const refresh = () => {
    void run(async () => { await loadProfiles(id); });
  };

  const compatible = Boolean(game?.installed && game?.compatible);
  const installedSummary = !game?.supported
    ? t('workspace.rw.unsupported')
    : game?.installed
      ? `${game.directory} · ${compatible ? t('workspace.rw.compatible') : t('workspace.rw.incompatible')}`
      : t('workspace.rw.notInstalled');

  const profileControl = !owner ? (
    <div className="flex flex-wrap items-center gap-3">
      <span className="text-sm text-ink-muted">{t('workspace.rw.signInRequired')}</span>
      <Button variant="secondary" size="sm" onClick={onSignIn}>{t('workspace.signInArmorial')}</Button>
    </div>
  ) : (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-3">
        <select
          aria-label={t('workspace.rw.profile')}
          className="min-w-0 flex-1 rounded-md border border-edge bg-raised px-3 text-ink"
          disabled={busy || running}
          value={id}
          onChange={event => {
            const next = event.target.value;
            if (!next) return;
            void run(async () => {
              await SelectWarfareProfile(owner, next);
              setId(next);
              onShellRefresh();
            });
          }}
        >
          <option value="">{t('workspace.rw.chooseProfile')}</option>
          {profiles.map(profile => (
            <option key={profile.id} value={profile.id}>{profile.name}</option>
          ))}
        </select>
        <Button variant="ghost" size="sm" disabled={busy} onClick={refresh}>
          <RefreshCw size={14} />{t('common.retry')}
        </Button>
      </div>
      <div className="flex flex-wrap gap-3">
        <input
          className="min-w-0 flex-1 rounded-md border border-edge bg-raised px-3 text-ink"
          placeholder={t('workspace.rw.newProfileName')}
          value={name}
          onChange={event => setName(event.target.value)}
        />
        <Button variant="secondary" disabled={busy || !name || !id} onClick={() => save(id)}>
          {t('workspace.rw.rename')}
        </Button>
        <Button variant="secondary" disabled={busy || !name} onClick={() => save('')}>
          {t('workspace.rw.create')}
        </Button>
      </div>
    </div>
  );

  const primaryAction = (
    <>
      <Button
        size="lg"
        className="min-w-[180px]"
        loading={busy && !running}
        disabled={busy || running || !compatible || !selected?.eligible || !owner}
        onClick={launch}
      >
        {!busy && <Play size={18} aria-hidden />}
        {running ? t('workspace.running') : t('workspace.play')}
      </Button>
      {running && <Badge tone="success">{t('workspace.running')}</Badge>}
    </>
  );

  const recovery = (
    <>
      {error && <Callout tone="danger" onDismiss={() => setError('')}>{error}</Callout>}
      {game?.issue && <Callout tone="danger">{game.issue}</Callout>}
      {game && !game.supported && <Callout tone="info">{t('workspace.rw.unsupported')}</Callout>}
      {game?.supported && !game.installed && <Callout tone="info">{t('workspace.rw.chooseDir')}</Callout>}
      {game?.installed && !game.compatible && <Callout tone="warning">{t('workspace.rw.incompatible')}</Callout>}
      {selected && !selected.eligible && <Callout tone="warning">{t('workspace.rw.renameRequired')}</Callout>}
      {owner && profiles.length === 0 && !busy && <Callout tone="info">{t('workspace.rw.noProfiles')}</Callout>}
    </>
  );

  const tools = (
    <section className="rounded-lg bg-panel p-5">
      <div className="flex flex-wrap items-center gap-3">
        <p className="min-w-0 flex-1 truncate text-sm text-ink-muted" title={game?.directory}>
          {game?.directory || t('workspace.rw.chooseDir')}
        </p>
        <Button size="sm" variant="ghost" disabled={busy || running} onClick={() => choose(true)}>
          {t('workspace.rw.steam')}
        </Button>
        <Button size="sm" variant="secondary" disabled={busy || running} onClick={() => choose(false)}>
          <FolderOpen size={16} />{t('workspace.rw.browse')}
        </Button>
      </div>
    </section>
  );

  return (
    <GameWorkspace
      gameId="rw"
      artwork={(
        <div className="relative">
          <img alt="" src={valley} className="h-48 w-full object-cover" />
          <div className="absolute inset-x-0 bottom-0 bg-gradient-to-t from-black/90 to-transparent px-6 pb-4 pt-12">
            <div className="text-lg font-semibold text-white">{t('workspace.rw')}</div>
          </div>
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
