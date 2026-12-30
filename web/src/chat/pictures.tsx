// The pictures a tool's result gave the model (Result.images: a Read of a picture, a screenshot),
// under the step's line: each the one the model was given, read from the agent's record, never
// the file as it is now; pressed, it opens whole over the page. Its place is kept as it loads by
// its size, which the server tells for all but a few (a Codex script still running); one the
// server cannot give is a faint box with why, pressed to ask again.
import { Image as ImageIcon, ImageOff } from "lucide-react";
import { useEffect, useState } from "react";
import { api } from "../api/client";
import type { Image as Picture } from "../api/types.gen";
import { t } from "../i18n";
import { cn, Spinner, Tip } from "../ui";
import { type Lost, lostText, lostWhy, Zoom } from "./files";
import { hasScript, kindOf, pictureName, type Step } from "./fold";
import { Gallery } from "./gallery";
import { knownPicDims, pictureBox, rememberPicDims, sideFor } from "./picdims";

export function PictureToggle({ step, shown, toggle }: { step: Step; shown: boolean; toggle: () => void }) {
  const n = step.result?.images?.length ?? 0;
  const count = hasScript(step.name) || (kindOf(step.name) === "image" && n > 1) ? n : 0;
  const label = t(shown ? "msg.hidePictures" : "msg.showPictures");
  return (
    <button type="button" aria-expanded={shown} aria-label={count ? `${label} (${count})` : label} onClick={toggle}
      className={cn("g-press grid h-7 min-w-7 shrink-0 place-items-center rounded-sm text-ink-3 hover:g-picked focus-visible:g-picked pointer-coarse:h-9 pointer-coarse:min-w-9", count > 0 && "px-1.5", shown && count > 0 && "g-picked text-ink")}>
      <span className="inline-flex shrink-0 items-center gap-1 text-xs tabular-nums">
        <ImageIcon size={14} aria-hidden />
        {count > 0 && count}
      </span>
    </button>
  );
}

/** The most a picture takes under its line, in CSS pixels: alone; in a row of a script's. */
const MAX_W = 420;
const MAX_H = 300;
const TILE_W = 600;
const TILE_H = 320;

/** Where picture n of the result at is read for its place under the line: a copy of the size it is
 *  drawn at; the original where its size is not told, or it is drawn as large. */
function shownURL(session: string, at: string, n: number, p: Picture, tile: boolean): string {
  const box = tile ? { w: TILE_W, h: TILE_H } : pictureBox(p.w, p.h, MAX_W, MAX_H, 120, 72);
  return api.imageURL(session, at, n, p.w && p.h && box ? sideFor(p.w, p.h, box.w, box.h, !tile) : undefined);
}

/** A fold can span several results. Keep each picture's own result address
 *  and index for previews and downloads, independently of its gallery number. */
export function PictureGrid({ session, steps }: { session: string; steps: Step[] }) {
  const images = steps.flatMap((s) => s.result?.images?.map((p, n) => ({ s, p, n })) ?? []);
  const shots = images.map(({ s, p, n }, i) => {
    const at = s.result!.at;
    const full = api.imageURL(session, at, n);
    const name = (images.length > 1 ? `${i + 1}-` : "") + pictureName(s, p.mime, n);
    return { full, under: shownURL(session, at, n, p, true), name, w: p.w, h: p.h };
  });
  return (
    <Gallery shots={() => shots}>
      <div className="mt-1 mb-1.5 ml-1.75 min-w-0 pl-3 shadow-[inset_1px_0_0_var(--edge)]">
        <div className={cn("grid w-full min-w-0 gap-2.5", images.length > 1 ? "max-w-150 grid-cols-[repeat(auto-fit,minmax(min(100%,13rem),1fr))]" : "max-w-130 grid-cols-1")}>
          {shots.map(({ full, under, name }, n) => (
            <One key={full} url={under} full={full} p={images[n]!.p} name={name} tile={images.length > 1 ? n + 1 : 0} />
          ))}
        </div>
      </div>
    </Gallery>
  );
}

/** The pictures of step s's result. */
export function Pictures({ session, s }: { session: string; s: Step }) {
  const r = s.result!;
  const images = r.images ?? [];
  if (hasScript(s.name) || (kindOf(s.name) === "image" && images.length > 1)) return <PictureGrid session={session} steps={[s]} />;
  return (
    <div className="mt-0.5 mb-1.5 ml-1.75 flex min-w-0 flex-col items-start gap-2 pl-3 shadow-[inset_1px_0_0_var(--edge)]">
      {images.map((p, n) => (
        <One key={n} url={shownURL(session, r.at, n, p, false)} full={api.imageURL(session, r.at, n)} p={p} name={(images.length > 1 ? `${n + 1}-` : "") + pictureName(s, p.mime, n)} />
      ))}
    </div>
  );
}

/** What became of a picture asked for: coming, here, or not given: its machine not connected
 *  (409), or not to be had (404, 410). One not in the record yet (425: a script still running) is
 *  asked again, a little later each time (at most every 16 s), `TRIES` times, about five minutes;
 *  if it is then not to be had, it is none, as a page put together now would not list it. */
type Fate = "coming" | "here" | "unreadable" | "offline" | "none";
const TRIES = 22;

