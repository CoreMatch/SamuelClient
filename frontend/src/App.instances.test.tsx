import { beforeEach, describe, expect, it, vi } from 'vitest';
import { act, render, screen, waitFor } from '@testing-library/react';
import App from './App';
import {
  GetInstalledVersions,
  GetJavaInstallations,
  GetLauncherConfig,
  GetShellSnapshot,
  GetUpdateStatus,
  LaunchGame,
  MinecraftProfiles,
  SetActiveGame,
} from '../wailsjs/go/main/App';
import type { ShellSnapshot } from './gameShell';
import type { HandoffPayload } from './types';

const eventListeners = vi.hoisted(() => new Map<string, (payload: unknown) => void>());

vi.mock('@ha/ui', () => ({ Asset: () => null }));
vi.mock('./components/MinecraftWorkspace', () => ({ default: () => <div>Minecraft workspace</div> }));
vi.mock('./components/Warfare', () => ({ default: () => <div>RW workspace</div> }));
vi.mock('./components/ProfileView', () => ({ default: () => <div>Account page</div> }));
vi.mock('./components/SettingsView', () => ({ default: () => <div>Settings page</div> }));
vi.mock('./components/LoginView', () => ({ default: () => <div>Login page</div> }));
vi.mock('./components/HandoffBanner', () => ({ default: () => null }));
vi.mock('./accountStorage', () => ({
  getMigrationOutcome: () => ({ done: true, storageError: '' }),
}));

vi.mock('../wailsjs/go/main/App', () => ({
  GetPendingHandoff: vi.fn(async () => ({ success: true, data: { status: 'none' } })),
  DismissHandoff: vi.fn(async () => ({ success: true })),
  GetInstalledVersions: vi.fn(async () => ({ success: true, data: { versions: [] } })),
  LaunchGame: vi.fn(async () => ({ success: true, data: { pid: 777, launch_id: 'launch-bw' } })),
  CancelInstall: vi.fn(async () => ({ success: true })),
  GetDownloadTasks: vi.fn(async () => ({ success: true, data: [] })),
  RetryDownload: vi.fn(async () => ({ success: true })),
  GetLaunchDiagnostics: vi.fn(async () => ({ success: true, data: [] })),
  GetShellSnapshot: vi.fn(),
  SetActiveGame: vi.fn(async () => ({ success: true })),
  DesktopLogout: vi.fn(async () => undefined),
  MinecraftProfiles: vi.fn(),
  GetJavaInstallations: vi.fn(async () => ({ success: true, data: [] })),
  GetLauncherConfig: vi.fn(async () => ({
    success: true,
    data: { max_memory: 4096, min_memory: 1024, java_args: '', game_width: 854, game_height: 480 },
  })),
  GetUpdateStatus: vi.fn(async () => ({
    success: true,
    data: { state: 'current', version: '', notes: '', mandatory: false, allowDowngrade: false, downloaded: 0, total: 0, error: '' },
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

const owner = 'owner-subject';
const assignedProfile = 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa';
const shell: ShellSnapshot = {
  active_game: 'rw',
  minecraft_provider: 'armorial',
  microsoft_available: true,
  account: { signed_in: true, subject: owner },
  games: [
    { id: 'minecraft', available: true, installed: true, running: false },
    { id: 'rw', available: true, installed: true, running: false },
  ],
};

function bedWarsHandoff(): HandoffPayload {
  return {
    version: 2,
    handoff_id: 'bw-handoff',
    nonce: 'nonce',
    expires_at: new Date(Date.now() + 5 * 60_000).toISOString(),
    match: {
      match_id: 'group-7',
      group_id: 7,
      profile_uuid: assignedProfile,
      mode: 'bedwars',
      join_target: { host: 'bw.example', port: 25565, game_version: '1.8.9' },
    },
  };
}

describe('BedWars handoff routing', () => {
  beforeEach(() => {
    eventListeners.clear();
    vi.mocked(GetShellSnapshot).mockResolvedValue({ success: true, data: shell } as never);
    vi.mocked(GetUpdateStatus).mockResolvedValue({
      success: true,
      data: { state: 'current', version: '', notes: '', mandatory: false, allowDowngrade: false, downloaded: 0, total: 0, error: '' },
    } as never);
    vi.mocked(MinecraftProfiles).mockResolvedValue({
      profiles: [{ id: assignedProfile, name: 'Assigned', is_default: false }],
      selected: 'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb',
    } as never);
    vi.mocked(GetInstalledVersions).mockResolvedValue({
      success: true,
      data: {
        versions: [{ id: '1.8.9', type: 'release', has_json: true, has_jar: true, game_dir: '/games/bw' }],
      },
    } as never);
    vi.mocked(LaunchGame).mockClear();
    vi.mocked(SetActiveGame).mockClear();
  });

  it('routes to Minecraft without rewriting the persisted workspace preference', async () => {
    render(<App />);
    expect(await screen.findByText('RW workspace')).toBeTruthy();

    act(() => {
      eventListeners.get('interop:handoff')?.({ status: 'pending', handoff: bedWarsHandoff() });
    });

    expect(await screen.findByText('Minecraft workspace')).toBeTruthy();
    expect(SetActiveGame).not.toHaveBeenCalled();
  });

  it('launches the assigned profile with the handoff destination', async () => {
    render(<App />);
    await screen.findByText('RW workspace');

    act(() => {
      eventListeners.get('interop:handoff')?.({ status: 'pending', handoff: bedWarsHandoff() });
    });

    await waitFor(() => expect(LaunchGame).toHaveBeenCalledTimes(1));
    expect(vi.mocked(LaunchGame).mock.calls[0][0]).toEqual(expect.objectContaining({
      provider: 'armorial',
      owner,
      profile_id: assignedProfile,
      handoff_id: 'bw-handoff',
      version_id: '1.8.9',
      game_dir: '/games/bw',
      join_server: 'bw.example',
      join_port: 25565,
    }));
    expect(SetActiveGame).not.toHaveBeenCalled();
    expect(GetJavaInstallations).toHaveBeenCalled();
    expect(GetLauncherConfig).toHaveBeenCalled();
  });
});
