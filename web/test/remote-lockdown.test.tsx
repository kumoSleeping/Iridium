// Remote executor groups, folders and sessions/channels have management controls locked down in
// the sidebar menus, group/channel/agent cards and swipe actions (docs/plan.md keeps group order
// and archiving/restoring), while local groups expose right-click rename.
import { Tooltip } from "@base-ui/react/tooltip";
import { QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { api, queryClient } from "../src/api/client";
import type { Session } from "../src/api/types.gen";
import { t } from "../src/i18n";
import { sessionActions, sessionSwipeActions, sessionTags, Sidebar } from "../src/sidebar";
import { setCarried } from "../src/store";
import { buildTree } from "../src/tree";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const LOCAL_ME = { id: "home/o1", name: "kumo", app: "home", node: "home", login: "o1", local: true, public: false, admin: true, bash: true, usedToday: 0 };

const S = (id: string, cwd: string, workspace: number, more: Partial<Session> = {}): Session => ({
  id,
  agent: "claude",
  cwd,
  status: "idle",
  hosted: true,
  live: true,
  updatedAt: 10,
  title: id,
  workspace,
  channel: true,
  ...more,
});

describe("remote session actions, swipe actions and tags", () => {
  test("remote session omits pin, rename and color tags; keeps archive, favorite, copy ID and stop", () => {
    const remote = S("r1", "C:/work", 1, { computer: "pc-1", status: "running" });
    const labels = sessionActions(remote, () => {}, true).map((x) => x.label);
    expect(labels).not.toContain(t("menu.rename"));
    expect(labels).not.toContain(t("menu.pin"));
    expect(labels).not.toContain(t("menu.unpin"));
    expect(labels).toContain(t("menu.archive"));
    expect(labels).toContain(t("menu.favorite"));
    expect(labels).toContain(t("menu.copyId"));
    expect(labels).toContain(t("menu.stop"));
    expect(sessionTags(remote, true)).toBeUndefined();
    expect(sessionSwipeActions(remote, { full: true, unread: 0, at: false }).map((x) => x.key)).toEqual(["archive"]);

    const local = S("l1", "/work", 2);
    const localLabels = sessionActions(local, () => {}, true).map((x) => x.label);
    expect(localLabels).toContain(t("menu.rename"));
    expect(localLabels).toContain(t("menu.pin"));
    expect(sessionTags(local, true)).toBeDefined();
    expect(sessionSwipeActions(local, { full: true, unread: 0, at: false }).map((x) => x.key)).toEqual(["pin", "archive"]);
  });
});

describe("remote and local group/folder menus and group card", () => {
  beforeEach(() => {
    setCarried("side", undefined);
    vi.spyOn(api, "favorites").mockResolvedValue({ channels: [] });
    vi.spyOn(api, "apps").mockResolvedValue({
      apps: [{ id: "pc-1", name: "remote-pc", type: "computer", online: true, computer: { os: "windows", home: "C:/Users/k", sep: "/", agents: [], seenAt: 1 } }],
      logins: [],
      invites: [],
    } as never);
    vi.spyOn(api, "me").mockResolvedValue(LOCAL_ME as never);
    queryClient.setQueryData(["me"], LOCAL_ME);
    queryClient.setQueryData(["favorites"], { channels: [] });
    queryClient.setQueryData(["apps"], {
      apps: [{ id: "pc-1", name: "remote-pc", type: "computer", online: true, computer: { os: "windows", home: "C:/Users/k", sep: "/", agents: [], seenAt: 1 } }],
      logins: [],
      invites: [],
    });
    vi.spyOn(api, "workspaces").mockResolvedValue([]);
    vi.spyOn(api, "settings").mockResolvedValue({} as never);
    vi.spyOn(api, "update").mockResolvedValue({ current: "0", phase: "idle" } as never);
  });
  afterEach(() => {
    vi.restoreAllMocks();
    document.body.innerHTML = "";
  });

  const menuInfo = () => {
    const items = [...document.body.querySelectorAll<HTMLElement>('[role="menuitem"]')].filter((el) => el.textContent).map((el) => el.textContent!);
    const colorLabels = [...document.body.querySelectorAll<HTMLElement>('[role="menuitem"]')].map((el) => el.getAttribute("aria-label") ?? "").filter(Boolean);
    return { items, colorLabels };
  };

  async function renderSidebar(list: Session[], ws: { id: number; name: string; path: string }[]) {
    const tree = buildTree(list, ws, "未归类", 0);
    setCarried("list", list);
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
    return { host, root };
  }

  async function openMenu(list: Session[], ws: { id: number; name: string; path: string }[], label: string) {
    const { host, root } = await renderSidebar(list, ws);
    const row = [...host.querySelectorAll<HTMLElement>('[role="treeitem"]')].find((el) => el.textContent?.includes(label))!;
    expect(row).toBeTruthy();
    await act(async () => void row.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true, clientX: 10, clientY: 10 })));
    const info = menuInfo();
    await act(async () => root.unmount());
    return info;
  }

  test("remote group omits rename, new subfolder, colour tags and group-card inline rename; keeps archive and copy path", async () => {
    const ws = [{ id: 1, name: "remote-proj", path: "pc-1:C:/work" }];
    const list = [S("r1", "C:/work", 1, { computer: "pc-1", own: true }), S("r2", "C:/work/sub", 1, { computer: "pc-1", own: true })];
    const got = await openMenu(list, ws, "remote-proj");
    expect(got.items).not.toContain(t("menu.rename"));
    expect(got.items).not.toContain(t("new.subFolder"));
    expect(got.items).toContain(t("menu.copyPath"));
    expect(got.items).toContain(t("menu.archiveHere", { n: 2 }));
    expect(got.colorLabels).toEqual([]);

    const { host, root } = await renderSidebar(list, ws);
    const infoBtn = host.querySelector<HTMLButtonElement>(`button[aria-label="${t("group.infoOf", { name: "remote-proj" })}"]`)!;
    expect(infoBtn).toBeTruthy();
    await act(async () => infoBtn.click());
    expect(document.body.querySelector(`button[aria-label="${t("menu.rename")}"]`)).toBeNull();
    expect(document.body.querySelector(`button[aria-label="${t("group.rebind")}"]`)).toBeNull();
    await act(async () => root.unmount());
  });

  test("remote folder omits pin, new subfolder and colour tags; keeps archive and copy path", async () => {
    const ws = [{ id: 1, name: "remote-proj", path: "pc-1:C:/work" }];
    const list = [S("r1", "C:/work", 1, { computer: "pc-1", own: true }), S("r2", "C:/work/sub", 1, { computer: "pc-1", own: true })];
    const got = await openMenu(list, ws, "sub");
    expect(got.items).not.toContain(t("menu.pin"));
    expect(got.items).not.toContain(t("menu.unpin"));
    expect(got.items).not.toContain(t("new.subFolder"));
    expect(got.items).toContain(t("menu.copyPath"));
    expect(got.items).toContain(t("menu.archiveHere", { n: 1 }));
    expect(got.colorLabels).toEqual([]);
  });

  test("local group exposes right-click rename, new subfolder, colour tags and group-card inline rename", async () => {
    const ws = [{ id: 1, name: "local-proj", path: "/w" }];
    const list = [S("l1", "/w", 1), S("l2", "/w/sub", 1)];
    const got = await openMenu(list, ws, "local-proj");
    expect(got.items).toContain(t("menu.rename"));
    expect(got.items).toContain(t("new.subFolder"));
    expect(got.colorLabels.length).toBeGreaterThan(0);

    const { host, root } = await renderSidebar(list, ws);
    const infoBtn = host.querySelector<HTMLButtonElement>(`button[aria-label="${t("group.infoOf", { name: "local-proj" })}"]`)!;
    await act(async () => infoBtn.click());
    expect(document.body.querySelector(`button[aria-label="${t("menu.rename")}"]`)).not.toBeNull();
    await act(async () => root.unmount());
  });
});
