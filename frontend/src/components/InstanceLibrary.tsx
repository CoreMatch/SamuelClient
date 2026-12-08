// InstanceLibrary is the launcher's default view (spec 0012 §5.1): one row per
// discovered install, addressed by version id + game root, with inline launch,
// folder badges, a guarded "open folder" action and recency ordering.

import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Copy, FolderOpen, Hammer, MoreVertical, Play } from 'lucide-react';
import { versionKey, type DiskVersion, type InstalledVersion } from '../types';
import {
  badgesFor,
  buildRows,
  displayName,
  parseLastLaunchTimes,
  repairReason,
  sortRows,
  type InstanceBadge,
  type InstanceRow,
} from '../instanceLibrary';
import { readVersionNicknames } from '../versionNicknames';
import { t } from '../i18n';
import { installStepKey, stageIcon, useInstallProgress } from '../useInstallProgress';
import { Badge } from '../ui/badge';
import { Button } from '../ui/button';
import { Callout } from '../ui/callout';
import { Dialog } from '../ui/dialog';
import { TextField } from '../ui/field';
import { Progress } from '../ui/progress';
import { EmptyState, LoadingSkeleton } from './states';
import {
  CancelInstall,
  CopyInstance,
  GetInstalledVersions,
  GetLastLaunchTimes,
  OpenGameDir,
} from '../../wailsjs/go/main/App';
import { services } from '../../wailsjs/go/models';

export interface InstanceLibraryProps {
  selectedVersion: InstalledVersion | null;
  // onLaunchRow runs the shared launch path for exactly this row and resolves
  // to whether a process was started. It never reads state back after a
  // setState: the row object is the target.
  onLaunchRow: (row: InstanceRow) => Promise<boolean>;
  onSelectVersion: (version: InstalledVersion | null) => void;
  // launchingKey marks the row whose launch is still in flight so a second
  // click cannot start the same request twice (spec 0012 §5.1).
  launchingKey: string | null;
  // focusKey is the row to focus after a login detour, without launching it.
  focusKey: string;
  onFocusHandled: () => void;
  onCreateInstance: () => void;
  onAddGameFolder: () => void;
}

const badgeLabel: Record<InstanceBadge, 'instances.badgeShared' | 'instances.badgeIsolated' | 'instances.badgePack'> = {
  shared: 'instances.badgeShared',
  isolated: 'instances.badgeIsolated',
  pack: 'instances.badgePack',
};

const badgeTone: Record<InstanceBadge, 'neutral' | 'info'> = {
  shared: 'neutral',
  isolated: 'neutral',
  pack: 'info',
};

const reasonLabel = {
  missing_json: 'instances.reasonMissingJson',
  missing_jar: 'instances.reasonMissingJar',
} as const;

