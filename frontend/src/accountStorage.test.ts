import { beforeEach, describe, expect, it, vi } from 'vitest';
import { AdoptMicrosoftAccount, RemoveLegacyMinecraftSessions } from '../wailsjs/go/main/App';
import { ACCOUNTS_SCHEMA_KEY, getMigrationOutcome, migrateLegacyAccounts } from './accountStorage';

vi.mock('../wailsjs/go/main/App', () => ({
  AdoptMicrosoftAccount: vi.fn(async () => ({ success: true })),
  RemoveLegacyMinecraftSessions: vi.fn(async () => undefined),
}));

const ACCOUNTS_KEY = 'minecraft_accounts';

beforeEach(() => {
  vi.clearAllMocks();
  localStorage.clear();
});

describe('legacy account migration (schema 5)', () => {
  it('drops offline and legacy identities and never imports their credentials', async () => {
    localStorage.setItem(ACCOUNTS_KEY, JSON.stringify([
      { id: 'off-1', username: 'Steve', uuid: 'offline', authType: 'offline', accessToken: 'secret-offline' },
      { id: 'legacy-1', username: 'Old', uuid: 'p1', authType: 'hrpauth', legacy: true, accessToken: 'at-old' },
      { id: 'desk-1', username: 'Player', uuid: 'p2', authType: 'desktop', owner: 'subject' },
    ]));
    localStorage.setItem(ACCOUNTS_KEY + '.backup-1', JSON.stringify([
      { id: 'backup-1', username: 'Backup', uuid: 'p3', authType: 'hrpauth' },
    ]));
    const outcome = await migrateLegacyAccounts();

    expect(outcome).toEqual({ done: true, storageError: '' });
    expect(AdoptMicrosoftAccount).not.toHaveBeenCalled();
    expect(RemoveLegacyMinecraftSessions).toHaveBeenCalledWith(['off-1', 'legacy-1', 'desk-1', 'backup-1']);
    expect(JSON.stringify(localStorage)).not.toContain('secret-offline');
    expect(JSON.stringify(localStorage)).not.toContain('at-old');
    expect(localStorage.getItem(ACCOUNTS_KEY)).toBeNull();
    expect(localStorage.getItem(ACCOUNTS_KEY + '.backup-1')).toBeNull();
    expect(localStorage.getItem(ACCOUNTS_SCHEMA_KEY)).toBe('5');
  });

  it('adopts one eligible Microsoft record and clears obsolete launch and mode keys', async () => {
    localStorage.setItem(ACCOUNTS_KEY, JSON.stringify([
      { id: 'ms-1', username: 'First', uuid: '11111111111111111111111111111111', authType: 'microsoft' },
      { id: 'ms-2', username: 'Last', uuid: '22222222222222222222222222222222', authType: 'microsoft', lastUsed: true },
      { id: 'ms-old', username: 'Old', uuid: '33333333333333333333333333333333', authType: 'microsoft', legacy: true },
    ]));
    localStorage.setItem('pending_launch_row', '{"version":"1.20.4"}');
    localStorage.setItem('launch_mode', 'offline');
    localStorage.setItem('rw_launch_mode', 'stock');

    await migrateLegacyAccounts();

    expect(AdoptMicrosoftAccount).toHaveBeenCalledTimes(1);
    expect(AdoptMicrosoftAccount).toHaveBeenCalledWith('ms-2', '22222222222222222222222222222222', 'Last');
    expect(localStorage.getItem('pending_launch_row')).toBeNull();
    expect(localStorage.getItem('launch_mode')).toBeNull();
    expect(localStorage.getItem('rw_launch_mode')).toBeNull();
  });

  it('runs once and reports failures without claiming completion', async () => {
    localStorage.setItem(ACCOUNTS_KEY, JSON.stringify([
      { id: 'desk-1', username: 'Player', uuid: 'p2', authType: 'desktop', owner: 'subject' },
    ]));
    vi.mocked(RemoveLegacyMinecraftSessions).mockRejectedValueOnce(new Error('unavailable'));
    const outcome = await migrateLegacyAccounts();
    expect(outcome).toEqual({ done: true, storageError: '' });
    expect(getMigrationOutcome()).toEqual({ done: true, storageError: '' });
    await migrateLegacyAccounts();
    expect(RemoveLegacyMinecraftSessions).toHaveBeenCalledTimes(1);
  });

  it('keeps an already-migrated installation untouched', async () => {
    localStorage.setItem(ACCOUNTS_SCHEMA_KEY, '5');
    localStorage.setItem(ACCOUNTS_KEY, JSON.stringify([
      { id: 'ms-1', username: 'Keep', uuid: '11111111111111111111111111111111', authType: 'microsoft' },
    ]));
    await migrateLegacyAccounts();
    expect(AdoptMicrosoftAccount).not.toHaveBeenCalled();
    expect(localStorage.getItem(ACCOUNTS_KEY)).not.toBeNull();
  });
});
