// A page left open over an upgrade (plan "弱网", Rhodium architecture §2): it loads itself again for
// the new build as soon as it is served, at most twice for one build and never twice within 10 s
// (kumo, 2026-12-03: it waited for the tab to come back in front, and sat on the old build with
// 刷新 in the corner). Nothing holds it back but a write under way, a few seconds at most: what
// would be lost is saved first and drawn again in place (keepover.ts; kumo, 2026-12-07: it waited
// while anything was typed or open, and sat on the old build). When an update is started or the
// daemon restarts, an in-SPA upgrade curtain covers the live DOM immediately and waits until the
// new server's health, HTML shell, and entry JS bundle are all ready before reloading atomically.
import { useSyncExternalStore } from "react";
import { ApiError, posting, request } from "./api/client";
import type { UpdateState } from "./api/types.gen";
import { saveOver } from "./keepover";
import { getCarried, onCarried, type Link } from "./store";
import { opened } from "./stream";

/** Swappable reload sink for unit tests. */
let reloadPage: () => void = () => location.reload();
export function setReloadForTest(fn?: () => void) {
  reloadPage = fn ?? (() => location.reload());
}

/** When the page last loaded itself again, and for which build, as this tab keeps it; null for
 *  storage that cannot be used. */
export function lastReload(): { at: number; build: string | null; times?: number } | null {
  try {
    return { at: Number(sessionStorage.getItem("reloaded")), build: sessionStorage.getItem("reloadedFor"), times: Number(sessionStorage.getItem("reloadedTimes")) || 0 };
  } catch {
    return null;
  }
}
/** Stamps first, so storage that throws means no reload unless force (explicit upgrade completion). */
export function reload(build: string | null, force = false) {
  try {
    sessionStorage.setItem("reloaded", String(Date.now()));
    if (build) {
      const again = sessionStorage.getItem("reloadedFor") === build;
      sessionStorage.setItem("reloadedTimes", String(again ? (Number(sessionStorage.getItem("reloadedTimes")) || 0) + 1 : 1));
      sessionStorage.setItem("reloadedFor", build);
    }
  } catch {
    if (!force) return;
  }
  reloadPage();
}
/** Saves what is kept over a load (keepover.ts), then loads the page; files that could not be
 *  saved: only if press (刷新 pressed: the person's to choose). */
async function saveAndReload(build: string | null, press = false) {
  if ((await saveOver()) || press) reload(build, press);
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

const readMine = () => (typeof document !== "undefined" ? document.querySelector('script[type="module"][src]')?.getAttribute("src") ?? null : null);
let MINE: string | null = readMine();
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
    () => false,
  );
/** 刷新 pressed: load the served build now. */
export const reloadServed = () => void saveAndReload(served, true);

// In-SPA full-screen upgrade curtain state.
let manualUpgrading = false;
let curtainLatched = false;
let sawDown = false;
let sawRestartPhase = false;
let startedVersion: string | null = null;
let waitingPromise: Promise<boolean> | null = null;
let watchStop: (() => void) | null = null;

const isRestartPhase = (phase?: string) => phase === "restarting" || phase === "applying";

/** Whether the full-screen upgrade curtain is active right now. */
export const isUpgrading = () => manualUpgrading || curtainLatched;

/** Reactive upgrade curtain state for App. */
export const useUpgrading = () =>
  useSyncExternalStore(
    (f) => (seen.add(f), () => void seen.delete(f)),
    isUpgrading,
    () => false,
  );

/** Whether chunk/preload failures must hold off immediate location.reload() and wait for readiness. */
export function shouldHoldChunkReload(): boolean {
  const link = getCarried<Link>("link");
  return isUpgrading() || link?.live === false || !!link?.starting;
}

/** Called right as the user triggers POST /v1/internal/update so the upgrade curtain shows at once. */
export function beginUpgrade() {
  const was = isUpgrading();
  manualUpgrading = true;
  startedVersion = getCarried<UpdateState>("update")?.current ?? null;
  if (!was) tell();
  void waitReadyAndReload();
}