export default function InstanceLibrary({
  selectedVersion,
  onLaunchRow,
  onSelectVersion,
  launchingKey,
  focusKey,
  onFocusHandled,
  onCreateInstance,
  onAddGameFolder,
}: InstanceLibraryProps) {
  const [status, setStatus] = useState<'loading' | 'ready' | 'error'>('loading');
  const [diskVersions, setDiskVersions] = useState<DiskVersion[]>([]);
  const [localVersions, setLocalVersions] = useState<InstalledVersion[]>([]);
  const [times, setTimes] = useState<Record<string, number>>({});
  const [nicknames] = useState(readVersionNicknames);
  const [error, setError] = useState('');
  const [openMenuKey, setOpenMenuKey] = useState('');
  const [actionError, setActionError] = useState('');
  const [busyRow, setBusyRow] = useState('');
  // copyRow is the instance the copy dialog is open for (spec 0012 §6.2).
  const [copyRow, setCopyRow] = useState<InstanceRow | null>(null);
  const launchRefs = useRef<Record<string, HTMLButtonElement | null>>({});
  // pendingFocusRef holds the copied row's key until the rescan renders it.
  const pendingFocusRef = useRef('');

  const refreshTimes = useCallback(async () => {
    try {
      const result = await GetLastLaunchTimes();
      setTimes(result.success ? parseLastLaunchTimes(result.data) : {});
    } catch {
      // Without persisted recency the library still sorts by name/id/dir.
      setTimes({});
    }
  }, []);

  const reload = useCallback(async () => {
    setStatus('loading');
    setError('');
    let stored: InstalledVersion[] = [];
    try {
      const parsed = JSON.parse(localStorage.getItem('installed_versions') ?? '[]');
      if (Array.isArray(parsed)) stored = parsed as InstalledVersion[];
    } catch {
      // A stale manual list must not block disk discovery.
    }
    setLocalVersions(stored);
    try {
      const result = await GetInstalledVersions();
      if (!result.success || !Array.isArray(result.data?.versions)) {
        setError(result.error || t('instances.loadFailed'));
        setStatus('error');
        return;
      }
      setDiskVersions(result.data.versions as DiskVersion[]);
      await refreshTimes();
      setStatus('ready');
    } catch (err) {
      setError(err instanceof Error ? err.message : t('instances.loadFailed'));
      setStatus('error');
    }
  }, [refreshTimes]);

  useEffect(() => {
    void reload();
  }, [reload]);

  const rows = useMemo(
    () => sortRows(buildRows(diskVersions, localVersions), times, nicknames),
    [diskVersions, localVersions, times, nicknames],
  );

  // Focus the row a login was interrupted for; never launch from here (A4).
  // A row that no longer exists simply has no node, so nothing is focused and
  // nothing starts.
  useEffect(() => {
    if (!focusKey || status !== 'ready') return;
    launchRefs.current[focusKey]?.focus();
    onFocusHandled();
  }, [focusKey, status, rows, onFocusHandled]);

  const selectedKey = selectedVersion ? versionKey(selectedVersion) : '';

  const handleLaunch = async (row: InstanceRow) => {
    // An in-flight request for this row is never re-issued (spec 0012 §5.1);
    // a missing session is App's concern: it remembers the row and opens login.
    if (busyRow === row.key || launchingKey === row.key) return;
    setActionError('');
    setBusyRow(row.key);
    try {
      const launched = await onLaunchRow(row);
      if (launched) await refreshTimes();
    } finally {
      setBusyRow('');
    }
  };

  const handleOpenFolder = async (row: InstanceRow) => {
    setOpenMenuKey('');
    if (!row.gameDir) return;
    setActionError('');
    try {
      const result = await OpenGameDir(row.gameDir);
      if (!result.success) {
        // The readable path is shown so the player can copy it by hand.
        const path = (result.data as { path?: string } | undefined)?.path ?? row.gameDir;
        setActionError(t('instances.openFolderFailed', { path, error: result.error || t('common.unknownError') }));
      }
    } catch (err) {
      setActionError(t('instances.openFolderFailed', {
        path: row.gameDir,
        error: err instanceof Error ? err.message : t('common.unknownError'),
      }));
    }
  };

  // A finished copy becomes the selected row and gets focus once the rescan
  // renders it, the same rule as every other row change (spec 0012 §6.2).
  const handleCopied = async (source: InstanceRow, result: CopyResult) => {
    const version = copyToVersion(source, result);
    setCopyRow(null);
    setActionError('');
    if (!version) {
      await reload();
      return;
    }
    onSelectVersion(version);
    pendingFocusRef.current = versionKey(version);
    await reload();
    await refreshTimes();
  };

  useEffect(() => {
    const key = pendingFocusRef.current;
    if (!key || status !== 'ready') return;
    const node = launchRefs.current[key];
    // The new root is not rendered yet; stay pending and retry on the next pass.
    if (!node) return;
    pendingFocusRef.current = '';
    node.focus();
  }, [status, rows]);

  if (status === 'loading') {
    return (
      <div className="space-y-4">
        <p className="text-base font-medium text-ink">{t('instances.loading')}</p>
        <div className="rounded-lg bg-panel px-5 py-6">
          <LoadingSkeleton rows={4} />
        </div>
        <p className="text-sm text-ink-muted">{t('instances.loadingHint')}</p>
      </div>
    );
  }

  const retry = (
    <div className="mt-5 flex justify-center gap-2">
      <Button variant="secondary" onClick={() => void reload()}>{t('common.retry')}</Button>
    </div>
  );

  // A failed scan stays distinguishable from a genuinely empty library.
  if (status === 'error' && rows.length === 0) {
    return (
      <div className="rounded-lg bg-panel px-8 py-14 text-center">
        <h3 className="text-xl font-semibold text-ink">{t('instances.loadFailed')}</h3>
        <p className="mx-auto mt-3 max-w-md text-base text-ink-muted">
          {error || t('instances.loadFailedHint')}
        </p>
        {retry}
      </div>
    );
  }

  if (rows.length === 0) {
    return (
      <div className="space-y-4">
        {status === 'error' && (
          <Callout tone="warning">
            <span>{t('instances.staleTitle')} {error}</span>
          </Callout>
        )}
        <EmptyState
          asset="state-no-installed-version"
          title={t('instances.empty')}
          actionLabel={t('instances.create')}
          onAction={onCreateInstance}
        />
        <p className="text-center text-sm text-ink-muted">{t('instances.emptyHint')}</p>
        <div className="flex justify-center">
          <Button variant="ghost" onClick={onAddGameFolder}>{t('instances.addFolder')}</Button>
        </div>
        {actionError && <Callout tone="danger">{actionError}</Callout>}
      </div>
    );
  }

  return (
    <div className="space-y-4">
      {status === 'error' && (
        <Callout tone="warning">
          <span>{t('instances.staleTitle')} {error}</span>
        </Callout>
      )}
      {actionError && (
        <Callout tone="danger">{actionError}</Callout>
      )}
      <div className="rounded-lg bg-panel">
        <ul className="space-y-0">
          {rows.map((row, index) => {
            const badges = badgesFor(row, rows);
            const reason = repairReason(row);
            const launching = launchingKey === row.key || busyRow === row.key;
            const blocked = !row.installed && row.repairable !== true;
            const label = displayName(row, nicknames);
            return (
              <li key={row.key} className={index > 0 ? 'border-t border-edge' : ''}>
                <div className="flex items-center gap-3 px-5 py-5 hover:bg-white/4"
                  data-selected={row.key === selectedKey || undefined}>
                  <div className="min-w-0 flex-1">
                    <span className="flex flex-wrap items-center gap-2.5">
                      <span className="min-w-0 wrap-anywhere text-base font-medium text-ink">{label}</span>
                      {row.key === selectedKey && (
                        <Badge tone="success">{t('versions.installedChip')}</Badge>
                      )}
                    </span>
                    <span className="mt-1 flex flex-wrap items-center gap-2">
                      {badges.map(badge => (
                        <Badge key={badge} tone={badgeTone[badge]}>{t(badgeLabel[badge])}</Badge>
                      ))}
                      {reason && <Badge tone="warning">{t('instances.badgeNeedsRepair')}</Badge>}
                    </span>
                    <span className="mt-1.5 block wrap-anywhere text-sm text-ink-muted">
                      {row.id} · <span>{row.loaderType ? `${row.loaderType} ${row.loaderVersion}` : t('instances.loaderVanilla')}</span>
                    </span>
                    <span className="mt-1 block break-all text-sm text-ink-muted">
                      {row.gameDir || t('instances.folderUnknown')}
                    </span>
                    {reason && (
                      <p className="mt-1.5 text-sm text-warn">{t(reasonLabel[reason])}</p>
                    )}
                    {!reason && row.repairable && (
                      <p className="mt-1.5 text-sm text-ink-muted">{t('instances.repairPack')}</p>
                    )}
                  </div>
                  <div className="flex shrink-0 items-center gap-2">
                    <Button
                      variant="primary"
                      size="sm"
                      loading={launching}
                      disabled={blocked}
                      aria-label={`${t('instances.launch')}: ${label} (${row.gameDir || t('instances.folderUnknown')})`}
                      onClick={() => { onSelectVersion(row); void handleLaunch(row); }}
                      ref={node => { launchRefs.current[row.key] = node; }}
                    >
                      {!launching && <Play size={15} aria-hidden />}
                      {launching ? t('instances.launching') : t('instances.launch')}
                    </Button>
                    {reason && (
                      <Button variant="ghost" size="sm" disabled title={t('instances.repairDisabled')}>
                        <Hammer size={15} aria-hidden /> {t('instances.repair')}
                      </Button>
                    )}
                    <div className="relative">
                      <Button
                        variant="ghost"
                        size="sm"
                        aria-haspopup="menu"
                        aria-expanded={openMenuKey === row.key}
                        // The root is part of the name: two installs of the same
                        // version id differ only by folder.
                        aria-label={`${t('instances.menu')}: ${label} (${row.gameDir || t('instances.folderUnknown')})`}
                        disabled={!row.gameDir}
                        onClick={() => setOpenMenuKey(openMenuKey === row.key ? '' : row.key)}
                      >
                        <MoreVertical size={15} aria-hidden />
                      </Button>
                      {openMenuKey === row.key && (
                        <div role="menu" className="absolute right-0 top-full z-10 rounded-md border border-edge bg-raised p-1">
                          <button
                            type="button"
                            role="menuitem"
                            className="flex items-center gap-2 rounded px-3 py-2 text-left text-sm text-ink hover:bg-white/6"
                            onClick={() => { setOpenMenuKey(''); setCopyRow(row); }}
                          >
                            <Copy size={15} aria-hidden /> {t('instances.copy')}
                          </button>
                          <button
                            type="button"
                            role="menuitem"
                            className="flex items-center gap-2 rounded px-3 py-2 text-left text-sm text-ink hover:bg-white/6"
                            onClick={() => void handleOpenFolder(row)}
                          >
                            <FolderOpen size={15} aria-hidden /> {t('instances.openFolder')}
                          </button>
                        </div>
                      )}
                    </div>
                  </div>
                </div>
              </li>
            );
          })}
        </ul>
      </div>
      {copyRow && (
        <CopyInstanceDialog
          row={copyRow}
          label={displayName(copyRow, nicknames)}
          onClose={() => setCopyRow(null)}
          onCopied={result => void handleCopied(copyRow, result)}
        />
      )}
    </div>
  );
}

