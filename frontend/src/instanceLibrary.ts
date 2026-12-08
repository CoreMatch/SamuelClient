// instanceLibrary.ts holds the pure model behind the instance library view
// (spec 0012 §5.1-§5.3): row identity per game root, the shared/isolated/pack
// badges, the needs-repair state, and the recency ordering. Keeping it free of
// React lets the row logic be tested directly and reused by any view.

import { diskRowFromVersion, rowKey, versionKey, type DiskVersion, type InstalledVersion } from './types';

// InstanceRow is one line in the library. `key` is the row id used for
// nicknames and last-launch times: versionKey([id, gameDir]).
export interface InstanceRow extends InstalledVersion {
  key: string;
}

export type InstanceBadge = 'shared' | 'isolated' | 'pack';

// legacyKey is the pre-multi-root combination key (no game dir) that older
// nicknames and selections were stored under.
export function legacyKey(id: string): string {
  return rowKey(id, '');
}

// buildRows turns the backend disk scan into rows and appends legacy local
// entries that have no disk twin, matching the compat rule HomeView and the
// version manager already use.
export function buildRows(disk: DiskVersion[], local: InstalledVersion[] = []): InstanceRow[] {
  // hasJson / hasJar are only carried on library rows: they explain a "needs
  // repair" badge, and other views keep the shared shape untouched.
  const rows: InstanceRow[] = disk.map(v => {
    const row = diskRowFromVersion(v);
    return {
      ...row,
      hasJson: v.has_json !== false,
      hasJar: v.has_jar !== false,
      key: versionKey(row),
    };
  });
  const diskIds = new Set(rows.map(r => r.id));
  for (const entry of local) {
    if (entry.gameDir || diskIds.has(entry.id)) continue;
    rows.push({ ...entry, key: versionKey(entry) });
  }
  return rows;
}

// dirGroupKey normalizes a root for "same physical folder" grouping. The
// backend already collapsed registered-root aliases (case-insensitive on
// Windows, cleaned paths), so this only strips the trailing separator and
// lower-cases on Windows hosts where case is not significant.
export function dirGroupKey(row: InstanceRow): string {
  const dir = row.gameDir ?? '';
  if (!dir) return '';
  const trimmed = dir.replace(/[\\/]+$/, '');
  return isWindowsHost() ? trimmed.toLowerCase() : trimmed;
}

function isWindowsHost(): boolean {
  return typeof navigator !== 'undefined' && /windows/i.test(navigator.userAgent ?? '');
}

// badgesFor labels a row: a managed pack, or shared versus isolated storage.
export function badgesFor(row: InstanceRow, rows: InstanceRow[]): InstanceBadge[] {
  const badges: InstanceBadge[] = [];
  const dir = dirGroupKey(row);
  if (dir) {
    const peers = rows.filter(other => dirGroupKey(other) === dir);
    badges.push(peers.length > 1 ? 'shared' : 'isolated');
  }
  if (row.modpackName) badges.push('pack');
  return badges;
}

// repairReason explains why a row cannot launch; '' means it can. A managed
// pack with a known recipe stays repairable and launchable (its pre-launch
// repair still runs); anything else missing files is an incomplete profile.
export function repairReason(row: InstanceRow): 'missing_json' | 'missing_jar' | '' {
  if (row.installed || row.repairable === true) return '';
  return row.hasJson === false ? 'missing_json' : 'missing_jar';
}

// displayName is what the row shows: nickname, else the instance root's own
// name (created/copied instances, spec 0012 §6), else pack name, else version id.
export function displayName(row: InstanceRow, nicknames: Record<string, string | undefined>): string {
  return nicknameFor(row, nicknames) || row.name || row.modpackName || row.id;
}

