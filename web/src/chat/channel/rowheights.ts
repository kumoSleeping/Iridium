// Per-channel persistent row height cache and remembered WorkLine step-row counts.
// Stored synchronously in memory using Map-backed true LRU order (avoiding JS integer-key
// Object.keys enumeration order thrash) and flushed with a trailing 2.5s idle debounce (+ pagehide)
// to IndexedDB confShelf ("rowh1", "workrows1") instead of localStorage, whose SQLite WAL macOS
// WebKit never checkpoints while a WebView stays open.
import { confShelf, takeLegacy, type Shelf } from "../../device/store";

const ROW_SHELF_KEY = "rowh1";
const LEGACY_ROW_KEY = "ir:rowh1";
export const ROW_CHANNELS = 64;
export const ROW_PER_CHANNEL = 200;

const WORK_SHELF_KEY = "workrows1";
const LEGACY_WORK_KEY = "ir:workrows1";
export const WORK_MAX = 256;

const FLUSH_IDLE_MS = 2_500;

export type ChannelRowHeights = {
  w: number;
  layout: string;
  at: number;
  rows: Record<string, [number, string]>;
};

type InternalChannelRows = {
  w: number;
  layout: string;
  at: number;
  rows: Map<string, [number, string]>;
};

let rowShelf: Shelf = confShelf(ROW_SHELF_KEY);
let workShelf: Shelf = confShelf(WORK_SHELF_KEY);

let rowStore: Map<string, InternalChannelRows> | null = null;
let workStore: Map<string, [number, number]> | null = null;
let rowTimer: ReturnType<typeof setTimeout> | undefined;
let workTimer: ReturnType<typeof setTimeout> | undefined;
let loadingPromise: Promise<void> | null = null;

function parseRowsRaw(raw: string | undefined): Map<string, InternalChannelRows> {
  const out = new Map<string, InternalChannelRows>();
  if (!raw) return out;
  try {
    const parsed = JSON.parse(raw) as unknown;
    if (!parsed || typeof parsed !== "object") return out;
    const entries: [string, unknown][] = Array.isArray(parsed)
      ? parsed.filter((x): x is [string, unknown] => Array.isArray(x) && typeof x[0] === "string")
      : Object.entries(parsed as Record<string, unknown>);
    for (const [id, v] of entries) {
      if (!v || typeof v !== "object") continue;
      const r = v as { w?: unknown; layout?: unknown; at?: unknown; rows?: unknown };
      if (typeof r.w !== "number" || !(r.w > 0) || typeof r.layout !== "string" || !r.rows || typeof r.rows !== "object") continue;
      const rows = new Map<string, [number, string]>();
      const rowEntries: [string, unknown][] = Array.isArray(r.rows)
        ? r.rows.filter((x): x is [string, unknown] => Array.isArray(x) && typeof x[0] === "string")
        : Object.entries(r.rows as Record<string, unknown>);
      for (const [k, pair] of rowEntries) {
        if (Array.isArray(pair) && typeof pair[0] === "number" && pair[0] > 0 && typeof pair[1] === "string") {
          rows.delete(k);
          rows.set(k, [pair[0], pair[1]]);
        }
      }
      while (rows.size > ROW_PER_CHANNEL) {
        const oldest = rows.keys().next().value;
        if (oldest === undefined) break;
        rows.delete(oldest);
      }
      out.set(id, { w: r.w, layout: r.layout, at: typeof r.at === "number" ? r.at : 0, rows });
    }
  } catch {
    return new Map();
  }
  return out;
}

function parseWorkRaw(raw: string | undefined): Map<string, [number, number]> {
  const out = new Map<string, [number, number]>();
  if (!raw) return out;
  try {
    const parsed = JSON.parse(raw) as unknown;
    if (!parsed || typeof parsed !== "object") return out;
    const entries: [string, unknown][] = Array.isArray(parsed)
      ? parsed.filter((x): x is [string, unknown] => Array.isArray(x) && typeof x[0] === "string")
      : Object.entries(parsed as Record<string, unknown>);
    for (const [k, v] of entries) {
      if (Array.isArray(v) && typeof v[0] === "number" && v[0] >= 0 && typeof v[1] === "number") {
        out.delete(k);
        out.set(k, [v[0], v[1]]);
      }
    }
    while (out.size > WORK_MAX) {
      const oldest = out.keys().next().value;
      if (oldest === undefined) break;
      out.delete(oldest);
    }
  } catch {
    return new Map();
  }
  return out;
}

