// A page left open over an upgrade (plan "弱网", Rhodium architecture §2): it loads itself again for
// the new build as soon as it is served, at most twice for one build and never twice within 10 s
// (kumo, 2026-12-03: it waited for the tab to come back in front, and sat on the old build with
// 刷新 in the corner). Nothing holds it back but a write under way, a few seconds at most: what
// would be lost is saved first and drawn again in place (keepover.ts; kumo, 2026-12-07: it waited
// while anything was typed or open, and sat on the old build). The build is the HTML's first
// module script, whose name has its hash; the served one is read from the HTML each time the
// stream opens.
import { useSyncExternalStore } from "react";
import { posting, request } from "./api/client";
import { saveOver } from "./keepover";
import { opened } from "./stream";

/** When the page last loaded itself again, and for which build, as this tab keeps it; null for
 *  storage that cannot be used. */
export function lastReload(): { at: number; build: string | null; times?: number } | null {
  try {
    return { at: Number(sessionStorage.getItem("reloaded")), build: sessionStorage.getItem("reloadedFor"), times: Number(sessionStorage.getItem("reloadedTimes")) || 0 };
  } catch {
    return null;
  }
}
/** Stamps first, so storage that throws means no reload, not a loop. */
export function reload(build: string | null) {
  try {
    sessionStorage.setItem("reloaded", String(Date.now()));
    if (build) {
      const again = sessionStorage.getItem("reloadedFor") === build;
      sessionStorage.setItem("reloadedTimes", String(again ? (Number(sessionStorage.getItem("reloadedTimes")) || 0) + 1 : 1));
      sessionStorage.setItem("reloadedFor", build);
    }
  } catch {
    return;
  }
  location.reload();
}
/** Saves what is kept over a load (keepover.ts), then loads the page; files that could not be
 *  saved: only if press (刷新 pressed: the person's to choose). */
async function saveAndReload(build: string | null, press = false) {
  if ((await saveOver()) || press) reload(build);
}
/** Loads the page again unless it did within 10 s, for whatever reason. */
export function reloadAgain() {
  const last = lastReload();
  if (last && Date.now() - last.at >= 10_000) void saveAndReload(null);
}

/** Whether to load the page again now: mine and served, the entry scripts of this page's build and
 *  of the daemon's; writing, the writes under way, waited for no longer than WRITES since the
 *  served build was first seen (waited); not within 10 s of the last time, nor a third time for one
 *  build (one that did not take, a cache: once more; then 刷新 is left to you). */
export const RELOADS = 2;
export const WRITES = 5_000;
export function reloadNow(mine: string | null, served: string | null, writing: number, waited: number, last: { at: number; build: string | null; times?: number }, now: number): boolean {
  const times = last.build === served ? (last.times ?? 1) : 0;
  return mine !== null && served !== null && served !== mine && times < RELOADS && now - last.at >= 10_000 && (writing === 0 || waited >= WRITES);
}

/** The first module script an HTML loads. */
export const entryOf = (html: string) => /<script[^>]*type="module"[^>]*src="([^"]+)"/.exec(html)?.[1] ?? null;

const MINE = document.querySelector('script[type="module"][src]')?.getAttribute("src") ?? null;
let served: string | null = null;
const seen = new Set<() => void>();
const tell = () => seen.forEach((f) => f());

/** Whether the daemon serves another build than this page's, as last read (kept while the stream
 *  reopens, so the link dot does not flicker): the link dot offers 刷新. */
let stale = false;
export const useStale = () =>
  useSyncExternalStore(
    (f) => (seen.add(f), () => void seen.delete(f)),
    () => stale,
  );
/** 刷新 pressed: load the served build now. */
export const reloadServed = () => void saveAndReload(served, true);

/** When the served build was first seen other than mine; whether it is being saved for, or could
 *  not be (files that did not fit: then 刷新 is left to you). */
let since = 0;
let going = false;
let failedFor: string | null = null;
function mayReload() {
  const last = lastReload();
  if (!stale || served === null) return void (since = 0);
  const now = Date.now();
  since ||= now;
  if (!last || going || failedFor === served || !reloadNow(MINE, served, posting.count, now - since, last, now)) return;
  const build = served;
  going = true;
  void saveOver().then((ok) => {
    going = false;
    if (ok) reload(build);
    else failedFor = build;
  });
}

export function watchUpgrade() {
  addEventListener("vite:preloadError", reloadAgain);
  document.addEventListener("visibilitychange", mayReload);
  opened.add((node) => {
    if (node) return;
    served = null;
    void request("/", { cache: "no-cache" })
      .then((r) => (r.ok ? r.text() : ""))
      .then((html) => ((served = entryOf(html)), (stale = MINE !== null && served !== null && served !== MINE), tell(), mayReload()))
      .catch(() => {});
  });
  setInterval(mayReload, 1_000);
}
