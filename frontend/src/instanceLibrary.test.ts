import { describe, expect, it } from 'vitest';
import {
  badgesFor,
  buildRows,
  dirGroupKey,
  displayName,
  legacyKey,
  needsRepair,
  nicknameFor,
  parseLastLaunchTimes,
  parseRepairPlan,
  parseRepairReport,
  repairReason,
  sortRows,
  type InstanceRow,
} from './instanceLibrary';
import { versionKey, type DiskVersion, type InstalledVersion } from './types';

const ROOT_A = '/games/root-a';
const ROOT_B = '/games/root-b';

function disk(id: string, gameDir: string, extra: Partial<DiskVersion> = {}): DiskVersion {
  return { id, type: 'release', has_json: true, has_jar: true, game_dir: gameDir, ...extra };
}

function makeRow(id: string, gameDir: string, extra: Partial<InstanceRow> = {}): InstanceRow {
  const base: InstalledVersion = { id, type: 'release', installed: true, gameDir };
  return { ...base, key: versionKey(base), hasJson: true, hasJar: true, ...extra };
}

describe('buildRows (A1)', () => {
  it('keeps the same version id in two roots as two independent rows', () => {
    const rows = buildRows([disk('1.20.4', ROOT_A), disk('1.20.4', ROOT_B)], []);

    expect(rows).toHaveLength(2);
    expect(rows.map(r => r.gameDir).sort()).toEqual([ROOT_A, ROOT_B]);
    // The row key carries the root, so identity never collapses onto the id.
    expect(rows[0].key).not.toBe(rows[1].key);
    expect(rows.every(r => r.key === versionKey({ id: '1.20.4', gameDir: r.gameDir, type: 'release', installed: true }))).toBe(true);
  });

  it('prefers the disk row over a manual entry and keeps manual-only rows', () => {
    const manual: InstalledVersion = { id: '1.19.4', type: 'release', installed: true };
    const rows = buildRows([disk('1.20.4', ROOT_A, { modpack_name: 'Sky' })], [manual]);

    expect(rows.map(r => r.id)).toEqual(['1.20.4', '1.19.4']);
    expect(rows[0].modpackName).toBe('Sky');
    // A manual row without a game root keeps the legacy key so old selections
    // and nicknames still resolve.
    expect(rows[1].key).toBe(legacyKey('1.19.4'));
  });
});

describe('badges, repair reasons and names (A2)', () => {
  it('marks several versions in one root as shared and a lone root as isolated', () => {
    const rows = [
      makeRow('1.20.4', ROOT_A),
      makeRow('1.20.5', ROOT_A),
      makeRow('fabric-solo', ROOT_B),
    ];

    expect(badgesFor(rows[0], rows)).toContain('shared');
    expect(badgesFor(rows[1], rows)).toContain('shared');
    expect(badgesFor(rows[2], rows)).toEqual(['isolated']);
  });

  it('adds a managed-pack badge on top of the folder badge', () => {
    const rows = [makeRow('1.20.4', ROOT_A, { modpackName: 'Sky' })];
    expect(badgesFor(rows[0], rows)).toEqual(['isolated', 'pack']);
  });

  it('trailing separators group the same root', () => {
    expect(dirGroupKey(makeRow('a', '/games/x/'))).toBe(dirGroupKey(makeRow('b', '/games/x')));
    expect(dirGroupKey(makeRow('a', '/games/x'))).not.toBe(dirGroupKey(makeRow('b', '/games/y')));
  });

  it('reports a repair reason only for rows that cannot launch', () => {
    expect(repairReason(makeRow('1.20.4', ROOT_A))).toBe('');
    expect(repairReason(makeRow('1.20.4', ROOT_A, { installed: false, hasJson: false }))).toBe('missing_json');
    expect(repairReason(makeRow('1.20.4', ROOT_A, { installed: false, hasJar: false }))).toBe('missing_jar');
    // A managed pack with a known recipe repairs itself on launch.
    expect(repairReason(makeRow('1.20.4', ROOT_A, { installed: false, hasJar: false, repairable: true }))).toBe('');
  });

  it('reads nicknames from the row key and falls back to the legacy key', () => {
    const row = makeRow('1.20.4', ROOT_A);

    expect(nicknameFor(row, { [legacyKey('1.20.4')]: 'Legacy name' })).toBe('Legacy name');
    expect(nicknameFor(row, { [row.key]: 'Row name', [legacyKey('1.20.4')]: 'Legacy name' })).toBe('Row name');
    expect(displayName(row, {})).toBe('1.20.4');
    expect(displayName(makeRow('1.20.4', ROOT_A, { modpackName: 'Sky' }), {})).toBe('Sky');
    // B1/B2: an isolated root's own recorded name titles the row, and a nickname
    // still overrides it.
    expect(displayName(makeRow('1.20.4', ROOT_A, { name: '十年之约' }), {})).toBe('十年之约');
    expect(displayName(makeRow('1.20.4', ROOT_A, { name: '十年之约', modpackName: 'Sky' }), {})).toBe('十年之约');
    expect(displayName(
      makeRow('1.20.4', ROOT_A, { name: '十年之约' }),
      { [versionKey({ id: '1.20.4', gameDir: ROOT_A, type: 'release', installed: true })]: '自定义' },
    )).toBe('自定义');
  });
});

