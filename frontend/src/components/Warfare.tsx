import { useEffect, useState } from 'react';
import { FolderOpen, Play, RefreshCw } from 'lucide-react';
import { ChooseWarfareDirectory, DesktopAccount, DesktopLogin, DesktopLogout,
  LaunchWarfare, SaveWarfareProfile, SelectWarfareProfile, WarfareProfiles, WarfareState } from '../../wailsjs/go/main/App';
import type { rw } from '../../wailsjs/go/models';
import { Button } from '../ui/button';
import { Callout } from '../ui/callout';
import { getLocale } from '../i18n';
import valley from './warfare-valley.png';

export default function Warfare({ onLogout }: { onLogout: () => void }) {
  const zh = getLocale() === 'zh-CN';
  const [game, setGame] = useState<rw.State>();
  const [owner, setOwner] = useState('');
  const [profiles, setProfiles] = useState<rw.Profile[]>([]);
  const [id, setId] = useState('');
  const [name, setName] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const selected = profiles.find(p => p.id === id);
  const running = game?.running;

  async function run(action: () => Promise<void>) {
    setBusy(true);
    setError('');
    try {
      await action();
    } catch (e) {
      setError(String(e));
    } finally {
      setBusy(false);
    }
  }

  async function load(preferred?: string) {
    const state = await WarfareState();
    setGame(state);
    const account = await DesktopAccount();
    setOwner(account);
    setProfiles([]);
    setId('');
    if (!account || !state.supported) return;
    const list = await WarfareProfiles(account);
    setProfiles(list);
    const target = preferred || state.selected || list.find(p => p.is_default)?.id;
    setId(list.find(p => p.id === target)?.id ?? '');
  }

  useEffect(() => { void run(() => load()); }, []);
  useEffect(() => {
    if (!running) return;
    const timer = window.setInterval(() => {
      WarfareState().then(setGame).catch(e => setError(String(e)));
    }, 3000);
    return () => window.clearInterval(timer);
  }, [running]);

  function launch(mode: 'stock' | 'online') {
    void run(async () => {
      await LaunchWarfare(owner, mode, id);
      setGame(await WarfareState());
    });
  }

  function choose(automatic: boolean) {
    void run(async () => {
      await ChooseWarfareDirectory(automatic);
      setGame(await WarfareState());
    });
  }

  function save(profile: string) {
    void run(async () => {
      const saved = await SaveWarfareProfile(owner, profile, name);
      setName('');
      await SelectWarfareProfile(owner, saved);
      await load(saved);
    });
  }

  if (game && !game.supported) return <Callout tone="info">{zh ? '铁锈战争目前支持 Linux x86-64。' : 'Rusted Warfare requires Linux x86-64.'}</Callout>;

  return <div className="space-y-6">
    <div className="relative overflow-hidden rounded-xl border border-edge">
      <img alt="" src={valley} className="h-48 w-full object-cover" />
      <div className="absolute inset-x-0 bottom-0 flex items-end justify-between bg-gradient-to-t from-black/90 to-transparent px-6 pt-12 pb-5">
        <div className="text-lg font-semibold text-white">{running ? (zh ? '游戏运行中' : 'Running') : (zh ? '原版' : 'Original')}</div>
        <Button disabled={busy || running || !game?.installed} onClick={() => launch('stock')}><Play size={16}/>{zh ? '启动原版' : 'Play original'}</Button>
      </div>
    </div>
    {(error || game?.issue) && <Callout tone="danger">{error || game?.issue}</Callout>}
    <div className="flex items-center gap-3">
      <p className="min-w-0 flex-1 truncate text-sm text-ink-muted" title={game?.directory}>{game?.directory || (zh ? '请选择游戏安装目录' : 'Choose your installation')}</p>
      <Button size="sm" variant="ghost" disabled={busy || running} onClick={() => choose(true)}>Steam</Button>
      <Button size="sm" variant="secondary" disabled={busy || running} onClick={() => choose(false)}><FolderOpen size={16}/>{zh ? '选择目录' : 'Browse'}</Button>
    </div>
    <section className="space-y-4 border-t border-edge pt-5">
      <div className="flex items-center gap-3">
        <h2 className="flex-1 text-xl font-semibold">Armorial · {zh ? '在线游戏' : 'Online'}</h2>
        <Button variant="ghost" size="sm" disabled={busy} onClick={() => run(() => load(id))}><RefreshCw size={14}/>{zh ? '刷新' : 'Refresh'}</Button>
        {owner && <Button variant="ghost" size="sm" disabled={busy} onClick={() => run(async () => {
          setOwner('');
          setId('');
          setProfiles([]);
          try { await DesktopLogout(); } finally { onLogout(); }
        })}>{zh ? '退出账号' : 'Sign out'}</Button>}
      </div>
      {game?.installed && !game.compatible && <Callout tone="warning">{zh ? '在线游戏需要 1.15 build 176 和内置注入器。' : 'Online play requires 1.15 build 176 with the bundled injector.'}</Callout>}
      {!owner ? <Button loading={busy} onClick={() => run(async () => { await DesktopLogin(); await load(); })}>
        {zh ? '在浏览器中登录 Armorial' : 'Sign in to Armorial in your browser'}
      </Button> : <>
        <div className="flex gap-3">
          <select aria-label={zh ? '游戏角色' : 'Profile'} className="min-w-0 flex-1 rounded-md border border-edge bg-raised px-3 text-ink" disabled={busy} value={id} onChange={e => {
            const next = e.target.value;
            if (next) void run(async () => {
              await SelectWarfareProfile(owner, next);
              setId(next);
            });
          }}>
            <option value="">{zh ? '选择角色' : 'Choose a profile'}</option>
            {profiles.map(p => <option key={p.id} value={p.id}>{p.name}</option>)}
          </select>
          <Button disabled={busy || running || !game?.compatible || !selected?.eligible} onClick={() => launch('online')}><Play size={16}/>{zh ? '在线启动' : 'Play online'}</Button>
        </div>
        {selected && !selected.eligible && <Callout tone="warning">{zh ? '该角色需要改名后才能启动。' : 'Rename this profile before launching.'}</Callout>}
        <div className="flex gap-3">
          <input className="min-w-0 flex-1 rounded-md border border-edge bg-raised px-3 text-ink" placeholder={zh ? '新角色名' : 'New profile name'} value={name} onChange={e => setName(e.target.value)}/>
          <Button variant="secondary" disabled={busy || !name || !id} onClick={() => save(id)}>{zh ? '重命名' : 'Rename'}</Button>
          <Button variant="secondary" disabled={busy || !name} onClick={() => save('')}>{zh ? '创建角色' : 'Create profile'}</Button>
        </div>
      </>}
    </section>
  </div>;
}
