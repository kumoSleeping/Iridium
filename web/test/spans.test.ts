import { afterEach, beforeEach, describe, expect, it, test, vi } from "vitest";
import { api } from "../src/api/client";
import type { Block, MessagePage } from "../src/api/types.gen";
import { readSteps, resetSpans, restoreSpans, seedSpans, spanBlocks, spanWhole, spansMark, stepsOf } from "../src/chat/spans";

const tool = (line: number, result = false): Block => ({ at: `${line}.0`, kind: "tool", id: `t${line}`, name: "Bash", input: '{"command":"ls"}', ...(result ? { result: { at: `${line}.1`, text: "ok" } } : {}) }) as Block;
const said = (session: string, from: number) => ({ author: { kind: "agent", session }, work: { from, steps: 1 } });

describe("spansMark: whether a channel's step records changed, without copying them", () => {
  beforeEach(() => resetSpans());
  it("stands still while they do, whatever another channel's do", () => {
    const mine = [said("a", 1), said("a", 9)];
    const before = spansMark(mine);
    seedSpans([{ session: "a", from: 1, to: 4, blocks: [tool(1)] }]);
    const one = spansMark(mine);
    expect(one).not.toBe(before);
    seedSpans([{ session: "b", from: 1, to: 4, blocks: [tool(1)] }]);
    expect(spansMark(mine)).toBe(one);
    seedSpans([{ session: "a", from: 9, to: 12, blocks: [tool(9)] }]);
    expect(spansMark(mine)).not.toBe(one);
  });
  it("tells a result that came with no step more", () => {
    const mine = [said("a", 1)];
    seedSpans([{ session: "a", from: 1, brief: true, blocks: [tool(1)] }]);
    const was = spansMark(mine);
    seedSpans([{ session: "a", from: 1, brief: true, blocks: [tool(1, true)] }]);
    expect(spansMark(mine)).not.toBe(was);
  });
  it("tells one put back from this device", () => {
    const mine = [said("a", 1)];
    const was = spansMark(mine);
    restoreSpans([{ session: "a", from: 1, to: 4, next: 4, whole: true, brief: true, blocks: [tool(1)] }]);
    expect(spansMark(mine)).not.toBe(was);
  });
});


function deferred<T>() {
  let resolve!: (v: T) => void;
  const promise = new Promise<T>((res) => {
    resolve = res;
  });
  return { promise, resolve };
}

afterEach(() => {
  resetSpans();
  vi.restoreAllMocks();
});

// Concurrency cap, viewport priority, urgent bypass, and inactive cancellation in readSteps.
test("readSteps caps non-urgent concurrency at 4, prioritizes visible rows, drops inactive queued rows, and lets urgent bypass", async () => {
  const started: string[] = [];
  const inflight = new Map<string, ReturnType<typeof deferred<MessagePage>>>();
  let cur = 0;
  let maxNonUrgent = 0;
  let urgentActive = false;

  vi.spyOn(api, "messages").mockImplementation((id, q) => {
    const key = `${id}:${q?.after}`;
    started.push(key);
    cur++;
    if (!urgentActive) maxNonUrgent = Math.max(maxNonUrgent, cur);
    const d = deferred<MessagePage>();
    inflight.set(key, d);
    return d.promise.finally(() => {
      cur--;
    });
  });

  let aliveDropped = true;
  const promises: Promise<unknown>[] = [];
  // Enqueue 10 rows in mount order: 0..7 offscreen (row 2 unmounts before dispatch), 8..9 visible.
  for (let i = 0; i < 10; i++) {
    const from = i * 10;
    const to = from + 5;
    const visible = i >= 8;
    const active = i === 2 ? () => aliveDropped : () => true;
    promises.push(readSteps("s1", from, to, undefined, { visible: () => visible, active }));
  }
  // Row 2 unmounts before the microtask drain runs.
  aliveDropped = false;

  // Let the microtask drain dispatch the first batch of 4.
  await Promise.resolve();
  await Promise.resolve();
  expect(cur).toBe(4);
  expect(maxNonUrgent).toBe(4);
  // Visible rows (80, 90) run first, followed by the newest offscreen rows (70, 60).
  expect(started).toEqual(["s1:90", "s1:80", "s1:70", "s1:60"]);

  // Urgent call bypasses the 4-slot cap immediately without waiting for slots.
  urgentActive = true;
  const urgentNew = readSteps("s1", 200, 205, undefined, { urgent: true });
  expect(cur).toBe(5);
  expect(started.at(-1)).toBe("s1:200");

  // Promoting an already-queued row (10) starts it immediately with no duplicate fetch.
  const promoted = readSteps("s1", 10, 15, undefined, { urgent: true });
  expect(cur).toBe(6);
  expect(started.at(-1)).toBe("s1:10");
  urgentActive = false;

  // Resolve in waves until everything drains.
  while (inflight.size > 0) {
    const entries = [...inflight.entries()];
    inflight.clear();
    for (const [k, d] of entries) {
      const from = Number(k.split(":")[1]);
      d.resolve({ blocks: [], start: from, end: from + 5, more: false });
    }
    await new Promise((r) => setTimeout(r, 0));
  }
  await Promise.all([...promises, urgentNew, promoted]);

  // Row 2 (from=20) unmounted while queued and must never have issued a fetch.
  expect(started).not.toContain("s1:20");
  expect(started.filter((k) => k === "s1:10")).toHaveLength(1);
});

