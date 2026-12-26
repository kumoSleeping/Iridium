// The one secret on screen: a new panel's invite link or a Bot's TOKEN, shown once to the panel
// that made or allowed it (the token never reaches an agent). Kept in memory only, till
// its card closes or its page is left; an invite drawn by src/secret.tsx where it was allowed (at:
// the session whose card allowed it), a TOKEN by the Bot's page (manage.tsx BotJoin).
import { useSyncExternalStore } from "react";
import type { Invite } from "./api/types.gen";

/** token: the TOKEN of the Bot bot (App.id). */
type Shown = ({ invite: Invite } | { bot: string; token: string }) & { at: string };
export type Secret = Shown & { key: number };

let current: Secret | null = null;
const subs = new Set<() => void>();

let n = 0;

export function showSecret(s: Shown | null) {
  current = s && { ...s, key: ++n };
  subs.forEach((f) => f());
}

/** The secret on screen now, outside a draw. */
export const secretNow = () => current;

export const useSecret = () =>
  useSyncExternalStore(
    (f) => (subs.add(f), () => void subs.delete(f)),
    () => current,
  );
