// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { dropLegacyWhoKeys } from "../src/data";
import { keep } from "../src/ui";
import {
  loadRowHeights,
  persistedRowHeights,
  pruneRowHeights,
  rememberRowHeight,
  rememberWorkRows,
  rememberedWorkRows,
  resetRowHeights,
  ROW_PER_CHANNEL,
  setRowHeightsShelves,
} from "../src/chat/channel/rowheights";

function createMemShelf() {
  let stored: string | undefined;
  let puts = 0;
  return {
    get raw() { return stored; },
    get puts() { return puts; },
    shelf: {
      get: async () => stored,
      put: async (v: string) => {
        stored = v;
        puts++;
      },
      drop: async () => {
        stored = undefined;
      },
    },
  };
}

let rowMem = createMemShelf();
let workMem = createMemShelf();

beforeEach(() => {
  localStorage.clear();
  rowMem = createMemShelf();
  workMem = createMemShelf();
  setRowHeightsShelves(rowMem.shelf, workMem.shelf);
});

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  resetRowHeights();
  localStorage.clear();
});

describe("rowheights Map LRU & confShelf persistence (zero localStorage WAL growth)", () => {
  test("maintains true Map LRU order for integer keys instead of Object.keys numeric eviction thrash", async () => {
    const layout = "1.0000:1.0000";
    // Insert integer message sequence keys "1".."200".
    for (let i = 1; i <= ROW_PER_CHANNEL; i++) {
      rememberRowHeight("ch1", layout, 640, String(i), 40 + (i % 10), `s${i}`);
    }
    // Touch integer keys "1" and "2" (e.g. pinned/visible header messages), then insert 5 higher integer keys "201".."205"
    // and 2 non-integer keys "turn:a", "turn:b". Under Object.keys, "1" and "2" were always first and got evicted!
    rememberRowHeight("ch1", layout, 640, "1", 41, "s1");
    rememberRowHeight("ch1", layout, 640, "2", 42, "s2");
    for (let i = 201; i <= 205; i++) {
      rememberRowHeight("ch1", layout, 640, String(i), 50, `s${i}`);
    }
    rememberRowHeight("ch1", layout, 640, "turn:a", 80, "sa");
    rememberRowHeight("ch1", layout, 640, "turn:b", 90, "sb");

    const snap = persistedRowHeights("ch1", layout)!;
    expect(Object.keys(snap.rows)).toHaveLength(ROW_PER_CHANNEL);
    // "1" and "2" were recently touched so they MUST survive; "3".."9" (7 oldest untouched) were evicted!
    expect(snap.rows["1"]).toEqual([41, "s1"]);
    expect(snap.rows["2"]).toEqual([42, "s2"]);
    expect(snap.rows["3"]).toBeUndefined();
    expect(snap.rows["9"]).toBeUndefined();
    expect(snap.rows["10"]).toBeDefined();
    expect(snap.rows["turn:b"]).toEqual([90, "sb"]);

    // Flush via pagehide and reload from confShelf: exact Map LRU order must survive serialization!
    window.dispatchEvent(new Event("pagehide"));
    expect(localStorage.getItem("ir:rowh1")).toBeNull();
    expect(rowMem.puts).toBe(1);

    resetRowHeights();
    await loadRowHeights();
    rememberRowHeight("ch1", layout, 640, "206", 55, "s206");
    const afterReload = persistedRowHeights("ch1", layout)!;
    expect(afterReload.rows["1"]).toEqual([41, "s1"]);
    expect(afterReload.rows["10"]).toBeUndefined(); // next oldest evicted cleanly
  });

  test("debounces confShelf writes with trailing 2500ms idle timer and never writes localStorage", async () => {
    vi.useFakeTimers();
    const layout = "1:1";
    for (let i = 0; i < 10; i++) {
      rememberRowHeight("ch-stream", layout, 700, `m${i}`, 100 + i, `sig${i}`);
      rememberWorkRows("ch-stream", i, 3);
      await vi.advanceTimersByTimeAsync(1_000);
      // Continual activity every 1000ms (< 2500ms trailing window) must perform ZERO intermediate shelf writes!
      expect(rowMem.puts).toBe(0);
      expect(workMem.puts).toBe(0);
    }
    await vi.advanceTimersByTimeAsync(2_500);
    expect(rowMem.puts).toBe(1);
    expect(workMem.puts).toBe(1);
    expect(localStorage.getItem("ir:rowh1")).toBeNull();
    expect(localStorage.getItem("ir:workrows1")).toBeNull();

    pruneRowHeights("ch-stream", new Set(["m0", "m1"]));
    await vi.advanceTimersByTimeAsync(2_500);
    expect(rowMem.puts).toBe(2);

    resetRowHeights();
    await loadRowHeights();
    expect(Object.keys(persistedRowHeights("ch-stream", layout)!.rows)).toEqual(["m0", "m1"]);
    expect(rememberedWorkRows("ch-stream", 4)).toBe(3);
  });

  test("migrates and removes legacy localStorage ir:rowh1, ir:workrows1, and ir:who1..3 keys, and skips no-op keep()", async () => {
    localStorage.setItem(
      "ir:rowh1",
      JSON.stringify({ "legacy-ch": { w: 500, layout: "1:1", at: 123, rows: { m1: [88, "s1"] } } }),
    );
    localStorage.setItem("ir:workrows1", JSON.stringify({ "legacy-ch 7": [5, 123] }));
    localStorage.setItem("ir:who1", "[1]");
    localStorage.setItem("ir:who2", "[2]");
    localStorage.setItem("ir:who3", "[3]");
    localStorage.setItem("ir:who4", "[4]");

    dropLegacyWhoKeys();
    expect(localStorage.getItem("ir:who1")).toBeNull();
    expect(localStorage.getItem("ir:who2")).toBeNull();
    expect(localStorage.getItem("ir:who3")).toBeNull();
    expect(localStorage.getItem("ir:who4")).toBe("[4]");

    await loadRowHeights();
    expect(localStorage.getItem("ir:rowh1")).toBeNull();
    expect(localStorage.getItem("ir:workrows1")).toBeNull();
    expect(persistedRowHeights("legacy-ch", "1:1")?.rows.m1).toEqual([88, "s1"]);
    expect(rememberedWorkRows("legacy-ch", 7)).toBe(5);
    expect(rowMem.raw).toContain("legacy-ch");
    expect(workMem.raw).toContain("legacy-ch 7");

    // ui.tsx keep() skips redundant setItem/removeItem calls when unchanged.
    const map = new Map<string, string>();
    let setCalls = 0;
    let remCalls = 0;
    const mockStorage = {
      get length() { return map.size; },
      clear: () => map.clear(),
      getItem: (k: string) => map.get(k) ?? null,
      key: (i: number) => [...map.keys()][i] ?? null,
      removeItem: (k: string) => { remCalls++; map.delete(k); },
      setItem: (k: string, v: string) => { setCalls++; map.set(k, v); },
    } satisfies Storage;
    keep("draft:c1", "hello", () => mockStorage);
    keep("draft:c1", "hello", () => mockStorage);
    expect(setCalls).toBe(1);
    keep("draft:c1", null, () => mockStorage);
    keep("draft:c1", null, () => mockStorage);
    expect(remCalls).toBe(1);
  });
});
