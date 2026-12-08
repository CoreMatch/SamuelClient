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
