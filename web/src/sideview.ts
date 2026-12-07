// Which of the sidebar's lists is shown (工作区 | 收件箱 | 收藏, docs/workspaces.md "底部"), kept on
// this device, and 收件箱's count (what waits on me and what answers me, sidebar.tsx): for the keys
// outside the sidebar that show or open it, a phone's sheet head and a chat's bar.
import { useSyncExternalStore } from "react";
import { keep, kept } from "./ui";

export type View = "ws" | "inbox" | "fav";
const KEY = "ir.sideView";
const told = new Set<() => void>();
const listen = (f: () => void) => (told.add(f), () => void told.delete(f));
let view: View | undefined;
let count = 0;

const now = (): View => {
  if (!view) {
    const k = kept(KEY);
    view = k === "inbox" || k === "fav" ? k : "ws";
  }
  return view;
};

export const sideView = () => now();

export function setSideView(v: View) {
  if (v === now()) return;
  view = v;
  keep(KEY, v);
  told.forEach((f) => f());
}

export function useSideView(): View {
  return useSyncExternalStore(listen, now, now);
}

/** Told by the sidebar as it draws. */
export function setInboxCount(n: number) {
  if (n === count) return;
  count = n;
  told.forEach((f) => f());
}

export function useInboxCount(): number {
  const get = () => count;
  return useSyncExternalStore(listen, get, get);
}