/** Clears the upgrade curtain when an update request was synchronously rejected while still live. */
export function cancelUpgrade() {
  const was = isUpgrading();
  manualUpgrading = false;
  const link = getCarried<Link>("link");
  const upd = getCarried<UpdateState>("update");
  if (!link?.starting && !isRestartPhase(upd?.phase)) {
    curtainLatched = false;
    sawDown = false;
    sawRestartPhase = false;
  }
  if (was !== isUpgrading()) tell();
}

/** Clears a manual beginUpgrade() only if the daemon rejected the update while still live and not restarting. */
export function cancelUpgradeIfLive(err?: unknown) {
  const link = getCarried<Link>("link");
  const upd = getCarried<UpdateState>("update");
  if (link?.starting || isRestartPhase(upd?.phase)) return;
  if (err instanceof ApiError && (err.status < 500 || (err.body && typeof err.body === "object" && "error" in err.body))) {
    cancelUpgrade();
    return;
  }
  if (link?.live === true) cancelUpgrade();
}

/** Intercepts vite:preloadError and lazy part() failures during upgrades or disconnects. */
export function onChunkLoadFailure(e?: Event) {
  if (shouldHoldChunkReload()) {
    e?.preventDefault();
    const was = isUpgrading();
    curtainLatched = true;
    sawDown = true;
    if (!was) tell();
    void waitReadyAndReload();
    return;
  }
  reloadAgain();
}

const wait = (ms: number) => new Promise<void>((r) => setTimeout(r, ms));

