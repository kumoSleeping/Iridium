// The sidebar as workspaces (docs/workspaces.md, otae-c, 2026-12-07): every workspace set by hand
// listed, empty too; its groups (分组) under it, each channel where the server placed it
// (Session.workspace, Session.group); one deeper than where it is listed says the folders between
// (Tree.deep); 其他 last, its channels by their whole path.
import { describe, expect, test } from "vitest";
import type { FolderGroup, Session, Workspace } from "../src/api/types.gen";
import { placeState } from "../src/filebrowser";
import { buildTree, foldersHolding, groupHolding, OTHER } from "../src/tree";

const ses = (id: string, cwd: string, more: Partial<Session>) => ({ id, cwd, updatedAt: 1, agent: "claude", status: "idle", hosted: true, live: false, channel: true, ...more }) as Session;

describe("workspaces", () => {
  const ws: Workspace[] = [
    { id: 1, name: "ir", path: "/home/u/ir", folders: ["/home/u/ir-wt"] },
    { id: 2, name: "empty", path: "/home/u/empty" },
    { id: 3, name: "home", path: "/home/u", only: true },
  ];
  const groups: FolderGroup[] = [{ path: "/home/u/ir/web", name: "前端" }, { path: "/home/u/elsewhere/g", name: "stray" }];
  const list = [
    ses("a", "/home/u/ir", { workspace: 1, updatedAt: 5 }),
    ses("b", "/home/u/ir/docs/x", { workspace: 1, updatedAt: 4 }),
    ses("c", "/home/u/ir/web/src", { workspace: 1, group: "/home/u/ir/web", updatedAt: 3 }),
    ses("d", "/home/u/ir-wt/feat", { workspace: 1, updatedAt: 2 }),
    ses("e", "/home/u", { workspace: 3 }),
    ses("f", "/srv/notes", {}),
  ];
  const tree = buildTree(list, ws, "其他", 0, undefined, undefined, groups);

  test("every workspace listed, in order, 其他 last", () => {
    expect(tree.workspaces.map((w) => w.key)).toEqual(["w1", "w2", "w3", OTHER]);
    expect(tree.workspaces[1]!.rows).toEqual([]);
    const dragged = buildTree(list, ws, "-", 0, undefined, { groups: ["w3", "w1"], order: {}, pinned: [] }, groups);
    expect(dragged.workspaces.map((w) => w.key)).toEqual(["w3", "w1", "w2", OTHER]);
  });

  test("a workspace's groups, then the channels right in it; none of another's folder", () => {
    const ir = tree.workspaces[0]!;
    expect(ir.rows.map((r) => (r.kind === "session" ? r.s.id : `g:${r.f.name}:${r.f.sessions.map((s) => s.id)}`))).toEqual(["g:前端:c", "a", "b", "d"]);
    expect(tree.workspaces[2]!.rows.every((r) => r.kind === "session")).toBe(true);
  });

  test("deeper than where it is listed: the folders between; in 其他 the whole path", () => {
    expect(Object.fromEntries(tree.deep)).toEqual({ b: "docs/x", c: "src", d: "feat", f: "/srv/notes" });
  });

  test("a place pressed: the workspace of the deepest folder holding it, and its group", () => {
    const ir = groupHolding(tree.workspaces, "/home/u/ir/web/src/x")!;
    expect(ir.id).toBe(1);
    expect(foldersHolding(ir, "/home/u/ir/web/src/x").map((f) => f.name)).toEqual(["前端"]);
    expect(groupHolding(tree.workspaces, "/home/u/ir-wt/y")?.id).toBe(1);
    expect(groupHolding(tree.workspaces, "/home/u/other")).toBeUndefined();
    expect(groupHolding(tree.workspaces, "/home/u")?.id).toBe(3);
  });

  test("the file browser's key: what the folder shown is, or 设为工作区 / 设为分组", () => {
    const at = (p: string, group = false) => placeState(p, ws, groups, group);
    expect(at("/home/u/ir")).toEqual({ kind: "is", name: "ir" });
    expect(at("/home/u/ir-wt/")).toEqual({ kind: "is", name: "ir" });
    expect(at("/home/u/ir/web")).toEqual({ kind: "isGroup", name: "前端" });
    expect(at("/home/u/ir/docs")).toEqual({ kind: "in", name: "ir" });
    // In one that holds only its own folder (home): one of its own.
    expect(at("/home/u/new")).toEqual({ kind: "set" });
    expect(at("/srv")).toEqual({ kind: "set" });
    // Opened by 添加分组.
    expect(at("/home/u/ir/docs", true)).toEqual({ kind: "setGroup" });
    expect(at("/home/u/ir/web/src", true)).toEqual({ kind: "inGroup", name: "前端" });
    expect(at("/home/u/elsewhere", true)).toEqual({ kind: "hasGroup", name: "stray" });
    expect(at("/home/u/new", true)).toBeNull();
    expect(placeState("C:\\w\\a", [{ id: 9, name: "w", path: "C:/w" }], [], true)).toEqual({ kind: "setGroup" });
  });
});
