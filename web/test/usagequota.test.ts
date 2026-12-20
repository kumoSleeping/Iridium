import { describe, expect, test } from "vitest";
import type { Usage, UsageRow } from "../src/api/types.gen";
import { OTHER, shares, spanStart } from "../src/usagequota";
import { showCreditsInline } from "../src/chat/meters";

const H = 3_600_000;
const now = new Date("2026-12-08T12:30:00").getTime();
const row = (day: string, terminal: string, n: number, model = "claude-opus", agent: UsageRow["agent"] = "claude"): UsageRow => ({ day, terminal, agent, model, turns: 1, input: n, output: 0, cacheRead: 0, cacheWrite: 0 });
const hours: Usage = {
  days: ["2026-12-08T11", "2026-12-08T12"],
  rows: [row("2026-12-08T12", "kumo", 300), row("2026-12-08T11", "phone", 100), row("2026-12-08T05", "kumo", 9999), row("2026-12-08T12", "", 100), row("2026-12-08T12", "kumo", 500, "gpt-5", "codex")],
  terminals: {},
};
const known = (id: string) => id === "kumo" || id === "phone";

describe("shares", () => {
  test("a billing month includes the previous month's last day and only the same provider", () => {
    const w = { group: "monthly", percent: 60, otherTokens: 10, resetsAt: Date.UTC(2028, 2, 31, 12) };
    const at = Date.UTC(2028, 2, 24, 12);
    expect(spanStart(w, at)).toBe(Date.UTC(2028, 1, 29, 12));
    const u = { days: ["2028-02-28", "2028-03-01"], terminals: {}, rows: [
      row("2028-02-27", "phone", 100, "opencode-go/flash", "opencode"),
      row("2028-03-01", "kumo", 20, "opencode-go/flash", "opencode"),
      row("2028-03-01", "phone", 100, "opencode/flash", "opencode"),
    ] };
    expect(shares("opencode", w, u, known, [], at, "", "opencode-go")).toEqual([["kumo", 40], [OTHER, 20]]);
  });

  test("the span's tokens by source, in the list's order, 其他 last, adding up to the percent", () => {
    const got = shares("claude", { group: "session", percent: 50, resetsAt: now + 2 * H }, hours, known, ["phone", "kumo"], now);
    expect(got.map(([id]) => id)).toEqual(["phone", "kumo", OTHER]);
    expect(got.map(([, p]) => p)).toEqual([10, 30, 10]);
  });

  test("a node's own callers and other tokens divide its quota even when only others used it", () => {
    const u = { ...hours, rows: [
      row("2026-12-08T12", "kumo", 100),
      { ...row("2026-12-08T12", "phone", 50), machine: "jp" },
      { ...row("2026-12-08T12", "phone", 800), machine: "other" },
    ] };
    const window = { group: "session", percent: 60, otherTokens: 100 };
    expect(shares("claude", window, u, known, [], now, "")).toEqual([["kumo", 30], [OTHER, 30]]);
    expect(shares("claude", window, u, known, [], now, "jp")).toEqual([["phone", 20], [OTHER, 40]]);
    expect(shares("claude", window, u, known, [], now, "idle")).toEqual([[OTHER, 60]]);
  });
});

describe("showCreditsInline", () => {
  const half = [{ group: "session", percent: 35 }, { group: "weekly", percent: 80 }];
  const sessionFull = [{ group: "session", percent: 100 }, { group: "weekly", percent: 40 }];
  const weeklyFull = [{ group: "session", percent: 20 }, { group: "weekly", percent: 99.6 }];

  test("desktop shows remaining credits whenever > 0; portrait only once 5-hour or weekly hits 100%", () => {
    expect(showCreditsInline({ remaining: 1000 }, half, false)).toBe(true);
    expect(showCreditsInline({ remaining: 0 }, half, false)).toBe(false);
    expect(showCreditsInline(undefined, sessionFull, false)).toBe(false);
    expect(showCreditsInline({ remaining: 1000 }, half, true)).toBe(false);
    expect(showCreditsInline({ remaining: 1000 }, sessionFull, true)).toBe(true);
    expect(showCreditsInline({ remaining: 15.2, currency: "USD" }, weeklyFull, true)).toBe(true);
  });
});