const isStartingHTML = (res: Response, html: string) =>
  !!res.headers.get("X-Iridium-Starting") || /<meta[^>]*name=["']ir-starting["']/i.test(html);

const isJSContentType = (ct: string | null) => !!ct && /(javascript|ecmascript)\b/i.test(ct);

async function probeNoStore(url: string, init?: RequestInit, timeoutMs = 4_000): Promise<Response> {
  const ac = new AbortController();
  const timer = setTimeout(() => ac.abort(), timeoutMs);
  try {
    return await fetch(url, { cache: "no-store", credentials: "same-origin", ...init, signal: ac.signal });
  } finally {
    clearTimeout(timer);
  }
}

/** Verifies that the new daemon is stable and its HTML shell + entry JS bundle are servable:
 *  1) GET /_ir/health returns 200 twice ~gapMs apart;
 *  2) GET / returns 200 without X-Iridium-Starting (and not starting.html) and extracts nextEntry;
 *  3) If nextEntry is present, HEAD (or GET) nextEntry returns 200 with a JS content-type. */
export async function checkServerReady(gapMs = 350): Promise<{ ready: boolean; nextEntry: string | null }> {
  try {
    const h1 = await probeNoStore("/_ir/health");
    if (h1.status !== 200) {
      sawDown = true;
      return { ready: false, nextEntry: null };
    }
    if (gapMs > 0) await wait(gapMs);
    const h2 = await probeNoStore("/_ir/health");
    if (h2.status !== 200) {
      sawDown = true;
      return { ready: false, nextEntry: null };
    }
    const doc = await probeNoStore("/", { headers: { Accept: "text/html" } });
    if (doc.status !== 200) {
      sawDown = true;
      return { ready: false, nextEntry: null };
    }
    const html = await doc.text();
    if (isStartingHTML(doc, html)) {
      sawDown = true;
      return { ready: false, nextEntry: null };
    }
    const nextEntry = entryOf(html);
    if (nextEntry) {
      let asset = await probeNoStore(nextEntry, { method: "HEAD" });
      if (asset.status === 405) asset = await probeNoStore(nextEntry, { method: "GET" });
      if (asset.status !== 200 || !isJSContentType(asset.headers.get("content-type"))) {
        return { ready: false, nextEntry: null };
      }
    }
    return { ready: true, nextEntry };
  } catch {
    sawDown = true;
    return { ready: false, nextEntry: null };
  }
}

function restartCyclePassed(nextEntry: string | null): boolean {
  if (sawDown) return true;
  if (MINE !== null && nextEntry !== null && nextEntry !== MINE) return true;
  const upd = getCarried<UpdateState>("update");
  if (sawRestartPhase && upd?.phase === "idle" && (!startedVersion || upd.current !== startedVersion)) return true;
  if (MINE === null && !manualUpgrading && !sawRestartPhase) return true;
  return false;
}

let waitingOpts: { pollMs: number; gapMs: number; doReload: (build: string | null) => void } | null = null;

/** Polls until the upgraded daemon passes checkServerReady, saves page state, and reloads atomically. */
export function waitReadyAndReload(opts?: { pollMs?: number; gapMs?: number; doReload?: (build: string | null) => void }): Promise<boolean> {
  if (opts || !waitingOpts) {
    waitingOpts = {
      pollMs: opts?.pollMs ?? waitingOpts?.pollMs ?? 450,
      gapMs: opts?.gapMs ?? waitingOpts?.gapMs ?? 350,
      doReload: opts?.doReload ?? waitingOpts?.doReload ?? ((build: string | null) => reload(build, true)),
    };
  }
  if (waitingPromise) return waitingPromise;
  waitingPromise = (async () => {
    try {
      while (isUpgrading()) {
        const cur = waitingOpts!;
        const link = getCarried<Link>("link");
        if (link?.live === false || link?.starting) sawDown = true;
        const { ready, nextEntry } = await checkServerReady(cur.gapMs);
        if (!isUpgrading()) return false;
        if (ready && restartCyclePassed(nextEntry)) {
          await saveOver().catch(() => false);
          if (!isUpgrading()) return false;
          cur.doReload(nextEntry);
          return true;
        }
        await wait(cur.pollMs);
      }
      return false;
    } finally {
      waitingPromise = null;
      waitingOpts = null;
    }
  })();
  return waitingPromise;
}

function syncCarriedUpgrade() {
  const link = getCarried<Link>("link");
  const upd = getCarried<UpdateState>("update");
  const was = isUpgrading();
  if (isRestartPhase(upd?.phase)) {
    curtainLatched = true;
    sawRestartPhase = true;
    if (startedVersion === null && upd?.current) startedVersion = upd.current;
  }
  if (link?.starting) {
    curtainLatched = true;
    sawDown = true;
  }
  if (isUpgrading() && link?.live === false) {
    sawDown = true;
  }
  // If a manual download failed before any restart began while the stream is still live, lift the curtain.
  if (manualUpgrading && !curtainLatched && upd?.phase === "failed" && link?.live === true && !link.starting) {
    manualUpgrading = false;
  }
  const now = isUpgrading();
  if (was !== now) tell();
  if (now) void waitReadyAndReload();
}

/** Resets module state (for Vitest unit tests). */
export function resetUpgradeForTest(mineOverride?: string | null) {
  watchStop?.();
  watchStop = null;
  manualUpgrading = false;
  curtainLatched = false;
  sawDown = false;
  sawRestartPhase = false;
  startedVersion = null;
  waitingPromise = null;
  waitingOpts = null;
  stale = false;
  served = null;
  since = 0;
  going = false;
  failedFor = null;
  MINE = mineOverride === undefined ? readMine() : mineOverride;
  reloadPage = () => location.reload();
  tell();
}

/** When the served build was first seen other than mine; whether it is being saved for, or could
 *  not be (files that did not fit: then 刷新 is left to you). */
let since = 0;
let going = false;
let failedFor: string | null = null;
function mayReload() {
  if (isUpgrading()) return;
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
  watchStop?.();
  const stopCarried = onCarried((key) => {
    if (key === "update" || key === "link") syncCarriedUpgrade();
  });
  watchStop = () => {
    stopCarried();
    removeEventListener("vite:preloadError", onChunkLoadFailure);
    document.removeEventListener("visibilitychange", mayReload);
  };
  syncCarriedUpgrade();
  addEventListener("vite:preloadError", onChunkLoadFailure);
  document.addEventListener("visibilitychange", mayReload);
  opened.add((node) => {
    if (node) return;
    served = null;
    void request("/", { cache: "no-cache" })
      .then((r) => (r.ok && !r.headers.get("X-Iridium-Starting") ? r.text() : ""))
      .then((html) => {
        if (!html || /<meta[^>]*name=["']ir-starting["']/i.test(html)) return;
        served = entryOf(html);
        stale = MINE !== null && served !== null && served !== MINE;
        tell();
        mayReload();
      })
      .catch(() => {});
  });
  setInterval(mayReload, 1_000);
}
