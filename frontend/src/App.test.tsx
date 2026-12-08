import { beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen } from '@testing-library/react';
import App from './App';
import { GetDownloadTasks, GetUpdateStatus, RetryDownload } from '../wailsjs/go/main/App';
import type { ServerDownloadTask } from './downloadQueue';

// serverRow is one download-centre record as GetDownloadTasks returns it.
function serverRow(overrides: Partial<ServerDownloadTask> = {}): ServerDownloadTask {
  return {
    task_id: '1.20.1',
    kind: 'version',
    version_id: '1.20.1',
    name: '1.20.1',
    stage: 'library',
    status: 'running',
    attempt: 1,
    downloaded: 40,
    total: 100,
    error: '',
    receipts: [],
    retryable: true,
    updated_at: Date.now(),
    ...overrides,
  };
}

const eventListeners = vi.hoisted(() => new Map<string, (payload: unknown) => void>());

vi.mock('@ha/ui', () => ({
  Asset: () => null,
}));

vi.mock('./components/HomeView', () => ({ default: () => 'Home page' }));
vi.mock('./components/InstanceLibrary', () => ({ default: () => 'Instances page' }));
vi.mock('./components/VersionManager', () => ({ default: () => 'Versions page' }));
vi.mock('./components/ProfileView', () => ({ default: () => 'Profile page' }));
vi.mock('./components/SettingsView', () => ({ default: () => 'Settings page' }));
vi.mock('./components/HandoffBanner', () => ({ default: () => null }));
vi.mock('./components/LoginView', () => ({ default: () => 'Login page' }));

vi.mock('./accountStorage', () => ({
  saveAccount: vi.fn(),
  restoreLastUsedAccount: vi.fn(async () => ({
    account: null,
    needsReLogin: false,
    keychainError: '',
  })),
  consumeOfflineRemovedNotice: vi.fn(() => null),
}));

vi.mock('../wailsjs/go/main/App', () => ({
  GetPendingHandoff: vi.fn(async () => ({ success: true, data: { status: 'none' } })),
  DismissHandoff: vi.fn(async () => ({ success: true })),
  GetInstalledVersions: vi.fn(async () => ({ success: true, data: { versions: [] } })),
  LaunchGame: vi.fn(async () => ({ success: true })),
  KeychainStatus: vi.fn(async () => ({
    success: true,
    data: { available: true, backend: 'keychain' },
  })),
  CancelInstall: vi.fn(async () => ({ success: true })),
  GetDownloadTasks: vi.fn(async () => ({ success: true, data: [] })),
  RetryDownload: vi.fn(async () => ({ success: true })),
  GetLaunchDiagnostics: vi.fn(async () => ({ success: true, data: [] })),
  CopyLaunchSummary: vi.fn(async () => ({ success: false, error: 'no diagnostic for that launch' })),
  GetUpdateStatus: vi.fn(async () => ({
    success: true,
    data: {
      state: 'current', version: '', notes: '', mandatory: false, allowDowngrade: false,
      downloaded: 0, total: 0, error: '',
    },
  })),
  CheckForUpdates: vi.fn(async () => ({ success: true })),
  InstallUpdate: vi.fn(async () => ({ success: true })),
}));

vi.mock('../wailsjs/runtime/runtime', () => ({
  EventsOn: vi.fn((name: string, callback: (payload: unknown) => void) => {
    eventListeners.set(name, callback);
    return () => eventListeners.delete(name);
  }),
  EventsOff: vi.fn((name: string) => eventListeners.delete(name)),
}));

