// Unread counts and 免打扰 (src/unread.ts): what is said off screen is counted, yours is not;
// another's session is quiet unless said otherwise.
import { afterEach, expect, test, vi } from "vitest";
import { api } from "../src/api/client";
import type { Session } from "../src/api/types.gen";
import { setCarried } from "../src/store";
import { attention, loadUnread, markAllRead, markRead, setUnreadShelf, unreadOf, watchUnread } from "../src/unread";

const s = (id: string, more: Partial<Session> = {}): Session => ({ id, agent: "claude", cwd: "/w", status: "idle", hosted: true, live: true, updatedAt: 1, ...more });
const me = { id: "web/kumo" };
let w: ReturnType<typeof watchUnread> | undefined;
// The device's database, in memory: what was put last.
let shelved: string | undefined;
const shelf = () => {
  shelved = undefined;
  return { get: async () => shelved, put: async (raw: string) => void (shelved = raw), drop: async () => void (shelved = undefined) };
};
setUnreadShelf(shelf());
afterEach(() => (w?.stop(), setUnreadShelf(shelf()), localStorage.clear(), setCarried("ats", null), setCarried("unread", null), vi.restoreAllMocks()));
const tick = () => new Promise((r) => setTimeout(r, 0));

test("what is said off screen is counted, a turn's end once, yours never", () => {
  let chat = "b";
  w = watchUnread(() => ({ chat, visible: true, focused: true }));
  w.take([s("a", { status: "running", last: { role: "user", text: "go", at: 1 } }), s("b")], me);
  expect(unreadOf("a")).toBe(0);
  w.take([s("a", { status: "running", last: { role: "assistant", text: "one", at: 2 } }), s("b")], me);
  w.take([s("a", { status: "running", last: { role: "assistant", text: "two", at: 3 } }), s("b")], me);
  expect(unreadOf("a")).toBe(2);
  // The turn ends: already counted.
  w.take([s("a", { last: { role: "assistant", text: "two", at: 3 } }), s("b")], me);
  expect(unreadOf("a")).toBe(2);
  // Mine, from another page of mine: not counted. Another login's: counted.
  w.take([s("a", { last: { role: "user", text: "hi", at: 4, fromTerminal: "web/kumo" } }), s("b")], me);
  expect(unreadOf("a")).toBe(2);
  w.take([s("a", { last: { role: "user", text: "hi", at: 5, fromTerminal: "web/otae" } }), s("b")], me);
  expect(unreadOf("a")).toBe(3);
  // In front of you: not counted, and a look clears it.
  chat = "a";
  w.take([s("a", { last: { role: "assistant", text: "three", at: 6 } }), s("b")], me);
  expect(unreadOf("a")).toBe(3);
  dispatchEvent(new Event("focus"));
  expect(unreadOf("a")).toBe(0);
  // A turn that ends with nothing said counts as one.
  w.take([s("a"), s("b", { status: "running" })], me);
  w.take([s("a"), s("b")], me);
  expect(unreadOf("b")).toBe(1);
});

test("kept over a reload; said while no page was open counts one; a channel it is in is in front", () => {
  w = watchUnread(() => ({ chat: "", visible: true, focused: true }));
  w.take([s("a", { last: { role: "assistant", text: "x", at: 1 } }), s("b", { last: { role: "assistant", text: "x", at: 1 } })], me);
  w.take([s("a", { last: { role: "assistant", text: "y", at: 2 } }), s("b", { last: { role: "assistant", text: "x", at: 1 } })], me);
  expect(unreadOf("a")).toBe(1);
  w.stop();
  expect(unreadOf("a")).toBe(0);
  // Loaded again: a's count is back; b spoke meanwhile.
  let chat = "";
  w = watchUnread(() => ({ chat, visible: true, focused: true }));
  expect(unreadOf("a")).toBe(1);
  w.take([s("a", { last: { role: "assistant", text: "y", at: 2 } }), s("b", { in: ["room"], last: { role: "assistant", text: "z", at: 5 } })], me);
  expect([unreadOf("a"), unreadOf("b")]).toEqual([1, 1]);
  // The channel b is in comes to the front: read. What it says while it is there is not counted.
  chat = "room";
  dispatchEvent(new Event("focus"));
  expect([unreadOf("a"), unreadOf("b")]).toEqual([1, 0]);
  w.take([s("a", { last: { role: "assistant", text: "y", at: 2 } }), s("b", { in: ["room"], last: { role: "assistant", text: "z", at: 6 } })], me);
  expect(unreadOf("b")).toBe(0);
});

