import { describe, it, expect, vi, beforeEach } from 'vitest';
import {
  RemoveLegacyMinecraftSessions, DesktopAccount,
  RestoreMicrosoft,
  DeleteAccountTokens,
} from '../wailsjs/go/main/App';
import {
  ACCOUNTS_STORAGE_KEY,
  StoredAccount,
  restoreLastUsedAccount,
  migrateAccountsIfNeeded,
  saveAccount,

  deleteAccountTokens,
  clearStoredAccounts,
} from './accountStorage';

// The Wails bindings are replaced with test doubles; account storage must
// never reach a real backend or a real token file.
vi.mock('../wailsjs/go/main/App', () => ({
  RemoveLegacyMinecraftSessions: vi.fn(), DesktopAccount: vi.fn(),
  RestoreMicrosoft: vi.fn(),
  DeleteAccountTokens: vi.fn(),
}));

const mockLoad = vi.mocked(RestoreMicrosoft);
const mockDelete = vi.mocked(DeleteAccountTokens);

// Schema-2 record shape: tokens inline in localStorage, offline allowed.
const schema2Raw = JSON.stringify([
  {
    id: '1',
    username: 'alice',
    uuid: 'p1',
    accessToken: 'at-alice',
    clientToken: 'ct-alice',
    authType: 'hrpauth',
    lastUsed: true,
  },
  {
    id: '2',
    username: 'bob',
    uuid: 'offline-uuid',
    accessToken: 'offline-uuid',
    clientToken: 'ct-bob',
    authType: 'offline',
  },
  {
    id: '3',
    username: 'carol',
    uuid: 'p3',
    accessToken: 'at-carol',
    clientToken: 'ct-carol',
    authType: 'hrpauth',
    legacy: true,
  },
]);

function readStored(): Array<Record<string, unknown>> {
  return JSON.parse(localStorage.getItem(ACCOUNTS_STORAGE_KEY) ?? '[]');
}

beforeEach(() => {
  vi.clearAllMocks();
  localStorage.clear();
  mockDelete.mockResolvedValue({ success: true, data: null, error: '' });
});

describe('desktop migration', () => {
  it('discards HA credentials and old backups without importing them', async () => {
    localStorage.setItem(ACCOUNTS_STORAGE_KEY, schema2Raw);
    localStorage.setItem(ACCOUNTS_STORAGE_KEY + '.backup-1', schema2Raw);
    await migrateAccountsIfNeeded();
    expect(RemoveLegacyMinecraftSessions).toHaveBeenCalledWith(['1']);
    expect(JSON.stringify(localStorage)).not.toContain('at-alice');
    await migrateAccountsIfNeeded();
    expect(RemoveLegacyMinecraftSessions).toHaveBeenCalledTimes(1);
  });

  it('retries cleanup using only IDs after failure', async () => {
    localStorage.setItem(ACCOUNTS_STORAGE_KEY, schema2Raw);
    vi.mocked(RemoveLegacyMinecraftSessions).mockRejectedValueOnce(new Error('unavailable'));
    expect((await restoreLastUsedAccount()).storageError).toBe('unavailable');
    expect(JSON.stringify(localStorage)).not.toContain('at-alice');
    expect((await migrateAccountsIfNeeded()).done).toBe(true);
    expect(RemoveLegacyMinecraftSessions).toHaveBeenCalledTimes(2);
  });

  it('checks the desktop owner on restart without accessing game credentials', async () => {
    await saveAccount({ username: 'Steve', uuid: 'p', authType: 'desktop', owner: 'alice' });
    vi.mocked(DesktopAccount).mockResolvedValueOnce('bob').mockResolvedValueOnce('alice');
    expect((await restoreLastUsedAccount()).account).toBeNull();
    expect((await restoreLastUsedAccount()).account?.uuid).toBe('p');
    expect(mockLoad).not.toHaveBeenCalled();
  });
});

describe('restoreLastUsedAccount (schema 4)', () => {
  const metadata: StoredAccount[] = [
    { id: '1', username: 'alice', uuid: 'p1', authType: 'microsoft', lastUsed: true },
  ];

  beforeEach(() => {
    localStorage.setItem('accounts_schema', '4');
    localStorage.setItem(ACCOUNTS_STORAGE_KEY, JSON.stringify(metadata));
  });

  it('requests validation in Go without hydrating credentials', async () => {
    mockLoad.mockResolvedValueOnce(true).mockResolvedValueOnce(false);
    expect((await restoreLastUsedAccount()).account).toEqual(metadata[0]);
    expect(mockLoad).toHaveBeenCalledWith('1','p1');
    expect((await restoreLastUsedAccount()).needsReLogin).toBe(true);
  });

  it('skips a legacy last-used account instead of restoring it', async () => {
    localStorage.setItem(
      ACCOUNTS_STORAGE_KEY,
      JSON.stringify([{ id: '9', username: 'old', uuid: 'p9', authType: 'microsoft', legacy: true, lastUsed: true }]),
    );

    const result = await restoreLastUsedAccount();

    expect(result.account).toBeNull();
    expect(result.needsReLogin).toBe(false);
    expect(mockLoad).not.toHaveBeenCalled();
  });

});

