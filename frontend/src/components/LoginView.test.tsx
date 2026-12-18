import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import LoginView, { LoggedInAccount } from './LoginView';
import {
  DesktopAccount, DesktopLogin, MinecraftProfiles, SelectMinecraftProfile, OfflineMinecraftID,
  MicrosoftBeginDeviceCode,
  MicrosoftCompleteDeviceCode,
} from '../../wailsjs/go/main/App';
import { BrowserOpenURL } from '../../wailsjs/runtime/runtime';

// The Wails bindings are replaced with test doubles; LoginView must never
// reach a real backend.
vi.mock('../../wailsjs/go/main/App', () => ({
  DesktopAccount: vi.fn(), DesktopLogin: vi.fn(), MinecraftProfiles: vi.fn(), SelectMinecraftProfile: vi.fn(), OfflineMinecraftID: vi.fn(),
  MicrosoftBeginDeviceCode: vi.fn(),
  MicrosoftCompleteDeviceCode: vi.fn(),
}));
vi.mock('../../wailsjs/runtime/runtime', () => ({
  BrowserOpenURL: vi.fn(),
}));


const mockMSBegin = vi.mocked(MicrosoftBeginDeviceCode);
const mockMSComplete = vi.mocked(MicrosoftCompleteDeviceCode);
const mockOpenURL = vi.mocked(BrowserOpenURL);

const deviceCodeData = {
  device_code: 'device-1',
  user_code: 'ABCD-EFGH',
  verification_uri: 'http://127.0.0.1:8088/device',
  expires_in: 900,
  interval: 1,
};

