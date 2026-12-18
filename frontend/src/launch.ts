// launch.ts is the single implementation of launch-request assembly, Java
// selection and session checks (spec 0012 §5.1). HomeView and the instance
// library both call into it so a row launches with exactly the same payload the
// Play page builds; the caller always passes the target in, never reads it back
// out of React state after a setState.

import { GetJavaInstallations, GetLauncherConfig, LaunchGame } from '../wailsjs/go/main/App';
import type { StoredAccount } from './accountStorage';
import { t } from './i18n';

export const JAVA_STORAGE_KEY = 'selected_java';

// Shapes of the backend payloads consumed here (see bindings.go).
export interface JavaInstallation {
  id: number;
  path: string;
  friendly_name: string;
  version: string;
  is_default: boolean;
}

export interface LaunchSettings {
  maxMemory: number;
  minMemory: number;
  javaArgs: string;
  gameWidth: number;
  gameHeight: number;
}

export const DEFAULT_LAUNCH_SETTINGS: LaunchSettings = {
  maxMemory: 4096,
  minMemory: 1024,
  javaArgs: '',
  gameWidth: 854,
  gameHeight: 480,
};

// LaunchTarget is the row-scoped subset of an instance the launcher needs.
export interface LaunchTarget {
  id: string;
  type: string;
  gameDir?: string;
}

interface BackendLauncherConfig {
  max_memory: number;
  min_memory: number;
  java_args: string;
  game_width: number;
  game_height: number;
}

// Loader ids mirror the backend install scheme (bindings.go):
// fabric-loader-<lv>-<mc>, <mc>-forge<lv>.
export interface InstalledLoader {
  type: 'fabric' | 'forge';
  version: string;
}

export function detectLoader(versionId: string): InstalledLoader | null {
  const fabric = versionId.match(/^fabric-loader-(.+)-([^-]+)$/);
  if (fabric) return { type: 'fabric', version: fabric[1] };
  const forge = versionId.match(/^(.+)-forge-?(.+)$/);
  if (forge) return { type: 'forge', version: forge[2] };
  return null;
}

// pickJavaInstallation resolves the Java to launch with: the user's stored
// choice wins over the auto-detected default.
export function pickJavaInstallation(
  installations: JavaInstallation[],
  storedId: string | null = localStorage.getItem(JAVA_STORAGE_KEY),
): JavaInstallation | null {
  const stored = storedId ? installations.find(j => String(j.id) === storedId) : undefined;
  const defaultJava = installations.find(j => j.is_default);
  return stored ?? defaultJava ?? installations[0] ?? null;
}

// buildLaunchRequest assembles the LaunchGame payload for one target. Tokens
// are passed through the in-process Wails binding only (ADR-0004).
export function buildLaunchRequest(
  target: LaunchTarget,
  account: StoredAccount,
  javaPath: string,
  settings: LaunchSettings,
) {
  const loader = detectLoader(target.id);
  return {
    version_id: target.id,
    version_type: target.type,
    username: account.username,
    uuid: account.uuid,
    access_token: account.accessToken ?? '',
    client_token: account.clientToken ?? '',
    auth_type: account.authType,
    desktop_owner: account.owner,
    authlib_jar: '',
    authlib_meta: '',
    // An empty game dir falls back to the backend default; a row always
    // carries its own root so the clicked folder is the one that launches.
    game_dir: target.gameDir ?? '',
    java_path: javaPath,
    loader_type: loader?.type ?? '',
    loader_version: loader?.version ?? '',
    join_server: '',
    join_port: 0,
    max_memory: settings.maxMemory,
    min_memory: settings.minMemory,
    java_args: settings.javaArgs,
    game_width: settings.gameWidth,
    game_height: settings.gameHeight,
  };
}

export type LaunchOutcome =
  // launchId correlates this request with the launcher:diagnostics records, which
  // is the only way two adjacent attempts can be told apart (spec 0012 §8).
  | { status: 'launched'; pid: number | undefined; launchId: string }
  | { status: 'failed'; error: string };

// launchInstance builds the request and runs it. It never touches React state,
// so both views keep their own pending/error presentation.
export async function launchInstance(
  target: LaunchTarget,
  account: StoredAccount,
  context: { javaPath: string; settings?: LaunchSettings },
): Promise<LaunchOutcome> {
  try {
    const result = await LaunchGame(buildLaunchRequest(
      target, account, context.javaPath, context.settings ?? DEFAULT_LAUNCH_SETTINGS,
    ));
    if (result.success) {
      return {
        status: 'launched',
        pid: result.data?.pid as number | undefined,
        launchId: (result.data?.launch_id as string | undefined) ?? '',
      };
    }
    return { status: 'failed', error: result.error || t('play.launchFailed') };
  } catch {
    return { status: 'failed', error: t('play.launchFailed') };
  }
}

// launchContext loads the global launch settings and the stored Java choice for
// a launch that happens outside the Play page (an instance row).
export async function loadLaunchContext(): Promise<{ javaPath: string; settings: LaunchSettings }> {
  let javaPath = '';
  try {
    const result = await GetJavaInstallations();
    if (result.success && Array.isArray(result.data)) {
      javaPath = pickJavaInstallation(result.data as JavaInstallation[])?.path ?? '';
    }
  } catch {
    // No Java resolved: the backend falls back to its own detection.
  }
  return { javaPath, settings: await loadGlobalSettings() };
}

// loadGlobalSettings reads the persisted launch settings, adopting a copy
// written before the SQLite migration once.
export async function loadGlobalSettings(): Promise<LaunchSettings> {
  try {
    const result = await GetLauncherConfig();
    if (!result.success || !result.data) return DEFAULT_LAUNCH_SETTINGS;
    const cfg = result.data as BackendLauncherConfig;
    return {
      maxMemory: cfg.max_memory,
      minMemory: cfg.min_memory,
      javaArgs: cfg.java_args ?? '',
      gameWidth: cfg.game_width,
      gameHeight: cfg.game_height,
    };
  } catch {
    return DEFAULT_LAUNCH_SETTINGS;
  }
}

// sessionGap reports why the account cannot launch, or null when it can. The
// instance library uses it to remember the clicked row and hand the player to
// the existing login view instead of launching a doomed game (A4).
export function sessionGap(account: StoredAccount | null): 'missing' | 'expired' | null {
  if (!account) return 'missing';
  if (account.authType === 'offline' || (account.authType === 'desktop' && account.owner)) return null;
  // Tokens are hydrated from the token file (ADR-0008); a session without
  // them must re-authenticate instead of launching.
  if (!account.accessToken || !account.clientToken) return 'expired';
  return null;
}