describe('saveAccount (schema 4)', () => {
  beforeEach(() => {
    localStorage.setItem('accounts_schema', '4');
  });

  it('stores tokens in the token file and keeps localStorage metadata-only', async () => {
    const { account, tokenStorageError } = await saveAccount({
      username: 'dave',
      uuid: 'p4',
      accessToken: 'at-dave',
      clientToken: 'ct-dave',
      authType: 'microsoft',
      lastUsed: true,
    });
    expect(account).not.toHaveProperty('accessToken');

    expect(tokenStorageError).toBe('');
    const stored = readStored();
    expect(stored).toHaveLength(1);
    expect(stored[0]).toMatchObject({ username: 'dave', authType: 'microsoft' });
    expect(stored[0].accessToken).toBeUndefined();
    expect(stored[0].clientToken).toBeUndefined();
  });

  it('dedupes by username+authType and keeps the stable id', async () => {
    const first = await saveAccount({
      username: 'dave',
      uuid: 'p4',
      accessToken: 'at-1',
      clientToken: 'ct-1',
      authType: 'microsoft',
    });
    await saveAccount({
      username: 'dave',
      uuid: 'p4',
      accessToken: 'at-2',
      clientToken: 'ct-2',
      authType: 'microsoft',
    });

    const stored = readStored();
    expect(stored).toHaveLength(1);
    expect(stored[0].id).toBe(first.account.id);
  });

  it('replaces the previous login and removes its stored session', async () => {
    localStorage.setItem(
      ACCOUNTS_STORAGE_KEY,
      JSON.stringify([{ id: 'previous', username: 'alice', uuid: 'p1', authType: 'microsoft', lastUsed: true }]),
    );

    const { account } = await saveAccount({
      username: 'bob',
      uuid: 'p2',
      accessToken: 'at-bob',
      clientToken: 'ct-bob',
      authType: 'microsoft',
    });

    expect(mockDelete).toHaveBeenCalledWith('previous');
    expect(readStored()).toEqual([expect.objectContaining({
      id: account.id,
      username: 'bob',
      uuid: 'p2',
      lastUsed: true,
    })]);
    expect(account.lastUsed).toBe(true);
  });

  it('drops injected credential fields from Microsoft metadata', async () => {
    const { account, tokenStorageError } = await saveAccount({
      username: 'SteveMS',
      uuid: 'uuid-ms',
      accessToken: 'at-ms',
      clientToken: 'ct-ms',
      authType: 'microsoft',
      msaRefreshToken: 'msa-refresh',
    });
    expect(account).not.toHaveProperty('accessToken');

    expect(tokenStorageError).toBe('');
    const stored = readStored();
    expect(stored).toHaveLength(1);
    expect(stored[0]).toMatchObject({ username: 'SteveMS', authType: 'microsoft' });
    // Neither session tokens nor the MSA refresh token may reach localStorage.
    expect(stored[0].accessToken).toBeUndefined();
    expect(stored[0].clientToken).toBeUndefined();
    expect((stored[0] as Record<string, unknown>).msaRefreshToken).toBeUndefined();
  });
});

describe('deleteAccountTokens', () => {
  it('forwards to the token file binding', async () => {
    await deleteAccountTokens('acc-9');
    expect(mockDelete).toHaveBeenCalledWith('acc-9');
  });

  it('never throws when the binding rejects', async () => {
    mockDelete.mockRejectedValue(new Error('backend gone'));
    await expect(deleteAccountTokens('acc-9')).resolves.toBeUndefined();
  });

  it('clears all known credentials and metadata on sign-out', async () => {
    localStorage.setItem(
      ACCOUNTS_STORAGE_KEY,
      JSON.stringify([
        { id: 'acc-1', username: 'one', uuid: 'p1', authType: 'microsoft' },
        { id: 'acc-2', username: 'two', uuid: 'p2', authType: 'microsoft' },
      ]),
    );

    await clearStoredAccounts(['memory-only']);

    expect(mockDelete).toHaveBeenCalledWith('acc-1');
    expect(mockDelete).toHaveBeenCalledWith('acc-2');
    expect(mockDelete).toHaveBeenCalledWith('memory-only');
    expect(readStored()).toEqual([]);
  });
});
