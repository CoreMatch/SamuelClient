import { useEffect, useRef, useState } from 'react';
import { DesktopAccount, DesktopLogin } from '../../wailsjs/go/main/App';
import { t } from '../i18n';
import { Button } from '../ui/button';
import { Callout } from '../ui/callout';

interface LoginViewProps {
  onLoginSuccess: (owner: string) => void;
}

// LoginView is the single Armorial owner sign-in. Game profiles are selected
// in their own workspaces; Microsoft sign-in lives inside Minecraft.
export default function LoginView({ onLoginSuccess }: LoginViewProps) {
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const alive = useRef(true);
  useEffect(() => () => { alive.current = false; }, []);

  const signIn = async () => {
    setLoading(true);
    setError('');
    try {
      const subject = await DesktopAccount() || await DesktopLogin();
      if (!alive.current) return;
      if (!subject) {
        setError(t('login.failedRetry'));
        return;
      }
      onLoginSuccess(subject);
    } catch (err) {
      if (alive.current) setError(err instanceof Error ? err.message : t('login.failedRetry'));
    } finally {
      if (alive.current) setLoading(false);
    }
  };

  return (
    <div className="mx-auto mt-10 w-full max-w-[460px]">
      <div className="rounded-lg bg-panel p-10">
        <div className="flex flex-col gap-6">
          {error && <Callout tone="danger" onDismiss={() => setError('')}>{error}</Callout>}
          <p className="text-sm text-ink-muted">{t('login.armorialHint')}</p>
          <Button size="lg" className="w-full" loading={loading} onClick={() => void signIn()}>
            {t('login.armorial')}
          </Button>
        </div>
      </div>
    </div>
  );
}