test("seedSpans updating a running in-flight span in place lets readSteps clear coming and seal later", async () => {
  const first = deferred<MessagePage>();
  const second = deferred<MessagePage>();
  const calls = [first, second];
  let idx = 0;
  vi.spyOn(api, "messages").mockImplementation(() => calls[idx++]!.promise);

  const run1 = readSteps("s-live", 10, undefined, 2, { urgent: true });
  expect(idx).toBe(1);
  // Late /work arrives while the first single-row fetch is already in flight.
  expect(seedSpans([{ session: "s-live", from: 10, brief: true, blocks: [tool(11)] }])).toBe(true);
  first.resolve({ blocks: [tool(11), tool(12)], start: 10, end: 13, more: false });
  const sp1 = await run1;
  expect(stepsOf(sp1.blocks, true).map((b) => b.id)).toEqual(["t11", "t12"]);

  // Once the turn ends, readSteps must not be stuck on a stale coming promise.
  const run2 = readSteps("s-live", 10, 20, undefined, { urgent: true });
  expect(idx).toBe(2);
  second.resolve({ blocks: [tool(15)], start: 13, end: 20, more: false });
  const sp2 = await run2;
  expect(stepsOf(sp2.blocks, false).map((b) => b.id)).toEqual(["t11", "t12", "t15"]);
  expect(sp2.blocks).toHaveLength(3);
  expect(spanWhole("s-live", 10, 20)).toBe(true);
});

test("merging batch and row step reads keeps the result in either arrival order", async () => {
  const finished = { ...tool(11), result: { at: "11.1", text: "", error: true, images: ["shot.png"] } } as Block;

  // Stale batch arrives first while the single-row read is in flight; row read finishes with result.
  const first = deferred<MessagePage>();
  vi.spyOn(api, "messages")
    .mockReturnValueOnce(first.promise)
    .mockResolvedValue({ blocks: [], start: 10, end: 13, more: false, brief: true });
  const runA = readSteps("ord-a", 10, undefined, 1, { urgent: true });
  await Promise.resolve();
  expect(seedSpans([{ session: "ord-a", from: 10, brief: true, blocks: [tool(11)] }])).toBe(true);
  first.resolve({ blocks: [finished], start: 10, end: 13, more: false, brief: true });
  await runA;
  expect(stepsOf(spanBlocks("ord-a", 10) ?? [], false).map((b) => ({ id: b.id, error: b.result?.error, images: b.result?.images }))).toEqual([
    { id: "t11", error: true, images: ["shot.png"] },
  ]);

  // Finished single-row read arrives first; stale batch with the same step count arrives afterward.
  vi.spyOn(api, "messages")
    .mockResolvedValueOnce({ blocks: [finished], start: 10, end: 13, more: false, brief: true })
    .mockResolvedValue({ blocks: [], start: 10, end: 13, more: false, brief: true });
  await readSteps("ord-b", 10, undefined, 1, { urgent: true });
  seedSpans([{ session: "ord-b", from: 10, brief: true, blocks: [tool(11)] }]);
  expect(stepsOf(spanBlocks("ord-b", 10) ?? [], false).map((b) => ({ id: b.id, error: b.result?.error, images: b.result?.images }))).toEqual([
    { id: "t11", error: true, images: ["shot.png"] },
  ]);
});

