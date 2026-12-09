// 收件箱 and 收藏 of the other Iridiums in the desktop app (internal/desktop/side.go; docs/app.md
// "跨服"): the app reads each one's own (the carried state "side") and gives every page all of
// them, in the rail's order; this page draws the others' beside its own. Pressed, a row asks the
// app to show its Iridium there (ir:side). Nothing of this in a browser.
import { useSyncExternalStore } from "react";
import type { Side, SideRow } from "./api/types.gen";
import { ahead, aheadDone, behind } from "./chats";
import { ask, settleAfter } from "./irapp";
import { openChat } from "./route";

/** An Iridium as the app gives it: its name and face, its stream up or not, its side once had. */
export type SideServer = { url: string; title: string; face?: string; local?: boolean; up: boolean; out?: boolean; side?: Side };
export type Sides = { self: string; servers: SideServer[] };
/** A row of another Iridium, with it. */
export type CrossRowOf = { row: SideRow; srv: SideServer };

let sides: Sides | null = null;
const subs = new Set<() => void>();
const sub = (f: () => void) => (subs.add(f), () => void subs.delete(f));

window.addEventListener("ir-app", (e) => {
  const d = (e as CustomEvent).detail as { side?: Sides; goto?: string; view?: string; ahead?: string; press?: boolean; behind?: boolean; inbox?: boolean };
  // The tray's 待办 pressed (internal/desktop/traytodo.go): 待办 opened here.
  if (d.inbox) {
    inboxAsked = true;
    inboxSubs.forEach((f) => f());
    return;
  }
  // Its row in another's page rested on or pressed (crossAhead): its chat fetched ahead here.
  if (typeof d.ahead === "string" && d.ahead) return ahead(d.ahead, !!d.press);
  if (d.behind) return behind();
  if (d.side) {
    sides = { self: d.side.self, servers: d.side.servers ?? [] };
    subs.forEach((f) => f());
  }
  // A row of this Iridium pressed in another's page: shown here, in the view it was pressed in.
  if (typeof d.goto === "string" && d.goto) {
    if (d.view) window.dispatchEvent(new CustomEvent("ir-side-view", { detail: d.view }));
    // Shown once its chat is drawn whole (irapp.ts settle), not before and then filled in.
    settleAfter(aheadDone(d.goto));
    openChat(d.goto);
  }
});

let inboxAsked = false;
const inboxSubs = new Set<() => void>();
/** f called as the app asks for 待办 to be open (asked before f was set, at once). Returns what stops it. */
export function onInboxAsked(f: () => void): () => void {
  inboxSubs.add(f);
  if (inboxAsked) f();
  return () => void inboxSubs.delete(f);
}
/** Is 待办 asked for? Taken then: asked once, opened once (by the first 待办 key told). */
export function takeInbox(): boolean {
  const was = inboxAsked;
  inboxAsked = false;
  return was;
}

/** Every Iridium's side as the app gives it; null: not in the app (or not told yet). */
export const useSides = () => useSyncExternalStore(sub, () => sides, () => null);

/** The other Iridiums, in the rail's order. */
export const others = (s: Sides | null) => (s ? s.servers.filter((x) => x.url !== s.self) : []);

/** A row of another's 已完成 pressed here: kept in this page's 收件箱, read, till this page is
 *  shown again (one leaves it as one goes to that Iridium), as one of this Iridium's stays while it
 *  is open (otae-c, 2026-12-07: it went the moment it was pressed). */
let held: CrossRowOf | null = null;
if (typeof document !== "undefined")
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState !== "visible" || !held) return;
    held = null;
    sides = sides && { ...sides }; // drawn again
    subs.forEach((f) => f());
  });

/** Rows of the others, of one part of their side, newest first (an inbox's part). */
export function crossOf(s: Sides | null, part: "needs" | "done" | "running"): CrossRowOf[] {
  const rows = others(s).flatMap((srv) => (srv.side?.[part] ?? []).map((row) => ({ row, srv })));
  if (part === "done" && held && !rows.some((c) => c.srv.url === held!.srv.url && c.row.id === held!.row.id)) {
    const srv = others(s).find((x) => x.url === held!.srv.url);
    if (srv) rows.push({ row: { ...held.row, unread: 0 }, srv });
  }
  return rows.sort((a, b) => b.row.updatedAt - a.row.updatedAt);
}

/** What is asked of a row of another Iridium: shown at it (in the view it was pressed in), in
 *  its window of its own, taken off its favorites; its favorites put in an order. */
export function crossOpen(server: string, id: string, view?: string) {
  if (view === "inbox") {
    const srv = sides?.servers.find((x) => x.url === server);
    const row = srv?.side?.done.find((r) => r.id === id);
    held = srv && row ? { row, srv } : null;
  }
  return ask("side", JSON.stringify({ op: "open", server, id, view }));
}
/** That Iridium shown, as its page is. */
/** A row of another rested on (press: pressed): its chat fetched ahead in that Iridium's page,
 *  once each (side.go "ahead"). */
let aheadOf = "";
export function crossAhead(server: string, id: string, press = false) {
  const k = `${server}#${id}`;
  if (k === aheadOf && !press) return;
  aheadOf = k;
  ask("side", JSON.stringify({ op: "ahead", server, id, press }));
}
/** The mouse left it: what is still coming there stops. */
export function crossBehind(server: string) {
  if (!aheadOf.startsWith(server + "#")) return;
  aheadOf = "";
  ask("side", JSON.stringify({ op: "behind", server }));
}
export const crossShow = (server: string) => ask("side", JSON.stringify({ op: "show", server }));
export const crossAway = (server: string, id: string) => ask("side", JSON.stringify({ op: "away", server, id }));
export const crossDrop = (server: string, id: string) => ask("side", JSON.stringify({ op: "drop", server, id }));
export const crossOrder = (server: string, ids: string[]) => ask("side", JSON.stringify({ op: "order", server, ids }));

/** What a row counts toward its view's badge: unread, a quiet one's only where it names me. */
export const loudOf = (r: SideRow) => (!r.quiet || r.at ? r.unread ?? 0 : 0);