test("kept in the device's database, not localStorage; an older build's copy moved in", async () => {
  w = watchUnread(() => ({ chat: "", visible: true, focused: true }));
  w.take([s("a", { last: { role: "assistant", text: "x", at: 1 } })], me);
  w.take([s("a", { last: { role: "assistant", text: "y", at: 2 } })], me);
  w.stop();
  w = undefined;
  expect(JSON.parse(shelved!)).toEqual({ n: { a: 1 }, at: { a: 2 } });
  expect(localStorage.getItem("ir.unread")).toBeNull();

  setUnreadShelf(shelf());
  localStorage.setItem("ir.unread", JSON.stringify({ n: { b: 3 }, at: { b: 5 } }));
  await loadUnread();
  expect(localStorage.getItem("ir.unread")).toBeNull();
  expect(JSON.parse(shelved!)).toEqual({ n: { b: 3 }, at: { b: 5 } });
  w = watchUnread(() => ({ chat: "", visible: true, focused: true }));
  expect(unreadOf("b")).toBe(3);
});

test("read after the watch began: its counts put in as they come", async () => {
  shelved = JSON.stringify({ n: { a: 2 }, at: { a: 1, b: 1 } });
  w = watchUnread(() => ({ chat: "", visible: true, focused: true }));
  expect(unreadOf("a")).toBe(0);
  await tick();
  expect(unreadOf("a")).toBe(2);
  // b's last line as kept: what it says next counts.
  w.take([s("a", { last: { role: "assistant", text: "x", at: 1 } }), s("b", { last: { role: "assistant", text: "y", at: 4 } })], me);
  expect(unreadOf("b")).toBe(1);
});

test("read in another tab of this browser: read here too", async () => {
  await loadUnread();
  w = watchUnread(() => ({ chat: "", visible: true, focused: true }));
  w.take([s("a", { last: { role: "assistant", text: "x", at: 1 } })], me);
  w.take([s("a", { last: { role: "assistant", text: "y", at: 2 } })], me);
  expect(unreadOf("a")).toBe(1);
  const other = new BroadcastChannel("ir-unread");
  other.postMessage({});
  other.close();
  await new Promise((r) => setTimeout(r, 20));
  expect(unreadOf("a")).toBe(0);
});

test("a channel the daemon counts: its count on every device; a turn's end one here; read there, read here", async () => {
  w = watchUnread(() => ({ chat: "", visible: true, focused: true }));
  const list = (at: number, status: Session["status"] = "idle") => [s("a", { status, last: { role: "assistant", text: "x", at } }), s("b", { last: { role: "assistant", text: "x", at } })];
  w.take(list(1), me);
  // The daemon counts a (read there before): 4 words since; b is this page's to count.
  setCarried("unread", { a: { read: 2, end: 9, n: 4 } });
  w.take(list(2), me);
  expect([unreadOf("a"), unreadOf("b")]).toEqual([4, 1]);
  expect(attention()).toBe(2);
  // Read on another device: none here either; a turn this page sees end, one.
  setCarried("unread", { a: { read: 9, end: 9, n: 0 } });
  expect(unreadOf("a")).toBe(0);
  w.take(list(2, "running"), me);
  w.take(list(2), me);
  expect(unreadOf("a")).toBe(1);
  // A page shut meanwhile shows what came, the daemon's count, not one.
  w.stop();
  setCarried("unread", { a: { read: 9, end: 20, n: 7 } });
  w = watchUnread(() => ({ chat: "", visible: true, focused: true }));
  w.take(list(3), me);
  expect(unreadOf("a")).toBe(7);
  // 标为已读: told the daemon; 全部已读: and this page's own counts go.
  const read = vi.spyOn(api, "read").mockResolvedValue({} as never);
  const all = vi.spyOn(api, "readAll").mockResolvedValue({ channels: ["a", "b"] });
  await markRead("a");
  expect(read).toHaveBeenCalledWith("a", 20);
  await markAllRead();
  expect(all).toHaveBeenCalled();
  expect(unreadOf("b")).toBe(0);
});

test("opening a channel clears its server unread immediately and does not flash back on quick switch", () => {
  let chat = "";
  w = watchUnread(() => ({ chat, visible: true, focused: true }));
  w.take([s("a"), s("b")], me);
  setCarried("unread", { a: { read: 2, end: 3, n: 1 } });
  expect(unreadOf("a")).toBe(1);
  // Open "a": clears at 0ms.
  chat = "a";
  dispatchEvent(new Event("focus"));
  expect(unreadOf("a")).toBe(0);
  // Switch away before the daemon pushes the updated unread snapshot: stays 0.
  chat = "b";
  dispatchEvent(new Event("focus"));
  expect(unreadOf("a")).toBe(0);
  // New message arrives past the opened end: counts again.
  setCarried("unread", { a: { read: 2, end: 4, n: 2 } });
  expect(unreadOf("a")).toBe(1);
});