// nicknameFor reads the row key and falls back to the legacy key, so names
// saved before instances carried a game root keep working (A2).
export function nicknameFor(row: Pick<InstalledVersion, 'id' | 'gameDir'>, nicknames: Record<string, string | undefined>): string {
  const fresh = nicknames[rowKey(row.id, row.gameDir)];
  if (typeof fresh === 'string' && fresh.trim()) return fresh;
  const legacy = nicknames[legacyKey(row.id)];
  return typeof legacy === 'string' ? legacy : '';
}

// parseLastLaunchTimes accepts the GetLastLaunchTimes payload; anything
// unusable becomes an empty map so ordering falls back to the stable sort.
export function parseLastLaunchTimes(data: unknown): Record<string, number> {
  if (!data || typeof data !== 'object' || Array.isArray(data)) return {};
  // The binding wraps the map in { times }; a bare map is accepted too so an
  // older payload shape still orders rows instead of being discarded.
  const raw = 'times' in data ? (data as { times: unknown }).times : data;
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return {};
  const out: Record<string, number> = {};
  for (const [key, value] of Object.entries(raw as Record<string, unknown>)) {
    const ms = typeof value === 'number' ? value : Number(value);
    if (Number.isFinite(ms) && ms > 0) out[key] = ms;
  }
  return out;
}

// sortRows puts the most recently launched instances first, then a stable
// name → version id → folder order (spec 0012 §5.2). Equal or missing
// timestamps never depend on insertion order.
export function sortRows(
  rows: InstanceRow[],
  times: Record<string, number>,
  nicknames: Record<string, string | undefined>,
): InstanceRow[] {
  return [...rows].sort((a, b) => {
    const recency = (times[b.key] ?? 0) - (times[a.key] ?? 0);
    if (recency !== 0) return recency;
    const byName = displayName(a, nicknames).localeCompare(displayName(b, nicknames));
    if (byName !== 0) return byName;
    const byId = a.id.localeCompare(b.id);
    if (byId !== 0) return byId;
    return (a.gameDir ?? '').localeCompare(b.gameDir ?? '');
  });
}

// --- 补全文件 / complete files (spec 0012 §7) -----------------------------------
// These mirror the Go binding payloads (services.RepairItem / RepairCounts /
// RepairPlan / RepairReport) field for field. Nothing here judges a file: the
// evidence is collected in Go, the view only reports it.

export type RepairState = 'ok' | 'missing' | 'size_mismatch' | 'hash_mismatch' | 'unverifiable';
export type RepairAction = '' | 'download' | 'replace' | 'restore' | 'skip';
export type RepairCategory = 'jar' | 'library' | 'native' | 'asset' | 'pack';

export interface RepairItem {
  rel_path: string;
  category: RepairCategory;
  state: RepairState;
  action: RepairAction;
  expect_size?: number;
  expect_sha1?: string;
  reason?: string;
}

export interface RepairCounts {
  checked: number;
  ok: number;
  missing: number;
  size_mismatch: number;
  hash_mismatch: number;
  unverifiable: number;
  preserved: number;
  actions: number;
  restorable: number;
  unrestorable: number;
}

export interface RepairPlan {
  game_dir: string;
  version_id: string;
  managed_pack: boolean;
  items: RepairItem[];
  notes: string[];
  counts: RepairCounts;
}

export interface RepairSummary extends RepairCounts {
  downloaded: number;
  replaced: number;
  cached: number;
  failed: number;
  restored: number;
}

export interface RepairReport {
  plan: RepairPlan;
  summary: RepairSummary;
  message: 'noop' | 'repaired' | 'partial' | '';
  failures: string[];
}

const REPAIR_STATES: RepairState[] = ['ok', 'missing', 'size_mismatch', 'hash_mismatch', 'unverifiable'];
const REPAIR_ACTIONS: RepairAction[] = ['', 'download', 'replace', 'restore', 'skip'];

function asNumber(value: unknown): number {
  return typeof value === 'number' && Number.isFinite(value) ? value : 0;
}

