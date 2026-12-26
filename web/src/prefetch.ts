// Fetching ahead: once the page is idle, the files of the later parts (the chat, the
// settings, the jump box…) the first screen did not load, one at a time at low priority, as the HTML's
// <meta name="later"> lists them (vite.config.ts); then their code runs from the cache (app.tsx). Nothing while the browser saves data.
import type { QueryClient } from "@tanstack/react-query";
import { lazy, useEffect, useRef, type ComponentType } from "react";
import { ApiError, queryClient, request } from "./api/client";
import { mayPrefetch } from "./chats";

let idle: Promise<void> | undefined;
/** Resolves once the page has loaded, no answer is out and the browser is idle. */
export const settled = () =>
  (idle ??= new Promise<void>((resolve) => {
    const look = () => {
      if (typeof document === "undefined") return; // a test's page gone
      if (document.readyState !== "complete" || queryClient.isFetching()) return void setTimeout(look, 200);
      if (typeof requestIdleCallback === "function") requestIdleCallback(() => resolve(), { timeout: 2_000 });
      else setTimeout(resolve, 200);
    };
    look();
  }));

/** Fetches the later files into the browser's cache; says whether every one came. */
export async function prefetch(): Promise<boolean> {
  const files = document.querySelector<HTMLMetaElement>('meta[name="later"]')?.content.split(" ").filter(Boolean) ?? [];
  await settled();
  let all = true;
  for (const f of files) {
    while (queryClient.isFetching()) await new Promise((r) => setTimeout(r, 500));
    if (!mayPrefetch()) return false;
    // Opening a chat already imports part of this list. WebKit may fetch
    // these modules again when requested a second time through fetch().
    const url = new URL(f, document.baseURI).href;
    const loaded = performance.getEntriesByName?.(url, "resource") as PerformanceResourceTiming[] | undefined;
    if (loaded?.some((r) => r.responseStatus === 200 || (!r.responseStatus && r.decodedBodySize > 0))) continue;
    const came = await request(f, { priority: "low" } as RequestInit)
      .then(async (r) => (await r.blob(), r.ok))
      .catch(() => false);
    all &&= came;
  }
  return all;
}

/** Whether key was answered so lately that a page merely open need not ask it again (kumo,
 *  2026-12-23: each channel opened asked every linked Iridium for all it shares anew); a refusal is
 *  an answer, a computer away (409) or a failure is none. A key pointed at or pressed goes by the
 *  query's own time instead. */
export function lately(qc: QueryClient, key: readonly unknown[]): boolean {
  const s = qc.getQueryState(key);
  if (!s) return false;
  const refused = s.error instanceof ApiError && [403, 404, 422].includes(s.error.status);
  const at = s.status === "error" ? (refused ? s.errorUpdatedAt : 0) : s.isInvalidated ? 0 : s.dataUpdatedAt;
  return Date.now() - at < 10 * 60_000;
}

/** The props of a key that opens a popup or a page: what it will draw fetched ahead
 *  (docs/前端设计规范.md "弹窗、页面打开时就是完整的") as the key is pointed at, pressed or
 *  focused. get starts the fetches (prefetchQuery: nothing again while what it has is fresh). */
export const ahead = (get: () => void) => ({ onPointerEnter: get, onPointerDown: get, onFocus: get });

/** ahead, and once the page is idle after the key is drawn (a card's keys as the card opens).
 *  deps: when to again. */
export function useAhead(get: (() => void) | undefined, deps: unknown[]) {
  const now = useRef(get);
  now.current = get;
  useEffect(() => {
    if (!now.current) return;
    let on = true;
    let id = 0;
    void settled().then(() => {
      if (!on) return;
      const run = () => on && now.current?.();
      id = typeof requestIdleCallback === "function" ? requestIdleCallback(run, { timeout: 1_000 }) : window.setTimeout(run, 100);
    });
    return () => {
      on = false;
      if (typeof cancelIdleCallback === "function") cancelIdleCallback(id);
      else clearTimeout(id);
    };
  }, deps);
  return get ? ahead(() => now.current?.()) : {};
}

/** A part of the page loaded as it is first drawn (React.lazy), whose code may be asked for ahead
 *  (lazy.ahead(): idle, a key pointed at): once come, it is drawn at once, in a popup's first frame,
 *  not its Suspense fallback first. ahead starts React's own load of it (its _init; React 19.3). */
export function lazyAhead<T extends ComponentType<any>>(load: () => Promise<T>) {
  const part = lazy(() => load().then((c) => ({ default: c })));
  const inner = part as unknown as { _init: (p: unknown) => unknown; _payload: unknown };
  const ahead = () => {
    try {
      inner._init(inner._payload);
    } catch {
      // Not come yet: it is on its way.
    }
  };
  return Object.assign(part, { ahead });
}
