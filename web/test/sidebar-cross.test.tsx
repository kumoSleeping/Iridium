// The desktop app's other Iridiums (side.ts, internal/desktop/side.go): in the favorites' block a
// group each, in the rail's order, with heads; a row pressed asks the app to show its Iridium at it.
import { Tooltip } from "@base-ui/react/tooltip";
import { QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { api, queryClient } from "../src/api/client";
import { setCarried } from "../src/store";
import type { Session, Side, SideRow } from "../src/api/types.gen";
import { Sidebar } from "../src/sidebar";
import { buildTree } from "../src/tree";
import { setFavorite } from "../src/favorites";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const LOCAL_ME = { id: "o1", name: "kumo", app: "ir_web", login: "o1", local: true, public: false, usedToday: 0 };
const ses = (id: string, updatedAt: number) =>
  ({ id, title: id, cwd: "/w", updatedAt, agent: "claude", status: "idle", hosted: false, live: false, workspace: 1, channel: true }) as Session;
const row = (id: string, more: Partial<SideRow> = {}): SideRow => ({ id, title: id, agent: "claude", lamp: "idle", updatedAt: 5, ...more });
const side = (more: Partial<Side>): Side => ({ needs: [], done: [], running: [], favs: [], ...more });
const tell = (detail: unknown) => window.dispatchEvent(new CustomEvent("ir-app", { detail }));

const invoke = vi.fn();
beforeEach(() => {
  vi.spyOn(api, "favorites").mockResolvedValue({ channels: [] });
  vi.spyOn(api, "apps").mockResolvedValue({ apps: [], logins: [], invites: [] });
  vi.spyOn(api, "workspaces").mockResolvedValue([]);
  vi.spyOn(api, "settings").mockResolvedValue({} as never);
  queryClient.setQueryData(["me"], LOCAL_ME);
  (window as unknown as { _wails: unknown })._wails = { invoke };
});
afterEach(() => (localStorage.clear(), vi.restoreAllMocks(), invoke.mockReset()));

test("other Iridiums' favorites, a group each", async () => {
  const sessions = [ses("mine", 9)];
  setCarried("list", sessions);
  const tree = buildTree(sessions, [{ id: 1, name: "proj", path: "/w" }], "未归类", 0);
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  await act(async () =>
    root.render(
      <QueryClientProvider client={queryClient}>
        <Tooltip.Provider>
          <Sidebar tree={tree} expanded={() => true} toggle={() => {}} more={() => 0} showMore={() => {}} foldBack={() => {}} selected="" onSelect={() => {}} phone={false} searching={false} search={null} onSearch={() => {}} confirms={[]} onConfirm={() => {}} wsPlus={(_w, el) => el} me={null} chatCode={() => {}} panelsCode={() => {}} />
        </Tooltip.Provider>
      </QueryClientProvider>,
    ),
  );
  await act(async () =>
    tell({
      side: {
        self: "http://a",
        servers: [
          { url: "http://a", title: "此电脑", local: true, up: true, side: side({}) },
          { url: "http://b", title: "霓虹", up: true, side: side({ done: [row("qq", { unread: 3, where: "ir" })], favs: [row("qq", { unread: 3 }), row("readme")] }) },
          { url: "http://c", title: "Star", up: false, out: true },
        ],
      },
    }),
  );
  const flips = () => [...host.querySelectorAll<HTMLElement>("[data-flip]")].map((el) => el.dataset.flip);
  await act(async () => setFavorite("mine", true));
  expect(flips().filter((f) => f?.startsWith("srv:") || f?.startsWith("fav"))).toEqual(["fav", "srv:http://a", "fav:mine", "srv:http://b", "fav:http://b#qq", "fav:http://b#readme", "srv:http://c"]);
  expect(host.querySelector('[data-flip="srv:http://c"]')?.textContent).toContain("Not logged in");
  const qq = host.querySelector<HTMLElement>('[data-flip="fav:http://b#qq"]')!;
  // Pressed: its chat read ahead in its Iridium's page first (otae-c #558), then that one shown.
  await act(async () => qq.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, pointerType: "mouse" })));
  expect(invoke).toHaveBeenCalledWith(`ir:side:${JSON.stringify({ op: "ahead", server: "http://b", id: "qq", press: true })}`);
  await act(async () => qq.click());
  expect(invoke).toHaveBeenCalledWith(`ir:side:${JSON.stringify({ op: "open", server: "http://b", id: "qq" })}`);
  // This one not in the app's list (此电脑 hidden from the rail): its own group still first.
  await act(async () => tell({ side: { self: "http://a", servers: [{ url: "http://b", title: "霓虹", up: true, side: side({ favs: [row("qq")] }) }] } }));
  await act(async () => setFavorite("mine", true)); // the favorites fetched again (mocked empty)
  expect(flips().filter((f) => f?.startsWith("srv:") || f?.startsWith("fav:"))).toEqual(["srv:http://a", "fav:mine", "srv:http://b", "fav:http://b#qq"]);
  await act(async () => root.unmount());
  host.remove();
});
