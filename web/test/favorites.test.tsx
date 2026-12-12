import { Tooltip } from "@base-ui/react/tooltip";
import { QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { api, queryClient } from "../src/api/client";
import type { Session } from "../src/api/types.gen";
import { favoriteAt, useFavorites } from "../src/favorites";
import { t } from "../src/i18n";
import { Sidebar } from "../src/sidebar";
import { setCarried } from "../src/store";
import { buildTree } from "../src/tree";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const LOCAL_ME = { id: "home/o1", name: "kumo", app: "home", node: "home", login: "o1", local: true, public: false, usedToday: 0 };

describe("favorites", () => {
  beforeEach(() => {
    localStorage.clear();
    setCarried("list", undefined);
    setCarried("side", undefined);
    window.dispatchEvent(new CustomEvent("ir-app", { detail: { side: { self: "", servers: [] } } }));
    queryClient.removeQueries({ queryKey: ["favorites"] });
  });

  afterEach(() => vi.restoreAllMocks());

  // kumo, 2026-11-26: reloaded, the block came a moment after the list, the groups pushed down.
  test("reloaded: the list kept on the device drawn at once, then asked again", async () => {
    localStorage.setItem("favorites", JSON.stringify({ channels: ["A", "B"] }));
    const got = vi.spyOn(api, "favorites").mockResolvedValue({ channels: ["B"] });
    const seen: string[][] = [];
    function Probe() {
      seen.push(useFavorites());
      return null;
    }
    const host = document.createElement("div");
    document.body.append(host);
    const root = createRoot(host);
    await act(async () => root.render(<Probe />));
    await act(async () => void (await new Promise((r) => setTimeout(r, 10))));
    expect(seen[0]).toEqual(["A", "B"]);
    expect(got).toHaveBeenCalled();
    expect(seen.at(-1)).toEqual(["B"]);
    expect(JSON.parse(localStorage.getItem("favorites")!)).toEqual({ channels: ["B"] });
    await act(async () => root.unmount());
    host.remove();
  });

  test("a favourite moved, or one from elsewhere put, at a row's edge", () => {
    expect(favoriteAt(["a", "b", "c"], "c", "a", "top")).toEqual(["c", "a", "b"]);
    expect(favoriteAt(["a", "b", "c"], "a", "c", "bottom")).toEqual(["b", "c", "a"]);
    expect(favoriteAt(["a", "b"], "x", "b", "top")).toEqual(["a", "x", "b"]);
    expect(favoriteAt(["a", "b"], "x", "gone", "top")).toEqual(["a", "b", "x"]);
  });

  test("empty local and cross-server favorites omit FavHead; folded with no visible rows omits empty group", async () => {
    const s = { id: "c1", title: "chat", cwd: "/w", updatedAt: 9, agent: "claude", status: "idle", hosted: false, live: false, workspace: 1, channel: true } as Session;
    setCarried("list", [s]);
    queryClient.setQueryData(["me"], LOCAL_ME);
    vi.spyOn(api, "favorites").mockResolvedValue({ channels: [] });
    vi.spyOn(api, "apps").mockResolvedValue({ apps: [], logins: [], invites: [] });
    vi.spyOn(api, "workspaces").mockResolvedValue([]);
    vi.spyOn(api, "settings").mockResolvedValue({} as never);
    const tree = buildTree([s], [{ id: 1, name: "proj", path: "/w" }], "未归类", 0);
    const host = document.createElement("div");
    document.body.append(host);
    const root = createRoot(host);
    const render = async (favOpen: boolean) =>
      act(async () =>
        root.render(
          <QueryClientProvider client={queryClient}>
            <Tooltip.Provider>
              <Sidebar tree={tree} expanded={(k) => k !== "fav" || favOpen} toggle={() => {}} more={() => 0} showMore={() => {}} foldBack={() => {}} selected="" onSelect={() => {}} phone={false} searching={false} search={null} onSearch={() => {}} confirms={[]} onConfirm={() => {}} wsPlus={(_w, el) => el} me={null} chatCode={() => {}} panelsCode={() => {}} />
            </Tooltip.Provider>
          </QueryClientProvider>,
        ),
      );

    await render(true);
    expect(host.querySelector(`[data-flip="fav"]`)).toBeNull();

    queryClient.setQueryData(["favorites"], { channels: ["c1"] });
    await render(false);
    expect(host.querySelector(`[data-flip="fav"]`)).not.toBeNull();
    expect(host.querySelector(`[role="group"][aria-label="${t("nav.favorites")}"]`)).toBeNull();

    await act(async () => root.unmount());
    host.remove();
  });
});
