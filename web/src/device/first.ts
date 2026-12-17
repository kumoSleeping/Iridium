// The first screen from this device (docs/plan.md "本机缓存"; kumo, 2026-11-23: the faces came
// late at each start of the app, the cache there but unused): the carried states the sidebar is
// drawn from, kept here as the stream brings them and put back before the first frame, so a start
// draws the rows with their faces at once (their versions known, the pictures the cache's), not
// after the stream's four round trips. The stream's own replace them as they come. The sessions
// ("list", "guilds") only while chats are kept (the 缓存 page); the faces' versions always.
//
// Kept in the device's database (store.ts "conf", key "first"), not localStorage (2026-12-18): the
// macOS WebKit keeps every localStorage write in its WAL till the app is opened again (it never
// checkpoints one while open), and this snapshot, megabytes rewritten every few seconds, grew one
// Mac's to 20 GB in two days. The database there checkpoints as any SQLite does.
import { getCarried, onCarried, setCarried } from "../store";
import { asked, db, done } from "./store";

/** Its key in the database's "conf" store. */
const KEY = "first";
/** Where it was kept before 2026-12-18: moved into the database at the next start, and let go. */
const LEGACY = "ir-first";
const CHATS = "ir-first-chats";
const FACES = ["faces", "avatars"];
const ROWS = ["list", "guilds", "noderows"];

/** Where the snapshot is kept, as JSON: the device's database; a test puts its own. */
export type Shelf = { get(): Promise<string | undefined>; put(raw: string): Promise<void>; drop(): Promise<void> };
const deviceShelf: Shelf = {
  async get() {
    const d = await db();
    if (!d) return undefined;
    const row = await asked(d.transaction("conf").objectStore("conf").get(KEY) as IDBRequest<{ raw?: unknown } | undefined>);
    return typeof row?.raw === "string" ? row.raw : undefined;
  },
  async put(raw) {
    const d = await db();
    if (!d) return;
    const t = d.transaction("conf", "readwrite");
    t.objectStore("conf").put({ key: KEY, raw });
    await done(t);
  },
  async drop() {
    const d = await db();
    if (!d) return;
    const t = d.transaction("conf", "readwrite");
    t.objectStore("conf").delete(KEY);
    await done(t);
  },
};
let shelf = deviceShelf;
/** The shelf used from now on (tests). */
export const setShelf = (s: Shelf) => void (shelf = s);

const chatsKept = () => {
  try {
    return localStorage.getItem(CHATS) !== "0";
  } catch {
    return false;
  }
};

/** What localStorage still has from before, taken out of it. */
function takeLegacy(): string | undefined {
  try {
    const raw = localStorage.getItem(LEGACY);
    if (raw !== null) localStorage.removeItem(LEGACY);
    return raw ?? undefined;
  } catch {
    return undefined;
  }
}

// The list and remote node rows as put back, till the stream's own take their place.
let restored: unknown;
let restoredNodeRows: unknown;
/** Whether the sessions' list is still this device's, not yet the server's: what reads a turn
 *  ending from it (unread, turns' ends, chats let go) waits for the server's. */
export const listFromDevice = () => restored !== undefined && getCarried("list") === restored;
/** Whether carried "noderows" is still this device's restored copy, not yet from the server stream. */
export const nodeRowsFromDevice = () => restoredNodeRows !== undefined && getCarried("noderows") === restoredNodeRows;

/** How long the first frame waits for the snapshot (main.tsx): read from the device's database in
 *  a few milliseconds; past this the page is drawn from the stream, and the snapshot put in as it
 *  comes for what the stream has not brought yet. */
export const RESTORE_WAIT = 150;