describe('LoginView', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    localStorage.clear();
  });

  it('authorizes in the browser and picks an owned profile without game tokens', async () => {
    const login = vi.fn();
    const profile = { name: 'Steve', id: 'p1', is_default: true };
    vi.mocked(DesktopAccount).mockResolvedValue('');
    vi.mocked(DesktopLogin).mockResolvedValue('owner');
    vi.mocked(MinecraftProfiles).mockResolvedValue({ profiles: [profile], selected: '', convertValues: vi.fn() });
    vi.mocked(SelectMinecraftProfile).mockResolvedValue(profile);
    render(<LoginView onLoginSuccess={login} />);
    expect(screen.queryByLabelText('Password')).toBeNull();
    fireEvent.click(screen.getByText(/Armorial/));
    fireEvent.click(await screen.findByText('Steve'));
    await waitFor(() => expect(login).toHaveBeenCalledWith({ username: 'Steve', uuid: 'p1', owner: 'owner', authType: 'desktop', accessToken: '', clientToken: '' }));
    expect(SelectMinecraftProfile).toHaveBeenCalledWith('owner', 'p1');
  });

  it('plays offline without Core', async () => {
    const login = vi.fn();
    vi.mocked(OfflineMinecraftID).mockResolvedValue('local');
    render(<LoginView onLoginSuccess={login} />);
    fireEvent.change(screen.getByLabelText('Offline player name'), { target: { value: 'Steve' } });
    fireEvent.click(screen.getByText('Play offline'));
    await waitFor(() => expect(login).toHaveBeenCalledWith(expect.objectContaining({ authType: 'offline', uuid: 'local' })));
    expect(DesktopAccount).not.toHaveBeenCalled();
  });

  describe('Microsoft device-code login (ADR-0007)', () => {
    it('shows the device code and propagates the exchanged Microsoft account', async () => {
      let resolveComplete!: (value: unknown) => void;
      const completePromise = new Promise(resolve => {
        resolveComplete = resolve;
      });
      mockMSBegin.mockResolvedValue({ success: true, data: deviceCodeData, error: '' });
      mockMSComplete.mockReturnValue(completePromise as ReturnType<typeof MicrosoftCompleteDeviceCode>);
      const onLoginSuccess = vi.fn();
      render(<LoginView onLoginSuccess={onLoginSuccess} />);

      fireEvent.click(screen.getByRole('button', { name: 'Sign in with Microsoft' }));

      // The device-code stage renders the user code and the verification URL.
      expect(await screen.findByText('ABCD-EFGH')).toBeTruthy();
      expect(screen.getByText('http://127.0.0.1:8088/device')).toBeTruthy();
      expect(mockMSComplete).toHaveBeenCalledWith('device-1', 900, 1);

      fireEvent.click(screen.getByRole('button', { name: 'Open sign-in page' }));
      expect(mockOpenURL).toHaveBeenCalledWith('http://127.0.0.1:8088/device');

      resolveComplete({
        success: true,
        data: {
          accessToken: 'ms-access',
          clientToken: 'ms-client',
          msaRefreshToken: 'msa-refresh',
          uuid: 'uuid-ms',
          username: 'SteveMS',
          claimRequired: false,
        },
        error: '',
      });

      await waitFor(() => expect(onLoginSuccess).toHaveBeenCalledTimes(1));
      const account: LoggedInAccount = onLoginSuccess.mock.calls[0][0];
      expect(account.username).toBe('SteveMS');
      expect(account.uuid).toBe('uuid-ms');
      expect(account.accessToken).toBe('ms-access');
      expect(account.authType).toBe('microsoft');
      expect(account.msaRefreshToken).toBe('msa-refresh');
    });

    it('surfaces the error when the device-code start fails', async () => {
      mockMSBegin.mockResolvedValue({ success: false, data: null, error: 'devicecode status 500' });
      render(<LoginView onLoginSuccess={vi.fn()} />);

      fireEvent.click(screen.getByRole('button', { name: 'Sign in with Microsoft' }));

      expect(await screen.findByText('devicecode status 500')).toBeTruthy();
      expect(mockMSComplete).not.toHaveBeenCalled();
      // The credential form stays usable.
      expect(screen.getByRole('button', { name: 'Sign in with Microsoft' })).toBeTruthy();
    });

    it('surfaces the exchange error and returns to the form', async () => {
      mockMSBegin.mockResolvedValue({ success: true, data: deviceCodeData, error: '' });
      mockMSComplete.mockResolvedValue({ success: false, data: null, error: 'mc_token_invalid' });
      render(<LoginView onLoginSuccess={vi.fn()} />);

      fireEvent.click(screen.getByRole('button', { name: 'Sign in with Microsoft' }));

      // The exchange fails fast; the view lands back on the form with the error.
      expect(await screen.findByText('mc_token_invalid')).toBeTruthy();
      // Back on the form, the Microsoft button is offered again.
      expect(await screen.findByRole('button', { name: 'Sign in with Microsoft' })).toBeTruthy();
    });

    it('drops a late exchange result after cancel', async () => {
      let resolveComplete!: (value: unknown) => void;
      const completePromise = new Promise(resolve => {
        resolveComplete = resolve;
      });
      mockMSBegin.mockResolvedValue({ success: true, data: deviceCodeData, error: '' });
      mockMSComplete.mockReturnValue(completePromise as ReturnType<typeof MicrosoftCompleteDeviceCode>);
      const onLoginSuccess = vi.fn();
      render(<LoginView onLoginSuccess={onLoginSuccess} />);

      fireEvent.click(screen.getByRole('button', { name: 'Sign in with Microsoft' }));
      expect(await screen.findByText('ABCD-EFGH')).toBeTruthy();

      fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
      expect(await screen.findByRole('button', { name: 'Sign in with Microsoft' })).toBeTruthy();

      resolveComplete({
        success: true,
        data: {
          accessToken: 'late-access',
          clientToken: 'late-client',
          msaRefreshToken: 'late-refresh',
          uuid: 'uuid-late',
          username: 'Late',
        },
        error: '',
      });
      // Give the dropped promise a chance to flush.
      await new Promise(r => setTimeout(r, 0));
      expect(onLoginSuccess).not.toHaveBeenCalled();
    });
  });
});
