// Step spans read from an agent's own record (work.tsx), kept in memory and persisted by
// device/chats.ts alongside each channel's copy so a page reload draws tool icons and step lists
// straight from cache without waiting for the network. Kept apart from work.tsx so device/chats.ts
// never pulls UI or Markdown into its chunk.
import { api } from "../api/client";
import type { Block, Result } from "../api/types.gen";
import { diffOf, folded, inputOf, kindOf, type Step } from "./fold";

const lineOf = (b: { at: string }) => parseInt(b.at);
/** Max cumulative blocks inspected past a span's end when pairing late results (matches transcript.PageBlocks). */
const LOOKAHEAD_BLOCKS = 200;

/** Lines from..to of a session's record as read so far: the blocks, where to read on from,
 *  whether it has all of it, and whether the blocks are brief summaries (collapsed rendering only;
 *  full details are fetched on demand when opened/hovered). */
export type Span = {
  blocks: Block[];
  next: number;
  to?: number;
  whole: boolean;
  brief?: boolean;
  coming?: Promise<Span>;
  want?: number;
  pastTo?: boolean;
  pastBlocks?: number;
  active?: boolean;
};

/** Serialized minimal span kept in this device's cache (device/chats.ts). */
export type KeptSpan = { session: string; from: number; to?: number; next: number; whole: boolean; pastTo?: boolean; brief?: boolean; blocks: Block[] };

const spans = new Map<string, Span>();
/** When each was last changed, one number counted up over them all: a span not in it is as it was
 *  put in. What asks whether a channel's spans changed (device/chats.ts, each kept channel's as any
 *  span anywhere does) compares these, and makes no brief copy of them to find they did not. */
const changedAt = new WeakMap<Span, number>();
let changeN = 0;
const changed = (sp: Span) => void changedAt.set(sp, ++changeN);
const put = (k: string, sp: Span) => (spans.set(k, sp), changed(sp), sp);
const spanSubs = new Set<() => void>();
const savedSubs = new Set<() => void>();
let spanVer = 0;

const told = () => {
  spanVer++;
  for (const f of spanSubs) f();
};
const notifySaved = () => {
  for (const f of savedSubs) f();
};

export const spanSub = (f: () => void) => (spanSubs.add(f), () => void spanSubs.delete(f));
export const onSpans = (f: () => void) => (savedSubs.add(f), () => void savedSubs.delete(f));
export const spanKey = (session: string, from: number) => `${session} ${from}`;
export const spanBlocks = (session: string, from: number): Block[] | undefined => spans.get(spanKey(session, from))?.blocks;
export const spanWhole = (session: string, from: number, to?: number) => {
  const sp = spans.get(spanKey(session, from));
  if (!sp) return false;
  // Messages can share a start. WorkLine clips the shared record at each message's end.
  if (sp.whole) return to === undefined || (sp.to !== undefined && sp.to >= to);
  return to !== undefined && sp.to !== undefined && sp.to >= to && spanComplete(sp.blocks, sp.next, to);
};
export const spanBrief = (session: string, from: number) => !!spans.get(spanKey(session, from))?.brief;
export const spanNext = (session: string, from: number) => spans.get(spanKey(session, from))?.next ?? from;
export const spansVersion = () => spanVer;

/** Whether blocks in [from, to) still include a tool call with no paired result. */
export function hasUnpairedTool(blocks: readonly Block[], to?: number): boolean {
  const results = new Set<string>();
  for (const b of blocks) {
    if (b.kind === "result" && b.id) results.add(b.id);
  }
  for (const b of blocks) {
    if (b.kind !== "tool") continue;
    if (to !== undefined && lineOf(b) >= to) continue;
    if (!b.result && (!b.id || !results.has(b.id))) return true;
  }
  return false;
}

