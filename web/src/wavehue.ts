import { onTint, tintNow } from "./tint";
/** The line's soft hues (oklch), ping-ponging across teal, blue, lavender, rose, peach
 *  so no step passes through green (kumo, 2026-12-07: 不要绿). */
const HUES = [200, 238, 285, 335, 410];
const ROUND = [...HUES, ...HUES.slice(1, -1).reverse()];
/** Each hue held this long (s), drifting a little, then over to the next in MOVE (s). */
const HOLD = 16, MOVE = 7;
export const WAVE_CYCLE_SEC = (HOLD + MOVE) * ROUND.length;

/** The line's hue at time t (s): held a while, drifting slowly (a tenth of the way), then going
 *  over a little quicker to the next, eased in and out. Hues past 360 are turned round by oklch. */
export function waveHue(t: number): number {
  const all = HOLD + MOVE, n = Math.floor(t / all), u = t / all - n, i = ((n % ROUND.length) + ROUND.length) % ROUND.length;
  const a = ROUND[i]!, b = ROUND[(i + 1) % ROUND.length]!;
  const k = Math.max(0, Math.min(1, (u * all - HOLD) / MOVE)), e = k * k * (3 - 2 * k);
  return a + (b - a) * (0.1 * u + 0.9 * e);
}

/** Wall-clock phase (offset 0) so every web surface stays locked to the desktop rail's waveHue(now). */
export const liveWaveHue = (nowMs = Date.now(), offsetSec = 0): number => waveHue(nowMs / 1000 + offsetSec);

// Keep the same phase across surfaces, but never invalidate inherited styles
// across the entire document. Desktop chats have no wave surface or timer.
const surfaces = new Set<HTMLElement>();
let timer: ReturnType<typeof setInterval> | undefined;
let offTint: (() => void) | undefined;
let lastHue = "";
let holds = 0;

/** Quantize to 0.5 deg (sub-perceptual in OKLCH) so hold phases do not invalidate styles 9x/sec. */
const quantizedHue = () => (Math.round(liveWaveHue() * 2) / 2).toFixed(1);

function paint(force = false) {
  if (holds > 0 && !force) return;
  const hue = quantizedHue();
  if (!force && hue === lastHue) return;
  lastHue = hue;
  for (const surface of surfaces) surface.style.setProperty("--wave-h", hue);
}

/** Pause wave-hue CSS custom property ticks during short UI animations (e.g. compositor folds)
 *  so unrelated inherited style recalculations never interrupt a 140-200ms transition. */
export function holdWave(): () => void {
  holds++;
  let done = false;
  return () => {
    if (done) return;
    done = true;
    if (holds > 0) holds--;
  };
}

function visibility() {
  clearInterval(timer);
  if (document.hidden || !surfaces.size || tintNow() !== "wave") return;
  paint(true);
  timer = setInterval(paint, 110);
}

/** Attach the wave to the smallest container shared by its colored elements. */
export function waveTint(surface: HTMLElement | null) {
  if (!surface) return;
  surfaces.add(surface);
  if (surfaces.size === 1) {
    document.addEventListener("visibilitychange", visibility);
    offTint = onTint(visibility);
    visibility();
  } else {
    surface.style.setProperty("--wave-h", lastHue || quantizedHue());
  }
  return () => {
    surfaces.delete(surface);
    if (!surfaces.size) {
      document.removeEventListener("visibilitychange", visibility);
      offTint?.();
      clearInterval(timer);
      lastHue = "";
    }
  };
}