/** url: what is drawn in its place; full: the picture as the model was given it, opened, copied. */
function One({ url, full, p, name, tile }: { url: string; full: string; p: Picture; name: string; tile?: number }) {
  const [fate, setFate] = useState<Fate>("coming");
  const [tries, setTries] = useState(0);
  const [later, setLater] = useState(0); // asked again in this many ms; 0: not
  const [asked, setAsked] = useState(0); // asked again by a press: another address, not the cache's
  const [waited, setWaited] = useState(false); // it was not in the record yet once
  const [lostFor, setWhy] = useState<Lost>("away"); // why, fate offline
  const [reloaded, setReloaded] = useState(false); // loaded again once, given as it failed
  useEffect(() => {
    if (!later) return;
    const id = setTimeout(() => (setLater(0), setTries((n) => n + 1)), later);
    return () => clearTimeout(id);
  }, [later]);
  // Not given: ask once more for why, as an <img> is not told. Given now: it came in between,
  // loaded again once (a picture the browser cannot show is given too).
  const lost = () =>
    void fetch(url, { cache: "no-store" }).then(
      (r) => {
        if (r.ok) void r.body?.cancel();
        if (r.ok && !reloaded) return setReloaded(true), setTries((n) => n + 1);
        if (r.status === 425 && tries < TRIES) return setWaited(true), setLater(1000 * 2 ** Math.min(tries, 4));
        if (r.ok) return setFate("unreadable");
        const none = waited && (r.status === 404 || r.status === 410 || r.status === 422);
        void lostWhy(r).then((why) => (setWhy(why), setFate(why !== "gone" ? "offline" : none ? "none" : "unreadable")));
      },
      () => (setWhy("away"), setFate("offline")),
    );
  // Its size on the page, where the record tells (or cached from an earlier load): at most MAX_W × MAX_H, clamping extreme strips.
  const [measured, setMeasured] = useState<{ w: number; h: number } | undefined>(() => (p.w && p.h ? undefined : knownPicDims(url)));
  const dims = p.w && p.h ? { w: p.w, h: p.h } : measured;
  const box = pictureBox(dims?.w, dims?.h, MAX_W, MAX_H, 120, 72);
  const framed = tile !== undefined;
  const sized = framed
    ? { width: "100%", aspectRatio: tile || !dims ? "16 / 10" : `${dims.w} / ${dims.h}`, maxHeight: "20rem" }
    : box ? { width: box.w, aspectRatio: `${box.w} / ${box.h}` } : undefined;
  const pos = box?.crop === "top" ? "object-top" : "object-center";
  if (fate === "none") return null;
  if (fate === "unreadable" || fate === "offline") {
    const why = fate === "offline" ? lostText(lostFor) : t("msg.unreadable");
    return (
      <Tip label={t("msg.retry")}>
        <button
          type="button"
          onClick={() => (setFate("coming"), setTries(0), setLater(0), setReloaded(false), setAsked(asked + 1))}
          aria-label={`${why} · ${t("msg.retry")}`}
          style={sized}
          className={cn("g-press flex max-w-full flex-col items-center justify-center gap-1.5 rounded-lg text-xs text-ink-4 shadow-[inset_0_0_0_0.5px_var(--edge)] hover:text-ink-3", !sized && "h-24 w-40")}
        >
          <ImageOff size={16} aria-hidden />
          {why}
        </button>
      </Tip>
    );
  }
  return (
    <figure className="grid min-w-0 max-w-full grid-cols-1 content-start gap-1">
      <Zoom full={full} name={name} shown={{ under: url, w: p.w, h: p.h }}>
        <button type="button" aria-label={`${name} · ${t("msg.openImage")}`} style={sized} className={cn("g-press relative block max-w-full overflow-hidden rounded-lg shadow-[0_0_0_0.5px_var(--edge)]", framed && "bg-fill", !sized && fate === "coming" && "h-24 w-40")}>
          {fate === "coming" && <Spinner className="absolute inset-0" />}
          <img
            key={`${asked}.${tries}`}
            src={asked || tries ? `${url}&try=${asked}.${tries}` : url}
            alt={name}
            width={box?.w}
            height={box?.h}
            loading="lazy"
            onLoad={(e) => {
              const el = e.currentTarget;
              if ((!p.w || !p.h) && el.naturalWidth && el.naturalHeight) {
                rememberPicDims(url, el.naturalWidth, el.naturalHeight);
                setMeasured((prev) => (prev && prev.w === el.naturalWidth && prev.h === el.naturalHeight ? prev : { w: el.naturalWidth, h: el.naturalHeight }));
              }
              setFate("here");
            }}
            onError={lost}
            className={cn("block max-w-full transition-opacity duration-(--dur-2) ease-(--ease-out)", framed ? "object-contain" : "object-cover", !framed && pos, sized ? "size-full" : "h-auto max-h-75 w-auto sm:max-w-105", fate === "here" ? (p.unsent ? "opacity-50" : "opacity-100") : "opacity-0")}
          />
        </button>
      </Zoom>
      {framed && (
        <figcaption className="flex min-w-0 items-center gap-1.5 px-0.5 text-xs text-ink-3 tabular-nums">
          {!!tile && <span className="font-medium text-ink-2">{tile}</span>}
          <span className="text-ink-4">{p.mime?.split("/")[1]?.toUpperCase()}</span>
          {dims && <span className="ml-auto">{dims.w} × {dims.h}</span>}
          {p.unsent && <span className="truncate">{t("msg.unsent")}</span>}
        </figcaption>
      )}
      {!framed && p.unsent && <figcaption className="text-xs text-ink-4">{t("msg.unsent")}</figcaption>}
    </figure>
  );
}
