// Armorial credentials belong exclusively to the Go desktop broker.
// WebView records contain display hints. Only Microsoft uses the old token file.
import {
  DesktopAccount, RemoveLegacyMinecraftSessions,
  RestoreMicrosoft,
  DeleteAccountTokens,
} from '../wailsjs/go/main/App';

// HRPAuth is the only online auth provider. This is the HISTORICAL built-in
// host that pre-migration (schema<=2) accounts stored in `authServer`; it is
// used solely to classify those legacy accounts during migration — it is
// never user-editable. It deliberately stays the old host even though the
// active endpoint (services.HRPAuthBaseURL) moved to ha.mcnb.dev, so existing
// accounts are recognized as first-party rather than marked legacy.
const HRPAUTH_HOST = 'backend.auth.samuelcheston.com';

export interface StoredAccount {
  id: string;
  username: string;
  uuid: string;
  // 'microsoft' accounts (ADR-0007) carry a Yggdrasil session obtained by
  // exchanging a licensed Minecraft account; they behave like 'hrpauth'
  // accounts from here on.
  owner?: string;
  authType: 'hrpauth' | 'microsoft' | 'desktop' | 'offline';
  lastUsed?: boolean;
  // Set by the migration for stored accounts that pointed at a non-HRPAuth
  // Yggdrasil server: they stay visible but cannot be used.
  legacy?: boolean;
  // accessToken is always the HA Yggdrasil session token, including for
  // Microsoft logins after the MC token has been exchanged. OAuth refresh
  // credentials remain in the token file and are never exposed here.
  // Session tokens are in-memory only since schema 3 (ADR-0008); stripTokens()
  // guards every persistence path.
  accessToken?: string;
  clientToken?: string;
}

export const ACCOUNTS_STORAGE_KEY = 'minecraft_accounts';
const ACCOUNTS_SCHEMA_KEY = 'accounts_schema';
const ACCOUNTS_SCHEMA_VERSION = '4';
// One-shot notice listing the offline accounts removed by the schema-3
// migration, consumed by the app shell so the user is never left wondering
// where they went.
const OFFLINE_REMOVED_KEY = 'offline_accounts_removed_v3';

export interface MigrationOutcome {
  // True once schema 4 is in place (whether by this call or an earlier one).
  done: boolean;
  // Usernames of offline accounts removed by this migration run (empty when
  // none were present or the run was a no-op).
  removedOffline: string[];
  // Non-empty when the token file rejected a token during migration; the old
  // storage was left untouched and the migration will retry next start.
  storageError: string;
}

interface LegacyStoredAccount {
  id?: string;
  username?: string;
  uuid?: string;
  accessToken?: string;
  clientToken?: string;
  authType?: string;
  authServer?: string;
  lastUsed?: boolean;
  legacy?: boolean;
}

let migrationInFlight: Promise<MigrationOutcome> | null = null;

function safeHost(url: string): string {
  try {
    return new URL(url).hostname;
  } catch {
    return '';
  }
}

// stripTokens returns a copy of the record without any secret fields. It
// guards every localStorage write so a future code path cannot reintroduce
// plaintext tokens by accident: the persisted shape is constructed field by
// field, never by subtracting secrets from a wider object.
function stripTokens(account: StoredAccount): StoredAccount {
  const metadata: StoredAccount = {
    id: account.id,
    username: account.username,
    uuid: account.uuid,
    authType: account.authType,
    owner: account.owner,
  };
  if (account.lastUsed !== undefined) metadata.lastUsed = account.lastUsed;
  if (account.legacy !== undefined) metadata.legacy = account.legacy;
  return metadata;
}

function readRawAccounts(): LegacyStoredAccount[] {
  const raw = localStorage.getItem(ACCOUNTS_STORAGE_KEY);
  if (!raw) return [];
  try {
    const parsed = JSON.parse(raw);
    return Array.isArray(parsed) ? (parsed as LegacyStoredAccount[]) : [];
  } catch {
    return [];
  }
}

export function migrateAccountsIfNeeded(): Promise<MigrationOutcome> {
  if (migrationInFlight) return migrationInFlight;
  migrationInFlight = runMigration().finally(() => {
    migrationInFlight = null;
  });
  return migrationInFlight;
}

async function runMigration(): Promise<MigrationOutcome> {
  const done = { done: true, removedOffline: [], storageError: '' };
  const pending = 'legacy_armorial_ids';
  try {
    if (localStorage.getItem(ACCOUNTS_SCHEMA_KEY) !== ACCOUNTS_SCHEMA_VERSION) {
      const accounts = readRawAccounts();
      const backups = Object.keys(localStorage).filter(key => key.startsWith(ACCOUNTS_STORAGE_KEY + '.backup-'));
      const candidates = [...accounts];
      for (const key of backups) {
        try {
          const backup = JSON.parse(localStorage.getItem(key) ?? '[]');
          if (Array.isArray(backup)) candidates.push(...backup);
        } catch { /* Drop unreadable historical backups too. */ }
      }
      const ids = new Set<string>(JSON.parse(localStorage.getItem(pending) ?? '[]'));
      const microsoft = new Set(candidates.filter(a => a?.authType === 'microsoft').map(a => a.id));
      for (const a of candidates) {
        if (!a?.id || a.legacy || microsoft.has(a.id)) continue;
        if (a.authType === 'hrpauth' || (a.authType === 'authlib-injector' &&
          (!a.authServer || [HRPAUTH_HOST, 'ha.mcnb.dev'].includes(safeHost(a.authServer))))) ids.add(a.id);
      }
      localStorage.setItem(pending, JSON.stringify([...ids]));
      persistAccountsMetadata(accounts.filter(a => a?.authType === 'microsoft' && a.id).map(a =>
        ({ id: a.id!, authType: 'microsoft', username: a.username ?? '', uuid: a.uuid ?? '', lastUsed: a.lastUsed })));
      for (const key of backups) localStorage.removeItem(key);
      localStorage.removeItem(OFFLINE_REMOVED_KEY);
      localStorage.setItem(ACCOUNTS_SCHEMA_KEY, ACCOUNTS_SCHEMA_VERSION);
    }
    const ids: string[] = JSON.parse(localStorage.getItem(pending) ?? '[]');
    if (ids.length) await RemoveLegacyMinecraftSessions(ids);
    localStorage.removeItem(pending);
    return done;
  } catch (err) {
    return { ...done, done: false, storageError: err instanceof Error ? err.message : String(err) };
  }
}