/** Puts back what was kept, before the page is first drawn; a state already there is left. */
export async function restore() {
  const legacy = takeLegacy();
  let raw: string | undefined;
  try {
    raw = await shelf.get();
  } catch {
    // Not readable (a private window, a broken database): drawn from the stream as before.
  }
  if (raw === undefined && legacy !== undefined) {
    raw = legacy;
    void shelf.put(legacy).catch(() => {});
  }
  if (raw === undefined || gone) return;
  try {
    const kept = JSON.parse(raw) as Record<string, unknown> | null;
    if (!kept) return;
    lastSaved ??= raw;
    for (const k of chatsKept() ? [...FACES, ...ROWS] : FACES) if (kept[k] !== undefined && getCarried(k) === undefined) setCarried(k, kept[k]);
    if (getCarried("list") === kept.list) restored = kept.list;
    if (getCarried("noderows") === kept.noderows) restoredNodeRows = kept.noderows;
  } catch {
    // A broken entry: drawn from the stream as before.
  }
}

/** How long to wait before persisting sidebar state (docs/plan.md "本机缓存": 2s after changes,
 *  and as the page hides or unloads). */
export const SAVE_DELAY = 2_000;
/** Sidebar rows truncate last.text to a single line: the stored preview is capped, so hundreds of
 *  sessions with long prompts are not kept whole. */
const MAX_LAST_TEXT = 200;

function slimList(list: unknown): unknown {
  if (!Array.isArray(list)) return list;
  let changed = false;
  const next: unknown[] = [];
  for (const item of list) {
    const s = item as { last?: { text?: unknown } } | null;
    if (s && typeof s === "object" && s.last && typeof s.last.text === "string" && s.last.text.length > MAX_LAST_TEXT) {
      changed = true;
      next.push({ ...s, last: { ...s.last, text: s.last.text.slice(0, MAX_LAST_TEXT) } });
    } else {
      next.push(item);
    }
  }
  return changed ? next : list;
}

function slimNodeRows(nr: unknown): unknown {
  if (!nr || typeof nr !== "object") return nr;
  const channels = (nr as { channels?: unknown }).channels;
  const slim = slimList(channels);
  return slim === channels ? nr : { ...(nr as Record<string, unknown>), channels: slim };
}

let due: ReturnType<typeof setTimeout> | undefined;
let lastSaved: string | undefined;
// Let go (forgetFirst): nothing written again till the page is loaded anew.
let gone = false;
export function flushFirst() {
  if (due !== undefined) {
    clearTimeout(due);
    due = undefined;
  }
  save();
}
function save() {
  due = undefined;
  if (gone) return;
  const out: Record<string, unknown> = {};
  for (const k of chatsKept() ? [...FACES, ...ROWS] : FACES) {
    const v = getCarried(k);
    if (v !== undefined) out[k] = k === "list" ? slimList(v) : k === "noderows" ? slimNodeRows(v) : v;
  }
  let raw: string;
  try {
    raw = JSON.stringify(out);
  } catch {
    return;
  }
  if (raw === lastSaved) return;
  lastSaved = raw;
  // Not written (the database full or closed): the next change writes it again; a start waits for the stream.
  void shelf.put(raw).catch(() => lastSaved === raw && (lastSaved = undefined));
}

/** Keeps them as they change: written 2s after (not at each of a turn's many), and as the
 *  page hides or unloads. */
export function watch() {
  const keys = new Set([...FACES, ...ROWS]);
  onCarried((k) => {
    if (keys.has(k) && due === undefined) due = setTimeout(save, SAVE_DELAY);
  });
  addEventListener("pagehide", () => due !== undefined && flushFirst());
  addEventListener("beforeunload", () => due !== undefined && flushFirst());
  document.addEventListener("visibilitychange", () => document.visibilityState === "hidden" && due !== undefined && flushFirst());
}

/** Whether the sessions are kept too (the 缓存 page's 在本机保存会话内容); off, they are let go. */
export function keepChats(on: boolean) {
  try {
    localStorage.setItem(CHATS, on ? "1" : "0");
  } catch {}
  save();
}

/** All of it let go (the login ended). */
export function forgetFirst() {
  gone = true;
  lastSaved = undefined;
  if (due !== undefined) clearTimeout(due), (due = undefined);
  takeLegacy();
  void shelf.drop().catch(() => {});
}
