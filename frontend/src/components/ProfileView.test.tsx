import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import ProfileView from './ProfileView';
import type { ShellSnapshot } from '../gameShell';
import {
  DeleteProfileTexture,
  GetProfileTextures,
  MinecraftProfiles,
  MicrosoftSignOut,
  UploadProfileTexture,
} from '../../wailsjs/go/main/App';

vi.mock('../../wailsjs/go/main/App', () => ({
  DeleteProfileTexture: vi.fn(),
  GetProfileTextures: vi.fn(),
  MinecraftProfiles: vi.fn(),
  MicrosoftSignOut: vi.fn(async () => ({ success: true })),
  UploadProfileTexture: vi.fn(),
}));
vi.mock('./SkinViewer3D', () => ({
  default: () => <div data-testid="skin-viewer-3d" />,
}));

const mockGetTextures = vi.mocked(GetProfileTextures);
const mockDeleteTexture = vi.mocked(DeleteProfileTexture);
const profileID = '0123456789abcdef0123456789abcdef';
const shell: ShellSnapshot = {
  minecraft_provider: 'armorial',
  microsoft_available: true,
  games: [],
  account: {
    signed_in: true,
    subject: 'owner-subject',
    microsoft: { id: 'ms-1', uuid: profileID, username: 'SteveMS' },
  },
};
const textureResponse = {
  success: true,
  error: '',
  data: {
    profiles: [{
      id: profileID,
      name: 'Steve',
      textures: {
        skin: { url: 'https://ha.mcnb.dev/textures/skin-hash' },
      },
    }],
  },
};

describe('ProfileView', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockGetTextures.mockResolvedValue(textureResponse as never);
    mockDeleteTexture.mockResolvedValue({ success: true, data: null, error: '' } as never);
    vi.mocked(UploadProfileTexture).mockResolvedValue({ success: true, data: null, error: '' } as never);
    vi.mocked(MinecraftProfiles).mockResolvedValue({
      profiles: [{ id: profileID, name: 'Steve', is_default: true }],
      selected: profileID,
    } as never);
  });

  it('shows the Armorial owner and the selected Minecraft profile textures', async () => {
    render(<ProfileView shell={shell} onSignIn={vi.fn()} onSignOut={vi.fn()} onShellRefresh={vi.fn()} />);

    expect(await screen.findByRole('heading', { name: 'Armorial account' })).toBeTruthy();
    expect(screen.getByText('owner-subject')).toBeTruthy();
    expect(screen.getByText('SteveMS')).toBeTruthy();
    expect(await screen.findByText('Skin')).toBeTruthy();
    expect(screen.getByText('Cape')).toBeTruthy();
    expect(await screen.findByText('Active')).toBeTruthy();
    expect(screen.getByText('Not set')).toBeTruthy();
    expect(await screen.findByTestId('skin-viewer-3d')).toBeTruthy();
    await waitFor(() => expect(mockGetTextures).toHaveBeenCalledWith('desktop:owner-subject'));
  });

  it('signs out the independent Microsoft identity', async () => {
    const refresh = vi.fn();
    render(<ProfileView shell={shell} onSignIn={vi.fn()} onSignOut={vi.fn()} onShellRefresh={refresh} />);
    fireEvent.click(await screen.findByRole('button', { name: 'Sign out Microsoft' }));
    await waitFor(() => expect(MicrosoftSignOut).toHaveBeenCalled());
    expect(refresh).toHaveBeenCalled();
  });

  it('hides the Microsoft identity section when the build does not offer it', async () => {
    render(<ProfileView
      shell={{ ...shell, microsoft_available: false }}
      onSignIn={vi.fn()}
      onSignOut={vi.fn()}
      onShellRefresh={vi.fn()}
    />);
    expect(await screen.findByRole('heading', { name: 'Armorial account' })).toBeTruthy();
    expect(screen.queryByText('Microsoft sign-in')).toBeNull();
    expect(screen.queryByRole('button', { name: 'Sign out Microsoft' })).toBeNull();
  });

  it('confirms and removes the active cape through Yggdrasil', async () => {
    mockGetTextures.mockResolvedValue({
      ...textureResponse,
      data: {
        profiles: [{
          ...textureResponse.data.profiles[0],
          textures: { cape: { url: 'https://ha.mcnb.dev/textures/cape-hash' } },
        }],
      },
    } as never);
    render(<ProfileView shell={shell} onSignIn={vi.fn()} onSignOut={vi.fn()} onShellRefresh={vi.fn()} />);

    fireEvent.click(await screen.findByRole('button', { name: 'Remove' }));
    const dialog = await screen.findByRole('alertdialog');
    fireEvent.click(within(dialog).getByRole('button', { name: 'Remove' }));

    await waitFor(() => {
      expect(mockDeleteTexture).toHaveBeenCalledWith('desktop:owner-subject', profileID, 'cape');
    });
  });

  it('offers sign-in when signed out', () => {
    const onSignIn = vi.fn();
    render(<ProfileView
      shell={{ ...shell, account: { signed_in: false } }}
      onSignIn={onSignIn}
      onSignOut={vi.fn()}
      onShellRefresh={vi.fn()}
    />);
    fireEvent.click(screen.getByRole('button', { name: 'Sign in' }));
    expect(onSignIn).toHaveBeenCalledOnce();
    expect(mockGetTextures).not.toHaveBeenCalled();
  });
});