/** Shared sealing rule across readSteps, seedSpans and restoreSpans: covered through `to` with no unpaired tool. */
function spanComplete(blocks: readonly Block[], next: number, to?: number): boolean {
  return to !== undefined && next >= to && !hasUnpairedTool(blocks, to);
}

/** Attaches a result learned from a single-block detail read back onto its span tool row. */
export function attachStepResult(session: string, from: number | undefined, at: string, result: Result): boolean {
  if (from === undefined) return false;
  const sp = spans.get(spanKey(session, from));
  if (!sp) return false;
  let updated = false;
  const blocks = sp.blocks.map((b) => {
    if (b.kind !== "tool" || b.at !== at) return b;
    if (b.result?.at === result.at && (!!b.result.images?.length || !result.images?.length)) return b;
    updated = true;
    return {
      ...b,
      result: {
        at: result.at,
        ...(result.time ? { time: result.time } : {}),
        text: sp.brief ? "" : result.text,
        ...(result.error ? { error: true } : {}),
        ...(result.images?.length ? { images: result.images } : {}),
      },
    };
  });
  if (!updated) return false;
  sp.blocks = blocks;
  if (sp.to !== undefined && sp.next >= sp.to && !hasUnpairedTool(sp.blocks, sp.to)) sp.whole = true;
  changed(sp);
  told();
  notifySaved();
  return true;
}

/** Max wait for batched /work before rendering messages and applying late steps afterward. */
export const WORK_WAIT = 400;

export function waitWork<T>(p: Promise<T | null>, ms = WORK_WAIT): Promise<{ ok: true; value: T | null } | { ok: false }> {
  return new Promise((resolve) => {
    let done = false;
    const timer = setTimeout(() => {
      if (done) return;
      done = true;
      resolve({ ok: false });
    }, ms);
    p.then(
      (value) => {
        if (done) return;
        done = true;
        clearTimeout(timer);
        resolve({ ok: true, value });
      },
      () => {
        if (done) return;
        done = true;
        clearTimeout(timer);
        resolve({ ok: true, value: null });
      },
    );
  });
}

/** Scheduling hints for per-row fallback reads when batched /work is unavailable. */
export type ReadStepsOpts = { urgent?: boolean; visible?: () => boolean; low?: boolean; active?: () => boolean; sessionActive?: boolean };

const MAX_STEP_READS = 4;
type QueuedStep = {
  it: Span;
  seq: number;
  low: boolean;
  visibles: (() => boolean)[];
  actives: (() => boolean)[];
  start: () => void;
  drop: (sp?: Span) => void;
};
let stepInFlight = 0;
let stepSeq = 0;
let stepQueued: QueuedStep[] = [];
const queuedBySpan = new WeakMap<Span, QueuedStep>();
let stepDrainScheduled = false;

function stepPriority(q: QueuedStep): number {
  if (q.visibles.some((f) => f())) return 2;
  return q.low ? 0 : 1;
}

function drainStepQueue() {
  stepDrainScheduled = false;
  while (stepInFlight < MAX_STEP_READS && stepQueued.length > 0) {
    const alive: QueuedStep[] = [];
    for (const q of stepQueued) {
      if (q.actives.length > 0 && !q.actives.some((f) => f())) {
        queuedBySpan.delete(q.it);
        q.drop();
      } else {
        alive.push(q);
      }
    }
    stepQueued = alive;
    if (!stepQueued.length) break;
    let bestIdx = 0;
    let bestPri = stepPriority(stepQueued[0]!);
    let bestSeq = stepQueued[0]!.seq;
    for (let i = 1; i < stepQueued.length; i++) {
      const q = stepQueued[i]!;
      const pri = stepPriority(q);
      if (pri > bestPri || (pri === bestPri && q.seq > bestSeq)) {
        bestIdx = i;
        bestPri = pri;
        bestSeq = q.seq;
      }
    }
    const [picked] = stepQueued.splice(bestIdx, 1);
    queuedBySpan.delete(picked!.it);
    picked!.start();
  }
}