function serializeRows(store: Map<string, InternalChannelRows>): string {
  // Persist as ordered [channel, {w, layout, at, rows: [[key, [h, sig]], ...]}] pairs so exact Map
  // LRU order survives reloads even for integer message-sequence keys ("1", "2", ...).
  const sorted = [...store.entries()].sort((a, b) => (a[1].at ?? 0) - (b[1].at ?? 0));
  const keep = sorted.slice(-ROW_CHANNELS);
  if (store.size > ROW_CHANNELS) {
    const keepIds = new Set(keep.map(([id]) => id));
    for (const id of [...store.keys()]) if (!keepIds.has(id)) store.delete(id);
  }
  return JSON.stringify(
    keep.map(([id, rec]) => [
      id,
      { w: rec.w, layout: rec.layout, at: rec.at, rows: [...rec.rows.entries()] },
    ]),
  );
}

function serializeWork(store: Map<string, [number, number]>): string {
  while (store.size > WORK_MAX) {
    const oldest = store.keys().next().value;
    if (oldest === undefined) break;
    store.delete(oldest);
  }
  return JSON.stringify([...store.entries()]);
}

function ensureStores(): { rows: Map<string, InternalChannelRows>; work: Map<string, [number, number]> } {
  if (!rowStore) {
    const legacy = takeLegacy(LEGACY_ROW_KEY);
    rowStore = parseRowsRaw(legacy);
    if (legacy !== undefined) void rowShelf.put(serializeRows(rowStore)).catch(() => {});
  }
  if (!workStore) {
    const legacy = takeLegacy(LEGACY_WORK_KEY);
    workStore = parseWorkRaw(legacy);
    if (legacy !== undefined) void workShelf.put(serializeWork(workStore)).catch(() => {});
  }
  return { rows: rowStore, work: workStore };
}

/** Loads persisted row heights and WorkLine counts from confShelf (main.tsx before first frame),
 *  migrating and deleting any legacy localStorage ir:rowh1 / ir:workrows1 entries once. */
export function loadRowHeights(): Promise<void> {
  loadingPromise ??= (async () => {
    const rFrom = rowShelf;
    const wFrom = workShelf;
    const legacyRows = takeLegacy(LEGACY_ROW_KEY);
    const legacyWork = takeLegacy(LEGACY_WORK_KEY);
    const [rawRows, rawWork] = await Promise.all([
      rFrom.get().catch(() => undefined),
      wFrom.get().catch(() => undefined),
    ]);
    if (rFrom !== rowShelf || wFrom !== workShelf) return;

    const loadedRows = parseRowsRaw(rawRows ?? legacyRows);
    if (rawRows === undefined && legacyRows !== undefined) {
      void rFrom.put(serializeRows(loadedRows)).catch(() => {});
    }
    if (!rowStore) {
      rowStore = loadedRows;
    } else {
      for (const [id, rec] of loadedRows) {
        if (!rowStore.has(id)) rowStore.set(id, rec);
      }
    }

    const loadedWork = parseWorkRaw(rawWork ?? legacyWork);
    if (rawWork === undefined && legacyWork !== undefined) {
      void wFrom.put(serializeWork(loadedWork)).catch(() => {});
    }
    if (!workStore) {
      workStore = loadedWork;
    } else {
      for (const [k, v] of loadedWork) {
        if (!workStore.has(k)) workStore.set(k, v);
      }
    }
  })();
  return loadingPromise;
}

/** Swaps the backing confShelf instances (for tests). */
export function setRowHeightsShelves(rows: Shelf, work: Shelf): void {
  resetRowHeights();
  rowShelf = rows;
  workShelf = work;
}

export function flushRowHeights(): void {
  if (rowTimer !== undefined) {
    clearTimeout(rowTimer);
    rowTimer = undefined;
    if (rowStore) void rowShelf.put(serializeRows(rowStore)).catch(() => {});
  }
  if (workTimer !== undefined) {
    clearTimeout(workTimer);
    workTimer = undefined;
    if (workStore) void workShelf.put(serializeWork(workStore)).catch(() => {});
  }
}

function scheduleRowFlush() {
  if (rowTimer !== undefined) clearTimeout(rowTimer);
  rowTimer = setTimeout(() => {
    rowTimer = undefined;
    if (rowStore) void rowShelf.put(serializeRows(rowStore)).catch(() => {});
  }, FLUSH_IDLE_MS);
}