describe('recency ordering (A3)', () => {
  const rows = [
    makeRow('1.20.4', ROOT_A),
    makeRow('1.20.5', ROOT_B),
    makeRow('fabric-2', ROOT_A),
  ];

  it('is empty for absent or corrupt payloads', () => {
    expect(parseLastLaunchTimes(undefined)).toEqual({});
    expect(parseLastLaunchTimes(null)).toEqual({});
    expect(parseLastLaunchTimes('not json')).toEqual({});
    expect(parseLastLaunchTimes([1, 2])).toEqual({});
    expect(parseLastLaunchTimes({ [rows[0].key]: 'soon' })).toEqual({});
  });

  it('accepts both the {times} wrapper and a bare map', () => {
    expect(parseLastLaunchTimes({ times: { [rows[0].key]: 5 } })).toEqual({ [rows[0].key]: 5 });
    expect(parseLastLaunchTimes({ [rows[0].key]: 7 })).toEqual({ [rows[0].key]: 7 });
  });

  it('puts the most recently launched row first', () => {
    const ordered = sortRows(rows, { [rows[2].key]: 10, [rows[1].key]: 20 }, {});
    expect(ordered.map(r => r.id)).toEqual(['1.20.5', 'fabric-2', '1.20.4']);
  });

  it('falls back to a stable name/id/dir order without recency', () => {
    const ordered = sortRows(rows, {}, {});
    expect(ordered.map(r => r.id)).toEqual(['1.20.4', '1.20.5', 'fabric-2']);
    expect(sortRows(rows, parseLastLaunchTimes('corrupt'), {})).toEqual(ordered);
  });

  it('sorts by displayed name when there is no recency', () => {
    const named = [makeRow('1.20.4', ROOT_A), makeRow('1.20.5', ROOT_B)];
    const ordered = sortRows(named, {}, {
      [named[0].key]: 'Zebra',
      [named[1].key]: 'Aardvark',
    });
    expect(ordered.map(r => r.id)).toEqual(['1.20.5', '1.20.4']);
  });
});

// The 补全文件 model is a projection of the Go payload; the view is only allowed
// to render what the evidence says (spec 0012 §7).
describe('repair plan parsing (E7)', () => {
  const counts = {
    checked: 3, ok: 1, missing: 1, size_mismatch: 0, hash_mismatch: 1, unverifiable: 1,
    preserved: 1, actions: 2, restorable: 2, unrestorable: 0,
  };

  it('reads a full plan and normalizes the counts', () => {
    const plan = parseRepairPlan({
      game_dir: '/games/root-a',
      version_id: '1.20.4',
      managed_pack: true,
      items: [
        { rel_path: 'versions/1.20.4/1.20.4.jar', category: 'jar', state: 'missing', action: 'download' },
        { rel_path: 'libraries/bad.jar', category: 'library', state: 'hash_mismatch', action: 'replace', expect_size: 10, expect_sha1: 'ab' },
        { rel_path: 'mods/mine.jar', category: 'pack', state: 'unverifiable', action: 'skip', reason: 'no recorded hash' },
        { rel_path: '', state: 'ok' },
        { rel_path: 'weird', state: 'exploded', action: 'explode' },
      ],
      notes: ['no cached pack archive'],
      counts,
    });

    expect(plan?.game_dir).toBe('/games/root-a');
    expect(plan?.managed_pack).toBe(true);
    // An item without a relative path is not an item, and an unknown judgement
    // degrades to "cannot prove anything" rather than to a fixable state.
    expect(plan?.items.map(item => item.rel_path)).toEqual([
      'versions/1.20.4/1.20.4.jar', 'libraries/bad.jar', 'mods/mine.jar', 'weird',
    ]);
    expect(plan?.items[3].state).toBe('unverifiable');
    expect(plan?.items[3].action).toBe('skip');
    expect(needsRepair(plan)).toBe(true);
  });

  it('treats a plan it cannot read as no plan at all, never as a clean one', () => {
    expect(parseRepairPlan(null)).toBeNull();
    expect(parseRepairPlan({})).toBeNull();
    // Missing game dir or a non-list of items means the comparison never ran.
    expect(parseRepairPlan({ version_id: '1.20.4', items: [], counts })).toBeNull();
    expect(parseRepairPlan({ game_dir: '/games/root-a', counts })).toBeNull();
    expect(needsRepair(null)).toBe(false);
    // Absent counters read as zero instead of undefined.
    const partial = parseRepairPlan({ game_dir: '/games/root-a', items: [] });
    expect(partial?.counts).toEqual({
      checked: 0, ok: 0, missing: 0, size_mismatch: 0, hash_mismatch: 0, unverifiable: 0,
      preserved: 0, actions: 0, restorable: 0, unrestorable: 0,
    });
  });

  it('keeps a zero-action result distinct from a repair that ran', () => {
    const plan = parseRepairPlan({ game_dir: '/games/root-a', items: [], counts: { ...counts, actions: 0 } });
    expect(needsRepair(plan)).toBe(false);

    const noop = parseRepairReport({ plan, summary: counts, message: 'noop', failures: [] });
    expect(noop?.message).toBe('noop');
    expect(noop?.summary.downloaded).toBe(0);
    expect(noop?.failures).toEqual([]);

    const ran = parseRepairReport({
      plan: { ...plan, counts: { ...counts, actions: 0 } },
      summary: { ...counts, actions: 0, downloaded: 2, replaced: 1, cached: 3, failed: 1, restored: 4 },
      message: 'partial',
      failures: ['a.jar: 404'],
    });
    expect(ran?.summary).toMatchObject({ downloaded: 2, replaced: 1, cached: 3, failed: 1, restored: 4 });
    expect(ran?.message).toBe('partial');
    expect(ran?.failures).toEqual(['a.jar: 404']);
    // A message the backend never produces is not invented by the view.
    expect(parseRepairReport({ plan, summary: counts, message: 'great success' })?.message).toBe('');
    expect(parseRepairReport({ summary: counts })).toBeNull();
    expect(parseRepairReport(null)).toBeNull();
  });
});
