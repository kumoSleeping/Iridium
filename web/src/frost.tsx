// Living four-season atmosphere for the composer (frost.css):
//   spring — drifting watercolour sakura petals, soft petal-rested rim, delicate corner blossoms
//   summer — gossamer sun-shower rain threads & top-rim ripples (+ fireflies in dark), corner bamboo & light caustics
//   autumn — graceful smooth-lobed crimson maple & golden ginkgo leaves, soft autumn rim, corner foliage
//   winter — layered falling snow, sculpted sunlit glacial snowdrift cap, 3D-etched corner frost ferns
//
// Low-overhead architecture:
// - Corner-bounded O(1) tiles (frost-tr / frost-bl): zero steady-state redraws once grown.
// - Smooth staggered cross-dissolve between seasons (manual switch or slow "flow" cycle):
//   outgoing leaves/petals/frost recede item-by-item while the incoming season buds from the opposite side,
//   reusing the same canvases with zero extra offscreen tiles and releasing outgoing state once settled.
// - Shared pre-rendered sprite atlases (< 5 KB per active season/theme): zero per-frame gradient churn.
// - Zero getBoundingClientRect / getComputedStyle inside rAF; adaptive 30fps / 60fps cadence.
// - Pauses automatically when hidden, offscreen or [data-still]; frees GPU buffers on unmount.
import { memo, useEffect, useRef } from "react";
import { useChoices, useFun } from "./fun";
import { FLOW_FADE, FLOW_HOLD, flowSeason, frost, SEASONS, type Frost } from "./season";
import { useMinute } from "./ui";
import "./frost.css";

export type FlowTiming = { hold: number; fade: number; manualFade?: number };

export function useFrost() {
  const { season } = useChoices();
  return frost(season, new Date(useMinute()));
}

export const SeasonalBackdrop = memo(function SeasonalBackdrop({ quiet, burst }: { quiet: boolean; burst?: boolean }) {
  const enabled = useFun();
  const { season } = useChoices();
  const scene = useFrost();
  return enabled && scene ? <Snow scene={scene} flow={season === "flow"} quiet={quiet} burst={burst} /> : null;
});

const clamp01 = (v: number) => (v <= 0 ? 0 : v >= 1 ? 1 : v);
const smoothstep = (v: number) => {
  const x = clamp01(v);
  return x * x * (3 - 2 * x);
};

type RGB = readonly [number, number, number];
type Palette = {
  core: RGB;
  accent: RGB;
  accent2: RGB;
  glow: RGB;
  rimTop: RGB;
  rimShade: RGB;
  flake: RGB;
  flake2: RGB;
  glint: RGB;
};

const PALETTES: Record<Frost, { light: Palette; dark: Palette }> = {
  spring: {
    light: {
      core: [154, 134, 138], // slender cherry twig
      accent: [216, 136, 160], // sakura blush rim
      accent2: [236, 186, 146], // warm stamen pollen tint
      glow: [246, 204, 218], // airy petal mist
      rimTop: [255, 250, 252],
      rimShade: [238, 182, 200],
      flake: [236, 164, 188], // sakura petal blush
      flake2: [250, 214, 226], // pale petal tip
      glint: [255, 252, 254],
    },
    dark: {
      core: [208, 186, 192],
      accent: [246, 186, 208],
      accent2: [250, 222, 186],
      glow: [236, 178, 200],
      rimTop: [252, 236, 242],
      rimShade: [218, 156, 180],
      flake: [248, 194, 214],
      flake2: [254, 226, 236],
      glint: [255, 250, 252],
    },
  },
  summer: {
    light: {
      core: [104, 154, 140], // cool ink-celadon bamboo
      accent: [128, 182, 168], // translucent bamboo blade
      accent2: [148, 196, 204], // clear sun-shower rain & ripple
      glow: [192, 228, 218], // cool summer breeze veil
      rimTop: [248, 255, 253],
      rimShade: [144, 196, 190],
      flake: [134, 186, 196], // silver-aqua rain & mist
      flake2: [174, 214, 196], // sun-dappled mote
      glint: [255, 255, 255],
    },
    dark: {
      core: [176, 222, 206],
      accent: [198, 236, 222],
      accent2: [176, 224, 236],
      glow: [146, 204, 188],
      rimTop: [238, 254, 248],
      rimShade: [148, 208, 204],
      flake: [188, 230, 240], // moonlit rain thread
      flake2: [250, 244, 182], // warm twilight firefly glow
      glint: [255, 253, 234],
    },
  },
  autumn: {
    light: {
      core: [148, 114, 92], // fine autumn twig
      accent: [208, 110, 80], // soft vermilion-maple crimson
      accent2: [224, 174, 92], // luminous ginkgo gold
      glow: [242, 206, 172], // warm late-autumn haze
      rimTop: [255, 250, 244],
      rimShade: [224, 168, 122],
      flake: [214, 118, 86], // maple leaf crimson-amber
      flake2: [232, 184, 98], // ginkgo fan gold
      glint: [255, 250, 240],
    },
    dark: {
      core: [208, 174, 148],
      accent: [242, 152, 116],
      accent2: [248, 208, 130],
      glow: [224, 172, 128],
      rimTop: [252, 236, 218],
      rimShade: [214, 156, 112],
      flake: [244, 158, 122],
      flake2: [248, 210, 136],
      glint: [255, 246, 230],
    },
  },
  winter: {
    light: {
      core: [122, 156, 196], // crisp etched ice-needle spine
      accent: [152, 186, 224],
      accent2: [255, 255, 255], // 3D embossed frost specular edge
      glow: [190, 218, 248], // glacial frost veil
      rimTop: [255, 255, 255], // sunlit snow crest
      rimShade: [164, 202, 244], // glacial snow underside shadow
      flake: [148, 184, 226],
      flake2: [190, 216, 244],
      glint: [255, 255, 255],
    },
    dark: {
      core: [230, 242, 255],
      accent: [206, 228, 252],
      accent2: [255, 255, 255],
      glow: [176, 210, 248],
      rimTop: [250, 253, 255],
      rimShade: [150, 186, 228],
      flake: [238, 246, 255],
      flake2: [208, 228, 252],
      glint: [255, 254, 248],
    },
  },
};

const palOf = (scene: Frost, dark: boolean) => (dark ? PALETTES[scene].dark : PALETTES[scene].light);
const rgba = (rgb: RGB, a: number) => `rgba(${rgb[0]},${rgb[1]},${rgb[2]},${a < 0 ? 0 : a > 1 ? 1 : a.toFixed(3)})`;