// Paired bounded-sealing tests:
// 1. Mid-tool user steer: reaching EOF while sessionActive is true must NOT seal early; once the
//    result lands on a later read it pairs onto the tool and seals.
// 2. Permanently result-less tool: once the session is inactive (or 1 lookahead page past to is
//    checked), the span seals and subsequent readSteps calls issue 0 requests.
test("mid-tool steer waits while session is active and pairs late result, while permanently result-less calls seal with 0 later requests", async () => {
  const img = { mime: "image/png", w: 2560, h: 6509 };
  const readCall: Block = { at: "10.0", kind: "tool", id: "c1", name: "read", input: '{"file_path":"/tmp/a.png"}' };
  const lateRes: Block = { at: "22.0", kind: "result", id: "c1", text: "", images: [img] };

  const spy = vi.spyOn(api, "messages")
    // First read when user steers at to=20: EOF reached while tool is still in flight.
    .mockResolvedValueOnce({ blocks: [readCall], start: 0, end: 20, more: false, brief: true })
    // Second read after session end grows: late result at 22.0 (>= to=20) arrives.
    .mockResolvedValueOnce({ blocks: [lateRes], start: 20, end: 25, more: false, brief: true });

  await readSteps("s-steer", 0, 20, undefined, { urgent: true, sessionActive: true });
  expect(spanWhole("s-steer", 0, 20)).toBe(false);
  expect(stepsOf(spanBlocks("s-steer", 0) ?? [], false)[0]?.result).toBeUndefined();

  await readSteps("s-steer", 0, 20, undefined, { urgent: true, sessionActive: true });
  expect(spanWhole("s-steer", 0, 20)).toBe(true);
  expect(stepsOf(spanBlocks("s-steer", 0) ?? [], false)[0]?.result?.images).toEqual([img]);
  expect(spy).toHaveBeenCalledTimes(2);

  // Permanently result-less tool call seals once turn is inactive, and later opens make 0 requests.
  spy.mockClear();
  const orphan: Block = { at: "10.0", kind: "tool", id: "orphan1", name: "bash", input: '{"command":"sleep 99"}' };
  const orphanSpy = vi.spyOn(api, "messages")
    .mockResolvedValueOnce({ blocks: [orphan], start: 0, end: 20, more: false, brief: true });
  await readSteps("s-orphan", 0, 20, undefined, { urgent: true, sessionActive: false });
  expect(spanWhole("s-orphan", 0, 20)).toBe(true);
  expect(orphanSpy).toHaveBeenCalledTimes(1);

  await readSteps("s-orphan", 0, 20, undefined, { urgent: true, sessionActive: false });
  expect(orphanSpy).toHaveBeenCalledTimes(1);
});

// Old sliced span split across pages: tool < to on page 1 (next present), image result >= to on page 2.
test("readSteps looks ahead at most 1 page past to for cross-page result images without leaking later tools", async () => {
  const img = { mime: "image/png", w: 1325, h: 945 };
  const spy = vi.spyOn(api, "messages")
    .mockResolvedValueOnce({
      blocks: [{ at: "8.0", kind: "tool", id: "t1", name: "read", input: '{"file_path":"/tmp/old.png"}' }],
      start: 0,
      end: 10,
      more: false,
      brief: true,
      next: "10",
    })
    .mockResolvedValueOnce({
      blocks: [
        { at: "12.0", kind: "result", id: "t1", text: "", images: [img] },
        { at: "14.0", kind: "tool", id: "t2", name: "bash", input: '{"command":"echo later"}' },
      ],
      start: 10,
      end: 20,
      more: true,
      brief: true,
    });

  await readSteps("s-old", 0, 10, undefined, { urgent: true, sessionActive: false });
  expect(spy).toHaveBeenCalledTimes(2);
  expect(spanWhole("s-old", 0, 10)).toBe(true);
  const steps = stepsOf(spanBlocks("s-old", 0) ?? [], false);
  expect(steps.map((s) => s.id)).toEqual(["t1"]);
  expect(steps[0]?.result?.at).toBe("12.0");
  expect(steps[0]?.result?.images).toEqual([img]);
});

