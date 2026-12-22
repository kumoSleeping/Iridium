// Compositor-only accordion/fold engine (FoldCard, Unfold, TermRows, appwin Fold, filebrowser):
// replaces per-frame main-thread CSS Grid track layout (grid-template-rows: 0fr -> 1fr) and
// box-shadow transitions with a 1-layout counter-translate curtain + sibling FLIP running purely
// on transform and opacity via Web Animations API (WAAPI).
//
// Geometry at progress u in [0, 1] for travel H:
//   - clipEl    : fixed height H, overflow: clip (only while data-folding is set)
//   - curtainEl : translate3d(0, -(1-u)*H, 0)  -> visible window inside clipEl is [0, u*H]
//   - innerEl   : translate3d(0, +(1-u)*H, 0)  -> net child offset is 0px (zero stretch, zero blur)
//   - siblings  : translate3d(0, -(1-u)*H, 0)  -> glide in exact 1:1 sync with curtain bottom edge
//
// Keeps children mounted after first open (or idle pre-warm when warm=true) inside
// [data-fold-closed] (content-visibility: hidden; height: 0; overflow: clip) so Blink preserves
// computed styles without layout/paint work while collapsed, eliminating warm re-open mount &
// style-teardown cost.
import { useEffect, useLayoutEffect, useRef, useState, type RefObject } from "react";
import { motion, reduced } from "./motion";
import { holdWave } from "./wavehue";

const EASE_P1X = 0.25;
const EASE_P1Y = 0.85;
const EASE_P2X = 0.35;
const EASE_P2Y = 1.0;

/** Evaluates cubic-bezier(0.25, 0.85, 0.35, 1) without forcing any DOM style/layout read. */
function evalEaseOut(t: number): number {
  if (t <= 0) return 0;
  if (t >= 1) return 1;
  const ax = 3 * EASE_P1X - 3 * EASE_P2X + 1;
  const bx = 3 * EASE_P2X - 6 * EASE_P1X;
  const cx = 3 * EASE_P1X;
  let s = t;
  for (let i = 0; i < 4; i++) {
    const x = ((ax * s + bx) * s + cx) * s - t;
    const dx = (3 * ax * s + 2 * bx) * s + cx;
    if (Math.abs(dx) < 1e-6) break;
    s -= x / dx;
    if (s < 0) s = 0;
    else if (s > 1) s = 1;
  }
  const ay = 3 * EASE_P1Y - 3 * EASE_P2Y + 1;
  const by = 3 * EASE_P2Y - 6 * EASE_P1Y;
  const cy = 3 * EASE_P1Y;
  return ((ay * s + by) * s + cy) * s;
}

function isScrollBoundary(el: HTMLElement): boolean {
  if (el === document.body || el === document.documentElement) return true;
  if (el.hasAttribute("data-settings-mobile") || el.hasAttribute("data-settings-desktop")) return true;
  const oy = getComputedStyle(el).overflowY;
  return oy === "auto" || oy === "scroll" || oy === "overlay";
}

type AncestorCurtain = {
  card: HTMLElement;
  clip: HTMLElement;
  curtain: HTMLElement;
  inner: HTMLElement;
};

/** Walks from anchor up to the nearest scroll container (pure DOM reads — call before any writes). */
function collectAffected(anchor: HTMLElement, travel: number): { siblings: HTMLElement[]; ancestors: AncestorCurtain[] } {
  const siblings: HTMLElement[] = [];
  const ancestors: AncestorCurtain[] = [];
  const vh = typeof window !== "undefined" ? window.innerHeight : 900;
  const minTop = -travel - 48;
  const maxTop = vh + travel + 48;

  let cur: HTMLElement | null = anchor;
  while (cur && cur.parentElement && cur !== document.body) {
    const parent: HTMLElement = cur.parentElement;
    if (cur !== anchor && cur.classList.contains("fold-card") && cur.dataset.foldOpen === "1") {
      const r = cur.getBoundingClientRect();
      if (r.bottom <= vh + travel + 48 && r.bottom >= -48) {
        const clip = cur.querySelector<HTMLElement>(":scope > .fold-clip");
        const curtain = clip?.querySelector<HTMLElement>(":scope > .fold-curtain");
        const inner = curtain?.querySelector<HTMLElement>(":scope > .fold-inner");
        if (clip && curtain && inner && !clip.hasAttribute("data-fold-closed")) {
          ancestors.push({ card: cur, clip, curtain, inner });
        }
      }
    }

    let sib = cur.nextElementSibling as HTMLElement | null;
    while (sib) {
      if (!sib.hidden && !sib.hasAttribute("data-fold-closed")) {
        const r = sib.getBoundingClientRect();
        if (r.top > maxTop) break;
        if (r.height > 0 && r.bottom >= minTop) {
          const pos = getComputedStyle(sib).position;
          if (pos !== "fixed" && pos !== "absolute") {
            siblings.push(sib);
          }
        }
      }
      sib = sib.nextElementSibling as HTMLElement | null;
    }

    if (isScrollBoundary(parent)) break;
    cur = parent;
  }
  return { siblings, ancestors };
}