describe('App download queue', () => {
  beforeEach(() => {
    eventListeners.clear();
    localStorage.clear();
    vi.mocked(GetUpdateStatus).mockResolvedValue({
      success: true,
      data: {
        state: 'current', version: '', notes: '', mandatory: false, allowDowngrade: false,
        downloaded: 0, total: 0, error: '',
      },
    });
  });

  it('keeps live download progress visible when switching pages', async () => {
    render(<App />);
    // The instance library is the landing view (spec 0012 §5.1); Play is one
    // navigation click away.
    expect(await screen.findByText('Instances page')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Play' }));
    expect(screen.getByText('Home page')).toBeTruthy();
    expect(screen.queryByRole('region', { name: 'Download queue' })).toBeNull();
    const onProgress = eventListeners.get('download:progress');
    expect(onProgress).toBeTypeOf('function');

    act(() => {
      onProgress?.({
        version_id: '1.21.4',
        stage: 'asset',
        name: 'Minecraft assets',
        downloaded: 25,
        total: 100,
      });
    });
    expect(screen.getByLabelText('1.21.4: In progress')).toBeTruthy();
    expect(screen.getByText('25%')).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: 'Versions' }));
    expect(screen.getByText('Versions page')).toBeTruthy();
    expect(screen.getByLabelText('1.21.4: In progress')).toBeTruthy();
    expect(screen.getByText('25%')).toBeTruthy();
  });

  it('blocks the launcher behind a mandatory update', async () => {
    vi.mocked(GetUpdateStatus).mockResolvedValue({
      success: true,
      data: {
        state: 'available', version: 'v1.2.0', notes: 'Security fix', mandatory: true,
        allowDowngrade: false, downloaded: 0, total: 0, error: '',
      },
    });

    render(<App />);

    expect(await screen.findByText('Required update')).toBeTruthy();
    expect(screen.queryByText('Home page')).toBeNull();
    expect(screen.queryByRole('button', { name: 'Install now' })).toBeTruthy();
  });

  it('opens the Profile view from primary navigation', async () => {
    render(<App />);
    fireEvent.click(await screen.findByRole('button', { name: 'Profile' }));

    expect(screen.getByText('Profile page')).toBeTruthy();
    expect(screen.getByRole('heading', { name: 'Profile' })).toBeTruthy();
  });

  it('restores the session download list on mount', async () => {
    vi.mocked(GetDownloadTasks).mockResolvedValueOnce({
      success: true,
      data: [serverRow({ task_id: 'java-25', kind: 'java', name: 'Temurin Java 25', stage: 'java-download' })],
    });

    render(<App />);

    expect(await screen.findByLabelText('Java runtime: In progress')).toBeTruthy();
    expect(screen.getByText('Downloading Java runtime')).toBeTruthy();
  });

  it('takes the per-file counts from the session list when a task finishes', async () => {
    render(<App />);
    await screen.findByText('Instances page');
    const onProgress = eventListeners.get('download:progress');
    vi.mocked(GetDownloadTasks).mockResolvedValueOnce({
      success: true,
      data: [serverRow({
        stage: 'completed',
        status: 'completed',
        downloaded: 100,
        total: 100,
        receipts: [
          { path: '/a/one.jar', name: 'one.jar', size: 10, hash: 'a'.repeat(40), action: 'downloaded' },
          { path: '/a/two.jar', name: 'two.jar', size: 10, hash: 'b'.repeat(40), action: 'downloaded' },
          { path: '/a/three.jar', name: 'three.jar', size: 10, hash: 'c'.repeat(40), action: 'cached' },
          { path: '/a/four.jar', name: 'four.jar', size: 10, hash: 'd'.repeat(40), action: 'replaced' },
        ],
      })],
    });

    act(() => {
      onProgress?.({ task_id: '1.20.1', version_id: '1.20.1', kind: 'version', stage: 'completed', downloaded: 100, total: 100 });
    });

    expect(await screen.findByText('2 fetched · 1 reused · 1 replaced')).toBeTruthy();
  });

  it('retries a finished task by its task id', async () => {
    vi.mocked(GetDownloadTasks)
      .mockResolvedValueOnce({ success: true, data: [serverRow({ stage: 'failed', status: 'failed', error: 'connection reset' })] })
      // The session accepted the retry, so the row comes back under attempt 2.
      .mockResolvedValueOnce({ success: true, data: [serverRow({ attempt: 2, error: '' })] });

    render(<App />);

    fireEvent.click(await screen.findByRole('button', { name: 'Retry Version install' }));
    expect(RetryDownload).toHaveBeenCalledWith('1.20.1');
    expect(await screen.findByLabelText('Version install: In progress')).toBeTruthy();
    expect(screen.getByText('Libraries · Attempt 2')).toBeTruthy();
  });

  it('does not rewind a retried attempt when the old attempt reports late', async () => {
    vi.mocked(GetDownloadTasks)
      .mockResolvedValueOnce({ success: true, data: [serverRow({ attempt: 2 })] })
      .mockResolvedValueOnce({ success: true, data: [serverRow({ attempt: 2 })] });

    render(<App />);
    expect(await screen.findByLabelText('Version install: In progress')).toBeTruthy();
    expect(screen.getByText('Libraries · Attempt 2')).toBeTruthy();

    act(() => {
      eventListeners.get('download:progress')?.({
        task_id: '1.20.1', version_id: '1.20.1', kind: 'version', attempt: 1, stage: 'failed', error: 'stale failure',
      });
    });

    expect(await screen.findByLabelText('Version install: In progress')).toBeTruthy();
    expect(screen.getByText('Libraries · Attempt 2')).toBeTruthy();
    expect(screen.queryByText('stale failure')).toBeNull();
  });
});