function scheduleStepDrain() {
  if (stepDrainScheduled) return;
  stepDrainScheduled = true;
  queueMicrotask(drainStepQueue);
}

// Read only summaries as the work grows. A concurrent update may raise
// the tool count or supply the final end while a page is in flight.
export function readSteps(session: string, from: number, to?: number, want?: number, opts?: ReadStepsOpts): Promise<Span> {
  const k = spanKey(session, from);
  let sp = spans.get(k);
  if (!sp) sp = put(k, { blocks: [], next: from, whole: false });
  const it = sp;
  if (opts?.sessionActive !== undefined) it.active = opts.sessionActive;
  else if (!it.coming) it.active = false;
  if (to !== undefined && (it.to === undefined || to > it.to)) {
    // The last page may have extended past the end we kept. Resume at the first omitted line.
    if (it.to !== undefined) it.next = Math.min(it.next, it.to);
    it.to = to;
    it.pastTo = false;
    it.pastBlocks = 0;
    it.blocks = pairResults(it.blocks.filter((b) => lineOf(b) < to), it.blocks, to);
    it.whole = spanComplete(it.blocks, it.next, to);
    if (it.whole) {
      // A cached page may already cover the final boundary. Notify the
      // open list even when no further request will complete.
      changed(it);
      told();
      notifySaved();
    }
  }
  if (want !== undefined) it.want = Math.max(want, it.want ?? 0);
  if (it.coming) {
    const q = queuedBySpan.get(it);
    if (q) {
      if (opts?.urgent) {
        const idx = stepQueued.indexOf(q);
        if (idx >= 0) stepQueued.splice(idx, 1);
        queuedBySpan.delete(it);
        q.start();
      } else {
        if (opts?.visible) q.visibles.push(opts.visible);
        q.actives.push(opts?.active ?? (() => true));
        q.low = q.low && !!opts?.low;
        q.seq = ++stepSeq;
      }
    }
    return it.coming;
  }
  const done = () => it.whole || (it.to === undefined && it.want !== undefined && stepsOf(it.blocks, false).length >= it.want);
  if (done()) return Promise.resolve(it);
  let grew = false;
  const runFetch = async () => {
    do {
      const at = it.next;
      const toAtStart = it.to;
      const wasWhole = it.whole;
      const wasActive = !!it.active;
      const p = await api.messages(session, { after: at, brief: true }, { priority: "low" } as RequestInit);
      if (p.end <= at) {
        // Turn finished while this poll was in flight: read once more with the final boundary known.
        if (toAtStart === undefined && it.to !== undefined && it.to > p.end) continue;
        // While a turn is still running (toAtStart === undefined), p.end <= at only means the record
        // has not flushed its next block yet — never seal the span whole prematurely.
        // Likewise, if a settled span still has an unpaired tool (e.g. user steered mid-tool) while
        // the session is still running, leave it open until the record grows, 1 page is checked, or
        // the turn ends.
        if (toAtStart !== undefined && !it.whole) {
          if (hasUnpairedTool(it.blocks, it.to)) {
            if (wasActive && !it.active && (it.pastBlocks ?? 0) < LOOKAHEAD_BLOCKS) continue;
            if (it.active) break;
          }
          it.pastTo = true;
          it.whole = true;
          grew = true;
          changed(it);
          told();
        }
        break;
      }
      const inWindow = p.blocks.filter((b) => lineOf(b) >= at && (it.to === undefined || lineOf(b) < it.to));
      const merged = joined(it.blocks, inWindow);
      const paired = pairResults(merged, p.blocks, it.to);
      const blocksChanged = inWindow.length > 0 || paired !== merged;
      it.next = Math.max(it.next, p.end);
      if (it.to !== undefined && it.next >= it.to) {
        const afterTo = p.blocks.filter((b) => lineOf(b) >= at && lineOf(b) >= it.to!).length;
        it.pastBlocks = (it.pastBlocks ?? 0) + (at >= it.to ? Math.max(afterTo, 1) : afterTo);
      }
      let hold = false;
      let recheck = false;
      if (it.to !== undefined && it.next >= it.to) {
        const unpaired = hasUnpairedTool(paired, it.to);
        if (!unpaired) {
          it.whole = true;
        } else if ((it.pastBlocks ?? 0) >= LOOKAHEAD_BLOCKS) {
          it.pastTo = true;
          it.whole = true;
        } else if (at >= it.to) {
          // We just fetched a lookahead read past to.
          if (p.next) {
            it.pastTo = true;
            it.whole = true;
          } else if (!it.active) {
            if (wasActive) recheck = true;
            else {
              it.pastTo = true;
              it.whole = true;
            }
          } else {
            // Reached current EOF while the agent is still active; wait for end growth or idle.
            hold = true;
          }
        } else if (p.next && !it.pastTo) {
          // More pages exist past this page boundary; loop once more for at most 1 lookahead page.
        } else if (it.active) {
          // Reached current EOF while the agent is still active; wait for end growth or idle.
          hold = true;
        } else if (wasActive) {
          recheck = true;
        } else {
          it.pastTo = true;
          it.whole = true;
        }
      }
      if (blocksChanged || (!wasWhole && it.whole)) {
        if (blocksChanged) {
          it.blocks = paired;
          it.brief ||= !!p.brief;
        }
        grew = true;
        changed(it);
        told();
      }
      if (recheck) continue;
      if (hold) break;
    } while (!done());
    return it;
  };
  let coming!: Promise<Span>;
  const finish = () => {
    if (it.coming === coming) it.coming = undefined;
    if (grew) notifySaved();
  };
  if (opts?.urgent) {
    stepInFlight++;
    coming = runFetch().finally(() => {
      stepInFlight--;
      finish();
      drainStepQueue();
    });
    it.coming = coming;
    return coming;
  }
  coming = new Promise<Span>((resolve, reject) => {
    const q: QueuedStep = {
      it,
      seq: ++stepSeq,
      low: !!opts?.low,
      visibles: opts?.visible ? [opts.visible] : [],
      actives: [opts?.active ?? (() => true)],
      start: () => {
        stepInFlight++;
        runFetch().then(resolve, reject).finally(() => {
          stepInFlight--;
          drainStepQueue();
        });
      },
      drop: (sp?: Span) => {
        if (it.coming === coming) it.coming = undefined;
        resolve(sp ?? it);
      },
    };
    stepQueued.push(q);
    queuedBySpan.set(it, q);
    scheduleStepDrain();
  }).finally(finish);
  it.coming = coming;
  return coming;
}