// copySwitches is the five independent toggles of spec 0012 §6.2, in the order
// the dialog shows them; the keys are the backend request field names.
const copySwitches = [
  { key: 'configs', label: 'copy.configs' },
  { key: 'mods', label: 'copy.mods' },
  { key: 'resource_packs', label: 'copy.resourcePacks' },
  { key: 'shader_packs', label: 'copy.shaderPacks' },
  { key: 'saves', label: 'copy.saves' },
] as const;

type CopySwitchKey = (typeof copySwitches)[number]['key'];

// defaultCopySwitches mirrors services.DefaultInstanceCopyOptions: only 配置 and
// 模组 start checked.
const defaultCopySwitches: Record<CopySwitchKey, boolean> = {
  configs: true,
  mods: true,
  resource_packs: false,
  shader_packs: false,
  saves: false,
};

// CopyResult is the service projection, kept loose on purpose so a backend
// field rename can never crash the library view.
interface CopyResult {
  name?: string;
  version_id?: string;
  game_dir?: string;
  loader?: string;
  loader_version?: string;
}

// copyToVersion rebuilds a selectable row from the copy result so the library
// addresses the new instance by version id + its own root instead of guessing.
function copyToVersion(source: InstanceRow, result: CopyResult): InstalledVersion | null {
  const id = result.version_id || source.id;
  const dir = result.game_dir || '';
  if (!dir) return null;
  return {
    id,
    type: source.type,
    installed: true,
    gameDir: dir,
    ...(result.name ? { name: result.name } : {}),
    ...(result.loader ? { loaderType: result.loader } : {}),
    ...(result.loader_version ? { loaderVersion: result.loader_version } : {}),
  };
}

