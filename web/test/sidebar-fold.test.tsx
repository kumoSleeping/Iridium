// Folding a sidebar group or folder folds any expanded sessions inside it (otae-c, 2026-11-27).
import { Tooltip } from "@base-ui/react/tooltip";
import { QueryClientProvider } from "@tanstack/react-query";
import { act, useState } from "react";
import { createRoot } from "react-dom/client";
import { beforeEach, describe, expect, test, vi } from "vitest";
import { api, queryClient } from "../src/api/client";
import type { Session } from "../src/api/types.gen";
import { setCarried } from "../src/store";
import { watchUnread } from "../src/unread";
import { Sidebar } from "../src/sidebar";
import { buildTree } from "../src/tree";

/** This machine's own page, logged in as a person (docs/node.md "本机"). */
const LOCAL_ME = { id: "o1", name: "kumo", app: "ir_web", login: "o1", local: true, public: false, usedToday: 0 };

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const ses = (id: string, cwd: string, updatedAt: number) =>
  ({ id, cwd, updatedAt, agent: "claude", status: "idle", hosted: false, live: false, workspace: 1, channel: true }) as Session;

describe("sidebar fold resets expanded sessions", () => {
  beforeEach(() => {
    vi.spyOn(api, "favorites").mockResolvedValue({ channels: [] });
    vi.spyOn(api, "apps").mockResolvedValue({ apps: [], logins: [], invites: [] });
    vi.spyOn(api, "me").mockResolvedValue({ id: "me", app: "ir_web", login: "me", local: true } as never);
    // Non-guest from the first draw: its groups and folders (a guest's list is flat).
    queryClient.setQueryData(["me"], LOCAL_ME);
    vi.spyOn(api, "workspaces").mockResolvedValue([]);
    vi.spyOn(api, "settings").mockResolvedValue({} as never);
  });

  test("folding an open folder or group calls foldBack for itself and nested folders", async () => {
    const sessions = [
      ...Array.from({ length: 8 }, (_, i) => ses(`r${i}`, "/w", 100 - i)),
      ...Array.from({ length: 8 }, (_, i) => ses(`a${i}`, "/w/sub", 200 - i)),
      ...Array.from({ length: 8 }, (_, i) => ses(`b${i}`, "/w/sub/deep", 300 - i)),
    ];
    const tree = buildTree(sessions, [{ id: 1, name: "proj", path: "/w" }], "未归类", 0);
    const foldBack = vi.fn();

    function Harness() {
      const [open, setOpen] = useState<Record<string, boolean>>({});
      const expanded = (k: string) => open[k] ?? k !== "archive";
      const toggle = (k: string) => setOpen((o) => ({ ...o, [k]: !(o[k] ?? k !== "archive") }));
      return (
        <QueryClientProvider client={queryClient}>
          <Tooltip.Provider>
            <Sidebar
              tree={tree}
              expanded={expanded}
              toggle={toggle}
              more={() => 5}
              showMore={() => {}}
              foldBack={foldBack}
              selected=""
              onSelect={() => {}}
              phone={false}
              searching={false}
              search={null}
              onSearch={() => {}}
              confirms={[]}
              onConfirm={() => {}}
              wsPlus={(_w, el) => el}
              me={null}
              chatCode={() => {}}
              panelsCode={() => {}}
            />
          </Tooltip.Provider>
        </QueryClientProvider>
      );
    }

    const host = document.createElement("div");
    document.body.append(host);
    const root = createRoot(host);
    await act(async () => root.render(<Harness />));

    const findRow = (label: string) =>
      [...host.querySelectorAll<HTMLElement>('[role="treeitem"]')].find((el) => el.textContent?.includes(label))!;

    // Folding folder "sub" folds sessions in "sub" and its nested folder "deep".
    const subRow = findRow("sub");
    expect(subRow).toBeTruthy();
    await act(async () => subRow.click());
    expect(foldBack).toHaveBeenCalledTimes(1);
    expect(foldBack).toHaveBeenLastCalledWith(["w1/sub", "w1/sub/deep"]);

    // Expanding "sub" again does NOT call foldBack.
    await act(async () => findRow("sub").click());
    expect(foldBack).toHaveBeenCalledTimes(1);

    // Folding group "proj" folds sessions at the group root and all nested folders.
    await act(async () => findRow("proj").click());
    expect(foldBack).toHaveBeenCalledTimes(2);
    expect(foldBack).toHaveBeenLastCalledWith(["w1", "w1/sub", "w1/sub/deep"]);

    await act(async () => root.unmount());
    host.remove();
  });

  test.each(["local", "linked"])("a folded group keeps the channel its %s agent works in", async (kind) => {
    const agent = { id: "ag", cwd: "/elsewhere", updatedAt: 1, agent: "claude", status: "running", hosted: true, live: true, in: ["ch"] } as Session;
    const linked = kind === "linked";
    const ch = { ...ses("ch", "/w", 2), agents: [{ session: "ag", agent: "claude", status: linked ? "running" : undefined }] } as Session;
    const sessions = [...Array.from({ length: 8 }, (_, i) => ses(`r${i}`, "/w", 100 - i)), ch, ...(linked ? [] : [agent])];
    setCarried("list", sessions);
    const tree = buildTree(sessions, [{ id: 1, name: "proj", path: "/w" }], "未归类", 0);
    const host = document.createElement("div");
    document.body.append(host);
    const root = createRoot(host);
    await act(async () =>
      root.render(
        <QueryClientProvider client={queryClient}>
          <Tooltip.Provider>
            <Sidebar tree={tree} expanded={(k) => k !== "archive"} toggle={() => {}} more={() => 0} showMore={() => {}} foldBack={() => {}} selected="" onSelect={() => {}} phone={false} searching={false} search={null} onSearch={() => {}} confirms={[]} onConfirm={() => {}} wsPlus={(_w, el) => el} me={null} chatCode={() => {}} panelsCode={() => {}} />
          </Tooltip.Provider>
        </QueryClientProvider>,
      ),
    );
    const rows = [...host.querySelectorAll<HTMLElement>('[data-flip^="s:"]')].map((el) => el.dataset.flip);
    expect(rows).toContain("s:ch");
    expect(rows).not.toContain("s:r7");
    expect(rows).not.toContain("s:ag");
    expect(host.querySelector('[data-flip="s:ch"] [data-s="running"]')).not.toBeNull();
    await act(async () => root.unmount());
    host.remove();
    setCarried("list", undefined);
  });

  test("a group folded still shows the open channel and one at work under its head (otae-c #1095), not the rest", async () => {
    const agent = { id: "ag", cwd: "/elsewhere", updatedAt: 1, agent: "claude", status: "running", hosted: true, live: true, in: ["ch"] } as Session;
    const ch = { ...ses("ch", "/w/sub", 2), agents: [{ session: "ag", agent: "claude" }] } as Session;
    const sessions = [ses("r0", "/w", 10), ses("open", "/w", 9), ses("idle", "/w/sub", 8), ch, agent];
    setCarried("list", sessions);
    const tree = buildTree(sessions, [{ id: 1, name: "proj", path: "/w" }], "未归类", 0);
    const host = document.createElement("div");
    document.body.append(host);
    const root = createRoot(host);
    await act(async () =>
      root.render(
        <QueryClientProvider client={queryClient}>
          <Tooltip.Provider>
            <Sidebar tree={tree} expanded={(k) => k !== "archive" && k !== "w1"} toggle={() => {}} more={() => 0} showMore={() => {}} foldBack={() => {}} selected="open" onSelect={() => {}} phone={false} searching={false} search={null} onSearch={() => {}} confirms={[]} onConfirm={() => {}} wsPlus={(_w, el) => el} me={null} chatCode={() => {}} panelsCode={() => {}} />
          </Tooltip.Provider>
        </QueryClientProvider>,
      ),
    );
    const rows = [...host.querySelectorAll<HTMLElement>('[data-flip^="s:"]')].map((el) => el.dataset.flip).sort();
    expect(rows).toEqual(["s:ch", "s:open"]);
    await act(async () => root.unmount());
    host.remove();
    setCarried("list", undefined);
  });

  test("one done with its work stays under the folded head till it is read and left (otae-c #1106)", async () => {
    const w = watchUnread(() => ({ chat: "", visible: true, focused: true }), async () => {});
    const agent = (status: string) => ({ id: "ag", cwd: "/elsewhere", updatedAt: 1, agent: "claude", status, hosted: true, live: true, in: ["ch"] }) as Session;
    const ch = { ...ses("ch", "/w", 2), agents: [{ session: "ag", agent: "claude" }] } as Session;
    const host = document.createElement("div");
    document.body.append(host);
    const root = createRoot(host);
    const draw = async (status: string) => {
      const sessions = [ses("r0", "/w", 10), ch, agent(status)];
      setCarried("list", sessions);
      const tree = buildTree(sessions, [{ id: 1, name: "proj", path: "/w" }], "未归类", 0);
      await act(async () =>
        root.render(
          <QueryClientProvider client={queryClient}>
            <Tooltip.Provider>
              <Sidebar tree={tree} expanded={(k) => k !== "archive" && k !== "w1"} toggle={() => {}} more={() => 0} showMore={() => {}} foldBack={() => {}} selected="" onSelect={() => {}} phone={false} searching={false} search={null} onSearch={() => {}} confirms={[]} onConfirm={() => {}} wsPlus={(_w, el) => el} me={null} chatCode={() => {}} panelsCode={() => {}} />
            </Tooltip.Provider>
          </QueryClientProvider>,
        ),
      );
    };
    const rows = () => [...host.querySelectorAll<HTMLElement>('[data-flip^="s:"]')].map((el) => el.dataset.flip);
    await draw("running");
    expect(rows()).toEqual(["s:ch"]);
    // Done, its answer unread: still there.
    await act(async () => setCarried("unread", { ch: { read: 1, end: 3, n: 2 } }));
    await draw("idle");
    expect(rows()).toEqual(["s:ch"]);
    // Read: folded away.
    await act(async () => setCarried("unread", { ch: { read: 3, end: 3, n: 0 } }));
    expect(rows()).toEqual([]);
    await act(async () => root.unmount());
    host.remove();
    w.stop();
    setCarried("list", undefined);
    setCarried("unread", undefined);
  });
});