const order = (a: string, b: string) => {
  const x = a.split("."), y = b.split(".");
  for (let i = 0; i < Math.max(x.length, y.length); i++) {
    const d = Number(x[i] ?? -1) - Number(y[i] ?? -1);
    if (d) return d;
  }
  return 0;
};
/** Two readings of one span as one: each block once, in order. A later reading replaces a block
 *  unless that would take away the result it already has. */
function joined(held: Block[], came: Block[]): Block[] {
  const by = new Map(held.map((b) => [b.at, b]));
  for (const b of came) if (b.result || !by.get(b.at)?.result) by.set(b.at, b);
  return [...by.values()].sort((a, b) => order(a.at, b.at));
}

/** Attaches standalone result blocks (including those at >= to from a lookahead page) onto
 *  unpaired tool calls inside the span so results survive boundary clipping without leaking
 *  later tools or thoughts into the span. */
function pairResults(held: Block[], incoming: readonly Block[], to?: number): Block[] {
  const byID = new Map<string, Block>();
  for (const b of incoming) {
    if (b.kind === "result" && b.id) byID.set(b.id, b);
  }
  if (!byID.size) return held;
  let updated = false;
  const out = held.map((b) => {
    if (b.kind !== "tool" || b.result || !b.id) return b;
    if (to !== undefined && lineOf(b) >= to) return b;
    const r = byID.get(b.id);
    if (!r) return b;
    updated = true;
    return {
      ...b,
      result: {
        at: r.at,
        ...(r.time ? { time: r.time } : {}),
        text: r.text ?? "",
        ...(r.length ? { length: r.length } : {}),
        ...(r.error ? { error: true } : {}),
        ...(r.images?.length ? { images: r.images } : {}),
      },
    };
  });
  return updated ? out : held;
}