function scheduleWorkFlush() {
  if (workTimer !== undefined) clearTimeout(workTimer);
  workTimer = setTimeout(() => {
    workTimer = undefined;
    if (workStore) void workShelf.put(serializeWork(workStore)).catch(() => {});
  }, FLUSH_IDLE_MS);
}

/** Returns persisted row heights for channel if layout matches; undefined otherwise. */
export function persistedRowHeights(channel: string, layout: string): ChannelRowHeights | undefined {
  if (!channel) return undefined;
  const { rows } = ensureStores();
  const hit = rows.get(channel);
  if (!hit || hit.layout !== layout || !(hit.w > 0)) return undefined;
  return {
    w: hit.w,
    layout: hit.layout,
    at: hit.at,
    rows: Object.fromEntries(hit.rows),
  };
}

/** Records a measured row height for channel under its width, layout key, and content signature. */
export function rememberRowHeight(channel: string, layout: string, w: number, key: string, h: number, sig: string): void {
  if (!channel || !(w > 0) || !(h > 0)) return;
  const { rows } = ensureStores();
  let rec = rows.get(channel);
  const rw = Math.round(w * 100) / 100;
  const rh = Math.round(h * 100) / 100;
  if (!rec || rec.layout !== layout || Math.abs(rec.w - rw) > 0.5) {
    rec = { w: rw, layout, at: Date.now(), rows: new Map() };
  }
  const prev = rec.rows.get(key);
  if (prev && Math.abs(prev[0] - rh) < 0.02 && prev[1] === sig) {
    // Still refresh LRU position so active visible rows are never evicted ahead of old offscreen rows.
    rec.rows.delete(key);
    rec.rows.set(key, prev);
    rows.delete(channel);
    rows.set(channel, rec);
    return;
  }
  rec.rows.delete(key);
  rec.rows.set(key, [rh, sig]);
  rec.at = Date.now();
  while (rec.rows.size > ROW_PER_CHANNEL) {
    const oldest = rec.rows.keys().next().value;
    if (oldest === undefined) break;
    rec.rows.delete(oldest);
  }
  rows.delete(channel);
  rows.set(channel, rec);
  while (rows.size > ROW_CHANNELS) {
    const oldestCh = rows.keys().next().value;
    if (oldestCh === undefined) break;
    rows.delete(oldestCh);
  }
  scheduleRowFlush();
}

/** Drops keys no longer in the channel's row list. */
export function pruneRowHeights(channel: string, keep: ReadonlySet<string>): void {
  if (!channel || !rowStore) return;
  const rec = rowStore.get(channel);
  if (!rec) return;
  let dirty = false;
  for (const k of [...rec.rows.keys()]) {
    if (!keep.has(k)) {
      rec.rows.delete(k);
      dirty = true;
    }
  }
  if (dirty) scheduleRowFlush();
}

/** Returns the remembered rendered step-row count (tools + thinking) for a WorkLine, if known. */
export function rememberedWorkRows(channel: string, n: number | string): number | undefined {
  const { work } = ensureStores();
  const k = `${channel} ${n}`;
  const hit = work.get(k);
  if (!hit) return undefined;
  work.delete(k);
  work.set(k, hit);
  return hit[0];
}

/** Records the exact rendered step-row count (tools + thinking) for a WorkLine. */
export function rememberWorkRows(channel: string, n: number | string, count: number): void {
  if (!channel || !Number.isInteger(count) || count < 0) return;
  const k = `${channel} ${n}`;
  const { work } = ensureStores();
  const prev = work.get(k);
  if (prev && prev[0] === count) {
    work.delete(k);
    work.set(k, prev);
    return;
  }
  work.delete(k);
  work.set(k, [count, Date.now()]);
  while (work.size > WORK_MAX) {
    const oldest = work.keys().next().value;
    if (oldest === undefined) break;
    work.delete(oldest);
  }
  scheduleWorkFlush();
}

/** Resets in-memory caches (for tests). */
export function resetRowHeights(): void {
  if (rowTimer !== undefined) clearTimeout(rowTimer);
  if (workTimer !== undefined) clearTimeout(workTimer);
  rowTimer = undefined;
  workTimer = undefined;
  rowStore = null;
  workStore = null;
  loadingPromise = null;
}

if (typeof window !== "undefined") {
  window.addEventListener("pagehide", flushRowHeights);
}
