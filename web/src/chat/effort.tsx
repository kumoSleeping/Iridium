// The thinking effort as a slider of stops (Codex's), in the model key's panel: dragged, tapped on
// the track or moved with the keys, it snaps to a level; only a level let go of is sent. A thick
// track, the knob inside it, the fill a flowing liquid of orange, pink and fire (chat/liquid.ts; the
// user, 2026-11-06). The knob pulls the liquid after it (chat/goo.ts): springs move the knob, the
// fill's front and the blobs between, the blobs drawn through the goo filter, so they run together
// under the liquid. The knob is frosted white balls run together through a goo of its own.
import { effortAt } from "../splash/figure";
import { Slider } from "@base-ui/react/slider";
import { useEffect, useId, useRef, useState, type CSSProperties, type ReactNode } from "react";
import { t, useLang } from "../i18n";
import { zh, type Key } from "../i18n/zh";
import { buzz, cn } from "../ui";
import { pull } from "./goo";
import { flow } from "./liquid";

/** The agents' own names of levels the page has no name for (dsh: a provider's Ultra), by id. */
const AGENT_NAMES = new Map<string, string>();
/** Keeps the agents' names of their levels, as the models list them. */
export function noteLevelNames(models: { effortNames?: { [k: string]: string } }[]) {
  for (const m of models) for (const [id, name] of Object.entries(m.effortNames ?? {})) AGENT_NAMES.set(id, name);
}

/** A level by its name in the page's language; one the page does not know as the agent names it
 *  (dsh's providers name theirs), else as it is (pi's own). */
export const levelName = (level: string) => (`effort.${level}` in zh ? t(`effort.${level}` as Key) : (AGENT_NAMES.get(level) ?? level));

/** Where the slider rests for level among levels: its stop, known; with none set or one this model
 *  does not take, medium's stop (else the middle one), not known: no level is named (never
 *  "default", the user, 2026-11-16), the liquid as ever (greyed, it read as broken; the user,
 *  2026-11-08). */
export function restAt(levels: string[], level?: string): { i: number; known: boolean } {
  const i = level ? levels.indexOf(level) : -1;
  if (i >= 0) return { i, known: true };
  const m = levels.indexOf("medium");
  return { i: m >= 0 ? m : Math.floor((levels.length - 1) / 2), known: false };
}

/** The blobs between the front and the knob, by size (px). */
const BLOBS = [15, 12, 10];
const BLOBS_COMPACT = [13, 10, 8];

/** The goo: blurred, then the alpha pulled hard, so the blobs near one another run together with
 *  round edges. Only the blobs go through it (a cap at the fill's front, those between, one under
 *  the knob); the fill itself is drawn sharp over them. */
function GooFilter({ id, compact }: { id: string; compact?: boolean }) {
  return (
    <svg aria-hidden width="0" height="0" className="absolute">
      <filter id={id} x="-10%" y="-60%" width="120%" height="220%" colorInterpolationFilters="sRGB">
        <feGaussianBlur in="SourceGraphic" stdDeviation={compact ? 3 : 3.5} result="blur" />
        <feColorMatrix in="blur" mode="matrix" values="1 0 0 0 0  0 1 0 0 0  0 0 1 0 0  0 0 0 16 -6" />
      </filter>
      {/* The knob's own goo (the user, 2026-11-06): its white balls run into one shape, half clear,
          a soft shadow only outside it. */}
      <filter id={`${id}k`} x="-10%" y="-100%" width="120%" height="300%" colorInterpolationFilters="sRGB">
        <feGaussianBlur in="SourceGraphic" stdDeviation={compact ? 2.4 : 3} result="blur" />
        <feColorMatrix in="blur" mode="matrix" values="1 0 0 0 0  0 1 0 0 0  0 0 1 0 0  0 0 0 18 -7" result="goo" />
        <feGaussianBlur in="goo" stdDeviation={compact ? 1.2 : 1.5} result="soft" />
        <feColorMatrix in="soft" mode="matrix" values="0 0 0 0 0  0 0 0 0 0  0 0 0 0 0  0 0 0 0.22 0" result="dark" />
        <feOffset in="dark" dy="1" result="drop" />
        <feComposite in="drop" in2="goo" operator="out" result="shadow" />
        <feColorMatrix in="goo" mode="matrix" values="1 0 0 0 0  0 1 0 0 0  0 0 1 0 0  0 0 0 0.6 0" result="frost" />
        <feMerge>
          <feMergeNode in="shadow" />
          <feMergeNode in="frost" />
        </feMerge>
      </filter>
    </svg>
  );
}

/** The knob's balls, by size (px), and the spring each follows: the knob itself, then two trailing
 *  it, looser (goo.ts --k1, --k2), as the code the user brought had them. */