const clip = (s: string, n: number) => (s.length <= n ? s : s.slice(0, n));

/** Strips a tool call's JSON input to the minimal fields required to render a collapsed work row. */
function briefInputClient(b: Block): string | undefined {
  if (!b.input) return b.input;
  const i = inputOf(b.input);
  const out: Record<string, unknown> = {};
  const copy = (limit: number, ...keys: string[]) => {
    for (const k of keys) {
      const v = i[k];
      if (typeof v === "string" && v) out[k] = clip(v, limit);
    }
  };
  copy(240, "file_path", "notebook_path", "path", "place");
  copy(400, "command", "cmd");
  if (kindOf(b.name) === "code") copy(1000, "code");
  if (kindOf(b.name) === "computer") copy(240, "computer", "script");
  if (kindOf(b.name) === "image") {
    copy(64, "crop");
    if (Array.isArray(i.paths)) {
      const paths = i.paths.filter((p): p is string => typeof p === "string" && !!p).map((p) => clip(p, 240));
      if (paths.length) out.paths = paths;
    }
  }
  if (i.run_in_background === true) out.run_in_background = true;
  copy(200, "pattern", "query", "url");
  copy(160, "description", "prompt", "subject", "plan");
  if (Array.isArray(i.todos)) out.todos = new Array<number>(i.todos.length).fill(0);
  if (Array.isArray(i.changes)) {
    const paths = i.changes.flatMap((c: { path?: unknown }) => (typeof c?.path === "string" && c.path ? [{ path: clip(c.path, 240) }] : []));
    if (paths.length) out.changes = paths;
  }
  const d = diffOf(b);
  if (d) out._diff = d;
  if (!Object.keys(out).length) {
    const first = Object.entries(i).find(([, v]) => typeof v === "string" && v);
    if (first) out[first[0]] = clip(first[1] as string, 160);
  }
  return JSON.stringify(out);
}

function briefThinkingClient(text: string): string {
  const clean = text.replace(/\s+/g, " ").trim();
  if (!clean) return "…";
  const r = [...clean];
  return r.length > 160 ? `${r.slice(0, 159).join("")}…` : clean;
}

/** Minimal rendering copy of blocks for device cache (no full tool outputs, file bodies or long thinking prose). */
export function briefBlocks(blocks: readonly Block[]): Block[] {
  const results = new Map(blocks.flatMap((b) => (b.kind === "result" && b.id ? [[b.id, b] as const] : [])));
  const out: Block[] = [];
  for (const b of blocks) {
    if (b.kind === "thinking") {
      if (b.text?.trim()) out.push({ at: b.at, kind: "thinking", ...(b.time ? { time: b.time } : {}), text: briefThinkingClient(b.text) });
      continue;
    }
    // A compaction in it is kept, small: the line says it with its steps (work.tsx).
    if (b.kind === "system" && b.event === "compact") {
      out.push({ at: b.at, kind: "system", event: b.event, ...(b.time ? { time: b.time } : {}), ...(b.compact ? { compact: b.compact } : {}) });
      continue;
    }
    if (b.kind !== "tool") continue;
    const r = b.result ?? (b.id ? results.get(b.id) : undefined);
    out.push({
      at: b.at,
      kind: "tool",
      ...(b.id ? { id: b.id } : {}),
      ...(b.name ? { name: b.name } : {}),
      ...(b.time ? { time: b.time } : {}),
      ...(b.input ? { input: briefInputClient(b) } : {}),
      ...(r ? { result: { at: r.at, ...(r.time ? { time: r.time } : {}), text: "", ...(r.error ? { error: true } : {}), ...(r.images?.length ? { images: r.images } : {}) } } : {}),
    });
  }
  return out;
}

