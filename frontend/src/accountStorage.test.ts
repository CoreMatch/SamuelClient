import { describe, it, expect, vi, beforeEach } from 'vitest';
import {
  RemoveLegacyMinecraftSessions, DesktopAccount,
  HRPAuthValidate,
  HRPAuthRefresh,
  StoreAccountTokens,
  StoreMicrosoftAccountTokens,
  LoadAccountTokens,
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
  HRPAuthValidate: vi.fn(),
  HRPAuthRefresh: vi.fn(),
  StoreAccountTokens: vi.fn(),
  StoreMicrosoftAccountTokens: vi.fn(),
  LoadAccountTokens: vi.fn(),
  DeleteAccountTokens: vi.fn(),
}));

const mockValidate = vi.mocked(HRPAuthValidate);
const mockRefresh = vi.mocked(HRPAuthRefresh);
const mockStore = vi.mocked(StoreAccountTokens);
const mockStoreMicrosoft = vi.mocked(StoreMicrosoftAccountTokens);
const mockLoad = vi.mocked(LoadAccountTokens);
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
  mockStore.mockResolvedValue({ success: true, data: null, error: '' });
  mockStoreMicrosoft.mockResolvedValue({ success: true, data: null, error: '' });
  mockDelete.mockResolvedValue({ success: true, data: null, error: '' });
});

describe('desktop migration', () => {
  it('discards HA credentials and old backups without importing them', async () => {
    localStorage.setItem(ACCOUNTS_STORAGE_KEY, schema2Raw);
    localStorage.setItem(ACCOUNTS_STORAGE_KEY + '.backup-1', schema2Raw);
    await migrateAccountsIfNeeded();
    expect(RemoveLegacyMinecraftSessions).toHaveBeenCalledWith(['1']);
    expect(mockStore).not.toHaveBeenCalled();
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

  it('hydrates tokens from the token file and validates them', async () => {
    mockLoad.mockResolvedValue({
      success: true,
      data: { accessToken: 'kc-access', clientToken: 'kc-client' },
    });
    mockValidate.mockResolvedValue({ success: true, data: null });

    const result = await restoreLastUsedAccount();

    expect(mockLoad).toHaveBeenCalledWith('1');
    expect(mockValidate).toHaveBeenCalledWith('kc-access', 'kc-client');
    expect(result.needsReLogin).toBe(false);
    expect(result.account?.accessToken).toBe('kc-access');
    // localStorage never gains token fields.
    expect(readStored()[0].accessToken).toBeUndefined();
  });

  it('prompts re-login when the token file has no entry for the account', async () => {
    mockLoad.mockResolvedValue({ success: false, data: null, error: 'token entry not found' });

    const result = await restoreLastUsedAccount();

    expect(result).toEqual({ account: null, needsReLogin: true, storageError: '' });
    expect(mockValidate).not.toHaveBeenCalled();
  });

  it('refreshes a stale token and writes the refreshed pair back to the token file', async () => {
    mockLoad.mockResolvedValue({
      success: true,
      data: { accessToken: 'kc-access', clientToken: 'kc-client' },
    });
    mockValidate.mockResolvedValue({ success: false, data: null, error: 'ForbiddenOperationException' });
    mockRefresh.mockResolvedValue({
      success: true,
      data: { accessToken: 'new-access', clientToken: 'new-client' },
    });

    const result = await restoreLastUsedAccount();

    expect(mockRefresh).toHaveBeenCalledWith('kc-access', 'kc-client', 'p1');
    expect(mockStore).toHaveBeenCalledWith('1', 'new-access', 'new-client');
    expect(result.needsReLogin).toBe(false);
    expect(result.account?.accessToken).toBe('new-access');
    // The refreshed tokens stay out of localStorage.
    expect(readStored()[0].accessToken).toBeUndefined();
  });

  it('prompts re-login when validation and refresh both fail', async () => {
    mockLoad.mockResolvedValue({
      success: true,
      data: { accessToken: 'kc-access', clientToken: 'kc-client' },
    });
    mockValidate.mockResolvedValue({ success: false, data: null, error: 'invalid token' });
    mockRefresh.mockResolvedValue({ success: false, data: null, error: 'refresh rejected' });

    const result = await restoreLastUsedAccount();

    expect(result.account).toBeNull();
    expect(result.needsReLogin).toBe(true);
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

    expect(tokenStorageError).toBe('');
    expect(mockStore).toHaveBeenCalledWith(account.id, 'at-dave', 'ct-dave');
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
    expect(mockStore).toHaveBeenLastCalledWith(first.account.id, 'at-2', 'ct-2');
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

  it('reports a token storage failure without losing the metadata', async () => {
    mockStore.mockResolvedValue({ success: false, data: null, error: 'token file locked' });

    const { tokenStorageError } = await saveAccount({
      username: 'erin',
      uuid: 'p5',
      accessToken: 'at-erin',
      clientToken: 'ct-erin',
      authType: 'microsoft',
    });

    expect(tokenStorageError).toBe('token file locked');
    expect(readStored()).toHaveLength(1);
  });

  it('routes Microsoft accounts through the triple-token token file binding (ADR-0007)', async () => {
    const { account, tokenStorageError } = await saveAccount({
      username: 'SteveMS',
      uuid: 'uuid-ms',
      accessToken: 'at-ms',
      clientToken: 'ct-ms',
      authType: 'microsoft',
      msaRefreshToken: 'msa-refresh',
    });

    expect(tokenStorageError).toBe('');
    expect(mockStoreMicrosoft).toHaveBeenCalledWith(account.id, 'at-ms', 'ct-ms', 'msa-refresh');
    expect(mockStore).not.toHaveBeenCalled();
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
