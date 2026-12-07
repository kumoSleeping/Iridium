// The list's bottom switch (docs/workspaces.md "底部"): 收件箱 holds what waits on me, what answers
// me unread (the daemon's "mine"), what is at work; 收藏 my favorites; the choice kept here.
import { Tooltip } from "@base-ui/react/tooltip";
import { QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { api, queryClient } from "../src/api/client";
import { setCarried } from "../src/store";
import type { Need, Session } from "../src/api/types.gen";
import { InboxKey, Sidebar } from "../src/sidebar";
import { setSideView } from "../src/sideview";
import { buildTree } from "../src/tree";
import { watchUnread } from "../src/unread";
import { setFavorite } from "../src/favorites";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const LOCAL_ME = { id: "o1", name: "kumo", app: "ir_web", login: "o1", local: true, public: false, usedToday: 0 };
const ses = (id: string, updatedAt: number, more: Partial<Session> = {}) =>
  ({ id, title: id, cwd: "/w/sub", updatedAt, agent: "claude", status: "idle", hosted: false, live: false, workspace: 1, channel: true, group: "/w/sub", ...more }) as Session;

let w: ReturnType<typeof watchUnread> | undefined;
beforeEach(() => {
  vi.spyOn(api, "favorites").mockResolvedValue({ channels: [] });
  vi.spyOn(api, "apps").mockResolvedValue({ apps: [], logins: [], invites: [] });
  vi.spyOn(api, "workspaces").mockResolvedValue([]);
  vi.spyOn(api, "settings").mockResolvedValue({} as never);
  queryClient.setQueryData(["me"], LOCAL_ME);
});
afterEach(() => (w?.stop(), localStorage.clear(), setCarried("unread", null), vi.restoreAllMocks()));

test("收件箱: needs, those answering me unread, those at work; 收藏: my favorites", async () => {
  // The need is of an agent working in channel asks: pressed, the channel opens, not the agent.
  const agent = { id: "ag", cwd: "/w/sub", updatedAt: 1, agent: "claude", status: "idle", hosted: true, live: true, in: ["asks"] } as Session;
  const sessions = [{ ...ses("asks", 9), agents: [{ session: "ag", agent: "claude" }] } as Session, agent, ses("done", 8), ses("theirs", 7), ses("busy", 6, { status: "running" }), ses("calm", 5)];
  setCarried("list", sessions);
  setCarried("unread", { done: { read: 1, end: 4, n: 2, mine: true }, theirs: { read: 1, end: 4, n: 2 } });
  w = watchUnread(() => ({ chat: "", visible: true, focused: true }));
  const need: Need = { id: "ask:asks:q1", kind: "ask", asker: "claude", session: "ag", createdAt: 1, expiresAt: 2 } as Need;
  const tree = buildTree(sessions, [{ id: 1, name: "proj", path: "/w" }], "未归类", 0, undefined, undefined, [{ path: "/w/sub", name: "sub" }]);
  const onSelect = vi.fn();
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  const draw = (selected: string) =>
    root.render(
      <QueryClientProvider client={queryClient}>
        <Tooltip.Provider>
          <Sidebar tree={tree} expanded={() => true} toggle={() => {}} more={() => 0} showMore={() => {}} foldBack={() => {}} selected={selected} onSelect={onSelect} phone={false} searching={false} search={null} onSearch={() => {}} confirms={[need]} onConfirm={() => {}} wsPlus={(_w, el) => el} me={null} chatCode={() => {}} panelsCode={() => {}} />
        </Tooltip.Provider>
      </QueryClientProvider>,
    );
  await act(async () => draw(""));
  const tab = (name: string) => [...host.querySelectorAll<HTMLElement>('[role="tab"]')].find((el) => el.textContent?.includes(name))!;
  const flips = () => [...host.querySelectorAll<HTMLElement>("[data-flip]")].map((el) => el.dataset.flip);
  // The need and the one answering me: 2 in the inbox's badge.
  expect(tab("Inbox").textContent).toContain("2");
  await act(async () => tab("Inbox").click());
  expect(flips()).toEqual(["inbox", "in:c:ask:asks:q1", "in:done", "in:busy"]);
  await act(async () => host.querySelector<HTMLElement>('[data-flip="in:c:ask:asks:q1"]')!.click());
  expect(onSelect).toHaveBeenCalledWith("asks");
  // Where it is listed first on its second line.
  expect(host.querySelector('[data-flip="in:done"]')?.textContent).toContain("proj/sub");
  expect(localStorage.getItem("ir.sideView")).toBe("inbox");
  // Opened and read: its row stays while it is open, and goes once another is.
  await act(async () => draw("done"));
  await act(async () => setCarried("unread", { done: { read: 4, end: 4, n: 0, mine: true }, theirs: { read: 1, end: 4, n: 2 } }));
  expect(flips()).toContain("in:done");
  expect(tab("Inbox").textContent).toContain("1");
  await act(async () => draw("calm"));
  expect(flips()).not.toContain("in:done");

  await act(async () => setFavorite("theirs", true));
  await act(async () => tab("Favorites").click());
  expect(flips()).toEqual(["fav", "fav:theirs"]);
  expect(tab("Favorites").textContent).toContain("2");
  await act(async () => tab("Workspaces").click());
  expect(flips()).toContain("s:calm");
  await act(async () => root.unmount());
  host.remove();
});

test("on a phone no switch: my favorites a block over the workspaces; 收件箱 by its key (the sheet's head, a chat's bar)", async () => {
  const sessions = [ses("a", 9), ses("b", 8)];
  setCarried("list", sessions);
  setSideView("fav");
  vi.spyOn(api, "favorites").mockResolvedValue({ channels: ["b"] });
  vi.spyOn(api, "putFavorites").mockResolvedValue({ channels: ["b"] });
  await act(async () => setFavorite("b", true));
  const tree = buildTree(sessions, [{ id: 1, name: "proj", path: "/w" }], "未归类", 0, undefined, undefined, [{ path: "/w/sub", name: "sub" }]);
  const need: Need = { id: "ask:a:q1", kind: "ask", asker: "claude", session: "a", createdAt: 1, expiresAt: 2 } as Need;
  const opened = vi.fn();
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  await act(async () =>
    root.render(
      <QueryClientProvider client={queryClient}>
        <Tooltip.Provider>
          <InboxKey />
          <InboxKey open={opened} />
          <Sidebar tree={tree} expanded={() => true} toggle={() => {}} more={() => 0} showMore={() => {}} foldBack={() => {}} selected="" onSelect={() => {}} phone searching={false} search={null} onSearch={() => {}} confirms={[need]} onConfirm={() => {}} wsPlus={(_w, el) => el} me={null} chatCode={() => {}} panelsCode={() => {}} noFoot />
        </Tooltip.Provider>
      </QueryClientProvider>,
    ),
  );
  expect(host.querySelectorAll('[role="tab"]').length).toBe(0);
  const flips = () => [...host.querySelectorAll<HTMLElement>("[data-flip]")].map((el) => el.dataset.flip);
  expect(flips().slice(0, 2)).toEqual(["fav", "fav:b"]);
  expect(flips()).toContain("s:a");
  // The keys say the count; the head's shows 收件箱 and the workspaces again; the bar's opens the sheet at it.
  const [head, bar] = [...host.querySelectorAll<HTMLButtonElement>('button[aria-label^="Inbox"]')];
  expect(head.getAttribute("aria-label")).toBe("Inbox, 1");
  await act(async () => head.click());
  expect(flips()[0]).toBe("inbox");
  await act(async () => head.click());
  expect(flips()[0]).toBe("fav");
  await act(async () => bar.click());
  expect(opened).toHaveBeenCalled();
  expect(flips()[0]).toBe("inbox");
  await act(async () => setSideView("ws"));
  await act(async () => root.unmount());
  host.remove();
});
