// @vitest-environment happy-dom
import { act, createElement } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { ApiError } from "../src/api/client";
import type { UpdateState } from "../src/api/types.gen";
import { setCarried } from "../src/store";
import {
  beginUpgrade,
  cancelUpgradeIfLive,
  checkServerReady,
  isUpgrading,
  onChunkLoadFailure,
  resetUpgradeForTest,
  setReloadForTest,
  useUpgrading,
  waitReadyAndReload,
  watchUpgrade,
} from "../src/upgrade";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

beforeEach(() => {
  document.body.innerHTML = "";
  sessionStorage.clear();
  setCarried("link", null);
  setCarried("update", null);
  resetUpgradeForTest("/assets/index-old.js");
});

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  document.body.innerHTML = "";
  sessionStorage.clear();
  setCarried("link", null);
  setCarried("update", null);
  resetUpgradeForTest(null);
});

describe("in-SPA upgrade curtain and readiness-gated reload", () => {
  test("activates immediately on beginUpgrade, clears on synchronous live ApiError, and latches on restarting/starting", async () => {
    vi.stubGlobal("fetch", () => new Promise(() => {})); // keep poll waiting
    watchUpgrade();

    const seen: boolean[] = [];
    function Probe() {
      const u = useUpgrading();
      seen.push(u);
      return createElement("div", { "data-upgrading": String(u) });
    }
    const host = document.createElement("div");
    document.body.append(host);
    const root = createRoot(host);
    await act(async () => root.render(createElement(Probe)));
    expect(seen.at(-1)).toBe(false);

    // Server is live; user clicks Update -> curtain activates immediately.
    setCarried("link", { live: true, rtt: 12 });
    setCarried("update", { current: "v1.0.0", phase: "idle", available: true, source: true } satisfies UpdateState);
    await act(async () => beginUpgrade());
    expect(isUpgrading()).toBe(true);
    expect(host.firstElementChild?.getAttribute("data-upgrading")).toBe("true");

    // Synchronous validation/permission rejection (e.g. 403/409) while live lifts the curtain.
    await act(async () => cancelUpgradeIfLive(new ApiError(403, "forbidden", { error: "forbidden" })));
    expect(isUpgrading()).toBe(false);
    expect(host.firstElementChild?.getAttribute("data-upgrading")).toBe("false");

    // Carried update transitioning to "restarting" latches the curtain on.
    await act(async () => {
      setCarried("update", { current: "v1.0.0", latest: "v1.1.0", phase: "restarting", available: false, source: true } satisfies UpdateState);
    });
    expect(isUpgrading()).toBe(true);
    expect(host.firstElementChild?.getAttribute("data-upgrading")).toBe("true");

    act(() => root.unmount());
  });

  test("intercepts vite:preloadError while disconnected or starting without calling premature location.reload", () => {
    let reloads = 0;
    setReloadForTest(() => { reloads++; });
    vi.stubGlobal("fetch", () => new Promise(() => {}));
    watchUpgrade();

    setCarried("link", { live: false, rtt: null, starting: true });
    const ev = new CustomEvent("vite:preloadError", { cancelable: true });
    onChunkLoadFailure(ev);

    expect(ev.defaultPrevented).toBe(true);
    expect(reloads).toBe(0);
    expect(isUpgrading()).toBe(true);
  });

  test("readiness gate requires 2x health 200, non-starting HTML, and 200 JS bundle before saving state and reloading", async () => {
    let healthCount = 0;
    let docPhase: "starting-hdr" | "starting-meta" | "live" = "starting-hdr";
    let jsPhase: "503" | "html-fallback" | "js-ok" = "503";

    vi.stubGlobal("fetch", async (url: string) => {
      if (url === "/_ir/health") {
        healthCount++;
        // First attempt flaps: 1st 200, 2nd 503. Subsequent attempts return 200.
        if (healthCount === 2) {
          return new Response(JSON.stringify({ ok: false, starting: true }), { status: 503 });
        }
        return new Response(JSON.stringify({ ok: true }), { status: 200 });
      }
      if (url === "/") {
        if (docPhase === "starting-hdr") {
          return new Response("<!doctype html><html><body>starting</body></html>", {
            status: 200,
            headers: { "content-type": "text/html; charset=utf-8", "X-Iridium-Starting": "1" },
          });
        }
        if (docPhase === "starting-meta") {
          return new Response('<!doctype html><html><head><meta name="ir-starting" content="1"></head></html>', {
            status: 200,
            headers: { "content-type": "text/html; charset=utf-8" },
          });
        }
        return new Response('<!doctype html><html><head><script type="module" src="/assets/index-new.js"></script></head><body><div id="root"></div></body></html>', {
          status: 200,
          headers: { "content-type": "text/html; charset=utf-8" },
        });
      }
      if (url === "/assets/index-new.js") {
        if (jsPhase === "503") return new Response("starting", { status: 503 });
        if (jsPhase === "html-fallback") {
          return new Response("<!doctype html>", { status: 200, headers: { "content-type": "text/html" } });
        }
        return new Response("export {};", { status: 200, headers: { "content-type": "application/javascript" } });
      }
      return new Response("not found", { status: 404 });
    });

    // 1) Flapping health (200 then 503) -> not ready.
    expect((await checkServerReady(5)).ready).toBe(false);
    // 2) Health 200x2, but / has X-Iridium-Starting: 1 -> not ready.
    expect((await checkServerReady(5)).ready).toBe(false);
    // 3) / has <meta name="ir-starting" content="1"> -> not ready.
    docPhase = "starting-meta";
    expect((await checkServerReady(5)).ready).toBe(false);
    // 4) / is live HTML, but JS bundle returns 503 -> not ready.
    docPhase = "live";
    expect((await checkServerReady(5)).ready).toBe(false);
    // 5) JS bundle returns text/html fallback -> not ready.
    jsPhase = "html-fallback";
    expect((await checkServerReady(5)).ready).toBe(false);

    // 6) JS bundle returns 200 application/javascript -> waitReadyAndReload saves data-keep fields & reloads once!
    jsPhase = "js-ok";
    const field = document.createElement("textarea");
    field.dataset.keep = "composer:c-up";
    field.value = "in-flight draft";
    document.body.append(field);

    const reloadedFor: (string | null)[] = [];
    setReloadForTest(() => reloadedFor.push(sessionStorage.getItem("reloadedFor")));
    setCarried("link", { live: false, rtt: null, starting: true });
    beginUpgrade();
    const ok = await waitReadyAndReload({
      pollMs: 5,
      gapMs: 5,
    });
    expect(ok).toBe(true);
    expect(reloadedFor).toEqual(["/assets/index-new.js"]);
    expect(sessionStorage.getItem("ir:over")).toContain("in-flight draft");
  });
});
