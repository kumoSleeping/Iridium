// The sidebar's workspaces (docs/workspaces.md, otae-c, 2026-12-07): every workspace a row at the
// top, one inside another's folder too; its groups (分组) under it, no subfolder a row. The menus:
// 添加分组 and 移除 on a workspace, 移除分组 on a group; no 新建子文件夹, no 显示方式, no path
// after a name.
import { Tooltip } from "@base-ui/react/tooltip";
import { QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { api, queryClient } from "../src/api/client";
import type { FolderGroup, Session, Workspace } from "../src/api/types.gen";
import { t } from "../src/i18n";
import { Sidebar } from "../src/sidebar";
import { buildTree, flat, type Folder, type WsNode } from "../src/tree";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const S = (id: string, cwd: string, workspace: number, more: Partial<Session> = {}): Session => ({ id, agent: "claude", cwd, status: "idle", hosted: true, live: true, updatedAt: 0, title: id, workspace, channel: !more.subagent, ...more });

/** A group as the tree draws it: its rows, a folder's folders in it. */
const shape = (w: WsNode): string => {
  const f = (x: Folder): string => `${x.name}${x.children.length ? `(${x.children.map(f).join(",")})` : ""}`;
  return `${w.name}{${w.rows.map((r) => (r.kind === "session" ? r.s.id : `[${f(r.f)}]`)).join(",")}}`;
};

describe("the groups", () => {
  const ws: Workspace[] = [
    { id: 1, name: "A", path: "/p/A" },
    { id: 2, name: "B", path: "/p/A/B" },
    { id: 3, name: "Y", path: "/p/A/x/y" },
    { id: 4, name: "R", path: "m:/p/A/r" },
    { id: 5, name: "u", path: "/home/u", only: true },
    { id: 6, name: "proj", path: "/home/u/proj" },
  ];
  const groups: FolderGroup[] = [{ path: "/p/A/x", name: "x" }, { path: "/p/A/B/s", name: "s" }];
  const list = [
    S("a", "/p/A", 1),
    S("ax", "/p/A/x", 1, { group: "/p/A/x" }),
    S("b", "/p/A/B", 2),
    S("bs", "/p/A/B/s", 2, { group: "/p/A/B/s" }),
    S("bd", "/p/A/B/s/t", 2, { group: "/p/A/B/s" }),
    S("bq", "/p/A/B/q/r", 2),
    S("y", "/p/A/x/y", 3),
    S("r", "/p/A/r", 4, { computer: "m", own: true }),
    S("u", "/home/u", 5),
    S("proj", "/home/u/proj", 6),
  ];
  test("every workspace at the top, one in another's folder too; its groups under it, none in one that holds only its own", () => {
    const tr = buildTree(list, ws, "未归类", 0, new Map(), undefined, groups);
    expect(tr.top.map(shape)).toEqual(["A{[x],a}", "B{[s],b,bq}", "Y{y}", "R{r}", "u{u}", "proj{proj}"]);
    expect(tr.top).toEqual(tr.workspaces);
    expect([tr.deep.get("bd"), tr.deep.get("bq")]).toEqual(["t", "q/r"]);
    // Alt+↑↓ goes as drawn.
    expect(flat(tr).map((s) => s.id)).toEqual(["ax", "a", "bs", "bd", "b", "bq", "y", "r", "u", "proj"]);
  });
  test("the order dragged to", () => {
    const places = { groups: ["w4", "w2", "w1"], order: {} };
    expect(buildTree(list, ws, "未归类", 0, new Map(), places).top.map((w) => w.name)).toEqual(["R", "B", "A", "Y", "u", "proj"]);
  });
});

describe("a workspace's menu and a group's", () => {
  beforeEach(() => {
    vi.spyOn(api, "favorites").mockResolvedValue({ channels: [] });
    vi.spyOn(api, "apps").mockResolvedValue({ apps: [], logins: [], invites: [] });
    vi.spyOn(api, "me").mockResolvedValue({ id: "me", app: "ir_web", login: "me", local: true } as never);
    // This machine's own page (a person by its local login), known before it is drawn (a guest's list has no group rows).
    queryClient.setQueryData(["me"], { id: "me", app: "ir_web", login: "me", local: true });
    vi.spyOn(api, "workspaces").mockResolvedValue([]);
    vi.spyOn(api, "settings").mockResolvedValue({} as never);
  });
  afterEach(() => {
    vi.restoreAllMocks();
    document.body.innerHTML = "";
  });

  // The items with words (not the colour dots), a picked one marked.
  const items = () => [...document.body.querySelectorAll<HTMLElement>('[role="menuitem"], [role="menuitemradio"]')].filter((el) => el.textContent).map((el) => `${el.textContent}${el.getAttribute("aria-checked") === "true" ? " ✓" : ""}`);

  async function menuOf(label: string, gone = false): Promise<{ items: string[]; names: string[]; sure: string[]; plus: number }> {
    const list = [S("r", "/w", 1), S("s", "/w/sub", 1, { group: "/w/sub" }), S("v", "/v/proj", 2)];
    const tree = buildTree(list, [{ id: 1, name: "proj", path: "/w", gone }, { id: 2, name: "proj", path: "/v/proj" }], "未归类", 0, new Map(), undefined, [{ path: "/w/sub", name: "sub", gone }]);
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
    const row = [...host.querySelectorAll<HTMLElement>('[role="treeitem"]')].find((el) => el.textContent?.startsWith(label))!;
    expect(row).toBeTruthy();
    await act(async () => void row.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true, clientX: 10, clientY: 10 })));
    const before = items();
    // What 移除 says before it is done: pressed once.
    const rm = [...document.body.querySelectorAll<HTMLElement>('[role="menuitem"]')].find((el) => el.textContent === t("ws.remove"));
    if (rm) await act(async () => rm.click());
    const sure = items();
    const plus = host.querySelectorAll(`[data-flip="w:w1"] button[aria-label="${t("nav.newHere", { ws: "proj" })}"]`).length;
    const got = { items: before, names: [...host.querySelectorAll<HTMLElement>('[data-flip^="w:"]')].map((el) => el.textContent ?? ""), sure, plus };
    await act(async () => root.unmount());
    return got;
  }

  test("添加分组 and 移除 on a workspace, 移除分组 on a group; no 新建子文件夹, no 显示方式; no path after a name, though two have one", async () => {
    const ws = await menuOf("proj");
    expect(ws.items).toContain(t("ws.addGroup"));
    expect(ws.items).toContain(t("ws.remove"));
    expect(ws.items).not.toContain(t("new.subFolder"));
    expect(ws.items.filter((x) => /拆开|Split|显示方式|Display|平铺|Flat|层级|Nested/.test(x))).toEqual([]);
    expect(ws.names.filter((n) => n.startsWith("proj")).length).toBe(2);
    expect(ws.names.some((n) => n.includes("/") || n.includes("~"))).toBe(false);
    const group = (await menuOf("sub")).items;
    expect(group).toContain(t("group.remove"));
    expect(group).not.toContain(t("new.subFolder"));
    expect(group).not.toContain(t("ws.addGroup"));
  });

  test("a workspace or a group whose folder is not on disk: said after its name, no \"+\", 移除 alone", async () => {
    const ws = await menuOf("proj", true);
    expect(ws.items).toEqual([t("ws.remove")]);
    expect(ws.names[0]).toContain(t("ws.gone"));
    expect(ws.plus).toBe(0);
    expect((await menuOf("sub", true)).items).toEqual([t("group.remove")]);
  });

  test("移除工作区 says the guests given it lose it", async () => {
    queryClient.removeQueries({ queryKey: ["apps"] });
    vi.spyOn(api, "apps").mockResolvedValue({ apps: [], logins: [{ app: "ir_web", id: "g1", name: "ipad", online: false, usedToday: 0, guest: true, guilds: [1] }], invites: [] } as never);
    const ws = await menuOf("proj");
    expect(ws.sure.join("|")).toContain(t("ws.removeGuests", { names: "ipad" }));
    queryClient.removeQueries({ queryKey: ["apps"] });
  });
});