// repairCounts reads a counts object leniently: an absent field is zero, never
// undefined, so a summary line cannot render "NaN".
function repairCounts(value: unknown): RepairCounts {
  const raw = (value && typeof value === 'object' ? value : {}) as Record<string, unknown>;
  return {
    checked: asNumber(raw.checked),
    ok: asNumber(raw.ok),
    missing: asNumber(raw.missing),
    size_mismatch: asNumber(raw.size_mismatch),
    hash_mismatch: asNumber(raw.hash_mismatch),
    unverifiable: asNumber(raw.unverifiable),
    preserved: asNumber(raw.preserved),
    actions: asNumber(raw.actions),
    restorable: asNumber(raw.restorable),
    unrestorable: asNumber(raw.unrestorable),
  };
}

function repairItem(value: unknown): RepairItem | null {
  if (!value || typeof value !== 'object') return null;
  const raw = value as Record<string, unknown>;
  const rel = typeof raw.rel_path === 'string' ? raw.rel_path : '';
  if (!rel) return null;
  const state = REPAIR_STATES.includes(raw.state as RepairState) ? raw.state as RepairState : 'unverifiable';
  const action = REPAIR_ACTIONS.includes(raw.action as RepairAction) ? raw.action as RepairAction : 'skip';
  return {
    rel_path: rel,
    category: (raw.category ?? '') as RepairCategory,
    state,
    action,
    ...(typeof raw.expect_size === 'number' ? { expect_size: raw.expect_size } : {}),
    ...(typeof raw.expect_sha1 === 'string' ? { expect_sha1: raw.expect_sha1 } : {}),
    ...(typeof raw.reason === 'string' ? { reason: raw.reason } : {}),
  };
}

// parseRepairPlan accepts the ApiResponse data for GetInstanceRepairPlan. A
// payload without a usable game dir or item list is not a plan at all, so the
// dialog can say the list could not be read instead of claiming nothing was
// wrong — an unread plan must never look like "no repair needed".
export function parseRepairPlan(data: unknown): RepairPlan | null {
  if (!data || typeof data !== 'object') return null;
  const raw = data as Record<string, unknown>;
  const gameDir = typeof raw.game_dir === 'string' ? raw.game_dir : '';
  if (!gameDir || !Array.isArray(raw.items)) return null;
  return {
    game_dir: gameDir,
    version_id: typeof raw.version_id === 'string' ? raw.version_id : '',
    managed_pack: raw.managed_pack === true,
    items: raw.items.map(repairItem).filter((item): item is RepairItem => item !== null),
    notes: (Array.isArray(raw.notes) ? raw.notes : []).filter((n): n is string => typeof n === 'string'),
    counts: repairCounts(raw.counts),
  };
}

export function parseRepairReport(data: unknown): RepairReport | null {
  const plan = parseRepairPlan((data as { plan?: unknown } | null)?.plan);
  if (!data || typeof data !== 'object' || !plan) return null;
  const raw = data as Record<string, unknown>;
  const summary = repairCounts(raw.summary) as RepairSummary;
  const extra = (raw.summary && typeof raw.summary === 'object' ? raw.summary : {}) as Record<string, unknown>;
  summary.downloaded = asNumber(extra.downloaded);
  summary.replaced = asNumber(extra.replaced);
  summary.cached = asNumber(extra.cached);
  summary.failed = asNumber(extra.failed);
  summary.restored = asNumber(extra.restored);
  const message = typeof raw.message === 'string' ? raw.message : '';
  return {
    plan,
    summary,
    message: (['noop', 'repaired', 'partial'] as const).includes(message as 'noop')
      ? message as RepairReport['message']
      : '',
    failures: (Array.isArray(raw.failures) ? raw.failures : []).filter((f): f is string => typeof f === 'string'),
  };
}

// needsRepair is the one question the library asks a plan: does anything the
// launcher can prove is broken, and can fetch again, exist? Zero means the
// dialog must say "nothing to repair" rather than offer a no-op run.
export function needsRepair(plan: RepairPlan | null): boolean {
  return (plan?.counts.actions ?? 0) > 0;
}
