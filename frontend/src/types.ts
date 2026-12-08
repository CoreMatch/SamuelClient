// InstalledVersion is the launcher's working copy of a Minecraft version
// (an installed vanilla or modded profile), shared across views.
export interface InstalledVersion {
  id: string;
  type: string;
  installed: boolean;
  gameDir?: string;
  loaderType?: string;
  loaderVersion?: string;
  inheritsFrom?: string;
  modpackName?: string;
  name?: string; // display name recorded by an isolated instance root (spec 0012 §6)
  repairable?: boolean; // managed pack with missing files but a known recipe
  hasJson?: boolean; // version json present on disk (backend disk scan)
  hasJar?: boolean; // client jar present on disk (backend disk scan)
}

export interface DiskVersion {
  id: string;
  type: string;
  has_json: boolean;
  has_jar: boolean;
  game_dir?: string;
  inherits_from?: string;
  modpack_name?: string;
  name?: string;
  repairable?: boolean;
}

export function isPlayableVersion(v: DiskVersion): boolean {
  return Boolean(v.repairable || (v.has_json && v.has_jar));
}

// diskRowFromVersion maps one discovered install into the shared shape. Rows
// the launcher cannot start yet stay representable (installed: false) so the
// instance library can list them as "needs repair" instead of hiding them.
export function diskRowFromVersion(v: DiskVersion): InstalledVersion {
  const fabric = v.id.match(/^fabric-loader-(.+)-([^-]+)$/);
  const forge = v.id.match(/^(.+)-forge-?(.+)$/);
  return {
    id: v.id,
    type: v.type || 'release',
    installed: isPlayableVersion(v),
    ...(v.game_dir ? { gameDir: v.game_dir } : {}),
    ...(v.inherits_from ? { inheritsFrom: v.inherits_from } : {}),
    ...(v.modpack_name ? { modpackName: v.modpack_name } : {}),
    ...(v.name ? { name: v.name } : {}),
    ...(v.repairable ? { repairable: true } : {}),
    ...(fabric ? { loaderType: 'fabric', loaderVersion: fabric[1] } : {}),
    ...(forge ? { loaderType: 'forge', loaderVersion: forge[2] } : {}),
  };
}

export function installedFromDisk(versions: DiskVersion[]): InstalledVersion[] {
  return versions.filter(isPlayableVersion).map(diskRowFromVersion);
}

// versionKey is the row identity shared by nicknames, selection and the
// backend last-launch map: [id, gameDir]. An empty dir is the legacy
// single-root key, which keeps pre-instance data readable.
export function versionKey(version: InstalledVersion): string {
  return rowKey(version.id, version.gameDir);
}

// rowKey is versionKey without requiring the whole InstalledVersion, so the
// backend row key can be rebuilt from a version id and a game root alone.
export function rowKey(id: string, gameDir?: string): string {
  return JSON.stringify([id, gameDir ?? '']);
}

// HandoffPayload mirrors the INTEROP-SPEC v1 handoff document delivered by
// the matchmaking client. It never carries credentials; SamuelClient joins
// with its own logged-in account.
export interface HandoffJoinTarget {
  host: string;
  port: number;
  game_version?: string;
}

export interface HandoffPlayer {
  username: string;
  uuid: string;
}

export interface HandoffPayload {
  version: number;
  handoff_id: string;
  nonce?: string;
  created_at?: string;
  expires_at: string;
  match: {
    match_id: string;
    group_id?: number;
    profile_uuid?: string;
    mode: string;
    map_name?: string;
    join_target: HandoffJoinTarget;
    players?: HandoffPlayer[];
  };
}
