import { useRef, useState } from 'react';
import {
  DesktopAccount, DesktopLogin, MinecraftProfiles, SelectMinecraftProfile, OfflineMinecraftID,
  MicrosoftBeginDeviceCode, MicrosoftCancel,
  MicrosoftCompleteDeviceCode,
} from '../../wailsjs/go/main/App';
import { BrowserOpenURL } from '../../wailsjs/runtime/runtime';
import { t } from '../i18n';
import { Button } from '../ui/button';
import { TextField } from '../ui/field';
import { Callout } from '../ui/callout';

interface LoginViewProps {
  onLoginSuccess: (account: LoggedInAccount) => void;
}

export interface LoggedInAccount {
  username: string;
  uuid: string;
  id?: string;
  owner?: string;
  authType: 'desktop' | 'offline' | 'microsoft';
}

// Device-code grant state shown while the Go side polls the MSA token
// endpoint (MicrosoftBeginDeviceCode -> MicrosoftCompleteDeviceCode).
interface DeviceCodeState {
  deviceCode: string;
  userCode: string;
  verificationUri: string;
  expiresIn: number;
  interval: number;
}



export default function LoginView({ onLoginSuccess }: LoginViewProps) {
  const [username, setUsername] = useState('');
  const [owner, setOwner] = useState('');
  const [choices, setChoices] = useState<Awaited<ReturnType<typeof MinecraftProfiles>>>();
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  // Microsoft device-code flow (ADR-0007): null while the credential form is
  // shown, set once the device code is issued and the Go side starts polling.
  const [deviceCode, setDeviceCode] = useState<DeviceCodeState | null>(null);
  const [msBusy, setMsBusy] = useState(false);
  // Every begin/cancel bumps the flow id; a completing poll whose id no
  // longer matches was cancelled and its result is dropped.
  const msFlowRef = useRef(0);

  const run = async (action: () => Promise<void>) => {
    setError('');
    setLoading(true);
    try { await action(); }
    catch (err) { setError(String(err)); }
    finally { setLoading(false); }
  };

  const handleLogin = () => run(async () => {
    setChoices(undefined);
    const subject = await DesktopAccount() || await DesktopLogin();
    setOwner(subject);
    const result = await MinecraftProfiles(subject);
    if (!result.profiles.length) setError(t('login.noProfile'));
    setChoices(result);
  });

  const choose = (id: string) => run(async () => {
    const profile = await SelectMinecraftProfile(owner, id);
    onLoginSuccess({ authType: 'desktop', owner, username: profile.name, uuid: profile.id });
  });

  const offline = () => run(async () => {
    const uuid = await OfflineMinecraftID(username.trim());
    onLoginSuccess({ authType: 'offline', username: username.trim(), uuid });
  });

  const resetMicrosoftFlow = () => {
    setDeviceCode(null);
    setMsBusy(false);
  };

  // Microsoft login (ADR-0007): show a device code, then let the Go side
  // walk MSA -> XBL -> XSTS -> Minecraft Services -> HA exchange while the
  // player completes the sign-in in a browser.
  const handleMicrosoftLogin = async () => {
    setError('');
    setMsBusy(true);
    const flow = ++msFlowRef.current;
    try {
      const begin = await MicrosoftBeginDeviceCode();
      if (!begin.success || !begin.data) {
        setError(begin.error || t('login.microsoft.failed'));
        setMsBusy(false);
        return;
      }
      const dc = begin.data as {
        flow: string;
        user_code: string;
        verification_uri: string;
        expires_in: number;
        interval: number;
      };
      setDeviceCode({
        deviceCode: dc.flow,
        userCode: dc.user_code,
        verificationUri: dc.verification_uri,
        expiresIn: dc.expires_in,
        interval: dc.interval,
      });

      const complete = await MicrosoftCompleteDeviceCode(dc.flow);
      if (flow !== msFlowRef.current) return; // cancelled while polling
      resetMicrosoftFlow();

      if (complete.success && complete.data) {
        const data = complete.data as {
          id: string;
          uuid?: string;
          username?: string;
        };
        if (!data.uuid || !data.username) {
          setError(t('login.noProfile'));
          return;
        }
        onLoginSuccess({
          username: data.username,
          uuid: data.uuid,
          id: data.id,
          authType: 'microsoft',
        });
      } else {
        setError(complete.error || t('login.microsoft.failed'));
      }
    } catch {
      // A cancelled flow must not touch the UI again.
      if (flow === msFlowRef.current) {
        resetMicrosoftFlow();
        setError(t('login.microsoft.failed'));
      }
    }
  };

  const handleMicrosoftCancel = () => {
    msFlowRef.current++;
    if (deviceCode) void MicrosoftCancel(deviceCode.deviceCode);
    resetMicrosoftFlow();
    setError('');
  };

  // Device-code stage: the player finishes the sign-in in a browser while
  // the Go side polls the MSA token endpoint.
  if (deviceCode) {
    return (
      <div className="mx-auto mt-10 w-full max-w-[460px]">
        <div className="rounded-lg bg-panel p-10">
          <div className="flex flex-col gap-6">
            {error && (
              <Callout tone="danger" onDismiss={() => setError('')}>
                {error}
              </Callout>
            )}

            <p className="text-sm text-ink-soft">{t('login.microsoft.codePrompt')}</p>

            <div
              aria-label={t('login.microsoft.codeLabel')}
              className="rounded-md border border-edge bg-raised px-4 py-5 text-center font-mono text-3xl font-semibold tracking-[0.3em] text-ink"
            >
              {deviceCode.userCode}
            </div>

            <div className="flex flex-col gap-2 text-sm text-ink-soft">
              <span>{deviceCode.verificationUri}</span>
              <Button variant="ghost" onClick={() => BrowserOpenURL(deviceCode.verificationUri)}>
                {t('login.microsoft.openPage')}
              </Button>
            </div>

            <p className="text-sm text-ink-faint">{t('login.microsoft.waiting')}</p>

            <Button variant="ghost" onClick={handleMicrosoftCancel}>
              {t('common.cancel')}
            </Button>
          </div>
        </div>
      </div>
    );
  }

  return (
    <div className="mx-auto mt-10 w-full max-w-[460px]">
      <div className="rounded-lg bg-panel p-10">
        <div className="flex flex-col gap-6">
          {error && (
            <Callout tone="danger" onDismiss={() => setError('')}>
              {error}
            </Callout>
          )}

          <Button size="lg" className="w-full" onClick={handleLogin} disabled={msBusy} loading={loading}>
            {t('login.desktop')}
          </Button>
          {choices?.profiles.map(profile => (
            <Button key={profile.id} disabled={loading || msBusy} variant="secondary" onClick={() => choose(profile.id)}>
              {profile.name}{choices.selected === profile.id ? ' ✓' : ''}
            </Button>
          ))}

          <div className="flex items-center gap-3 text-xs text-ink-faint">
            <div className="h-px flex-1 bg-edge" />
            {t('login.or')}
            <div className="h-px flex-1 bg-edge" />
          </div>

          <Button variant="secondary" className="w-full" disabled={loading} onClick={handleMicrosoftLogin} loading={msBusy}>
            {t('login.microsoft.submit')}
          </Button>
          <TextField label={t('login.offlineName')} value={username} onChange={e => setUsername(e.target.value)} />
          <Button variant="secondary" disabled={loading || msBusy || !username.trim()} onClick={offline}>{t('login.playOffline')}</Button>

        </div>
      </div>
    </div>
  );
}