// CopyInstanceDialog duplicates an instance's launch identity into a new
// isolated root (spec 0012 §6.2). Cancelling stops the task and the backend
// removes its staging folder, so no partial instance can appear.
function CopyInstanceDialog({
  row,
  label,
  onClose,
  onCopied,
}: {
  row: InstanceRow;
  label: string;
  onClose: () => void;
  onCopied: (result: CopyResult) => void;
}) {
  const [name, setName] = useState(label);
  // nameError keeps validation next to the field instead of pretending a copy
  // was attempted and failed.
  const [nameError, setNameError] = useState('');
  const [switches, setSwitches] = useState<Record<CopySwitchKey, boolean>>(defaultCopySwitches);
  const [phase, setPhase] = useState<'idle' | 'copying' | 'cancelled' | 'error'>('idle');
  const [error, setError] = useState('');
  const [taskID, setTaskID] = useState('');
  const cancelRequested = useRef(false);
  const { progress, clearProgress } = useInstallProgress();
  const activeProgress = phase === 'copying' && taskID ? progress[taskID] ?? null : null;

  const start = async () => {
    const trimmed = name.trim();
    if (!trimmed) {
      setNameError(t('copy.nameMissing'));
      return;
    }
    setNameError('');
    clearProgress();
    setError('');
    cancelRequested.current = false;
    const id = `copy-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`;
    setTaskID(id);
    setPhase('copying');
    try {
      const result = await CopyInstance(id, new services.InstanceCopyRequest({
        source_dir: row.gameDir ?? '',
        version_id: row.id,
        name: trimmed,
        options: { ...switches },
      }));
      if (!result.success) throw new Error(result.error || t('copy.failed', { error: '' }));
      onCopied((result.data ?? {}) as CopyResult);
    } catch (err) {
      if (cancelRequested.current) {
        clearProgress();
        setPhase('cancelled');
      } else {
        setError(err instanceof Error ? err.message : String(err));
        setPhase('error');
      }
    } finally {
      setTaskID('');
    }
  };

  const cancel = () => {
    if (!taskID) return;
    cancelRequested.current = true;
    void CancelInstall(taskID);
  };

  return (
    <Dialog
      open
      onOpenChange={next => { if (!next) onClose(); }}
      title={t('copy.title', { name: label })}
      closeLabel={t('common.close')}
    >
      <div className="space-y-4">
        <p className="text-sm text-ink-muted">{t('copy.nameHint')}</p>
        <TextField
          label={t('copy.name')}
          value={name}
          onChange={e => { setName(e.target.value); setNameError(''); }}
          maxLength={80}
          required
          disabled={phase === 'copying'}
        />
        {nameError && <p className="-mt-2 text-sm text-danger">{nameError}</p>}
        <fieldset disabled={phase === 'copying'}>
          <legend className="text-sm font-medium text-ink">{t('copy.what')}</legend>
          <div className="mt-2 space-y-1.5">
            {copySwitches.map(item => (
              <label key={item.key} className="flex items-center gap-2.5 text-sm text-ink">
                <input
                  type="checkbox"
                  checked={switches[item.key]}
                  onChange={e => setSwitches(prev => ({ ...prev, [item.key]: e.target.checked }))}
                />
                {t(item.label)}
              </label>
            ))}
          </div>
        </fieldset>
        <p className="text-sm text-ink-muted">{t('copy.always')}</p>
        <p className="text-sm text-ink-muted">{t('copy.never')}</p>
        {phase === 'copying' && (
          <div>
            <span className="mb-2 inline-flex items-center gap-2 text-sm text-ink-muted">
              {stageIcon(activeProgress?.stage || '')}
              {t(installStepKey(activeProgress?.stage || ''))}
            </span>
            <Progress value={activeProgress?.pct ?? null} />
            <div className="mt-3 flex justify-end">
              <Button variant="secondary" onClick={cancel}>{t('common.cancel')}</Button>
            </div>
          </div>
        )}
        {phase === 'cancelled' && <Callout tone="warning">{t('copy.cancelled')}</Callout>}
        {phase === 'error' && <Callout tone="danger">{t('copy.failed', { error })}</Callout>}
        <div className="flex justify-end gap-2">
          <Button variant="secondary" onClick={onClose}>{t('common.close')}</Button>
          <Button
            loading={phase === 'copying'}
            disabled={phase === 'copying'}
            onClick={() => void start()}
          >
            {phase === 'copying' ? t('copy.copying') : t('copy.start')}
          </Button>
        </div>
      </div>
    </Dialog>
  );
}