test("incremental growth past to seals after 1 cumulative page (200 blocks) even while session stays active", async () => {
  const orphan: Block = { at: "10.0", kind: "tool", id: "o-cap", name: "bash", input: '{"command":"hang"}' };
  let step = 0;
  const spy = vi.spyOn(api, "messages").mockImplementation(async (_id, q) => {
    const after = q?.after ?? 0;
    if (after < 20) return { blocks: [orphan], start: 0, end: 20, more: false, brief: true };
    const line = 20 + step;
    step++;
    return {
      blocks: [{ at: `${line}.0`, kind: "thinking", text: `later ${line}` }],
      start: line,
      end: line + 1,
      more: false,
      brief: true,
    };
  });

  await readSteps("s-cap", 0, 20, undefined, { urgent: true, sessionActive: true });
  expect(spanWhole("s-cap", 0, 20)).toBe(false);
  for (let i = 0; i < 300; i++) {
    await readSteps("s-cap", 0, 20, undefined, { urgent: true, sessionActive: true });
  }
  expect(spanWhole("s-cap", 0, 20)).toBe(true);
  // 1 initial read + 200 incremental blocks past to = 201 reads; growths 201..300 make 0 requests.
  expect(spy).toHaveBeenCalledTimes(201);
});

test("seedSpans and restoreSpans keep unpaired spans open so late results pair and then seal", async () => {
  const img = { mime: "image/png", w: 640, h: 480 };
  const call: Block = { at: "10.0", kind: "tool", id: "c-reload", name: "read", input: '{"file_path":"/tmp/r.png"}' };
  const res: Block = { at: "22.0", kind: "result", id: "c-reload", text: "", images: [img] };

  // 1. First-screen seedSpans entry with an unpaired tool must not prematurely seal.
  seedSpans([{ session: "s-seed-open", from: 0, to: 20, brief: true, blocks: [call] }]);
  expect(spanWhole("s-seed-open", 0, 20)).toBe(false);
  const spy = vi.spyOn(api, "messages")
    .mockResolvedValueOnce({ blocks: [res], start: 20, end: 25, more: false, brief: true })
    .mockResolvedValueOnce({ blocks: [res], start: 20, end: 25, more: false, brief: true });

  await readSteps("s-seed-open", 0, 20, undefined, { urgent: true, sessionActive: true });
  expect(spanWhole("s-seed-open", 0, 20)).toBe(true);
  expect(stepsOf(spanBlocks("s-seed-open", 0) ?? [], false)[0]?.result?.images).toEqual([img]);

  // 2. Device-cache restoreSpans entry with an unpaired tool must not prematurely seal either.
  restoreSpans([{ session: "s-restore-open", from: 0, to: 20, next: 20, whole: false, brief: true, blocks: [call] }]);
  expect(spanWhole("s-restore-open", 0, 20)).toBe(false);
  await readSteps("s-restore-open", 0, 20, undefined, { urgent: true, sessionActive: true });
  expect(spanWhole("s-restore-open", 0, 20)).toBe(true);
  expect(stepsOf(spanBlocks("s-restore-open", 0) ?? [], false)[0]?.result?.images).toEqual([img]);
  expect(spy).toHaveBeenCalledTimes(2);

  // 3. A legitimately sealed orphan persisted with pastTo=true stays sealed on restore with 0 requests.
  restoreSpans([{ session: "s-restore-sealed", from: 0, to: 20, next: 20, whole: true, pastTo: true, brief: true, blocks: [call] }]);
  expect(spanWhole("s-restore-sealed", 0, 20)).toBe(true);
  await readSteps("s-restore-sealed", 0, 20, undefined, { urgent: true, sessionActive: false });
  expect(spy).toHaveBeenCalledTimes(2);
});

test("session going idle while readSteps is in flight still seals the span once the read settles", async () => {
  const orphan: Block = { at: "10.0", kind: "tool", id: "c-mid-idle", name: "bash", input: '{"command":"x"}' };
  let release!: () => void;
  const gate = new Promise<void>((r) => { release = r; });
  const spy = vi.spyOn(api, "messages")
    .mockImplementationOnce(async () => {
      await gate;
      return { blocks: [orphan], start: 0, end: 20, more: false, brief: true };
    })
    .mockResolvedValueOnce({ blocks: [], start: 20, end: 20, more: false, brief: true });

  const p1 = readSteps("s-mid-idle", 0, 20, undefined, { urgent: true, sessionActive: true });
  // Session flips idle while p1 is still awaiting api.messages.
  const p2 = readSteps("s-mid-idle", 0, 20, undefined, { urgent: true, sessionActive: false });
  release();
  await Promise.all([p1, p2]);

  expect(spanWhole("s-mid-idle", 0, 20)).toBe(true);
  expect(spy).toHaveBeenCalledTimes(2);
  // Sealed: subsequent read issues 0 requests.
  await readSteps("s-mid-idle", 0, 20, undefined, { urgent: true, sessionActive: false });
  expect(spy).toHaveBeenCalledTimes(2);
});