function mulberry(seed: number) {
  let a = seed >>> 0;
  return () => {
    a |= 0;
    a = (a + 0x6d2b79f5) | 0;
    let t = Math.imul(a ^ (a >>> 15), 1 | a);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

// --- Refined Organic Botanical Drawing Primitives ---

function drawSakuraPetal(g: CanvasRenderingContext2D, r: number) {
  g.beginPath();
  g.moveTo(0, r * 0.92);
  g.bezierCurveTo(r * 0.84, r * 0.44, r * 0.8, -r * 0.54, r * 0.24, -r * 0.94);
  g.lineTo(0, -r * 0.56);
  g.lineTo(-r * 0.24, -r * 0.94);
  g.bezierCurveTo(-r * 0.8, -r * 0.54, -r * 0.84, r * 0.44, 0, r * 0.92);
  g.closePath();
}

// Graceful smooth-lobed Japanese momiji (5 slender organic teardrop lobes — never jagged spiky stars!)
function drawSmoothMaple(g: CanvasRenderingContext2D, r: number, pal: Palette, alpha: number, dark: boolean) {
  const lobes: readonly [number, number, number][] = [
    [0, 1.0, 0.27],
    [-0.74, 0.84, 0.24],
    [0.74, 0.84, 0.24],
    [-1.44, 0.56, 0.19],
    [1.44, 0.56, 0.19],
  ];
  const fillGrad = g.createRadialGradient(0, r * 0.1, r * 0.08, 0, -r * 0.2, r * 1.05);
  fillGrad.addColorStop(0, rgba(pal.accent2, alpha * (dark ? 0.52 : 0.65)));
  fillGrad.addColorStop(0.58, rgba(pal.accent, alpha * (dark ? 0.58 : 0.68)));
  fillGrad.addColorStop(1, rgba(pal.accent, alpha * (dark ? 0.34 : 0.42)));

  g.fillStyle = fillGrad;
  g.strokeStyle = rgba(pal.accent, alpha * (dark ? 0.62 : 0.56));
  g.lineWidth = 0.48;

  for (const [ang, lenMul, widMul] of lobes) {
    g.save();
    g.rotate(ang);
    const L = r * lenMul;
    const W = r * widMul;
    g.beginPath();
    g.moveTo(0, r * 0.14);
    g.bezierCurveTo(W * 1.15, -L * 0.22, W * 0.65, -L * 0.72, 0, -L);
    g.bezierCurveTo(-W * 0.65, -L * 0.72, -W * 1.15, -L * 0.22, 0, r * 0.14);
    g.closePath();
    g.fill();
    g.stroke();
    g.restore();
  }

  // Delicate stem + central vein hairlines
  g.strokeStyle = rgba(pal.core, alpha * 0.58);
  g.lineWidth = 0.45;
  g.lineCap = "round";
  g.beginPath();
  g.moveTo(0, r * 0.14);
  g.lineTo(0, r * 0.68);
  g.moveTo(0, r * 0.1);
  g.lineTo(0, -r * 0.68);
  g.moveTo(0, r * 0.05);
  g.lineTo(-r * 0.44, -r * 0.42);
  g.moveTo(0, r * 0.05);
  g.lineTo(r * 0.44, -r * 0.42);
  g.stroke();
}

// Silky watercolor fan ginkgo leaf with soft curved lobes & fine radial veins
function drawSilkyGinkgo(g: CanvasRenderingContext2D, r: number, pal: Palette, alpha: number, dark: boolean) {
  const grad = g.createLinearGradient(0, r * 0.4, 0, -r * 0.85);
  grad.addColorStop(0, rgba(pal.accent2, alpha * (dark ? 0.5 : 0.58)));
  grad.addColorStop(0.65, rgba(pal.flake2, alpha * (dark ? 0.58 : 0.72)));
  grad.addColorStop(1, rgba(pal.rimTop, alpha * (dark ? 0.3 : 0.48)));

  g.beginPath();
  g.moveTo(0, r * 0.42);
  g.bezierCurveTo(-r * 0.68, r * 0.18, -r * 1.04, -r * 0.4, -r * 0.58, -r * 0.78);
  g.bezierCurveTo(-r * 0.28, -r * 0.96, -r * 0.06, -r * 0.74, 0, -r * 0.46);
  g.bezierCurveTo(r * 0.06, -r * 0.74, r * 0.28, -r * 0.96, r * 0.58, -r * 0.78);
  g.bezierCurveTo(r * 1.04, -r * 0.4, r * 0.68, r * 0.18, 0, r * 0.42);
  g.closePath();
  g.fillStyle = grad;
  g.fill();
  g.strokeStyle = rgba(pal.accent2, alpha * (dark ? 0.6 : 0.58));
  g.lineWidth = 0.48;
  g.stroke();

  // Hair-thin stem + 3 delicate fan veins
  g.strokeStyle = rgba(pal.core, alpha * 0.52);
  g.lineWidth = 0.42;
  g.lineCap = "round";
  g.beginPath();
  g.moveTo(0, r * 0.42);
  g.lineTo(0, r * 0.86);
  g.moveTo(0, r * 0.34);
  g.lineTo(-r * 0.38, -r * 0.46);
  g.moveTo(0, r * 0.34);
  g.lineTo(r * 0.38, -r * 0.46);
  g.stroke();
}

function drawBambooLeaf(g: CanvasRenderingContext2D, len: number, width: number) {
  g.beginPath();
  g.moveTo(0, 0);
  g.quadraticCurveTo(len * 0.34, -width, len, 0);
  g.quadraticCurveTo(len * 0.34, width, 0, 0);
  g.closePath();
}

// --- Shared pre-rendered seasonal sprite atlas (< 5 KB per active season/theme) ---
const SPRITE_SIZE = 28;
const spriteCache = new Map<string, HTMLCanvasElement[]>();
function getSprites(scene: Frost, dark: boolean): HTMLCanvasElement[] {
  const key = `${scene}:${dark ? "d" : "l"}`;
  const hit = spriteCache.get(key);
  if (hit) return hit;

  const pal = palOf(scene, dark);
  const make = (draw: (g: CanvasRenderingContext2D, m: number) => void) => {
    const c = document.createElement("canvas");
    c.width = SPRITE_SIZE;
    c.height = SPRITE_SIZE;
    const g = c.getContext("2d");
    if (g) draw(g, SPRITE_SIZE * 0.5);
    return c;
  };

  let set: HTMLCanvasElement[];
  if (scene === "spring") {
    const pollen = make((g, m) => {
      const rg = g.createRadialGradient(m, m, 0.4, m, m, 5.4);
      rg.addColorStop(0, rgba(pal.glint, 0.95));
      rg.addColorStop(0.5, rgba(pal.flake, 0.55));
      rg.addColorStop(1, rgba(pal.flake, 0));
      g.fillStyle = rg;
      g.beginPath();
      g.arc(m, m, 5.4, 0, Math.PI * 2);
      g.fill();
    });
    const petalA = make((g, m) => {
      g.translate(m, m);
      drawSakuraPetal(g, 8.2);
      const pg = g.createLinearGradient(0, 7, 0, -8);
      pg.addColorStop(0, rgba(pal.accent, 0.84));
      pg.addColorStop(0.55, rgba(pal.flake, 0.82));
      pg.addColorStop(1, rgba(pal.rimTop, 0.9));
      g.fillStyle = pg;
      g.fill();
      g.strokeStyle = rgba(pal.accent, 0.55);
      g.lineWidth = 0.65;
      g.stroke();
    });
    const petalB = make((g, m) => {
      g.translate(m, m);
      drawSakuraPetal(g, 7.0);
      const pg = g.createLinearGradient(0, 6, 0, -7);
      pg.addColorStop(0, rgba(pal.flake, 0.85));
      pg.addColorStop(1, rgba(pal.rimTop, 0.94));
      g.fillStyle = pg;
      g.fill();
      g.strokeStyle = rgba(pal.accent, 0.42);
      g.lineWidth = 0.6;
      g.stroke();
    });
    set = [pollen, petalA, petalB];
  } else if (scene === "summer") {
    // 0: gossamer slanted sun-shower rain streak (drawn rotated/slanted directly via sprite!)
    const rainThread = make((g, m) => {
      const lg = g.createLinearGradient(m + 2.5, m - 10, m - 2.5, m + 10);
      lg.addColorStop(0, rgba(pal.flake, 0));
      lg.addColorStop(0.5, rgba(pal.flake, dark ? 0.72 : 0.78));
      lg.addColorStop(0.85, rgba(pal.glint, dark ? 0.9 : 0.85));
      lg.addColorStop(1, rgba(pal.flake, 0));
      g.strokeStyle = lg;
      g.lineWidth = 1.05;
      g.lineCap = "round";
      g.beginPath();
      g.moveTo(m + 2.4, m - 10);
      g.lineTo(m - 2.4, m + 10);
      g.stroke();
    });
    // 1: soft glowing firefly orb (dark) / sunlit mist-sparkle (light)
    const firefly = make((g, m) => {
      const rg = g.createRadialGradient(m, m, 0.4, m, m, 9.2);
      rg.addColorStop(0, rgba(pal.glint, 1));
      rg.addColorStop(0.3, rgba(pal.flake2, dark ? 0.88 : 0.58));
      rg.addColorStop(1, rgba(pal.flake2, 0));
      g.fillStyle = rg;
      g.beginPath();
      g.arc(m, m, 9.2, 0, Math.PI * 2);
      g.fill();
    });
    // 2: fine mist sparkle
    const mistDot = make((g, m) => {
      const rg = g.createRadialGradient(m, m, 0.3, m, m, 5.2);
      rg.addColorStop(0, rgba(pal.glint, 0.92));
      rg.addColorStop(0.5, rgba(pal.accent, 0.45));
      rg.addColorStop(1, rgba(pal.accent, 0));
      g.fillStyle = rg;
      g.beginPath();
      g.arc(m, m, 5.2, 0, Math.PI * 2);
      g.fill();
    });
    set = [rainThread, firefly, mistDot];
  } else if (scene === "autumn") {
    const speck = make((g, m) => {
      const rg = g.createRadialGradient(m, m, 0.4, m, m, 4.8);
      rg.addColorStop(0, rgba(pal.flake2, 0.95));
      rg.addColorStop(0.55, rgba(pal.flake, 0.45));
      rg.addColorStop(1, rgba(pal.flake, 0));
      g.fillStyle = rg;
      g.beginPath();
      g.arc(m, m, 4.8, 0, Math.PI * 2);
      g.fill();
    });
    const ginkgo = make((g, m) => {
      g.translate(m, m);
      drawSilkyGinkgo(g, 9.2, pal, 0.95, dark);
    });
    const maple = make((g, m) => {
      g.translate(m, m);
      drawSmoothMaple(g, 9.5, pal, 0.95, dark);
    });
    set = [speck, ginkgo, maple];
  } else {
    const mote = make((g, m) => {
      const rg = g.createRadialGradient(m, m, 0.4, m, m, 5.4);
      rg.addColorStop(0, rgba(pal.flake, 1));
      rg.addColorStop(0.52, rgba(pal.flake, 0.52));
      rg.addColorStop(1, rgba(pal.flake, 0));
      g.fillStyle = rg;
      g.beginPath();
      g.arc(m, m, 5.4, 0, Math.PI * 2);
      g.fill();
    });
    const pearl = make((g, m) => {
      const rg = g.createRadialGradient(m, m, 0.6, m, m, 7.6);
      rg.addColorStop(0, rgba(dark ? pal.glint : pal.rimTop, 1));
      rg.addColorStop(0.45, rgba(pal.flake, dark ? 0.55 : 0.72));
      rg.addColorStop(1, rgba(pal.flake, 0));
      g.fillStyle = rg;
      g.beginPath();
      g.arc(m, m, 7.6, 0, Math.PI * 2);
      g.fill();
    });
    const crystal = make((g, m) => {
      g.strokeStyle = rgba(pal.flake, 0.96);
      g.lineWidth = 1.1;
      g.lineCap = "round";
      g.beginPath();
      for (let i = 0; i < 6; i++) {
        const a = (i * Math.PI) / 3;
        const dx = Math.cos(a) * 8.2;
        const dy = Math.sin(a) * 8.2;
        g.moveTo(m, m);
        g.lineTo(m + dx, m + dy);
        // tiny side branch on each arm for refined snowflake silhouette
        const bx = m + Math.cos(a) * 4.8;
        const by = m + Math.sin(a) * 4.8;
        g.moveTo(bx, by);
        g.lineTo(bx + Math.cos(a + 0.85) * 2.4, by + Math.sin(a + 0.85) * 2.4);
        g.moveTo(bx, by);
        g.lineTo(bx + Math.cos(a - 0.85) * 2.4, by + Math.sin(a - 0.85) * 2.4);
      }
      g.stroke();
      g.fillStyle = rgba(pal.glint, 0.95);
      g.beginPath();
      g.arc(m, m, 1.15, 0, Math.PI * 2);
      g.fill();
    });
    set = [mote, pearl, crystal];
  }

  spriteCache.set(key, set);
  return set;
}

// --- Corner Tile Geometry Generators (O(1) bounded top-right + bottom-left tiles) ---

type Seg = { x1: number; y1: number; x2: number; y2: number; w: number; a: number; birth: number };
type Grain = { x: number; y: number; r: number; a: number; birth: number };
type Ornament = {
  kind: "sakura" | "petal" | "bud" | "bamboo" | "caustic" | "maple" | "ginkgo" | "iceplum";
  x: number;
  y: number;
  r: number;
  rot: number;
  birth: number;
  a: number;
};
type Bucket = { segs: Seg[]; grains: Grain[]; ornaments: Ornament[] };

function generateTileArt(scene: Frost, tw: number, bw: number, h: number): { tr: Bucket; bl: Bucket } {
  const seed = scene === "spring" ? 3037 : scene === "summer" ? 6073 : scene === "autumn" ? 9097 : 20287;
  const rnd = mulberry(seed);
  const tr: Bucket = { segs: [], grains: [], ornaments: [] };
  const bl: Bucket = { segs: [], grains: [], ornaments: [] };
  const tall = h > 68;

  if (scene === "winter") {
    // De-cluttered, architectural crystalline frost: fewer, cleaner, clearly separated ice ferns
    // with generous negative space between branches so every crystal structure reads crisply.
    const branchAngle = 1.02;
    const curveAmt = 0.055;
    const grow = (target: Bucket, x: number, y: number, angle: number, len: number, width: number, depth: number, maxDepth: number, b0: number, bSpan: number, alpha: number) => {
      const steps = depth === 0 ? 7 : depth === 1 ? 3 : 2;
      let cx = x, cy = y, ca = angle;
      const stepLen = len / steps;
      const curveDir = (rnd() < 0.5 ? -1 : 1) * curveAmt;
      for (let i = 0; i < steps; i++) {
        const frac = i / steps;
        const nx = cx + Math.cos(ca) * stepLen;
        const ny = cy + Math.sin(ca) * stepLen;
        const sb = b0 + frac * bSpan;
        const sw = Math.max(0.22, width * (1 - frac * 0.68));
        const sa = alpha * (1 - frac * 0.44);
        target.segs.push({ x1: cx, y1: cy, x2: nx, y2: ny, w: sw, a: sa, birth: sb });
        if (depth === 0 && rnd() < 0.55) {
          const sp = 2.8 * (0.4 + rnd());
          const ga = ca + (rnd() - 0.5) * Math.PI;
          target.grains.push({ x: cx + (nx - cx) * rnd() + Math.cos(ga) * sp, y: cy + (ny - cy) * rnd() + Math.sin(ga) * sp, r: 0.34 + rnd() * 0.52, a: sa * (0.28 + rnd() * 0.38), birth: sb + 0.04 });
        }
        if (depth < maxDepth && i >= 1 && (depth === 0 || i === 1)) {
          const sides = depth === 0 ? [-1, 1] : [rnd() < 0.5 ? -1 : 1];
          for (const side of sides) {
            if (rnd() < (depth === 0 ? 0.86 : 0.55)) {
              const subLen = len * (depth === 0 ? 0.3 + rnd() * 0.18 : 0.32 + rnd() * 0.16) * (1 - frac * 0.45);
              if (subLen > 3.0) grow(target, nx, ny, ca + side * (branchAngle * (0.9 + (rnd() - 0.5) * 0.14)), subLen, sw * 0.65, depth + 1, maxDepth, sb + 0.04, Math.max(0.1, bSpan * 0.58), sa * 0.82);
            }
          }
        }
        cx = nx; cy = ny; ca += curveDir + (rnd() - 0.5) * 0.035;
      }
    };

    // 5 cleanly separated primary ice ferns fanning gracefully from the top-right corner (no tangled overlap!)
    const trAnchors = [
      { x: tw - 6, y: 0.5, ang: Math.PI * 0.76, len: Math.min(h * 0.78, 56), w: 0.96, a: 0.8 },
      { x: tw - 32, y: 0.5, ang: Math.PI * 0.64, len: Math.min(h * 0.62, 42), w: 0.82, a: 0.64 },
      { x: tw - 68, y: 0.5, ang: Math.PI * 0.58, len: Math.min(h * 0.44, 28), w: 0.66, a: 0.44 },
      { x: tw - 108, y: 0.5, ang: Math.PI * 0.56, len: Math.min(h * 0.28, 19), w: 0.5, a: 0.26 },
      { x: tw - 0.5, y: 14, ang: Math.PI * 0.9, len: Math.min(tw * 0.34, 46), w: 0.88, a: 0.7 },
    ];
    if (tall) {
      trAnchors.push({ x: tw - 0.5, y: h * 0.58, ang: Math.PI * 1.04, len: 30, w: 0.68, a: 0.44 });
    }
    for (const a of trAnchors) grow(tr, a.x, a.y, a.ang, a.len, a.w, 0, 2, rnd() * 0.1, 0.54 + rnd() * 0.2, a.a);

    // Bottom-left: just 2 clean crystalline ferns tucked delicately into the bottom-left arc
    grow(bl, 3, h - 1, -Math.PI * 0.24, Math.min(h * 0.48, 28), 0.76, 0, 2, 0.08, 0.52, 0.52);
    grow(bl, 18, h - 0.5, -Math.PI * 0.36, Math.min(h * 0.32, 19), 0.6, 0, 1, 0.16, 0.48, 0.36);

    // Sparse crisp frost-sugar micro-glints (half the old count for clean crystalline clarity)
    for (let i = 0; i < 42; i++) {
      const d = Math.pow(rnd(), 1.8);
      tr.grains.push({ x: tw - d * tw * 0.92, y: Math.pow(rnd(), 1.25) * h, r: 0.32 + rnd() * 0.62, a: (1 - d) * (0.14 + rnd() * 0.26), birth: d * 0.6 });
    }
    for (let i = 0; i < 12; i++) {
      const d = Math.pow(rnd(), 1.8);
      bl.grains.push({ x: d * bw * 0.78, y: h - Math.pow(rnd(), 1.5) * h * 0.68, r: 0.32 + rnd() * 0.56, a: (1 - d) * (0.14 + rnd() * 0.24), birth: d * 0.6 });
    }
    return { tr, bl };
  }

  if (scene === "spring") {
    // Whisper-fine single corner twig + layered watercolor sakura blooms & airy scattered petals
    const growTwig = (target: Bucket, x: number, y: number, angle: number, len: number, width: number, depth: number, b0: number, bSpan: number, alpha: number) => {
      const steps = depth === 0 ? 6 : 3;
      let cx = x, cy = y, ca = angle;
      const stepLen = len / steps;
      const curve = (depth === 0 ? 0.055 : 0.085) * (rnd() < 0.5 ? -1 : 1);
      for (let i = 0; i < steps; i++) {
        const frac = i / steps;
        const nx = cx + Math.cos(ca) * stepLen;
        const ny = cy + Math.sin(ca) * stepLen;
        const sb = b0 + frac * bSpan;
        const sw = Math.max(0.26, width * (1 - frac * 0.64));
        const sa = alpha * (1 - frac * 0.42);
        target.segs.push({ x1: cx, y1: cy, x2: nx, y2: ny, w: sw, a: sa, birth: sb });
        if (depth === 0 && i === 3) {
          growTwig(target, nx, ny, ca - 0.52, len * 0.32, sw * 0.66, 1, sb + 0.08, bSpan * 0.5, sa * 0.85);
        }
        if (i === 2 || i === 4) {
          target.ornaments.push({
            kind: i === 2 ? "sakura" : "bud",
            x: nx + (rnd() - 0.5) * 3,
            y: ny + (rnd() - 0.5) * 3,
            r: (i === 2 ? 4.8 : 3.4) + rnd() * 1.1,
            rot: rnd() * Math.PI * 2,
            birth: sb + 0.1,
            a: sa * 0.92,
          });
        }
        cx = nx; cy = ny; ca += curve + (rnd() - 0.5) * 0.05;
      }
      target.ornaments.push({
        kind: depth === 0 ? "sakura" : "bud",
        x: cx,
        y: cy,
        r: (depth === 0 ? 5.2 : 3.5) + rnd() * 1.0,
        rot: rnd() * Math.PI * 2,
        birth: b0 + bSpan * 0.82,
        a: alpha * 0.9,
      });
    };

    growTwig(tr, tw - 4, 2, Math.PI * 0.86, Math.min(tw * 0.38, tall ? 70 : 58), 0.72, 0, 0.02, 0.48, 0.5);

    const trPetals: readonly [number, number, number][] = tall
      ? [[tw - 24, 16, 4.8], [tw - 50, 12, 4.0], [tw - 82, 18, 4.4], [tw - 118, 13, 3.4], [tw - 38, 38, 4.6], [tw - 70, 44, 3.8], [tw - 16, 56, 4.0], [tw - 98, 34, 3.2], [tw - 146, 20, 2.9]]
      : [[tw - 22, 12, 4.4], [tw - 48, 10, 3.8], [tw - 78, 16, 4.2], [tw - 112, 11, 3.2], [tw - 34, 31, 4.2], [tw - 66, 34, 3.5], [tw - 96, 28, 3.0], [tw - 142, 18, 2.7]];
    for (let i = 0; i < trPetals.length; i++) {
      const [px, py, pr] = trPetals[i]!;
      tr.ornaments.push({ kind: "petal", x: px, y: py, r: pr, rot: rnd() * Math.PI * 2, birth: 0.14 + i * 0.07, a: 0.62 + rnd() * 0.28 });
    }

    const blPetals: readonly [number, number, number][] = [
      [11, h - 10, 4.0],
      [23, h - 7, 3.2],
      [16, h - 22, 2.9],
    ];
    for (let i = 0; i < blPetals.length; i++) {
      const [px, py, pr] = blPetals[i]!;
      bl.ornaments.push({ kind: "petal", x: px, y: py, r: pr, rot: rnd() * Math.PI * 2, birth: 0.18 + i * 0.12, a: 0.54 + rnd() * 0.24 });
    }

    for (let i = 0; i < 34; i++) {
      const d = Math.pow(rnd(), 1.7);
      tr.grains.push({ x: tw - d * tw * 0.95, y: Math.pow(rnd(), 1.2) * h, r: 0.42 + rnd() * 0.72, a: (1 - d) * (0.16 + rnd() * 0.24), birth: d * 0.6 });
    }
    for (let i = 0; i < 10; i++) {
      const d = Math.pow(rnd(), 1.6);
      bl.grains.push({ x: d * bw * 0.75, y: h - Math.pow(rnd(), 1.4) * h * 0.65, r: 0.38 + rnd() * 0.62, a: (1 - d) * (0.14 + rnd() * 0.2), birth: d * 0.6 });
    }
    return { tr, bl };
  }

  if (scene === "summer") {
    // Cool sun-dappled translucent bamboo leaves + soft water-light caustic arcs (NO ugly green rim bubbles!)
    const addBamboo = (target: Bucket, x: number, y: number, angle: number, len: number, width: number, b0: number, alpha: number) => {
      const nodes = 2;
      let cx = x, cy = y, ca = angle;
      const segLen = len / nodes;
      for (let i = 0; i < nodes; i++) {
        const nx = cx + Math.cos(ca) * segLen;
        const ny = cy + Math.sin(ca) * segLen;
        const sb = b0 + (i / nodes) * 0.42;
        target.segs.push({ x1: cx, y1: cy, x2: nx, y2: ny, w: Math.max(0.36, width * (1 - i * 0.3)), a: alpha * (1 - i * 0.25), birth: sb });
        const leafCount = i === nodes - 1 ? 3 : 2;
        for (let l = 0; l < leafCount; l++) {
          const fan = (l - (leafCount - 1) * 0.5) * 0.46 + (rnd() - 0.5) * 0.14;
          target.ornaments.push({
            kind: "bamboo",
            x: nx,
            y: ny,
            r: (16 + rnd() * 12) * (1 - i * 0.12),
            rot: ca + fan + 0.14,
            birth: sb + 0.12 + l * 0.05,
            a: alpha * (0.64 + rnd() * 0.28),
          });
        }
        cx = nx; cy = ny; ca += (rnd() - 0.5) * 0.09;
      }
    };

    addBamboo(tr, tw - 4, 1, Math.PI * 0.82, Math.min(tw * 0.34, tall ? 62 : 46), 0.78, 0.02, 0.56);
    addBamboo(tr, tw - 48, 0.5, Math.PI * 0.68, Math.min(h * 0.58, tall ? 44 : 28), 0.64, 0.12, 0.44);
    // Floating sun-dappled translucent bamboo leaf in top-right open space
    tr.ornaments.push({ kind: "bamboo", x: tw - 102, y: 16, r: 16, rot: Math.PI * 0.72, birth: 0.32, a: 0.36 });
    tr.ornaments.push({ kind: "bamboo", x: tw - 126, y: 12, r: 12, rot: Math.PI * 0.62, birth: 0.44, a: 0.26 });

    // Soft water-light caustic ripple arcs nested delicately in the corner glass
    const caustics: readonly [number, number, number][] = tall
      ? [[tw - 36, 26, 20], [tw - 78, 18, 16], [tw - 26, 54, 15]]
      : [[tw - 36, 18, 17], [tw - 80, 14, 14], [tw - 22, 34, 12]];
    for (let i = 0; i < caustics.length; i++) {
      const [cx, cy, cr] = caustics[i]!;
      tr.ornaments.push({ kind: "caustic", x: cx, y: cy, r: cr, rot: rnd() * Math.PI, birth: 0.22 + i * 0.12, a: 0.5 });
    }

    // Bottom-left: 2 slender cool bamboo leaves tucked cleanly into the corner arc
    bl.ornaments.push({ kind: "bamboo", x: 3, y: h - 5, r: 16, rot: -0.34, birth: 0.16, a: 0.48 });
    bl.ornaments.push({ kind: "bamboo", x: 5, y: h - 3, r: 12, rot: -0.68, birth: 0.26, a: 0.38 });
    bl.ornaments.push({ kind: "caustic", x: 18, y: h - 12, r: 11, rot: 0.4, birth: 0.34, a: 0.38 });

    for (let i = 0; i < 28; i++) {
      const d = Math.pow(rnd(), 1.7);
      tr.grains.push({ x: tw - d * tw * 0.92, y: Math.pow(rnd(), 1.25) * h, r: 0.38 + rnd() * 0.66, a: (1 - d) * (0.14 + rnd() * 0.22), birth: d * 0.6 });
    }
    return { tr, bl };
  }

  // Autumn: ultra-graceful smooth-lobed crimson-amber maple & silky golden ginkgo leaves (zero spiky burrs!)
  const growAutumn = (target: Bucket, x: number, y: number, angle: number, len: number, width: number, b0: number, bSpan: number, alpha: number) => {
    const steps = 5;
    let cx = x, cy = y, ca = angle;
    const stepLen = len / steps;
    const curve = 0.055 * (rnd() < 0.5 ? -1 : 1);
    for (let i = 0; i < steps; i++) {
      const frac = i / steps;
      const nx = cx + Math.cos(ca) * stepLen;
      const ny = cy + Math.sin(ca) * stepLen;
      const sb = b0 + frac * bSpan;
      const sw = Math.max(0.26, width * (1 - frac * 0.64));
      const sa = alpha * (1 - frac * 0.42);
      target.segs.push({ x1: cx, y1: cy, x2: nx, y2: ny, w: sw, a: sa, birth: sb });
      cx = nx; cy = ny; ca += curve + (rnd() - 0.5) * 0.05;
    }
  };

  growAutumn(tr, tw - 4, 2, Math.PI * 0.86, Math.min(tw * 0.34, tall ? 62 : 50), 0.72, 0.02, 0.45, 0.46);

  const trLeaves: readonly [number, number, number, "maple" | "ginkgo", number][] = tall
    ? [
        [tw - 26, 20, 9.2, "maple", -0.35],
        [tw - 58, 16, 8.2, "ginkgo", 0.48],
        [tw - 92, 22, 7.6, "maple", -0.72],
        [tw - 130, 14, 6.4, "ginkgo", 0.22],
        [tw - 44, 48, 8.0, "ginkgo", -0.45],
        [tw - 76, 44, 6.8, "maple", 0.65],
        [tw - 18, 56, 7.2, "ginkgo", -0.9],
      ]
    : [
        [tw - 26, 15, 8.6, "maple", -0.35],
        [tw - 56, 13, 7.6, "ginkgo", 0.48],
        [tw - 90, 19, 7.2, "maple", -0.72],
        [tw - 128, 12, 6.0, "ginkgo", 0.25],
        [tw - 46, 34, 7.4, "ginkgo", -0.45],
        [tw - 78, 33, 6.4, "maple", 0.62],
      ];
  for (let i = 0; i < trLeaves.length; i++) {
    const [lx, ly, lr, lk, lrot] = trLeaves[i]!;
    tr.ornaments.push({ kind: lk, x: lx, y: ly, r: lr, rot: lrot, birth: 0.14 + i * 0.08, a: 0.62 + (i < 3 ? 0.16 : 0.04) });
  }

  bl.ornaments.push({ kind: "ginkgo", x: 14, y: h - 11, r: 7.2, rot: -0.52, birth: 0.18, a: 0.6 });
  bl.ornaments.push({ kind: "maple", x: 26, y: h - 8, r: 6.2, rot: 0.68, birth: 0.3, a: 0.5 });

  for (let i = 0; i < 34; i++) {
    const d = Math.pow(rnd(), 1.7);
    tr.grains.push({ x: tw - d * tw * 0.94, y: Math.pow(rnd(), 1.2) * h, r: 0.38 + rnd() * 0.7, a: (1 - d) * (0.14 + rnd() * 0.22), birth: d * 0.6 });
  }
  for (let i = 0; i < 10; i++) {
    const d = Math.pow(rnd(), 1.6);
    bl.grains.push({ x: d * bw * 0.75, y: h - Math.pow(rnd(), 1.4) * h * 0.65, r: 0.36 + rnd() * 0.58, a: (1 - d) * (0.12 + rnd() * 0.2), birth: d * 0.6 });
  }
  return { tr, bl };
}

function paintTile(
  ctx: CanvasRenderingContext2D,
  scene: Frost,
  bucket: Bucket,
  w: number,
  h: number,
  dark: boolean,
  growth: number,
  isTR: boolean,
  clear = true,
  fade = 0,
) {
  const pal = palOf(scene, dark);
  if (clear) ctx.clearRect(0, 0, w, h);
  if (fade >= 0.999 || growth <= 0.001) return;

  // Staggered item-by-item receding fade: outer petals/leaves dissolve first, inner corner stems last.
  const fading = fade > 0;
  const keepAt = (birth: number) => {
    const start = (1 - Math.min(0.86, birth)) * 0.54;
    return 1 - smoothstep((fade - start) / 0.44);
  };

  const gx = isTR ? w - 2 : 2;
  const gy = isTR ? 2 : h - 2;
  const grad = ctx.createRadialGradient(gx, gy, 1.5, gx, gy, w * 0.96);
  const peak = isTR ? (dark ? 0.14 : 0.24) : dark ? 0.095 : 0.16;
  const glowVis = fading ? 1 - smoothstep(fade * 1.05) : growth;
  if (glowVis > 0.005) {
    grad.addColorStop(0, rgba(pal.glow, peak * glowVis));
    grad.addColorStop(0.45, rgba(pal.glow, peak * 0.35 * glowVis));
    grad.addColorStop(1, rgba(pal.glow, 0));
    ctx.fillStyle = grad;
    ctx.fillRect(0, 0, w, h);
  }

  ctx.lineCap = "round";
  for (const s of bucket.segs) {
    let segP: number;
    let vis: number;
    if (fading) {
      const k = keepAt(s.birth);
      if (k <= 0.01) continue;
      segP = 0.28 + 0.72 * k;
      vis = k;
    } else {
      if (growth <= s.birth) continue;
      segP = Math.min(1, (growth - s.birth) / 0.22);
      vis = segP;
    }
    const ex = s.x1 + (s.x2 - s.x1) * segP;
    const ey = s.y1 + (s.y2 - s.y1) * segP;
    const a = s.a * vis * (scene === "winter" ? (dark ? 0.58 : 0.72) : dark ? 0.44 : 0.48);
    if (a < 0.01) continue;

    if (scene === "winter" && s.w > 0.52) {
      // 3D embossed glass-etch highlight beside main glacial ice spines!
      ctx.strokeStyle = dark ? rgba(pal.glow, a * 0.34) : rgba(pal.accent2, Math.min(0.92, a * 1.15));
      ctx.lineWidth = s.w * (dark ? 2.3 : 1.75);
      ctx.beginPath();
      ctx.moveTo(s.x1 - 0.45, s.y1 - 0.45);
      ctx.lineTo(ex - 0.45, ey - 0.45);
      ctx.stroke();
    }
    ctx.strokeStyle = rgba(pal.core, a);
    ctx.lineWidth = s.w;
    ctx.beginPath();
    ctx.moveTo(s.x1, s.y1);
    ctx.lineTo(ex, ey);
    ctx.stroke();
  }

  for (const o of bucket.ornaments) {
    let scale: number;
    let a: number;
    let driftX = 0;
    let driftY = 0;
    if (fading) {
      const k = keepAt(o.birth);
      if (k <= 0.01) continue;
      scale = 0.8 + 0.2 * k;
      a = o.a * k;
      driftX = (isTR ? -1 : 1) * (1 - k) * 2.4;
      driftY = (1 - k) * 2.8;
    } else {
      if (growth <= o.birth) continue;
      const p = Math.min(1, (growth - o.birth) / 0.26);
      scale = 0.48 + 0.52 * (1 - (1 - p) * (1 - p));
      a = o.a * p;
    }
    ctx.save();
    ctx.translate(o.x + driftX, o.y + driftY);
    ctx.rotate(o.rot);
    ctx.scale(scale, scale);

    if (o.kind === "iceplum") {
      const ia = (dark ? 0.34 : 0.36) * (a / Math.max(0.01, o.a));
      ctx.strokeStyle = rgba(pal.core, ia);
      ctx.fillStyle = rgba(pal.glow, ia * 0.45);
      ctx.lineWidth = 0.5;
      for (let i = 0; i < 5; i++) {
        ctx.save();
        ctx.rotate((i * Math.PI * 2) / 5);
        ctx.beginPath();
        ctx.ellipse(0, -o.r * 0.54, o.r * 0.25, o.r * 0.38, 0, 0, Math.PI * 2);
        ctx.fill();
        ctx.stroke();
        ctx.restore();
      }
    } else if (o.kind === "sakura") {
      // Exquisite silkscreen 5-petal sakura bloom: soft watercolor wash, delicate inner blush veins & filament stamens
      for (let i = 0; i < 5; i++) {
        ctx.save();
        ctx.rotate((i * Math.PI * 2) / 5);
        ctx.translate(0, -o.r * 0.48);
        drawSakuraPetal(ctx, o.r * 0.48);
        const pg = ctx.createLinearGradient(0, o.r * 0.44, 0, -o.r * 0.46);
        pg.addColorStop(0, rgba(pal.accent, a * (dark ? 0.58 : 0.72)));
        pg.addColorStop(0.5, rgba(pal.flake2, a * (dark ? 0.48 : 0.82)));
        pg.addColorStop(1, rgba(pal.rimTop, a * (dark ? 0.35 : 0.92)));
        ctx.fillStyle = pg;
        ctx.fill();
        ctx.strokeStyle = rgba(pal.accent, a * 0.48);
        ctx.lineWidth = 0.42;
        ctx.stroke();
        // Whisper-fine inner petal vein
        ctx.strokeStyle = rgba(pal.accent, a * 0.3);
        ctx.lineWidth = 0.32;
        ctx.beginPath();
        ctx.moveTo(0, o.r * 0.34);
        ctx.lineTo(0, -o.r * 0.08);
        ctx.stroke();
        ctx.restore();
      }
      // Fine filament stamens with warm pollen tips
      ctx.strokeStyle = rgba(pal.accent, a * 0.55);
      ctx.fillStyle = rgba(pal.accent2, a * 0.95);
      ctx.lineWidth = 0.34;
      for (let s = 0; s < 5; s++) {
        const sa = (s * Math.PI * 2) / 5 + 0.3;
        const sl = o.r * 0.26;
        ctx.beginPath();
        ctx.moveTo(0, 0);
        ctx.lineTo(Math.cos(sa) * sl, Math.sin(sa) * sl);
        ctx.stroke();
        ctx.beginPath();
        ctx.arc(Math.cos(sa) * sl, Math.sin(sa) * sl, 0.45, 0, Math.PI * 2);
        ctx.fill();
      }
    } else if (o.kind === "petal") {
      drawSakuraPetal(ctx, o.r);
      const pg = ctx.createLinearGradient(0, o.r * 0.8, 0, -o.r * 0.85);
      pg.addColorStop(0, rgba(pal.flake, a * (dark ? 0.58 : 0.76)));
      pg.addColorStop(1, rgba(pal.rimTop, a * (dark ? 0.38 : 0.9)));
      ctx.fillStyle = pg;
      ctx.fill();
      ctx.strokeStyle = rgba(pal.accent, a * 0.48);
      ctx.lineWidth = 0.45;
      ctx.stroke();
    } else if (o.kind === "bud") {
      ctx.fillStyle = rgba(pal.flake, a * (dark ? 0.52 : 0.68));
      ctx.strokeStyle = rgba(pal.accent, a * 0.58);
      ctx.lineWidth = 0.46;
      ctx.beginPath();
      ctx.ellipse(0, 0, o.r * 0.32, o.r * 0.52, 0, 0, Math.PI * 2);
      ctx.fill();
      ctx.stroke();
    } else if (o.kind === "bamboo") {
      drawBambooLeaf(ctx, o.r, o.r * 0.17);
      const bg = ctx.createLinearGradient(0, 0, o.r, 0);
      bg.addColorStop(0, rgba(pal.core, a * (dark ? 0.34 : 0.36)));
      bg.addColorStop(0.65, rgba(pal.accent, a * (dark ? 0.24 : 0.28)));
      bg.addColorStop(1, rgba(pal.glow, a * 0.12));
      ctx.fillStyle = bg;
      ctx.fill();
      ctx.strokeStyle = rgba(pal.core, a * (dark ? 0.48 : 0.52));
      ctx.lineWidth = 0.46;
      ctx.stroke();
      ctx.strokeStyle = rgba(pal.core, a * 0.3);
      ctx.lineWidth = 0.36;
      ctx.beginPath();
      ctx.moveTo(1, 0);
      ctx.lineTo(o.r * 0.82, 0);
      ctx.stroke();
    } else if (o.kind === "caustic") {
      // Soft water-light ripple arc refracting on summer glass (airy & crystalline)
      ctx.strokeStyle = rgba(pal.accent2, a * (dark ? 0.26 : 0.32));
      ctx.lineWidth = 0.65;
      ctx.beginPath();
      ctx.arc(0, 0, o.r, -0.7, 0.9);
      ctx.stroke();
      ctx.strokeStyle = rgba(pal.glint, a * (dark ? 0.22 : 0.58));
      ctx.lineWidth = 0.5;
      ctx.beginPath();
      ctx.arc(0, 0, o.r * 0.68, -0.4, 0.7);
      ctx.stroke();
    } else if (o.kind === "maple") {
      drawSmoothMaple(ctx, o.r, pal, a, dark);
    } else if (o.kind === "ginkgo") {
      drawSilkyGinkgo(ctx, o.r, pal, a, dark);
    }
    ctx.restore();
  }

  // Batched micro dust / pollen / frost grains (2 draw calls total)
  const grainFade = fading ? 1 - smoothstep(fade / 0.76) : 1;
  if (grainFade > 0.01) {
    const gCol = scene === "winter" ? pal.core : pal.accent;
    const gMul = (scene === "winter" ? (dark ? 0.62 : 0.68) : dark ? 0.4 : 0.42) * grainFade;
    ctx.beginPath();
    ctx.fillStyle = rgba(gCol, 0.28 * gMul);
    for (const g of bucket.grains) {
      if ((!fading && growth <= g.birth) || g.a >= 0.36) continue;
      ctx.moveTo(g.x + g.r, g.y);
      ctx.arc(g.x, g.y, g.r, 0, Math.PI * 2);
    }
    ctx.fill();
    ctx.beginPath();
    ctx.fillStyle = rgba(gCol, 0.62 * gMul);
    for (const g of bucket.grains) {
      if ((!fading && growth <= g.birth) || g.a < 0.36) continue;
      ctx.moveTo(g.x + g.r, g.y);
      ctx.arc(g.x, g.y, g.r, 0, Math.PI * 2);
    }
    ctx.fill();
  }
}

function baseDriftHeight(u: number) {
  const shoulder = Math.sin(Math.min(1, u / 0.055) * Math.PI * 0.5) * Math.sin(Math.min(1, (1 - u) / 0.055) * Math.PI * 0.5);
  const wave =
    3.5 +
    1.4 * Math.sin(u * Math.PI * 3.8 + 1.5) +
    0.78 * Math.sin(u * Math.PI * 8.6 + 1.1) +
    0.34 * Math.sin(u * Math.PI * 16.5 + 0.7);
  return Math.max(0, wave * shoulder);
}

type AirParticle = {
  x: number;
  y: number;
  r: number;
  z: number;
  vx: number;
  vy: number;
  rot: number;
  spin: number;
  tumble: number;
  phase: number;
  swayFreq: number;
  swayAmp: number;
  kind: 0 | 1 | 2;
};

type RimItem = {
  u: number;
  size: number;
  rot: number;
  kind: 0 | 1;
  displaced: number;
  phase: number;
};

type Ripple = { x: number; age: number; life: number; maxR: number };
type Puff = { x: number; y: number; vx: number; vy: number; r: number; rot: number; spin: number; age: number; life: number; kind: 0 | 1 | 2 };

type SkyLayer = {
  scene: Frost;
  air: AirParticle[];
  rimItems: RimItem[];
  ripples: Ripple[];
  puffs: Puff[];
  wisp: { x: number; y: number; len: number; amp: number; speed: number; phase: number };
  driftDelta: Float32Array;
};

type TilePair = { tr: Bucket; bl: Bucket };

const MANUAL_FADE = 2.8;

export const Snow = memo(function Snow({
  scene,
  flow,
  flowTiming,
  quiet,
  burst,
  onScene,
  mixOverride,
}: {
  scene: Frost;
  flow?: boolean;
  flowTiming?: FlowTiming;
  quiet?: boolean;
  burst?: boolean;
  onScene?: (s: Frost) => void;
  /** Deterministic transition snapshot for previews/tests; omit in normal use. */
  mixOverride?: { from: Frost; to: Frost; mix: number };
}) {
  const skyRef = useRef<HTMLCanvasElement>(null);
  const clipRef = useRef<HTMLSpanElement>(null);
  const trRef = useRef<HTMLCanvasElement>(null);
  const blRef = useRef<HTMLCanvasElement>(null);
  const sceneRef = useRef(scene);
  sceneRef.current = scene;
  const flowRef = useRef(!!flow);
  flowRef.current = !!flow;
  const timingRef = useRef(flowTiming);
  timingRef.current = flowTiming;
  const onSceneRef = useRef(onScene);
  onSceneRef.current = onScene;
  const overrideRef = useRef(mixOverride);
  overrideRef.current = mixOverride;
  const quietRef = useRef(!!quiet);
  quietRef.current = !!quiet;
  const scatterRef = useRef<((strength?: number) => void) | null>(null);
  const wakeRef = useRef<(() => void) | null>(null);

  useEffect(() => {
    if (burst) scatterRef.current?.(1);
  }, [burst]);

  useEffect(() => {
    wakeRef.current?.();
  }, [scene, flow, flowTiming?.hold, flowTiming?.fade, mixOverride?.from, mixOverride?.to, mixOverride?.mix]);

  useEffect(() => {
    const skyCanvas = skyRef.current;
    const clipEl = clipRef.current;
    const trCanvas = trRef.current;
    const blCanvas = blRef.current;
    const host = clipEl?.parentElement;
    if (!skyCanvas || !clipEl || !trCanvas || !blCanvas || !host) return;

    let skyCtx: CanvasRenderingContext2D | null = null;
    let trCtx: CanvasRenderingContext2D | null = null;
    let blCtx: CanvasRenderingContext2D | null = null;
    try {
      skyCtx = skyCanvas.getContext("2d");
      trCtx = trCanvas.getContext("2d");
      blCtx = blCanvas.getContext("2d");
    } catch {
      return;
    }
    if (!skyCtx || !trCtx || !blCtx) return;

    const readDark = () => document.documentElement.dataset.theme === "dark";
    let dark = readDark();

    let trBackup: HTMLCanvasElement | null = null;
    let blBackup: HTMLCanvasElement | null = null;
    const freeBackups = () => {
      if (trBackup) { trBackup.width = 0; trBackup.height = 0; trBackup = null; }
      if (blBackup) { blBackup.width = 0; blBackup.height = 0; blBackup = null; }
    };

    let w = host.clientWidth || 360;
    let h = host.clientHeight || 52;
    let tw = Math.min(204, Math.round(w * 0.52));
    let bw = Math.min(76, Math.round(w * 0.24));
    let skyW = w + 24;
    let skyH = 88;
    let roofY = 74;
    let boxLeft = 12;
    let radius = 20;

    const BINS = 64;
    const driftBase = new Float32Array(BINS + 1);
    const roofPtsX = new Float32Array(BINS + 1);
    const roofPtsY = new Float32Array(BINS + 1);
    for (let i = 0; i <= BINS; i++) driftBase[i] = baseDriftHeight(i / BINS);

    const makeSkyLayer = (s: Frost, entering = false): SkyLayer => {
      const seed = s === "spring" ? 3307 : s === "summer" ? 6607 : s === "autumn" ? 9907 : 5519;
      const rnd = mulberry(seed);
      const baseN = s === "winter" ? 22 : s === "summer" ? 18 : 13;
      const n = Math.max(8, Math.min(baseN, Math.round(w / (s === "winter" ? 30 : s === "summer" ? 38 : 48))));
      const air: AirParticle[] = Array.from({ length: n }, (_, i) => ({
        x: 12 + rnd() * Math.max(80, skyW - 24),
        y: entering ? -4 - rnd() * 24 : rnd() * Math.max(18, roofY - 4),
        r: (s === "winter" ? 0.8 : 0.95) + rnd() * 1.35,
        z: 0.28 + rnd() * 0.72,
        vx: 0,
        vy: 0,
        rot: rnd() * Math.PI * 2,
        spin: (rnd() < 0.5 ? -1 : 1) * (0.55 + rnd() * 1.0),
        tumble: rnd() * Math.PI * 2,
        phase: rnd() * Math.PI * 2,
        swayFreq: 0.65 + rnd() * 0.95,
        swayAmp: (s === "autumn" ? 12 : 7) + rnd() * 10,
        kind:
          s === "summer"
            ? ((i < 5 ? 1 : i % 6 === 0 ? 2 : 0) as 0 | 1 | 2)
            : ((rnd() < 0.36 ? 2 : rnd() < 0.72 ? 1 : 0) as 0 | 1 | 2),
      }));

      const rimSpots =
        s === "spring"
          ? [0.16, 0.24, 0.58, 0.75, 0.84, 0.91]
          : s === "autumn"
            ? [0.19, 0.62, 0.77, 0.88]
            : [];
      const rimItems: RimItem[] = rimSpots.map((u, i) => ({
        u: u + (rnd() - 0.5) * 0.025,
        size: s === "autumn" ? 6.2 + (i % 2) * 1.3 + rnd() * 0.8 : 3.2 + (i % 2) * 1.0 + rnd() * 0.8,
        rot: (rnd() - 0.5) * 1.2,
        kind: (i % 2) as 0 | 1,
        displaced: 0,
        phase: rnd() * Math.PI * 2,
      }));

      return {
        scene: s,
        air,
        rimItems,
        ripples: [],
        puffs: [],
        wisp: {
          x: skyW * 0.35,
          y: Math.max(14, roofY * 0.38),
          len: Math.min(130, w * 0.28),
          amp: 3.4,
          speed: s === "spring" ? 16 : s === "autumn" ? 18 : 13,
          phase: 0.9,
        },
        driftDelta: new Float32Array(BINS + 1),
      };
    };

    const initialScene: Frost = overrideRef.current
      ? overrideRef.current.to
      : flowRef.current && !timingRef.current
        ? flowSeason(Date.now(), FLOW_HOLD, FLOW_FADE).from
        : sceneRef.current;

    let active: SkyLayer = makeSkyLayer(initialScene, false);
    let activeTiles: TilePair = generateTileArt(initialScene, tw, bw, h);
    let outgoing: SkyLayer | null = null;
    let outTiles: TilePair | null = null;
    let transMix = 0; // 0 = steady; 0 < transMix < 1 = cross-dissolving outgoing -> active
    let manualTrans = false; // advance the dissolve by elapsed time, independent of the flow clock
    let wasFlow = flowRef.current;
    let localFlowMs = 0; // local clock used when flowTiming is provided (e.g. settings preview)
    let reportedScene: Frost = initialScene;

    const initLocalFlow = (anchor: Frost) => {
      const ft = timingRef.current;
      if (!ft) return;
      const idx = Math.max(0, SEASONS.indexOf(anchor));
      const slot = ft.hold + ft.fade;
      // Start near the end of `hold` so the user enjoys a brief steady breath, then watches the dissolve promptly.
      localFlowMs = (idx * slot + Math.max(0, ft.hold - 2.4)) * 1000;
    };
    if (flowRef.current && timingRef.current) initLocalFlow(initialScene);

    const reportScene = (s: Frost) => {
      if (s === reportedScene) return;
      reportedScene = s;
      clipEl.dataset.scene = s;
      onSceneRef.current?.(s);
    };
    clipEl.dataset.scene = initialScene;

    const beginTransition = (next: Frost, isManual: boolean) => {
      if (next === active.scene && !outgoing) return;
      if (outgoing && outTiles && outgoing.scene === next) {
        // Reversing mid-dissolve: swap layers and invert progress so there is zero visual snap.
        const prevLayer = outgoing;
        const prevTiles = outTiles;
        outgoing = active;
        outTiles = activeTiles;
        active = prevLayer;
        activeTiles = prevTiles;
        transMix = Math.max(0.001, 1 - transMix);
      } else {
        if (!outgoing || transMix >= 0.45) {
          outgoing = active;
          outTiles = activeTiles;
        }
        active = makeSkyLayer(next, true);
        activeTiles = generateTileArt(next, tw, bw, h);
        transMix = 0.001;
      }
      manualTrans = isManual;
      freeBackups();
      tileDirty = true;
      growT = 1;
      activeBoost = Math.max(activeBoost, 0.8);
    };

    const finishTransition = () => {
      outgoing = null;
      outTiles = null;
      transMix = 0;
      manualTrans = false;
      freeBackups();
      tileDirty = true;
      reportScene(active.scene);
    };

    let tileDirty = true;
    let lastWarm = false;
    let growT = 0;
    let calm = quietRef.current ? 1 : 0;
    let breeze = 0;
    let activeBoost = 1.6;
    let t = 0;
    let visible = true;

    const ptr = { x: -999, y: -999, insideBox: false, insideStage: false, vx: 0, vy: 0 };

    const clampLayerToBounds = (layer: SkyLayer) => {
      for (const f of layer.air) {
        if (f.x > skyW - 8) f.x = 12 + (f.x % Math.max(40, skyW - 24));
        if (f.y > roofY) f.y = Math.max(0, roofY - 6);
      }
    };

    const resize = () => {
      const br = host.getBoundingClientRect();
      const sr = skyCanvas.getBoundingClientRect();
      const nw = host.clientWidth || br.width;
      const nh = host.clientHeight || br.height;
      if (!nw || !nh) return;
      const rawDpr = window.devicePixelRatio || 1;
      const frostDpr = Math.min(rawDpr, 2);
      const skyDpr = Math.min(rawDpr, 1.25);

      w = nw;
      h = nh;
      tw = Math.min(Math.round(trCanvas.clientWidth || 204), Math.round(w * 0.52));
      bw = Math.min(Math.round(blCanvas.clientWidth || 76), Math.round(w * 0.24));
      skyW = sr.width || w + 24;
      skyH = sr.height || 88;
      roofY = br.top && sr.top ? Math.max(18, br.top - sr.top) : 74;
      boxLeft = br.left && sr.left ? br.left - sr.left : 12;
      radius = parseFloat(getComputedStyle(host).borderTopLeftRadius) || 20;

      trCanvas.width = Math.max(1, Math.round(tw * frostDpr));
      trCanvas.height = Math.max(1, Math.round(h * frostDpr));
      trCtx.setTransform(frostDpr, 0, 0, frostDpr, 0, 0);

      blCanvas.width = Math.max(1, Math.round(bw * frostDpr));
      blCanvas.height = Math.max(1, Math.round(h * frostDpr));
      blCtx.setTransform(frostDpr, 0, 0, frostDpr, 0, 0);

      skyCanvas.width = Math.max(1, Math.round(skyW * skyDpr));
      skyCanvas.height = Math.max(1, Math.round(skyH * skyDpr));
      skyCtx.setTransform(skyDpr, 0, 0, skyDpr, 0, 0);

      freeBackups();
      activeTiles = generateTileArt(active.scene, tw, bw, h);
      if (outgoing) {
        outTiles = generateTileArt(outgoing.scene, tw, bw, h);
        clampLayerToBounds(outgoing);
      }
      active = makeSkyLayer(active.scene, false);
      tileDirty = true;
      activeBoost = Math.max(activeBoost, 1.2);
    };
    resize();

    const scatter = (strength = 1) => {
      const layer = active;
      const s = layer.scene;
      const count = Math.round((s === "winter" ? 14 : 10) * strength);
      breeze = Math.min(1, breeze + 0.85 * strength);
      activeBoost = 2.0;
      for (const item of layer.rimItems) item.displaced = Math.min(1, item.displaced + 0.78 * strength);
      if (s === "summer") {
        for (let i = 0; i < 6; i++) {
          layer.ripples.push({ x: boxLeft + w * (0.14 + i * 0.14 + Math.random() * 0.05), age: 0, life: 0.55 + Math.random() * 0.25, maxR: 11 + Math.random() * 6 });
        }
      }
      for (let i = 0; i < count; i++) {
        const u = 0.08 + Math.random() * 0.84;
        const bin = Math.round(u * BINS);
        layer.driftDelta[bin] = Math.max(-2.6, layer.driftDelta[bin]! - 1.4 * strength);
        layer.puffs.push({
          x: boxLeft + u * w,
          y: roofY - 2 - Math.random() * 2.5,
          vx: (Math.random() - 0.5) * 44 - (s === "autumn" || s === "spring" ? 14 : 8),
          vy: -(s === "summer" ? 18 : 12) - Math.random() * 22,
          r: 0.9 + Math.random() * 1.2,
          rot: Math.random() * Math.PI * 2,
          spin: (Math.random() - 0.5) * 4,
          age: 0,
          life: 0.72 + Math.random() * 0.48,
          kind: (Math.random() < 0.5 ? 1 : 2) as 1 | 2,
        });
      }
      kickLoop();
    };
    scatterRef.current = scatter;

    const drawLayer = (layer: SkyLayer, dt: number, mode: "steady" | "out" | "in", progress: number) => {
      const s = layer.scene;
      const pal = palOf(s, dark);
      const sprites = getSprites(s, dark);

      for (let i = 0; i <= BINS; i++) {
        const v = layer.driftDelta[i]!;
        if (v !== 0) {
          const next = v * Math.max(0, 1 - dt * 0.35);
          layer.driftDelta[i] = Math.abs(next) < 0.01 ? 0 : next;
        }
      }
      for (const item of layer.rimItems) {
        if (item.displaced > 0) item.displaced = Math.max(0, item.displaced - dt * 0.22);
      }

      const gust = 0.62 + 0.28 * Math.sin(t * 0.48) + breeze * 0.52;
      const airMaster = 1 - calm * 0.55;
      const wispFade = mode === "steady" ? 1 : mode === "out" ? 1 - smoothstep(progress / 0.65) : smoothstep((progress - 0.24) / 0.72);

      // Single whisper-thin seasonal breeze ribbon high above the roof
      layer.wisp.x -= layer.wisp.speed * gust * dt;
      if (layer.wisp.x + layer.wisp.len < boxLeft - 10) layer.wisp.x = boxLeft + w + 18;
      const wMid = layer.wisp.x + layer.wisp.len * 0.5;
      const hFade = Math.min(1, Math.max(0, Math.min((wMid - boxLeft) / 56, (boxLeft + w - wMid) / 56)));
      const wa = (dark ? 0.13 : 0.16) * hFade * airMaster * wispFade;
      if (wa > 0.01) {
        const wg = skyCtx.createLinearGradient(layer.wisp.x, layer.wisp.y, layer.wisp.x + layer.wisp.len, layer.wisp.y);
        wg.addColorStop(0, rgba(pal.accent, 0));
        wg.addColorStop(0.28, rgba(pal.accent, wa));
        wg.addColorStop(0.72, rgba(pal.accent, wa * 0.82));
        wg.addColorStop(1, rgba(pal.accent, 0));
        skyCtx.strokeStyle = wg;
        skyCtx.lineWidth = 0.75;
        skyCtx.lineCap = "round";
        skyCtx.beginPath();
        for (let i = 0; i <= 18; i++) {
          const u = i / 18;
          const px = layer.wisp.x + u * layer.wisp.len;
          const py = layer.wisp.y + Math.sin(u * Math.PI * 1.9 + t * 1.05 + layer.wisp.phase) * layer.wisp.amp;
          if (i === 0) skyCtx.moveTo(px, py);
          else skyCtx.lineTo(px, py);
        }
        skyCtx.stroke();
      }

      // Floating / falling seasonal particles via cached sprite atlas
      const nAir = layer.air.length;
      const allowSpawn = mode !== "out" || progress < 0.28;
      for (let idx = 0; idx < nAir; idx++) {
        const f = layer.air[idx]!;
        const slot = idx / Math.max(1, nAir);
        const pFade =
          mode === "steady"
            ? 1
            : mode === "out"
              ? 1 - smoothstep((progress - slot * 0.28) / 0.62)
              : smoothstep((progress - (0.08 + slot * 0.46)) / 0.34);
        if (mode === "in" && pFade <= 0.005) continue;

        let tvx = 0;
        let tvy = 0;
        if (s === "spring") {
          tvx = -(10 + f.z * 12) * gust + Math.cos(t * f.swayFreq + f.phase) * f.swayAmp;
          tvy = 6.2 + f.z * 7.2 + Math.sin(t * 1.5 + f.phase) * 3.6;
        } else if (s === "summer") {
          if (f.kind === 0) {
            tvx = -(16 + f.z * 14) - breeze * 14;
            tvy = 62 + f.z * 48;
          } else {
            tvx = Math.cos(t * 0.55 + f.phase) * (8 + f.z * 7) - breeze * 8;
            tvy = -2.8 - f.z * 3.4 + Math.sin(t * 0.9 + f.phase) * 4.2;
          }
        } else if (s === "autumn") {
          tvx = -(7 + f.z * 9) * gust + Math.cos(t * 1.15 + f.phase) * (f.swayAmp * 1.12);
          tvy = 7.0 + f.z * 8.0 + Math.sin(t * 2.3 + f.phase) * 2.4;
        } else {
          tvx = -(8 + f.z * 11) * gust + Math.cos(t * f.swayFreq + f.phase) * (f.swayAmp * 0.72);
          tvy = 10 + f.z * 11.5;
        }

        if (ptr.insideStage) {
          const px = ptr.x + boxLeft;
          const py = ptr.y + roofY;
          const dx = f.x - px;
          const dy = f.y - py;
          const d2 = dx * dx + dy * dy;
          if (d2 < 4400 && d2 > 1) {
            const d = Math.sqrt(d2);
            const k = (1 - d / 66) * (1 - d / 66);
            tvx += ((dx / d) * 36 + ptr.vx * 0.32) * k;
            tvy += ((dy / d) * 24 + ptr.vy * 0.22) * k;
          }
        }

        f.vx += (tvx - f.vx) * Math.min(1, dt * (s === "summer" && f.kind === 0 ? 12 : 5));
        f.vy += (tvy - f.vy) * Math.min(1, dt * (s === "summer" && f.kind === 0 ? 12 : 5));
        f.x += f.vx * dt;
        f.y += f.vy * dt;
        f.rot += f.spin * dt;
        f.tumble += (1.1 + f.z * 0.7) * dt;

        if (f.x < 6) f.x = skyW - 8;
        else if (f.x > skyW - 6) f.x = 8;

        const u = (f.x - (boxLeft + radius * 0.35)) / Math.max(1, w - radius * 0.7);
        const onRoof = u > 0.02 && u < 0.98;

        if (s === "summer" && f.kind > 0) {
          if (f.y < -6) {
            if (allowSpawn) {
              f.y = roofY - 4;
              f.x = boxLeft + Math.random() * w;
            }
          } else if (f.y > roofY + 6) {
            f.y = 6;
          }
        } else {
          const landY = onRoof ? roofY - 1.5 : roofY + 12;
          if (f.y >= landY) {
            if (onRoof && pFade > 0.2) {
              if (s === "winter") {
                const bin = Math.max(0, Math.min(BINS, Math.round(u * BINS)));
                layer.driftDelta[bin] = Math.min(1.3, layer.driftDelta[bin]! + 0.5);
              }
              if (s === "summer") {
                if (layer.ripples.length < 14) {
                  layer.ripples.push({ x: f.x, age: 0, life: 0.52 + Math.random() * 0.26, maxR: 7.5 + f.z * 6.5 });
                }
              } else if (layer.puffs.length < 16) {
                layer.puffs.push({ x: f.x, y: roofY - 2, vx: (Math.random() - 0.5) * 9, vy: -4 - Math.random() * 6, r: f.r * 0.78, rot: f.rot, spin: f.spin, age: 0, life: 0.55, kind: f.kind });
              }
            }
            if (allowSpawn) {
              f.y = -4 - Math.random() * 14;
              f.x = boxLeft + Math.random() * w;
            } else {
              f.y = roofY + 30; // let departed particles stay offscreen
            }
          }
        }

        if (pFade <= 0.01 || f.y > roofY + 14) continue;
        const topFade = Math.min(1, Math.max(0, (f.y + 4) / 26));
        const botFade = s === "summer" && f.kind > 0 ? Math.min(1, Math.max(0, (roofY + 2 - f.y) / 14)) : 1;
        const sideFade = Math.min(1, Math.min(f.x / 18, (skyW - f.x) / 18));
        const fireflyPulse = s === "summer" && f.kind === 1 ? 0.28 + 0.72 * (0.5 + 0.5 * Math.sin(t * 2.1 + f.phase)) : 1;
        const a = (dark ? 0.34 + f.z * 0.44 : 0.36 + f.z * 0.38) * topFade * botFade * sideFade * fireflyPulse * airMaster * pFade;
        if (a < 0.012) continue;

        const spr = sprites[f.kind]!;
        const sz =
          s === "winter"
            ? f.kind === 2 ? f.r * 6.8 : f.kind === 1 ? f.r * 5.2 : f.r * 4.8
            : s === "summer"
              ? f.kind === 0 ? 14 + f.z * 9 : f.kind === 1 ? f.r * 6.4 : f.r * 4.8
              : f.kind === 0 ? f.r * 4.2 : f.r * 8.2;

        skyCtx.globalAlpha = a;
        if ((s === "spring" || s === "autumn") && f.kind > 0) {
          const sy = 0.54 + 0.46 * Math.abs(Math.cos(f.tumble));
          skyCtx.save();
          skyCtx.translate(f.x, f.y);
          skyCtx.rotate(f.rot);
          skyCtx.scale(1, sy);
          skyCtx.drawImage(spr, -sz * 0.5, -sz * 0.5, sz, sz);
          skyCtx.restore();
        } else {
          skyCtx.drawImage(spr, f.x - sz * 0.5, f.y - sz * 0.5, sz, sz);
        }
      }
      skyCtx.globalAlpha = 1;

      // Top-edge seasonal rim resting flush along the composer's upper border
      const capLeft = boxLeft + radius * 0.42;
      const capRight = boxLeft + w - radius * 0.42;
      const capSpan = Math.max(40, capRight - capLeft);
      const baseCapScale = Math.min(1, growT * 1.35) * (1 - calm * 0.24);
      const rimTrans =
        mode === "steady"
          ? 1
          : mode === "out"
            ? 1 - smoothstep(progress / 0.84)
            : smoothstep((progress - 0.18) / 0.82);
      const capScale = baseCapScale * rimTrans;

      if (capScale > 0.02 || (mode !== "steady" && (s === "spring" || s === "autumn"))) {
        if (s === "winter" && capScale > 0.02) {
          for (let i = 0; i <= BINS; i++) {
            const u = i / BINS;
            const shoulder = Math.sin(Math.min(1, u / 0.06) * Math.PI * 0.5) * Math.sin(Math.min(1, (1 - u) / 0.06) * Math.PI * 0.5);
            const waveScale =
              mode === "steady"
                ? 1
                : mode === "out"
                  ? 1 - smoothstep((progress - u * 0.22) / 0.64)
                  : smoothstep((progress - 0.12 - u * 0.22) / 0.62);
            const dh = Math.max(0.25 * shoulder * waveScale, (driftBase[i]! + layer.driftDelta[i]!) * baseCapScale * waveScale);
            const edgeDrop = u < 0.04 ? (1 - u / 0.04) * 1.4 : u > 0.96 ? ((u - 0.96) / 0.04) * 1.4 : 0;
            roofPtsX[i] = capLeft + u * capSpan;
            roofPtsY[i] = roofY + edgeDrop - dh;
          }

          skyCtx.beginPath();
          skyCtx.moveTo(capLeft, roofY + 1.8);
          for (let i = 0; i <= BINS; i++) skyCtx.lineTo(roofPtsX[i]!, roofPtsY[i]!);
          skyCtx.lineTo(capRight, roofY + 1.8);
          skyCtx.lineTo(capRight - 4, roofY + 0.8);
          skyCtx.lineTo(capLeft + 4, roofY + 0.8);
          skyCtx.closePath();

          const sg = skyCtx.createLinearGradient(0, roofY - 7.4, 0, roofY + 1.4);
          if (dark) {
            sg.addColorStop(0, rgba(pal.rimTop, 0.5 * capScale));
            sg.addColorStop(0.5, rgba(pal.rimShade, 0.3 * capScale));
            sg.addColorStop(1, rgba(pal.rimShade, 0.08 * capScale));
          } else {
            sg.addColorStop(0, rgba(pal.rimTop, 0.96 * capScale));
            sg.addColorStop(0.32, rgba(pal.rimShade, 0.44 * capScale));
            sg.addColorStop(0.75, rgba(pal.rimShade, 0.58 * capScale));
            sg.addColorStop(1, rgba(pal.rimShade, 0.16 * capScale));
          }
          skyCtx.fillStyle = sg;
          skyCtx.fill();

          skyCtx.strokeStyle = dark ? rgba(pal.rimTop, 0.42 * capScale) : rgba(pal.rimShade, 0.42 * capScale);
          skyCtx.lineWidth = 0.65;
          skyCtx.beginPath();
          for (let i = 0; i <= BINS; i++) {
            if (i === 0) skyCtx.moveTo(roofPtsX[i]!, roofPtsY[i]!);
            else skyCtx.lineTo(roofPtsX[i]!, roofPtsY[i]!);
          }
          skyCtx.stroke();

          for (let i = 0; i < 6; i++) {
            const idx = Math.round((0.14 + (i / 5) * 0.74) * BINS);
            const pulse = Math.max(0, Math.sin(t * 1.6 + i * 2.1)) ** 4 * rimTrans;
            if (pulse < 0.08) continue;
            skyCtx.fillStyle = rgba(pal.glint, pulse * (dark ? 0.84 : 0.98));
            skyCtx.beginPath();
            skyCtx.arc(roofPtsX[idx]!, roofPtsY[idx]! + 1.0, 1.05, 0, Math.PI * 2);
            skyCtx.fill();
          }
        } else if (s === "summer") {
          if (capScale > 0.02) {
            const rg = skyCtx.createLinearGradient(capLeft, 0, capRight, 0);
            const rimA = (dark ? 0.18 : 0.24) * capScale;
            rg.addColorStop(0, rgba(pal.accent2, 0));
            rg.addColorStop(0.2, rgba(pal.accent2, rimA));
            rg.addColorStop(0.75, rgba(pal.accent2, rimA * 1.1));
            rg.addColorStop(1, rgba(pal.accent2, 0));
            skyCtx.strokeStyle = rg;
            skyCtx.lineWidth = 1.0;
            skyCtx.beginPath();
            skyCtx.moveTo(capLeft + 4, roofY - 0.1);
            skyCtx.lineTo(capRight - 4, roofY - 0.1);
            skyCtx.stroke();
          }

          for (let i = layer.ripples.length - 1; i >= 0; i--) {
            const rp = layer.ripples[i]!;
            rp.age += dt;
            if (rp.age >= rp.life) {
              layer.ripples.splice(i, 1);
              continue;
            }
            const p = rp.age / rp.life;
            const ease = 1 - (1 - p) * (1 - p);
            const rx = 2.0 + rp.maxR * ease;
            const ry = 0.9 + rp.maxR * 0.28 * ease;
            const a = (1 - p) * (1 - p) * (dark ? 0.62 : 0.66) * airMaster * rimTrans;
            if (a < 0.01) continue;
            skyCtx.strokeStyle = rgba(pal.accent2, a);
            skyCtx.lineWidth = 0.72;
            skyCtx.beginPath();
            skyCtx.ellipse(rp.x, roofY - 0.4, rx, ry, 0, Math.PI, Math.PI * 2);
            skyCtx.stroke();
            if (p < 0.35) {
              const hop = Math.sin((p / 0.35) * Math.PI);
              skyCtx.fillStyle = rgba(pal.glint, a * 1.2);
              skyCtx.beginPath();
              skyCtx.arc(rp.x, roofY - 1.2 - hop * 3.6, 0.85, 0, Math.PI * 2);
              skyCtx.fill();
            }
          }
        } else if (s === "spring" || s === "autumn") {
          if (capScale > 0.02) {
            const rg = skyCtx.createLinearGradient(capLeft, 0, capRight, 0);
            const rimA = (dark ? 0.14 : 0.18) * capScale;
            rg.addColorStop(0, rgba(pal.rimShade, 0));
            rg.addColorStop(0.25, rgba(pal.rimShade, rimA));
            rg.addColorStop(0.75, rgba(pal.rimShade, rimA));
            rg.addColorStop(1, rgba(pal.rimShade, 0));
            skyCtx.strokeStyle = rg;
            skyCtx.lineWidth = 0.9;
            skyCtx.beginPath();
            skyCtx.moveTo(capLeft + 8, roofY - 0.1);
            skyCtx.lineTo(capRight - 8, roofY - 0.1);
            skyCtx.stroke();
          }

          // Progressive wave across the top rim: outgoing items vanish left-to-right while incoming bud left-to-right behind them.
          for (const item of layer.rimItems) {
            const itemWave =
              mode === "steady"
                ? 1
                : mode === "out"
                  ? 1 - smoothstep((progress - item.u * 0.36) / 0.44)
                  : smoothstep((progress - (0.20 + item.u * 0.38)) / 0.40);
            const vis = (1 - item.displaced) * baseCapScale * itemWave;
            if (vis < 0.04) continue;
            const ix = capLeft + item.u * capSpan;
            const driftLift = mode === "out" ? -(1 - itemWave) * 2.4 : 0;
            const iy = roofY - 1.4 + driftLift;
            const itemScale = mode === "steady" ? 1 : mode === "out" ? 0.78 + 0.22 * itemWave : 0.54 + 0.46 * itemWave;
            skyCtx.save();
            skyCtx.translate(ix, iy);
            if (s === "spring") {
              skyCtx.rotate(item.rot + Math.sin(t * 1.2 + item.phase) * 0.05);
              skyCtx.scale(itemScale, 0.6 * itemScale);
              drawSakuraPetal(skyCtx, item.size);
              skyCtx.fillStyle = rgba(item.kind === 0 ? pal.flake : pal.flake2, vis * (dark ? 0.62 : 0.86));
              skyCtx.strokeStyle = rgba(pal.accent, vis * 0.5);
              skyCtx.lineWidth = 0.45;
              skyCtx.fill();
              skyCtx.stroke();
            } else {
              skyCtx.rotate(item.rot + Math.sin(t * 1.0 + item.phase) * 0.04);
              skyCtx.scale(itemScale, 0.56 * itemScale);
              if (item.kind === 0) drawSilkyGinkgo(skyCtx, item.size, pal, vis * (dark ? 0.78 : 0.86), dark);
              else drawSmoothMaple(skyCtx, item.size, pal, vis * (dark ? 0.76 : 0.84), dark);
            }
            skyCtx.restore();
          }
        }
      }

      // Airborne brush/send scatter puffs via cached sprite atlas
      const puffFade = mode === "steady" ? 1 : mode === "out" ? 1 - smoothstep(progress / 0.7) : smoothstep((progress - 0.15) / 0.6);
      for (let i = layer.puffs.length - 1; i >= 0; i--) {
        const pf = layer.puffs[i]!;
        pf.age += dt;
        if (pf.age >= pf.life) {
          layer.puffs.splice(i, 1);
          continue;
        }
        pf.vy += (s === "summer" ? -8 : 30) * dt;
        pf.vx *= Math.max(0, 1 - dt * 1.8);
        pf.x += pf.vx * dt;
        pf.y += pf.vy * dt;
        pf.rot += pf.spin * dt;
        const p = pf.age / pf.life;
        const spr = sprites[pf.kind]!;
        const sz = s === "winter" ? pf.r * 4.8 : pf.r * 7.2;
        skyCtx.globalAlpha = (1 - p) * (1 - p) * (dark ? 0.66 : 0.64) * airMaster * puffFade;
        skyCtx.save();
        skyCtx.translate(pf.x, pf.y);
        skyCtx.rotate(pf.rot);
        skyCtx.drawImage(spr, -sz * 0.5, -sz * 0.5, sz, sz);
        skyCtx.restore();
      }
      skyCtx.globalAlpha = 1;
    };

    const drawSkyAndRoof = (dt: number) => {
      skyCtx.clearRect(0, 0, skyW, skyH);
      if (outgoing && transMix > 0) {
        drawLayer(outgoing, dt, "out", transMix);
        drawLayer(active, dt, "in", transMix);
      } else {
        drawLayer(active, dt, "steady", 0);
      }
    };

    const applyHoverMask = (ctx: CanvasRenderingContext2D, cx: number, cy: number) => {
      ctx.save();
      ctx.globalCompositeOperation = "destination-out";
      const mg = ctx.createRadialGradient(cx, cy, 4, cx, cy, 46);
      mg.addColorStop(0, "rgba(0,0,0,0.65)");
      mg.addColorStop(0.55, "rgba(0,0,0,0.2)");
      mg.addColorStop(1, "rgba(0,0,0,0)");
      ctx.fillStyle = mg;
      ctx.beginPath();
      ctx.arc(cx, cy, 46, 0, Math.PI * 2);
      ctx.fill();
      ctx.restore();
    };

    const updateCorners = () => {
      const hoverTR = ptr.insideBox && ptr.x > w - tw - 48;
      const hoverBL = ptr.insideBox && ptr.x < bw + 48;
      const hovering = hoverTR || hoverBL;

      // Staggered cross-transition: top-right sheds outgoing leaves/petals one-by-one while bottom-left buds incoming first.
      if (outgoing && outTiles && transMix > 0) {
        const outFadeTR = clamp01(transMix / 0.86);
        const outFadeBL = clamp01((transMix - 0.04) / 0.72);
        const inGrowBL = smoothstep((transMix - 0.10) / 0.72);
        const inGrowTR = smoothstep((transMix - 0.24) / 0.76);

        paintTile(trCtx, outgoing.scene, outTiles.tr, tw, h, dark, 1, true, true, outFadeTR);
        if (inGrowTR > 0.005) paintTile(trCtx, active.scene, activeTiles.tr, tw, h, dark, inGrowTR, true, false, 0);
        if (hoverTR) applyHoverMask(trCtx, ptr.x - (w - tw), ptr.y);

        paintTile(blCtx, outgoing.scene, outTiles.bl, bw, h, dark, 1, false, true, outFadeBL);
        if (inGrowBL > 0.005) paintTile(blCtx, active.scene, activeTiles.bl, bw, h, dark, inGrowBL, false, false, 0);
        if (hoverBL) applyHoverMask(blCtx, ptr.x, ptr.y);

        tileDirty = false;
        lastWarm = hovering;
        return;
      }

      const growing = growT < 1;
      if (!growing && !tileDirty && !hovering && !lastWarm) return;

      const growth = growing ? 1 - Math.pow(1 - growT, 2.2) : 1;

      if (growing || tileDirty) {
        paintTile(trCtx, active.scene, activeTiles.tr, tw, h, dark, growth, true, true, 0);
        paintTile(blCtx, active.scene, activeTiles.bl, bw, h, dark, growth, false, true, 0);
        tileDirty = false;
        freeBackups();
      }

      if (hovering && !growing) {
        if (hoverTR) {
          if (!trBackup) {
            trBackup = document.createElement("canvas");
            trBackup.width = trCanvas.width;
            trBackup.height = trCanvas.height;
            trBackup.getContext("2d")?.drawImage(trCanvas, 0, 0);
          }
          trCtx.clearRect(0, 0, tw, h);
          trCtx.drawImage(trBackup, 0, 0, tw, h);
          applyHoverMask(trCtx, ptr.x - (w - tw), ptr.y);
        }
        if (hoverBL) {
          if (!blBackup) {
            blBackup = document.createElement("canvas");
            blBackup.width = blCanvas.width;
            blBackup.height = blCanvas.height;
            blBackup.getContext("2d")?.drawImage(blCanvas, 0, 0);
          }
          blCtx.clearRect(0, 0, bw, h);
          blCtx.drawImage(blBackup, 0, 0, bw, h);
          applyHoverMask(blCtx, ptr.x, ptr.y);
        }
        lastWarm = true;
      } else if (lastWarm) {
        if (trBackup) { trCtx.clearRect(0, 0, tw, h); trCtx.drawImage(trBackup, 0, 0, tw, h); }
        if (blBackup) { blCtx.clearRect(0, 0, bw, h); blCtx.drawImage(blBackup, 0, 0, bw, h); }
        freeBackups();
        lastWarm = false;
      }
    };

    const syncTimeline = (dt: number) => {
      const ov = overrideRef.current;
      if (ov) {
        if (ov.mix <= 0 || ov.from === ov.to) {
          if (outgoing || active.scene !== ov.to) {
            outgoing = null;
            outTiles = null;
            transMix = 0;
            active = makeSkyLayer(ov.to, false);
            activeTiles = generateTileArt(ov.to, tw, bw, h);
            tileDirty = true;
          }
          reportScene(ov.to);
        } else {
          if (!outgoing || outgoing.scene !== ov.from) {
            outgoing = makeSkyLayer(ov.from, false);
            outTiles = generateTileArt(ov.from, tw, bw, h);
          }
          if (active.scene !== ov.to) {
            active = makeSkyLayer(ov.to, false);
            activeTiles = generateTileArt(ov.to, tw, bw, h);
          }
          transMix = clamp01(ov.mix);
          reportScene(transMix >= 0.45 ? ov.to : ov.from);
        }
        return;
      }

      const isFlow = flowRef.current;
      if (isFlow && !wasFlow) {
        if (timingRef.current) initLocalFlow(active.scene);
      }
      wasFlow = isFlow;

      if (isFlow) {
        const ft = timingRef.current;
        const hold = ft?.hold ?? FLOW_HOLD;
        const fade = ft?.fade ?? FLOW_FADE;
        if (ft) localFlowMs += dt * 1000;
        const nowMs = ft ? localFlowMs : Date.now();
        const st = flowSeason(nowMs, hold, fade);

        if (st.mix === 0) {
          if (outgoing && active.scene === st.from && !manualTrans) {
            finishTransition();
          } else if (active.scene !== st.from) {
            if (!manualTrans) beginTransition(st.from, true);
          }
          if (!manualTrans) reportScene(st.from);
        } else {
          // Dissolve window: st.from -> st.to
          if (!outgoing || active.scene !== st.to) {
            if (active.scene !== st.from && !outgoing) {
              active = makeSkyLayer(st.from, false);
              activeTiles = generateTileArt(st.from, tw, bw, h);
            }
            beginTransition(st.to, false);
          }
          manualTrans = false;
          transMix = st.mix;
          reportScene(st.mix >= 0.45 ? st.to : st.from);
        }
      } else {
        const target = sceneRef.current;
        if (target !== active.scene) {
          beginTransition(target, true);
        } else if (outgoing) {
          // Picking the incoming season stops the flow clock. Finish from the current mix.
          manualTrans = true;
        }
      }

      if (manualTrans && outgoing) {
        transMix += dt / (timingRef.current?.manualFade ?? MANUAL_FADE);
        if (transMix >= 0.45) reportScene(active.scene);
        if (transMix >= 1) finishTransition();
      }
    };

    const isStill = () => !!document.querySelector("[data-still]");
    const drawStill = () => {
      growT = 1;
      calm = quietRef.current ? 1 : 0;
      syncTimeline(0);
      tileDirty = true;
      drawSkyAndRoof(0.016);
      updateCorners();
    };

    let raf = 0;
    let lastTick = performance.now();
    let lastDraw = 0;

    const frame = (now: number) => {
      raf = 0;
      if (document.hidden || !visible || isStill()) return;
      raf = requestAnimationFrame(frame);

      const rawDt = Math.min(0.05, Math.max(0.001, (now - lastTick) / 1000));
      lastTick = now;

      const targetCalm = quietRef.current ? 1 : 0;
      const transitioning = !!outgoing && transMix > 0;
      const interactive = activeBoost > 0 || growT < 1 || active.puffs.length > 0 || active.ripples.length > 0 || Math.abs(targetCalm - calm) > 0.01;
      const minGap = interactive ? 0 : transitioning ? 23 : 32;
      if (minGap > 0 && now - lastDraw < minGap) return;

      const dt = lastDraw ? Math.min(0.05, (now - lastDraw) / 1000) : rawDt;
      lastDraw = now;

      t += dt;
      activeBoost = Math.max(0, activeBoost - dt);
      const wasGrowing = growT < 1;
      growT = Math.min(1, growT + dt * 0.85);
      if (wasGrowing && growT >= 1) tileDirty = true;
      calm += (targetCalm - calm) * Math.min(1, dt * 4.5);
      breeze = Math.max(0, breeze - dt * 0.9);
      syncTimeline(dt);
      drawSkyAndRoof(dt);
      updateCorners();
    };

    const stop = () => {
      if (raf) {
        cancelAnimationFrame(raf);
        raf = 0;
      }
    };
    const kickLoop = () => {
      if (raf) return;
      if (isStill()) return void drawStill();
      if (document.hidden || !visible) return;
      lastTick = performance.now();
      raf = requestAnimationFrame(frame);
    };
    wakeRef.current = () => {
      activeBoost = Math.max(activeBoost, 0.8);
      if (isStill()) drawStill();
      else kickLoop();
    };

    if (isStill()) drawStill();
    else kickLoop();

    const ro = typeof ResizeObserver === "function" ? new ResizeObserver(() => (resize(), isStill() ? drawStill() : kickLoop())) : null;
    ro?.observe(host);

    const io =
      typeof IntersectionObserver === "function"
        ? new IntersectionObserver((entries) => {
            visible = entries.some((e) => e.isIntersecting);
            if (visible) kickLoop();
            else stop();
          })
        : null;
    io?.observe(host);

    const mo =
      typeof MutationObserver === "function"
        ? new MutationObserver(() => {
            const nextDark = readDark();
            if (nextDark !== dark) {
              dark = nextDark;
              tileDirty = true;
              freeBackups();
              activeBoost = 0.5;
              if (isStill()) drawStill();
              else kickLoop();
            }
          })
        : null;
    mo?.observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });

    const onVis = () => (document.hidden ? stop() : kickLoop());
    document.addEventListener("visibilitychange", onVis);

    let lastPx = 0;
    let lastPy = 0;
    const onMove = (e: PointerEvent) => {
      const br = host.getBoundingClientRect();
      const nx = e.clientX - br.left;
      const ny = e.clientY - br.top;
      const inZone = nx >= -20 && nx <= br.width + 20 && ny >= -84 && ny <= br.height + 8;
      if (!inZone) {
        if (ptr.insideStage || lastWarm) {
          ptr.insideStage = false;
          ptr.insideBox = false;
          if (lastWarm) {
            tileDirty = true;
            lastWarm = false;
            freeBackups();
          }
        }
        return;
      }
      ptr.vx = Math.max(-160, Math.min(160, (nx - lastPx) * 16));
      ptr.vy = Math.max(-160, Math.min(160, (ny - lastPy) * 16));
      lastPx = nx;
      lastPy = ny;
      ptr.x = nx;
      ptr.y = ny;
      ptr.insideStage = true;
      ptr.insideBox = nx >= 0 && nx <= br.width && ny >= 0 && ny <= br.height;
      activeBoost = 1.2;

      if (ny > -14 && ny < 10 && nx > 12 && nx < br.width - 12) {
        const u = nx / Math.max(1, br.width);
        const layer = active;
        if (layer.scene === "winter") {
          const center = Math.round(u * BINS);
          for (let k = -3; k <= 3; k++) {
            const idx = center + k;
            if (idx >= 0 && idx <= BINS) layer.driftDelta[idx] = Math.max(-2.8, layer.driftDelta[idx]! - 0.42 * (1 - Math.abs(k) / 4));
          }
          if (layer.puffs.length < 20 && Math.hypot(ptr.vx, ptr.vy) > 18) {
            layer.puffs.push({ x: boxLeft + nx, y: roofY - 2, vx: ptr.vx * 0.22 + (Math.random() - 0.5) * 16, vy: -10 - Math.random() * 14, r: 0.85 + Math.random() * 1.05, rot: 0, spin: 0, age: 0, life: 0.52 + Math.random() * 0.32, kind: 1 });
          }
        } else if (layer.scene === "summer") {
          if (layer.ripples.length < 14 && Math.hypot(ptr.vx, ptr.vy) > 16) {
            layer.ripples.push({ x: boxLeft + nx, age: 0, life: 0.55, maxR: 10 + Math.random() * 5 });
          }
        } else {
          for (const item of layer.rimItems) {
            if (Math.abs(item.u - u) < 0.06 && item.displaced < 0.5) {
              item.displaced = 1;
              if (layer.puffs.length < 18) {
                layer.puffs.push({ x: boxLeft + nx, y: roofY - 2, vx: ptr.vx * 0.22 + (Math.random() - 0.5) * 18, vy: -12 - Math.random() * 14, r: 0.9 + Math.random() * 1.1, rot: item.rot, spin: (Math.random() - 0.5) * 4, age: 0, life: 0.65 + Math.random() * 0.35, kind: (item.kind === 0 ? 1 : 2) as 1 | 2 });
              }
            }
          }
        }
      }
    };
    const onInput = () => {
      breeze = Math.min(1, breeze + 0.42);
      activeBoost = 1.4;
    };
    window.addEventListener("pointermove", onMove, { passive: true });
    host.addEventListener("input", onInput, { passive: true });

    return () => {
      scatterRef.current = null;
      wakeRef.current = null;
      stop();
      ro?.disconnect();
      io?.disconnect();
      mo?.disconnect();
      document.removeEventListener("visibilitychange", onVis);
      window.removeEventListener("pointermove", onMove);
      host.removeEventListener("input", onInput);
      freeBackups();
      outgoing = null;
      outTiles = null;
      skyCanvas.width = 0; skyCanvas.height = 0;
      trCanvas.width = 0; trCanvas.height = 0;
      blCanvas.width = 0; blCanvas.height = 0;
    };
  }, []);

  return (
    <>
      <canvas ref={skyRef} aria-hidden="true" className="frost-sky" />
      <span ref={clipRef} aria-hidden="true" className="frost-clip" data-scene={scene} data-quiet={quiet || undefined}>
        <canvas ref={trRef} className="frost-tile frost-tr" />
        <canvas ref={blRef} className="frost-tile frost-bl" />
      </span>
    </>
  );
});