type ActiveFold = {
  gen: number;
  dir: "open" | "close";
  startTime: number;
  duration: number;
  fromFrac: number;
  toFrac: number;
  cleanup: () => void;
};

export interface CompositorFoldOptions {
  open: boolean;
  /** Outer card element (for FoldCard surface splitting and sibling anchor). Omit for bare Unfold. */
  cardRef?: RefObject<HTMLElement | null>;
  /** Called when opening completes (e.g., Unfold's intoView). */
  onOpened?: (clipEl: HTMLElement) => void;
  /** Play the opening animation on initial mount when open starts true (e.g., newly inserted rows). */
  animateInitial?: boolean;
  /** Keep children unmounted until first open (default true). */
  lazy?: boolean;
  /** Pre-mount children during browser idle after first paint (for zero-jank first tap on high-traffic cards). */
  warm?: boolean;
}

export function useCompositorFold({ open, cardRef, onOpened, animateInitial = false, lazy = true, warm = false }: CompositorFoldOptions) {
  const clipRef = useRef<HTMLDivElement>(null);
  const curtainRef = useRef<HTMLDivElement>(null);
  const innerRef = useRef<HTMLDivElement>(null);

  const [warmed, setWarmed] = useState(false);
  const everRef = useRef(!lazy || open);
  if (open || warmed) everRef.current = true;

  // Idle pre-mount for opted-in cards (no extra network fetches): mounts into content-visibility:hidden
  // after first paint so the very first tap has zero React mount or avatar decode stutter.
  useEffect(() => {
    if (!warm || everRef.current || typeof window === "undefined") return;
    let cancelled = false;
    const run = () => {
      if (!cancelled && !everRef.current) setWarmed(true);
    };
    const ric = (window as unknown as { requestIdleCallback?: (cb: () => void, o?: { timeout: number }) => number }).requestIdleCallback;
    const cic = (window as unknown as { cancelIdleCallback?: (id: number) => void }).cancelIdleCallback;
    if (ric && cic) {
      const id = ric(run, { timeout: 140 });
      return () => {
        cancelled = true;
        cic(id);
      };
    }
    const id = setTimeout(run, 80);
    return () => {
      cancelled = true;
      clearTimeout(id);
    };
  }, [warm]);

  const mountedRef = useRef(false);
  const prevOpenRef = useRef(open);
  const activeRef = useRef<ActiveFold | null>(null);
  const genRef = useRef(0);
  const onOpenedRef = useRef(onOpened);
  onOpenedRef.current = onOpened;

  const cancelActive = (readProgress: boolean): number | null => {
    const act = activeRef.current;
    if (!act) return null;
    let frac: number | null = null;
    if (readProgress && act.duration > 0) {
      const elapsed = Math.max(0, performance.now() - act.startTime);
      const u = evalEaseOut(Math.min(1, elapsed / act.duration));
      frac = act.fromFrac + (act.toFrac - act.fromFrac) * u;
    }
    act.cleanup();
    activeRef.current = null;
    return frac;
  };

  useLayoutEffect(() => {
    const clipEl = clipRef.current;
    const curtainEl = curtainRef.current;
    const innerEl = innerRef.current;
    const cardEl = cardRef?.current ?? null;
    if (!clipEl || !curtainEl || !innerEl) return;

    const isMount = !mountedRef.current;
    mountedRef.current = true;
    const wasOpen = prevOpenRef.current;
    prevOpenRef.current = open;

    if (isMount) {
      if (open) clipEl.removeAttribute("data-fold-closed");
      else clipEl.setAttribute("data-fold-closed", "");
      if (!(animateInitial && open)) return;
    } else if (wasOpen === open) {
      return;
    }

    const midFrac = cancelActive(true);
    const gen = ++genRef.current;
    const canAnimate = !reduced() && typeof curtainEl.animate === "function" && typeof document !== "undefined" && !document.hidden;

    if (open) {
      clipEl.removeAttribute("data-fold-closed");
      if (!canAnimate) {
        clipEl.style.height = "";
        onOpenedRef.current?.(clipEl);
        return;
      }

      // Phase 1: PURE READS (single layout pass, zero read-after-write thrash).
      const fullH = clipEl.offsetHeight;
      if (fullH <= 0) {
        onOpenedRef.current?.(clipEl);
        return;
      }
      const vh = typeof window !== "undefined" ? window.innerHeight : 900;
      const clipTop = clipEl.getBoundingClientRect().top;
      const maxVisible = Math.max(480, vh - Math.max(0, clipTop) + 80);
      const capped = fullH > maxVisible + 120;
      const travel = capped ? maxVisible : fullH;
      const anchor = cardEl ?? clipEl;
      const { siblings, ancestors } = collectAffected(anchor, travel);

      // Phase 2: PURE WRITES + GPU WAAPI animations.
      if (capped) clipEl.style.height = `${travel}px`;

      const fromFrac = midFrac !== null ? Math.max(0, Math.min(0.98, midFrac)) : 0;
      const startY = -(1 - fromFrac) * travel;
      const baseDur = motion.fold(true);
      const duration = Math.max(60, Math.round(baseDur * (1 - fromFrac)));
      const easing = motion.ease("out");
      const opt: KeyframeAnimationOptions = { duration, easing };

      const foldingEls: HTMLElement[] = [clipEl];
      clipEl.setAttribute("data-folding", "open");
      if (cardEl) {
        cardEl.setAttribute("data-folding", "open");
        foldingEls.push(cardEl);
      }
      for (const a of ancestors) {
        a.card.setAttribute("data-folding", "nested");
        a.clip.setAttribute("data-folding", "nested");
        foldingEls.push(a.card, a.clip);
      }

      const releaseWave = holdWave();
      const anims: Animation[] = [];
      const lead = curtainEl.animate(
        [{ transform: `translate3d(0,${startY}px,0)` }, { transform: "translate3d(0,0,0)" }],
        opt,
      );
      anims.push(lead);
      anims.push(
        innerEl.animate(
          [
            { transform: `translate3d(0,${-startY}px,0)`, opacity: fromFrac < 0.05 ? 0.01 : fromFrac },
            { transform: "translate3d(0,0,0)", opacity: 1 },
          ],
          opt,
        ),
      );
      for (const a of ancestors) {
        anims.push(
          a.curtain.animate(
            [{ transform: `translate3d(0,${startY}px,0)` }, { transform: "translate3d(0,0,0)" }],
            { ...opt, composite: "add" },
          ),
        );
        anims.push(
          a.inner.animate(
            [{ transform: `translate3d(0,${-startY}px,0)` }, { transform: "translate3d(0,0,0)" }],
            { ...opt, composite: "add" },
          ),
        );
      }
      for (const sib of siblings) {
        anims.push(
          sib.animate(
            [{ transform: `translate3d(0,${startY}px,0)` }, { transform: "translate3d(0,0,0)" }],
            { ...opt, composite: "add" },
          ),
        );
      }

      const cleanup = () => {
        releaseWave();
        for (const a of anims) a.cancel();
        clipEl.style.height = "";
        for (const el of foldingEls) el.removeAttribute("data-folding");
      };

      activeRef.current = { gen, dir: "open", startTime: performance.now(), duration, fromFrac, toFrac: 1, cleanup };

      void lead.finished
        .then(() => {
          if (genRef.current !== gen) return;
          cleanup();
          activeRef.current = null;
          onOpenedRef.current?.(clipEl);
        })
        .catch(() => {});
    } else {
      if (!canAnimate) {
        clipEl.style.height = "";
        clipEl.setAttribute("data-fold-closed", "");
        return;
      }

      // Phase 1: PURE READS while clipEl remains in flow (zero scroll jump during collapse).
      clipEl.removeAttribute("data-fold-closed");
      const fullH = clipEl.offsetHeight;
      if (fullH <= 0) {
        clipEl.setAttribute("data-fold-closed", "");
        return;
      }
      const vh = typeof window !== "undefined" ? window.innerHeight : 900;
      const clipTop = clipEl.getBoundingClientRect().top;
      const maxVisible = Math.max(480, vh - Math.max(0, clipTop) + 80);
      const capped = fullH > maxVisible + 120;
      const travel = capped ? maxVisible : fullH;
      const anchor = cardEl ?? clipEl;
      const { siblings, ancestors } = collectAffected(anchor, travel);

      // Phase 2: PURE WRITES + GPU WAAPI animations.
      if (capped) clipEl.style.height = `${travel}px`;

      const fromFrac = midFrac !== null ? Math.max(0.02, Math.min(1, midFrac)) : 1;
      const startY = -(1 - fromFrac) * travel;
      const endY = -travel;
      const baseDur = motion.fold(false);
      const duration = Math.max(60, Math.round(baseDur * fromFrac));
      const easing = motion.ease("out");
      const opt: KeyframeAnimationOptions = { duration, easing, fill: "forwards" };

      const foldingEls: HTMLElement[] = [clipEl];
      clipEl.setAttribute("data-folding", "close");
      if (cardEl) {
        cardEl.setAttribute("data-folding", "close");
        foldingEls.push(cardEl);
      }
      for (const a of ancestors) {
        a.card.setAttribute("data-folding", "nested");
        a.clip.setAttribute("data-folding", "nested");
        foldingEls.push(a.card, a.clip);
      }

      const releaseWave = holdWave();
      const anims: Animation[] = [];
      const lead = curtainEl.animate(
        [{ transform: `translate3d(0,${startY}px,0)` }, { transform: `translate3d(0,${endY}px,0)` }],
        opt,
      );
      anims.push(lead);
      anims.push(
        innerEl.animate(
          [
            { transform: `translate3d(0,${-startY}px,0)`, opacity: fromFrac },
            { transform: `translate3d(0,${-endY}px,0)`, opacity: 0 },
          ],
          opt,
        ),
      );
      for (const a of ancestors) {
        anims.push(
          a.curtain.animate(
            [{ transform: `translate3d(0,${startY}px,0)` }, { transform: `translate3d(0,${endY}px,0)` }],
            { ...opt, composite: "add" },
          ),
        );
        anims.push(
          a.inner.animate(
            [{ transform: `translate3d(0,${-startY}px,0)` }, { transform: `translate3d(0,${-endY}px,0)` }],
            { ...opt, composite: "add" },
          ),
        );
      }
      for (const sib of siblings) {
        anims.push(
          sib.animate(
            [{ transform: `translate3d(0,${startY}px,0)` }, { transform: `translate3d(0,${endY}px,0)` }],
            { ...opt, composite: "add" },
          ),
        );
      }

      const cleanup = () => {
        releaseWave();
        for (const a of anims) a.cancel();
        clipEl.style.height = "";
        for (const el of foldingEls) el.removeAttribute("data-folding");
      };

      activeRef.current = { gen, dir: "close", startTime: performance.now(), duration, fromFrac, toFrac: 0, cleanup };

      void lead.finished
        .then(() => {
          if (genRef.current !== gen) return;
          // Atomic handoff: collapse clipEl via content-visibility:hidden and cancel forwards-filled transforms together.
          releaseWave();
          clipEl.style.height = "";
          clipEl.setAttribute("data-fold-closed", "");
          for (const a of anims) a.cancel();
          for (const el of foldingEls) el.removeAttribute("data-folding");
          activeRef.current = null;
        })
        .catch(() => {});
    }
  }, [open]);

  useLayoutEffect(
    () => () => {
      genRef.current++;
      cancelActive(false);
    },
    [],
  );

  return { clipRef, curtainRef, innerRef, ever: everRef.current };
}
