// launch.ts is the single implementation of launch-request assembly, Java
// selection and identity checks for Minecraft. The workspace, instance rows
// and BedWars handoff all call into it so Go receives one explicit provider
// and profile instead of a caller-supplied identity.

import { GetJavaInstallations, GetLauncherConfig, LaunchGame } from '../wailsjs/go/main/App';
import { t } from './i18n';

export const JAVA_STORAGE_KEY = 'selected_java';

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

export type LaunchIdentity =
  | { provider: 'armorial'; owner: string; profileId: string }
  | { provider: 'microsoft'; microsoftId: string; profileId: string };

interface BackendLauncherConfig {
  max_memory: number;
  min_memory: number;
  java_args: string;
  game_width: number;
  game_height: number;
}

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

export function pickJavaInstallation(
  installations: JavaInstallation[],
  storedId: string | null = localStorage.getItem(JAVA_STORAGE_KEY),
): JavaInstallation | null {
  const stored = storedId ? installations.find(j => String(j.id) === storedId) : undefined;
  const defaultJava = installations.find(j => j.is_default);
  return stored ?? defaultJava ?? installations[0] ?? null;
}

// identityGap reports why an identity cannot launch, or null when it can.
export function identityGap(identity: LaunchIdentity | null): 'missing' | null {
  if (!identity) return 'missing';
  if (identity.provider === 'armorial') {
    return identity.owner && identity.profileId ? null : 'missing';
  }
  return identity.microsoftId && identity.profileId ? null : 'missing';
}

export function buildLaunchRequest(
  target: LaunchTarget,
  identity: LaunchIdentity,
  javaPath: string,
  settings: LaunchSettings,
  extra: { handoffId?: string; joinServer?: string; joinPort?: number } = {},
) {
  const loader = detectLoader(target.id);
  return {
    handoff_id: extra.handoffId ?? '',
    version_id: target.id,
    version_type: target.type,
    provider: identity.provider,
    owner: identity.provider === 'armorial' ? identity.owner : '',
    profile_id: identity.profileId,
    microsoft_id: identity.provider === 'microsoft' ? identity.microsoftId : '',
    authlib_jar: '',
    authlib_meta: '',
    game_dir: target.gameDir ?? '',
    java_path: javaPath,
    loader_type: loader?.type ?? '',
    loader_version: loader?.version ?? '',
    join_server: extra.joinServer ?? '',
    join_port: extra.joinPort ?? 0,
    max_memory: settings.maxMemory,
    min_memory: settings.minMemory,
    java_args: settings.javaArgs,
    game_width: settings.gameWidth,
    game_height: settings.gameHeight,
  };
}

export type LaunchOutcome =
  | { status: 'launched'; pid: number | undefined; launchId: string; offlineSnapshot: boolean }
  | { status: 'failed'; error: string };

export async function launchInstance(
  target: LaunchTarget,
  identity: LaunchIdentity | null,
  context: {
    javaPath: string;
    settings?: LaunchSettings;
    handoffId?: string;
    joinServer?: string;
    joinPort?: number;
  },
): Promise<LaunchOutcome> {
  if (!identity || identityGap(identity)) {
    return { status: 'failed', error: t('play.identityRequired') };
  }
  try {
    const result = await LaunchGame(buildLaunchRequest(
      target, identity, context.javaPath, context.settings ?? DEFAULT_LAUNCH_SETTINGS,
      { handoffId: context.handoffId, joinServer: context.joinServer, joinPort: context.joinPort },
    ));
    if (result.success) {
      const data = (result.data ?? {}) as { pid?: number; launch_id?: string; offline_snapshot?: boolean };
      return {
        status: 'launched',
        pid: data.pid,
        launchId: data.launch_id ?? '',
        offlineSnapshot: Boolean(data.offline_snapshot),
      };
    }
    return { status: 'failed', error: result.error || t('play.launchFailed') };
  } catch {
    return { status: 'failed', error: t('play.launchFailed') };
  }
}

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
