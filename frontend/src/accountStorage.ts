// Legacy WebView account storage migration. The Armorial owner lives in Go's
// private auth/session.json; Microsoft sessions live in the private token file
// with display metadata in SQLite. This module only removes obsolete browser
// hints before first render and adopts one validated Microsoft record.

import { AdoptMicrosoftAccount, RemoveLegacyMinecraftSessions } from '../wailsjs/go/main/App';

export const ACCOUNTS_SCHEMA_KEY = 'accounts_schema';
const ACCOUNTS_SCHEMA_VERSION = '5';
const ACCOUNTS_STORAGE_KEY = 'minecraft_accounts';
const OBSOLETE_KEYS = ['offline_accounts_removed_v3', 'legacy_armorial_ids'];
const OBSOLETE_PREFIXES = ['pending_launch', 'launch_mode', 'rw_launch_mode', 'rw.launch.mode'];

interface LegacyStoredAccount {
  id?: string;
  username?: string;
  uuid?: string;
  authType?: string;
  lastUsed?: boolean;
  legacy?: boolean;
}

export interface MigrationOutcome {
  done: boolean;
  storageError: string;
}

let lastOutcome: MigrationOutcome = { done: true, storageError: '' };

export function getMigrationOutcome(): MigrationOutcome {
  return lastOutcome;
}

function readAccounts(key: string): LegacyStoredAccount[] {
  try {
    const parsed = JSON.parse(localStorage.getItem(key) ?? '[]');
    return Array.isArray(parsed) ? parsed as LegacyStoredAccount[] : [];
  } catch {
    return [];
  }
}

function clearObsoleteKeys(): void {
  for (const key of Object.keys(localStorage)) {
    if (OBSOLETE_KEYS.includes(key) || key.startsWith(ACCOUNTS_STORAGE_KEY) ||
      OBSOLETE_PREFIXES.some(prefix => key.startsWith(prefix))) {
      localStorage.removeItem(key);
    }
  }
}

// migrateLegacyAccounts runs before the shell renders. Old offline and legacy
// Armorial identities are discarded, one existing Microsoft token record may
// adopt its display metadata, and pending launches / saved mode defaults are
// ignored.
export async function migrateLegacyAccounts(): Promise<MigrationOutcome> {
  try {
    if (localStorage.getItem(ACCOUNTS_SCHEMA_KEY) === ACCOUNTS_SCHEMA_VERSION) {
      lastOutcome = { done: true, storageError: '' };
      return lastOutcome;
    }
    const candidates = [...readAccounts(ACCOUNTS_STORAGE_KEY)];
    for (const key of Object.keys(localStorage)) {
      if (key.startsWith(ACCOUNTS_STORAGE_KEY + '.backup-')) {
        candidates.push(...readAccounts(key));
      }
    }
    const microsoft = candidates
      .filter(account => account?.authType === 'microsoft' && !account.legacy &&
        account.id && account.uuid && account.username)
      .sort((a, b) => Number(Boolean(b.lastUsed)) - Number(Boolean(a.lastUsed)))[0];
    if (microsoft) {
      try {
        await AdoptMicrosoftAccount(microsoft.id!, microsoft.uuid!, microsoft.username!);
      } catch {
        // The token entry no longer exists or is broken: drop the hint.
      }
    }
    const legacyIds = new Set<string>();
    for (const account of candidates) {
      if (!account?.id || account.authType === 'microsoft') continue;
      if (account.authType === 'hrpauth' || account.authType === 'authlib-injector' ||
        account.authType === 'offline' || account.authType === 'desktop' || account.legacy) {
        legacyIds.add(account.id);
      }
    }
    if (legacyIds.size > 0) {
      try {
        await RemoveLegacyMinecraftSessions([...legacyIds]);
      } catch {
        // Best-effort cleanup: the records stay inert and unusable.
      }
    }
    clearObsoleteKeys();
    localStorage.setItem(ACCOUNTS_SCHEMA_KEY, ACCOUNTS_SCHEMA_VERSION);
    lastOutcome = { done: true, storageError: '' };
    return lastOutcome;
  } catch (err) {
    lastOutcome = { done: false, storageError: err instanceof Error ? err.message : String(err) };
    return lastOutcome;
  }
}
