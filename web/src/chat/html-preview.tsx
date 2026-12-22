import { lostText, type Lost, lostWhy } from "./files";
import { FileX2 } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { cn, Spinner } from "../ui";

/** An embedded document's least height, and the height of one not yet measured. Its most is
 *  CSS's (min(80dvh, 56rem)); above that it scrolls in its frame. */
export const EMBED_MIN = 120;
const EMBED_FIRST = 240;
const KEEP = 256;

/** The heights embedded documents told, by preview URL (the file and its version): one drawn again
 *  (back to its channel, its row drawn anew) is at its height from the first frame. */
const heights = new Map<string, number>();

export function rememberedHeight(url: string): number | undefined {
  return heights.get(url);
}

function remember(url: string, h: number) {
  heights.delete(url);
  heights.set(url, h);
  if (heights.size > KEEP) heights.delete(heights.keys().next().value!);
}

/** The height a message tells, if it is the reporter's (internal/files/serve.go heightReporter)
 *  in this frame: from another window (another embed, the page itself) it is nothing. */
export function embedHeight(e: MessageEvent, frame: HTMLIFrameElement | null): number | undefined {
  if (!frame || !e.source || e.source !== frame.contentWindow) return undefined;
  const d: unknown = e.data;
  if (!d || typeof d !== "object" || (d as { type?: unknown }).type !== "ir-embed-height") return undefined;
  const h = (d as { h?: unknown }).h;
  if (typeof h !== "number" || !Number.isFinite(h) || h < 0) return undefined;
  return Math.min(Math.max(EMBED_MIN, Math.ceil(h)), 1 << 16);
}

/** Match the server's CSP sandbox. Give the document its own origin and no parent privileges.
 *  A message's file (…/files/<ref>) is asked for its info as the frame loads: one not there
 *  (gone, its reference no longer known) says so in a small box, not the frame's error.
 *  embed (in a message): as tall as its document says, gliding as that changes; until it has
 *  loaded, a quiet box of the height it last had, which it fades in over. */
export function HTMLPreview({ url, name, embed }: { url: string; name: string; embed?: boolean }) {
  const source = new URL(url, window.location.origin);
  source.searchParams.set("preview", "html");
  const info = /\/files\/[^/]+$/.test(source.pathname) ? `${source.pathname}/info` : "";
  const [lost, setLost] = useState<Lost>();
  useEffect(() => {
    if (!info) return;
    const stop = new AbortController();
    void fetch(info, { cache: "no-store", signal: stop.signal }).then(
      (r) => {
        if (r.ok) return void r.body?.cancel();
        void lostWhy(r).then(setLost);
      },
      () => stop.signal.aborted || setLost("away"),
    );
    return () => stop.abort();
  }, [info]);
  if (embed) source.searchParams.set("embed", "");
  const src = source.pathname + source.search;
  const frame = useRef<HTMLIFrameElement>(null);
  const [height, setHeight] = useState(() => (embed && rememberedHeight(url)) || EMBED_FIRST);
  const [shown, setShown] = useState(false);
  useEffect(() => {
    if (!embed) return;
    const on = (e: MessageEvent) => {
      const h = embedHeight(e, frame.current);
      if (h === undefined) return;
      remember(url, h);
      setHeight(h);
      setShown(true);
    };
    window.addEventListener("message", on);
    return () => window.removeEventListener("message", on);
  }, [embed, url]);
  if (lost)
    return (
      <span role="status" className="flex min-h-24 w-full flex-col items-center justify-center gap-1.5 text-xs text-ink-4">
        <FileX2 size={16} aria-hidden />
        {lostText(lost)}
      </span>
    );
  if (!embed)
    return (
      <span className="relative block">
        {!shown && <Spinner className="absolute inset-0" />}
        <iframe
          onLoad={() => setShown(true)}
          title={name}
          src={src}
          loading="lazy"
          sandbox="allow-scripts"
          referrerPolicy="no-referrer"
          className="block h-[min(68dvh,42rem)] min-h-64 w-full border-0"
        />
      </span>
    );
  return (
    <span className="relative block">
      <span aria-hidden className={cn("absolute inset-0 bg-fill/60 transition-opacity duration-(--fade)", shown && "opacity-0")} />
      {!shown && <Spinner className="absolute inset-0" />}
      <iframe
        ref={frame}
        title={name}
        src={src}
        loading="lazy"
        sandbox="allow-scripts"
        referrerPolicy="no-referrer"
        // Loaded with no word of its height (no reporter in it): shown at the height it has.
        onLoad={() => setTimeout(() => setShown(true), 200)}
        style={{ height }}
        data-shown={shown || undefined}
        className={cn(
          "relative block max-h-[min(80dvh,56rem)] w-full border-0 opacity-0 [transition:height_var(--move)_var(--ease-out),opacity_var(--fade)_var(--ease-out)]",
          shown && "opacity-100",
        )}
      />
    </span>
  );
}