export interface SaveAccountResult {
  account: StoredAccount;
  // Non-empty when the tokens could not be stored in the token file. The
  // account metadata is still persisted and the session keeps working
  // in-memory; the caller should surface a warning.
  tokenStorageError: string;
}

// Go persists Microsoft credentials before returning the account ID.
export async function saveAccount(
  account: Omit<StoredAccount, 'id'> & { id?: string; msaRefreshToken?: string },
): Promise<SaveAccountResult> {
  await migrateAccountsIfNeeded();
  const accounts = readStoredMetadata();

  // Resolve the stable id first: an existing record with the same
  // username+authType keeps its id, and the token file entry must be written
  // under exactly that id so metadata and tokens never diverge.
  const existing = accounts.find(
    acc => acc.username === account.username && acc.authType === account.authType,
  );
  const id = account.id || existing?.id || Date.now().toString();

  const newAccount: StoredAccount = {
    username: account.username,
    uuid: account.uuid,
    authType: account.authType,
    owner: account.owner,
    lastUsed: true,
    legacy: account.legacy,
    id,
  };
  const tokenStorageError = '';

  // The launcher now has one signed-in identity. Replace any previous
  // metadata and remove its Microsoft token file entry after storing the new
  // session, so switching users never leaves an inactive login behind.
  for (const previous of accounts) {
    if (previous.authType === 'microsoft' && previous.id !== newAccount.id) {
      await deleteAccountTokens(previous.id);
    }
  }

  localStorage.setItem(ACCOUNTS_STORAGE_KEY, JSON.stringify([stripTokens(newAccount)]));
  return { account: newAccount, tokenStorageError };
}

function readStoredMetadata(): StoredAccount[] {
  try {
    const stored = localStorage.getItem(ACCOUNTS_STORAGE_KEY);
    if (!stored) return [];
    const parsed = JSON.parse(stored);
    return Array.isArray(parsed) ? (parsed as StoredAccount[]) : [];
  } catch {
    return [];
  }
}

// persistAccountsMetadata writes metadata-only records (used by the account
// manager for selection/deletion); tokens never pass through it.
export function persistAccountsMetadata(accounts: StoredAccount[]): void {
  localStorage.setItem(ACCOUNTS_STORAGE_KEY, JSON.stringify(accounts.map(stripTokens)));
}

// deleteAccountTokens removes the token file entry of one account. Best-effort
// by design: deleting an account must not fail because the token file is
// already clean or momentarily unreachable.
export async function deleteAccountTokens(id: string): Promise<void> {
  try {
    await DeleteAccountTokens(id);
  } catch {
    // swallow: metadata removal proceeds regardless
  }
}

// clearStoredAccounts removes every known session token before clearing the
// single-account metadata record.
export async function clearStoredAccounts(extraAccountIDs: string[] = []): Promise<void> {
  const accounts = readStoredMetadata();
  const ids = new Set([...accounts.map(account => account.id), ...extraAccountIDs]);
  await Promise.all([...ids].map(id => deleteAccountTokens(id)));
  persistAccountsMetadata([]);
}

export interface RestoredAccount {
  account: StoredAccount | null;
  needsReLogin: boolean;
  storageError: string;
}

// Check the local desktop identity without rotating an idle session.
export async function restoreLastUsedAccount(): Promise<RestoredAccount> {
  const migration = await migrateAccountsIfNeeded();
  if (!migration.done) {
    return { account: null, needsReLogin: true, storageError: migration.storageError };
  }

  const accounts = readStoredMetadata();
  const lastUsed = accounts.find(acc => acc.lastUsed && !acc.legacy)
    ?? accounts.find(acc => !acc.legacy);
  if (!lastUsed) {
    return { account: null, needsReLogin: false, storageError: '' };
  }

  if (lastUsed.authType === 'desktop') {
    try {
      if (!lastUsed.owner || await DesktopAccount() !== lastUsed.owner) {
        return { account: null, needsReLogin: true, storageError: '' };
      }
    } catch (err) {
      return { account: null, needsReLogin: true, storageError: String(err) };
    }
  }
  if (lastUsed.authType === 'desktop' || lastUsed.authType === 'offline') {
    return { account: lastUsed, needsReLogin: false, storageError: '' };
  }
  if (lastUsed.authType !== 'microsoft') return { account: null, needsReLogin: true, storageError: '' };
  try {
    if (await RestoreMicrosoft(lastUsed.id, lastUsed.uuid)) {
      return { account: stripTokens(lastUsed), needsReLogin: false, storageError: '' };
    }
  } catch (err) {
    return { account: null, needsReLogin: true, storageError: String(err) };
  }
  return { account: null, needsReLogin: true, storageError: '' };
}
