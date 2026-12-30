// A channel held while another is on screen is kept as it would be drawn (src/chat/channel/overhear.ts):
// what is said there put in, the steps of its agents' lines read.
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { api, queryClient, type ChannelMessage } from "../src/api/client";
import { msgOf } from "../src/chat/channel/lib";
import { channelLog } from "../src/chat/channel/log";
import { lineSpans, overheard } from "../src/chat/channel/overhear";
import { resetSpans, spanBlocks, spanWhole, stepsOf } from "../src/chat/spans";
import { setCarried } from "../src/store";
import { events } from "../src/stream";

type Work = { from: number; to?: number; steps?: number; running?: boolean };
const work = (w: Work) => `<iridium:work from="${w.from}"${w.to ? ` to="${w.to}"` : ""} steps="${w.steps ?? 1}"${w.running ? ' running="true"' : ""}/>`;
const agent = (n: number, text = "hi", w?: Work, data?: object): ChannelMessage => ({ id: String(n), content: text + (w ? work(w) : ""), user: { id: "home/agent:a", name: "a", is_bot: true }, created_at: n, ...(data ? { _data: data } : {}) }) as ChannelMessage;
const tell = (id: string, m: ChannelMessage, type = "message-created") => events.forEach((f) => f({ id: 1, type, channel: { id }, message: m } as never));

let n = 0;
/** A channel held, its newest page read, on no screen. */
const held = (...ms: ChannelMessage[]) => {
  const id = `c${++n}`;
  const { log } = channelLog(id);
  log.take({ data: ms, start: Number(ms[0]?.id ?? 0), end: Number(ms.at(-1)?.id ?? 0), more: false });
  return { id, log };
};

let asked: [string, number | undefined][];
const reads = (f: (session: string, after: number) => Promise<unknown>) =>
  vi.spyOn(api, "messages").mockImplementation(((s: string, q: { after: number }) => (asked.push([s, q.after]), f(s, q.after))) as never);
/** All that was to come of it has come. */
const settle = () => vi.runAllTimersAsync();
/** Lets time go on till it is so. */
const until = async (so: () => boolean) => {
  for (let i = 0; i < 1_000 && !so(); i++) await vi.advanceTimersToNextTimerAsync();
  expect(so()).toBe(true);
};

beforeEach(() => {
  vi.useFakeTimers();
  vi.restoreAllMocks();
  resetSpans();
  asked = [];
  reads(async (_, after) => ({ blocks: [], end: after + 5 }));
  vi.spyOn(api, "channelMessages").mockResolvedValue({ data: [], start: 0, end: 0, more: false } as never);
  // Kept however long the tests' time goes on.
  queryClient.setQueryDefaults(["me"], { gcTime: Infinity });
  queryClient.setQueryData(["me"], { admin: true });
});
afterEach(async () => {
  await settle();
  vi.useRealTimers();
});

describe("what is said in a channel not on screen", () => {
  test("put in, the latest of each message; one taken back is out", async () => {
    const { id, log } = held(agent(1));
    tell(id, agent(2, "a", undefined, { writing: true }));
    tell(id, agent(2, "a b", undefined, { writing: true }), "message-updated");
    tell(id, agent(3, "c"));
    await settle();
    expect(log.msgs.map((m) => m.text)).toEqual(["hi", "a b", "c"]);
    tell(id, agent(2, "a b c"), "message-updated");
    tell(id, agent(3), "message-deleted");
    await settle();
    expect(log.msgs.map((m) => m.text)).toEqual(["hi", "a b c"]);
  });
  test("put in at once as its row is pressed", () => {
    const { id, log } = held(agent(1));
    tell(id, agent(2, "now"));
    overheard(id);
    expect(log.msgs.map((m) => m.text)).toEqual(["hi", "now"]);
  });
  test("what the events left out is read: an ask's line, those missed before one", async () => {
    const said = [agent(1), agent(2, "may I"), agent(3, "missed"), agent(4, "last")];
    let end = 2;
    vi.mocked(api.channelMessages).mockImplementation((async (_: string, q: { after?: number }) => {
      const data = said.filter((m) => Number(m.id) > (q.after ?? 0) && Number(m.id) <= end);
      return { data, start: 1, end, more: false };
    }) as never);
    const { id, log } = held(agent(1));
    tell(id, { ...agent(2), id: "ask:a:r" });
    await settle();
    expect(log.msgs.map((m) => m.text)).toEqual(["hi", "may I"]);
    end = 4;
    tell(id, agent(4, "last"));
    await settle();
    expect(log.msgs.map((m) => m.text)).toEqual(["hi", "may I", "missed", "last"]);
  });
});

