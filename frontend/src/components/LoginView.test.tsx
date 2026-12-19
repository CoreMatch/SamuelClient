import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import LoginView from './LoginView';
import { DesktopAccount, DesktopLogin } from '../../wailsjs/go/main/App';

vi.mock('../../wailsjs/go/main/App', () => ({
  DesktopAccount: vi.fn(),
  DesktopLogin: vi.fn(),
}));

describe('LoginView', () => {
  beforeEach(() => vi.clearAllMocks());

  it('authorizes the Armorial owner in the browser', async () => {
    const onLoginSuccess = vi.fn();
    vi.mocked(DesktopAccount).mockResolvedValue('');
    vi.mocked(DesktopLogin).mockResolvedValue('owner');
    render(<LoginView onLoginSuccess={onLoginSuccess} />);

    expect(screen.queryByLabelText(/Offline/i)).toBeNull();
    expect(screen.queryByRole('button', { name: /Microsoft/i })).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: /Armorial/i }));
    await waitFor(() => expect(onLoginSuccess).toHaveBeenCalledWith('owner'));
    expect(DesktopLogin).toHaveBeenCalledTimes(1);
  });

  it('reuses an already signed-in owner without starting another login', async () => {
    const onLoginSuccess = vi.fn();
    vi.mocked(DesktopAccount).mockResolvedValue('owner');
    render(<LoginView onLoginSuccess={onLoginSuccess} />);

    fireEvent.click(screen.getByRole('button', { name: /Armorial/i }));
    await waitFor(() => expect(onLoginSuccess).toHaveBeenCalledWith('owner'));
    expect(DesktopLogin).not.toHaveBeenCalled();
  });

  it('surfaces a failed authorization', async () => {
    vi.mocked(DesktopAccount).mockResolvedValue('');
    vi.mocked(DesktopLogin).mockRejectedValue(new Error('authorization cancelled'));
    render(<LoginView onLoginSuccess={vi.fn()} />);

    fireEvent.click(screen.getByRole('button', { name: /Armorial/i }));
    expect(await screen.findByText('authorization cancelled')).toBeTruthy();
  });
});