/** Seeds brief spans delivered by /first into memory without overwriting fuller spans already loaded. */
export function seedSpans(items: readonly { session: string; from?: number; to?: number; brief?: boolean; blocks: Block[] }[] | undefined): boolean {
  if (!items?.length) return false;
  let any = false;
  for (const item of items) {
    if (!item.session || typeof item.from !== "number") continue;
    const end = typeof item.to === "number" && item.to > item.from ? item.to : undefined;
    if (!item.blocks.length && end === undefined) continue;
    const k = spanKey(item.session, item.from);
    const cur = spans.get(k);
    const isBrief = item.brief ?? false;
    // The first screen can fill in a result (including its pictures) without
    // adding a step. Keep the longest completed range even when step counts tie.
    if (cur && !cur.brief && cur.blocks.length > 0) continue;
    if (cur?.whole && (end === undefined || (cur.to !== undefined && cur.to > end))) continue;
    if (cur?.whole && cur.to === end && !cur.blocks.length && !item.blocks.length) continue;
    const last = item.blocks.at(-1);
    const next = Math.max(end ?? 0, last ? lineOf(last) + 1 : item.from);
    if (cur) {
      const q = cur.coming ? queuedBySpan.get(cur) : undefined;
      if (end !== undefined && (cur.to === undefined || end > cur.to)) cur.to = end;
      const to = cur.to;
      const seeded = to === undefined ? item.blocks : pairResults(item.blocks.filter((b) => lineOf(b) < to), item.blocks, to);
      cur.blocks = pairResults(joined(cur.blocks, seeded), item.blocks, to);
      cur.next = Math.max(cur.next, next);
      if (spanComplete(cur.blocks, cur.next, to)) cur.whole = true;
      cur.brief = isBrief;
      if (q && cur.whole) {
        const idx = stepQueued.indexOf(q);
        if (idx >= 0) stepQueued.splice(idx, 1);
        queuedBySpan.delete(cur);
        q.drop(cur);
      }
      changed(cur);
    } else {
      const blocks = end === undefined ? item.blocks : pairResults(item.blocks.filter((b) => lineOf(b) < end), item.blocks, end);
      put(k, {
        blocks,
        next,
        ...(end !== undefined ? { to: end } : {}),
        whole: spanComplete(blocks, next, end),
        brief: isBrief,
      });
    }
    any = true;
  }
  if (any) {
    told();
    notifySaved();
  }
  return any;
}

/** The calls of a span read so far, in order; running: its last calls may still be. */
export function stepsOf(blocks: Block[], running: boolean): Step[] {
  return folded(blocks, running).flatMap((b) => (b.kind === "fold" ? b.steps.filter((s) => s.kind === "tool") : b.kind === "running" ? [b.tool as Step] : []));
}

/** The parent block position of a step ("10.0" for both "10.0" and expanded "10.0.2"). */
function parentAt(at: string): string {
  const first = at.indexOf(".");
  if (first < 0) return at;
  const second = at.indexOf(".", first + 1);
  return second < 0 ? at : at.slice(0, second);
}

/** The steps of a span read so far with its thinking, as far as its limit-th call (all, with none). */
export function allStepsOf(blocks: Block[], running: boolean, limit?: number): Step[] {
  const all = folded(blocks, running).flatMap((b) => (b.kind === "fold" ? b.steps : b.kind === "running" ? [b.tool as Step] : []));
  if (limit === undefined) return all;
  let calls = 0;
  let prevParent = "";
  const out: Step[] = [];
  for (const s of all) {
    if (s.kind === "tool") {
      const p = parentAt(s.at);
      if (p !== prevParent) {
        if (++calls > limit) break;
        prevParent = p;
      }
    }
    out.push(s);
  }
  return out;
}

