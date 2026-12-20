// Host-owned shell snapshot shared by both peer game workspaces.
export type GameId = 'minecraft' | 'rw';
export type MinecraftProvider = 'armorial' | 'microsoft';

export interface GameOperation {
  id: string;
  game_id: GameId;
  kind: string;
  state: string;
  target?: string;
  progress?: number | null;
  message?: string;
}

export interface GameSnapshot {
  id: GameId;
  available: boolean;
  installed: boolean;
  compatible?: boolean;
  running: boolean;
  version?: string;
  directory?: string;
  issue?: string;
  selected_profile?: string;
  operation?: GameOperation | null;
}

export interface MicrosoftAccount {
  id: string;
  uuid: string;
  username: string;
}

export interface AccountSnapshot {
  signed_in: boolean;
  subject?: string;
  cleanup_error?: string;
  microsoft?: MicrosoftAccount | null;
}

export interface ShellSnapshot {
  active_game?: GameId | '';
  minecraft_provider: MinecraftProvider;
  microsoft_available: boolean;
  games: GameSnapshot[];
  account: AccountSnapshot;
}

export function findGame(shell: ShellSnapshot | null, id: GameId): GameSnapshot | undefined {
  return shell?.games.find(game => game.id === id);
}

export function shortSubject(subject?: string): string {
  if (!subject) return '';
  return subject.length > 10 ? `${subject.slice(0, 8)}…` : subject;
}
