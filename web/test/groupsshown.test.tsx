// The workspaces the pickers offer (guest.tsx shownGroups, folderGrants): those the sidebar
// lists, every one set by hand, empty too, in its order; one given before and gone now, still
// there to take off.
import { describe, expect, test } from "vitest";
import type { Session } from "../src/api/types.gen";
import { folderGrants, shownGroups } from "../src/guest";

const S = (id: string, cwd: string, workspace: number): Session => ({ id, agent: "claude", cwd, status: "idle", hosted: true, live: true, updatedAt: 0, title: id, channel: true, workspace }) as Session;

describe("groups offered", () => {
  const ws = [
    { id: 1, name: "Iridium", path: "/w/ir" },
    { id: 2, name: "work", path: "/tmp/a/work" },
    { id: 3, name: "KDJ", path: "/w/kdj" },
  ];
  const list = [S("a", "/w/ir", 1), S("b", "/w/kdj", 3)];
  test("every workspace listed, in the order dragged to", () => {
    const shown = shownGroups(list, ws, { groups: ["w3", "w1"], order: {}, pinned: [] });
    expect(shown).toEqual([{ id: 3, name: "KDJ" }, { id: 1, name: "Iridium" }, { id: 2, name: "work" }]);
  });
  test("one given and not listed: kept, marked gone", () => {
    const rows = folderGrants([{ id: 1, name: "Iridium" }], [], { guilds: [1, 2], channels: [] });
    expect(rows.map((r) => [r.id, !!r.gone])).toEqual([["g:1", false], ["g:2", true]]);
  });
});