type SpanRef = { author: { kind: string; session?: string; node?: string }; work?: { from: number; steps?: number }; src?: { session: string; from?: number } };

/** Each span the messages name, once. */
function eachSpan(msgs: readonly SpanRef[], f: (session: string, from: number, hasWorkSteps: boolean, sp: Span) => void) {
  const seen = new Set<string>();
  for (const m of msgs) {
    const one = (s: string | undefined, from: number, hasWorkSteps: boolean) => {
      if (!s) return;
      const session = m.author.kind === "agent" && m.author.node ? `${m.author.node}/${s}` : s;
      const k = spanKey(session, from);
      if (seen.has(k)) return;
      seen.add(k);
      const sp = spans.get(k);
      if (sp) f(session, from, hasWorkSteps, sp);
    };
    if (m.work) one(m.author.kind === "agent" ? m.author.session : m.src?.session, m.work.from, (m.work.steps ?? 0) > 0);
    if (m.src?.from !== undefined) one(m.src.session, m.src.from, false);
  }
}

/** How the spans these messages name stand: another word once any of them is read further, or one
 *  more is here. */
export function spansMark(msgs: readonly SpanRef[]): string {
  let n = 0;
  let last = 0;
  eachSpan(msgs, (_s, _f, _w, sp) => (n++, (last = Math.max(last, changedAt.get(sp) ?? 0))));
  return `${n}.${last}`;
}

/** Collects minimal brief spans referenced by a channel's messages, for device/chats.ts to persist. */
export function collectSpans(msgs: readonly SpanRef[]): KeptSpan[] {
  const out: KeptSpan[] = [];
  eachSpan(msgs, (session, from, hasWorkSteps, sp) => {
    const blocks = briefBlocks(sp.blocks);
    const ended = sp.whole && sp.to !== undefined && sp.to > from;
    if (!blocks.length && (!ended || hasWorkSteps)) return;
    out.push({ session, from, ...(sp.to !== undefined ? { to: sp.to } : {}), next: sp.next, whole: sp.whole, ...(sp.pastTo ? { pastTo: true } : {}), brief: true, blocks });
  });
  return out;
}

/** Restores cached brief spans from device/chats.ts into memory without overwriting fuller spans. */
export function restoreSpans(kept: readonly KeptSpan[] | undefined): boolean {
  if (!kept?.length) return false;
  let any = false;
  for (const c of kept) {
    const sealed = !!c.whole && !!c.pastTo;
    const whole = sealed || spanComplete(c.blocks, c.next, c.to);
    const ended = whole && typeof c.to === "number" && c.to > c.from;
    if (!c.session || typeof c.from !== "number" || !Array.isArray(c.blocks) || (!c.blocks.length && !ended)) continue;
    const k = spanKey(c.session, c.from);
    const cur = spans.get(k);
    const isBrief = c.brief ?? false;
    if (cur && ((!cur.brief && cur.blocks.length > 0) || cur.blocks.length > c.blocks.length || cur.whole)) continue;
    put(k, {
      blocks: c.blocks,
      next: c.next,
      ...(c.to !== undefined ? { to: c.to } : {}),
      whole,
      ...(sealed ? { pastTo: true } : {}),
      brief: isBrief,
    });
    any = true;
  }
  if (any) told();
  return any;
}

/** Clears the in-memory span cache (tests). */
export function resetSpans() {
  const dropped = stepQueued;
  stepQueued = [];
  for (const q of dropped) {
    queuedBySpan.delete(q.it);
    q.drop();
  }
  spans.clear();
  told();
}