const KNOB = [
  [28, "--knob"],
  [23, "--k1"],
  [19, "--k2"],
] as const;
const KNOB_COMPACT = [
  [22, "--knob"],
  [18, "--k1"],
  [15, "--k2"],
] as const;

/** The keys the slider moves by: kept from the menu around it, whose list would move on them too. */
const SLIDER_KEY = /^(Arrow|Page|Home$|End$)/;

/** The effort slider. value: the level in use (set, or the agent's own); set sends one, and says
 *  whether it was taken: till the session's state says so, the slider stays where it was let go.
 *  aside: what sits at the track's right (UltraCode's switch); tag: words before the level's name
 *  (UltraCode, when on). */
/** bare: no line of words over the track (the phone's layout under a list of models: a rule over
 *  it says what it is, kumo 2026-11-25). page: a line of a page of rows (a role's, roleboard.tsx),
 *  its words as the rows' are, the splash behind not moved by it. loose: value is the level a
 *  start would run at, not one set: let go of there, it is set. compact: flush 20px track for
 *  AgentCard (kumo, 2026-12-21). */
export function EffortSlider({ levels, value, set, aside, tag, bare, page, loose, compact }: { levels: string[]; value?: string; set: (level: string) => Promise<boolean>; aside?: ReactNode; tag?: ReactNode; bare?: boolean; page?: boolean; loose?: boolean; compact?: boolean }) {
  useLang();
  const [want, setWant] = useState<string | null>(null);
  const [drag, setDrag] = useState<number | null>(null);
  if (want !== null && value === want) setWant(null);
  const rest = restAt(levels, want ?? value);
  const i = drag ?? rest.i;
  const known = rest.known || drag !== null;
  const n = levels.length;
  const frac = n > 1 ? i / (n - 1) : 0;
  const fracNow = useRef(frac);
  fracNow.current = frac;
  // The splash behind, where there is one, goes with the level (splash/).
  useEffect(() => void (known && !page && effortAt(levels[i] ?? "", frac)), [i, known]);
  const canvas = useRef<HTMLCanvasElement>(null);
  const root = useRef<HTMLDivElement>(null);
  const goo = `goo${useId().replace(/\W/g, "")}`;
  useEffect(() => {
    const el = canvas.current;
    const box = root.current;
    if (!el || !box) return;
    const still = !!document.querySelector("[data-still]");
    // Where the finger is along the track while it holds the knob (0..1), else null: the knob is
    // drawn there, not at the stop the slider has it at.
    let held: number | null = null;
    const at = (e: PointerEvent) => {
      const r = box.querySelector("[data-track]")?.getBoundingClientRect();
      const h = r?.height || (compact ? 20 : 24);
      return r && r.width > h ? Math.min(1, Math.max(0, (e.clientX - r.left - h / 2) / (r.width - h))) : null;
    };
    // A tap glides to the selected stop. Only a drag follows the pointer directly.
    let press: { id: number; x: number } | null = null;
    const down = (e: PointerEvent) => {
      if (e.button === 0 && e.isPrimary && (e.target as Element).closest?.("[data-track-control]")) press = { id: e.pointerId, x: e.clientX };
    };
    const move = (e: PointerEvent) => {
      if (press?.id === e.pointerId && (held !== null || Math.abs(e.clientX - press.x) >= 2)) held = at(e);
    };
    const up = (e: PointerEvent) => {
      if (press?.id === e.pointerId) {
        press = null;
        held = null;
      }
    };
    box.addEventListener("pointerdown", down, true);
    window.addEventListener("pointermove", move, { passive: true });
    window.addEventListener("pointerup", up);
    window.addEventListener("pointercancel", up);
    const stopFlow = flow(el, () => held ?? fracNow.current, still);
    const stopPull = pull(box, () => fracNow.current, still, () => (still ? null : held));
    return () => (stopFlow(), stopPull(), box.removeEventListener("pointerdown", down, true), window.removeEventListener("pointermove", move), window.removeEventListener("pointerup", up), window.removeEventListener("pointercancel", up));
  }, [compact]);
  const commit = (k: number) => {
    setDrag(null);
    const level = levels[k];
    if (!level || (level === (want ?? value) && !(loose && want === null))) return;
    setWant(level);
    void set(level).then((ok) => ok || setWant(null));
  };
  const h = compact ? 20 : 24;
  const r = h / 2;
  const blobs = compact ? BLOBS_COMPACT : BLOBS;
  const knob = compact ? KNOB_COMPACT : KNOB;
  const name = (
    <span key={known ? levels[i] : ""} className={cn("g-fade whitespace-nowrap", page ? "text-[15px]" : compact ? "text-xs font-medium" : "text-sm font-medium", !!aside && "justify-self-center", known ? "text-ink-2" : "text-ink-3")}>
      {known ? levelName(levels[i]!) : ""}
    </span>
  );
  return (
    <div
      ref={root}
      data-compact={compact ? "" : undefined}
      className={cn("effort-slider select-none [-webkit-touch-callout:none]", compact ? "px-0 py-0.5" : cn("px-2.5", bare ? "py-0.5" : "pt-1.5 pb-2"))}
      onKeyDown={(e) => SLIDER_KEY.test(e.key) && e.stopPropagation()}
      style={{ "--frac": frac, ...(compact ? { "--eh": "20px", "--er": "10px" } : {}) } as CSSProperties}
    >
      {/* With a key beside it (UltraCode), two columns: the track and that key, the level's name over
          the key, centred on it (the user, 2026-11-06). Without one, the track the whole width, the
          name at the end of the line over it: nothing left empty at its right (the user, 2026-11-06). */}
      <div className={cn("grid items-center", compact ? "gap-x-2.5" : "gap-x-3", aside ? "grid-cols-[minmax(0,1fr)_auto]" : "grid-cols-1")}>
        <div className={cn("flex min-w-0 items-center justify-between gap-2", page ? "h-12 text-[15px]" : compact ? "h-5 text-xs" : "h-6 text-xs", bare && !tag && "hidden")}>
          <span className={page ? undefined : "text-ink-3"}>{t("composer.effort")}</span>
          <span className="flex min-w-0 items-center gap-2">
            {tag}
            {!aside && name}
          </span>
        </div>
        {aside && !bare && name}
        <Slider.Root thumbAlignment="edge-client-only" value={i} min={0} max={n - 1} step={1} onValueChange={(v) => (v !== i && buzz(), setDrag(v as number))} onValueCommitted={(v) => commit(v as number)} aria-label={t("composer.effort")} className="group/effort min-w-0">
          <Slider.Control data-track-control className={cn("relative flex cursor-grab touch-none items-center data-dragging:cursor-grabbing", compact ? "h-6 pointer-coarse:h-9" : "h-7 pointer-coarse:h-10")}>
            <Slider.Track data-track className={cn("relative w-full rounded-full bg-fill-2 shadow-[inset_0_1px_2px_oklch(0_0_0/0.12)]", compact ? "h-5" : "h-6")}>
              <span aria-hidden className="absolute inset-0 overflow-hidden rounded-full">
                {/* Under: the neck the knob draws out, the blobs run together; over: the liquid. */}
                <span className="absolute inset-0" style={{ filter: `url(#${goo})` }}>
                  <span className="effort-blob" style={{ "--b": "var(--front)", "--s": `${h}px` } as CSSProperties} />
                  {blobs.map((size, k) => (
                    <span key={k} className="effort-blob" style={{ "--b": `var(--b${k})`, "--s": `${size}px` } as CSSProperties} />
                  ))}
                  <span className="effort-blob" style={{ "--b": "var(--knob)", "--s": `${compact ? 15 : 18}px` } as CSSProperties} />
                </span>
                <span className="effort-body absolute inset-0">
                  <canvas ref={canvas} className="absolute inset-0 size-full" />
                </span>
              </span>
              {/* The stops: notches on the line the knob's middle runs along (r in from each end). */}
              {levels.map((l, k) => (
                <span key={l} aria-hidden className={cn("absolute top-1/2 size-1 -translate-1/2 rounded-full transition-colors duration-(--dur-2)", k === i ? "bg-white/0" : k < i ? "bg-white/70" : "bg-ink-4")} style={{ left: `calc(${r}px + (100% - ${h}px) * ${n > 1 ? k / (n - 1) : 0})` }} />
              ))}
              {/* The knob: the liquid frosted under it, and over that its white balls through the goo, so it
                  stretches and wobbles as it moves. */}
              <span aria-hidden className="effort-frost pointer-events-none group-has-[:focus-visible]/effort:outline-2 group-has-[:focus-visible]/effort:outline-offset-1 group-has-[:focus-visible]/effort:outline-ink-3" />
              <span aria-hidden className="pointer-events-none absolute inset-0" style={{ filter: `url(#${goo}k)` }}>
                {knob.map(([size, v]) => (
                  <span key={v} className="effort-blob effort-ball" style={{ "--b": `var(${v})`, "--s": `${size}px` } as CSSProperties} />
                ))}
              </span>
              {/* What the keys and a screen reader take; drawn by the knob above, which glides. */}
              <Slider.Thumb getAriaValueText={(_, v) => (known ? levelName(levels[v] ?? "") : "")} aria-label={t("composer.effort")} className={cn("opacity-0 outline-none", compact ? "size-[20px]" : "size-[24px]")} />
            </Slider.Track>
          </Slider.Control>
        </Slider.Root>
        {aside && <span className="justify-self-center">{aside}</span>}
      </div>
      <GooFilter id={goo} compact={compact} />
    </div>
  );
}