describe("the steps of its lines", () => {
  test("where each line reads them: work ended and going on, before the words, by the message's own span", () => {
    const ms = [
      agent(1, "old", undefined, { session: "a", from: 1, to: 4 }),
      agent(2, "said", { from: 8, to: 12, steps: 2 }, { session: "a", from: 5 }),
      agent(3, "on", { from: 12, steps: 3, running: true }),
      agent(4, "nothing done", { from: 20, steps: 0, running: true }),
    ].map((m) => msgOf(m)!);
    expect(lineSpans(ms)).toEqual([
      { session: "a", from: 1, to: 4 },
      { session: "a", from: 5, to: 8 },
      { session: "a", from: 8, to: 12 },
      { session: "a", from: 12, steps: 3 },
    ]);
  });
  test("read as it is said", async () => {
    const { id } = held(agent(1, "x", { from: 1, to: 6 }));
    await until(() => spanWhole("a", 1, 6));
    tell(id, agent(2, "y", { from: 6, to: 9 }));
    await until(() => spanWhole("a", 6, 9));
  });
  test("none asked for by one with no access to records", async () => {
    queryClient.setQueryData(["me"], { admin: false });
    held(agent(1, "w", { from: 40, to: 43 }));
    await settle();
    expect(asked).toEqual([]);
  });
  test("of work going on: read up to now as its row is pressed", async () => {
    const on = (steps: number) => agent(1, "", { from: 1, steps, running: true });
    reads(async (_, after) => ({ blocks: [{ at: `${after}.0`, kind: "tool", id: `t${after}`, name: "Bash", input: "{}" }], end: after + 1 }));
    const { id } = held(on(1));
    await until(() => !!spanBlocks("a", 1)?.length);
    tell(id, on(6), "message-updated");
    overheard(id);
    await until(() => spanBlocks("a", 1)!.length === 6);
  });
  test("the network gone: read again later", async () => {
    reads(async () => { throw new TypeError("Failed to fetch"); });
    const { id } = held(agent(1, "x", { from: 50, to: 53 }));
    await until(() => asked.length > 0);
    await settle();
    reads(async (_, after) => ({ blocks: [], end: after + 5 }));
    vi.setSystemTime(Date.now() + 60_000);
    tell(id, agent(2));
    await until(() => spanWhole("a", 50, 53));
  });
  test("background prefetch keeps an unpaired span open while its session is active so a late result pairs and seals", async () => {
    const img = { mime: "image/png", w: 640, h: 480 };
    const call = { at: "10.0", kind: "tool", id: "c-bg", name: "read", input: '{"file_path":"/tmp/bg.png"}' };
    const res = { at: "22.0", kind: "result", id: "c-bg", text: "", images: [img] };
    let landed = false;
    reads(async (_, after) => {
      if (after < 20) return { blocks: [call], start: 0, end: 20, more: false, brief: true };
      if (!landed) return { blocks: [], start: 20, end: 20, more: false, brief: true };
      return { blocks: [res], start: 20, end: 25, more: false, brief: true };
    });
    setCarried("session:a", { id: "a", status: "running", end: 20, asks: [], tasks: [], proc: 1 });
    try {
      const { id } = held(agent(1, "steered", { from: 0, to: 20, steps: 1 }));
      await until(() => asked.length === 1);
      await settle();
      // Session is still active and result has not landed: background prefetch must NOT seal early.
      expect(spanWhole("a", 0, 20)).toBe(false);

      // Once the result lands and the channel is revisited / prefetched again, it pairs and seals.
      landed = true;
      overheard(id);
      await until(() => spanWhole("a", 0, 20));
      expect(stepsOf(spanBlocks("a", 0) ?? [], false)[0]?.result?.images).toEqual([img]);

      // When list reports idle (even if an unsubscribed session: cache is stale running), prefetch seals.
      resetSpans();
      asked = [];
      landed = false;
      setCarried("list", [{ id: "a", status: "idle" }]);
      held(agent(2, "done", { from: 0, to: 20, steps: 1 }));
      await until(() => spanWhole("a", 0, 20));
    } finally {
      setCarried("session:a", null);
      setCarried("list", null);
    }
  });
  test("background span waiting for a late result is throttled to AGAIN (4s) on new messages but reads immediately on overheard", async () => {
    const call = { at: "70.0", kind: "tool", id: "c-throttle", name: "bash", input: '{"command":"sleep 99"}' };
    let workCalls = 0;
    vi.spyOn(api, "channelWork").mockImplementation((async () => {
      workCalls++;
      return [];
    }) as never);
    reads(async (_, after) => {
      if (after < 80) return { blocks: [call], start: 60, end: 80, more: false, brief: true };
      return { blocks: [], start: 80, end: 80, more: false, brief: true };
    });
    setCarried("session:a", { id: "a", status: "running", end: 80, asks: [], tasks: [], proc: 1 });
    try {
      const { id } = held(agent(1, "steered", { from: 60, to: 80, steps: 1 }));
      await until(() => asked.length === 1);
      // 20 new messages arriving 1s apart while the tool still has no result: must throttle to ~4s.
      for (let i = 2; i <= 21; i++) {
        tell(id, agent(i, `msg ${i}`));
        await vi.advanceTimersByTimeAsync(1_000);
      }
      await settle();
      expect(asked.length).toBeLessThanOrEqual(7);
      expect(workCalls).toBeLessThanOrEqual(7);

      // Opening/hovering the channel row (overheard) bypasses the 4s throttle immediately.
      const before = asked.length;
      overheard(id);
      await until(() => asked.length === before + 1);
    } finally {
      setCarried("session:a", null);
    }
  });
});
