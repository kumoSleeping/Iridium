// Per-person Link sharing without a Link-level ceiling (members.tsx LinkMembers, manage.tsx LinkDetail):
// each peer login is configured directly on its card, live peer
// logins from api.nodeLogins merge in, and pairing cards confirm without scope pickers.
import { Tooltip } from "@base-ui/react/tooltip";
import { QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { api, queryClient } from "../src/api/client";
import type { Login, Me, Need, ServerLink, Session } from "../src/api/types.gen";
import { ConfirmCard } from "../src/confirms";
import { t } from "../src/i18n";
import { accessQ, peerLoginsQ } from "../src/machineroster";
import { AccessRights, LinkMembers } from "../src/members";
import { setCarried } from "../src/store";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const FULL: Me = { id: "home/k1", name: "kumo", app: "home", node: "home", login: "k1", web: true, public: true, admin: true, bash: true, usedToday: 0 };
const LINK: ServerLink = { on: true, id: "l1", name: "Bee", url: "https://bee", app: "ir_bee", connected: true, offered: [{ login: "claude", agent: "claude", state: "ok" }] };

const roots: ReturnType<typeof createRoot>[] = [];
async function draw(node: ReactNode): Promise<HTMLDivElement> {
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  roots.push(root);
  await act(async () =>
    root.render(
      <QueryClientProvider client={queryClient}>
        <Tooltip.Provider>{node}</Tooltip.Provider>
      </QueryClientProvider>,
    ),
  );
  return host;
}
const click = async (el: Element | null | undefined) => {
  expect(el).toBeTruthy();
  await act(async () => (el as HTMLElement).click());
};
const keyOf = (el: HTMLElement, words: string) => [...el.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.trim() === words);
const chips = (el: HTMLElement) => [...el.querySelectorAll<HTMLButtonElement>(`[role="group"][aria-label="${t("members.groups")}"] button[role="checkbox"]`)].slice(0, 3);

beforeEach(() => {
  queryClient.clear();
  localStorage.clear();
  queryClient.setQueryData(["me"], FULL);
  queryClient.setQueryData(["agents"], [{ agent: "claude", modes: [] }]);
  queryClient.setQueryData(peerLoginsQ("ir_bee").queryKey, []);
  queryClient.setQueryData(accessQ("link:l1").queryKey, { master: "", users: [] });
  setCarried("list", [{ id: "c1", title: "Alpha", agent: "", cwd: "/w", status: "idle", hosted: false, live: false, updatedAt: 1, channel: true, workspace: 1 } as unknown as Session, { id: "c2", title: "Beta", agent: "", cwd: "/s", status: "idle", hosted: false, live: false, updatedAt: 1, channel: true, workspace: 2 } as unknown as Session]);
  setCarried("guilds", { guilds: [{ id: 1, name: "proj", path: "/w" }, { id: 2, name: "side", path: "/s" }], folders: [] });
  vi.stubGlobal("fetch", async () => new Response("{}", { status: 404, headers: { "content-type": "application/json" } }));
});
afterEach(() => {
  for (const r of roots.splice(0)) act(() => r.unmount());
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  document.body.innerHTML = "";
});

const PEER_LOGINS = [
  { id: "alice", app: "ir_bee", name: "Alice", online: true, approvedAt: 1 },
  { id: "bob", app: "ir_bee", name: "Bob", online: false, approvedAt: 1 },
] as never[];

describe("per-person Link sharing without ceiling", () => {
  test("each member's Harness and groups are switched on its own card", async () => {
    const setAccess = vi.spyOn(api, "setAccess").mockImplementation(async (_m, who, g) => ({ who, admin: !!g.admin, bash: !!g.admin, ...g }));
    const el = await draw(<LinkMembers l={LINK} peerLogins={PEER_LOGINS} manage />);
    const pickIn = async (scope: HTMLElement, group: string, label: string) => {
      const more = scope.querySelector<HTMLButtonElement>(`button[aria-label="${group} ${t("top.more")}"]`);
      await click(more);
      const item = [...document.querySelectorAll<HTMLButtonElement>('[role="checkbox"]')].find((b) => b.textContent?.trim() === label);
      await click(item);
      await click(more);
    };
    const aliceCard = el.querySelector<HTMLElement>('[data-member="ir_bee/alice"]')!;
    await click(aliceCard.querySelector('[role="button"]'));
    expect(chips(aliceCard)).toEqual([]);
    await pickIn(aliceCard, t("members.groups"), "proj");
    expect(setAccess).toHaveBeenLastCalledWith("link:l1", "ir_bee/alice", expect.objectContaining({ all: false, guilds: [1] }));

    await pickIn(aliceCard, "Harness", "OpenCode");
    expect(setAccess).toHaveBeenLastCalledWith("link:l1", "ir_bee/alice", expect.objectContaining({ harness: ["opencode"] }));
  });

  test("默认配置: those with no row have it and change with it; one changed has its own; 恢复默认 gives that up", async () => {
    const roster = { master: "", users: [{ who: "ir_bee/*", admin: false, bash: false, guilds: [1], harness: ["claude"] }, { who: "ir_bee/bob", admin: false, bash: false, guilds: [], harness: [] }] };
    queryClient.setQueryData(accessQ("link:l1").queryKey, roster);
    vi.spyOn(api, "access").mockImplementation(async () => structuredClone(roster) as never);
    const setAccess = vi.spyOn(api, "setAccess").mockImplementation(async (_m, who, g) => {
      const row = { who, admin: !!g.admin, bash: !!g.admin, guilds: g.guilds ?? [], harness: g.harness ?? [] };
      roster.users = [...roster.users.filter((u) => u.who !== who), row];
      return row;
    });
    const revoke = vi.spyOn(api, "revokeAccess").mockImplementation(async (_m, who) => {
      roster.users = roster.users.filter((u) => u.who !== who);
      return { ok: true };
    });
    const el = await draw(<LinkMembers l={LINK} peerLogins={PEER_LOGINS} manage />);
    const card = (login: string) => el.querySelector<HTMLElement>(`[data-member="ir_bee/${login}"]`)!;
    const line = (login: string) => card(login).querySelector('[role="button"]')!.textContent!;
    const harness = (login: string, name: string) => [...card(login).querySelectorAll<HTMLButtonElement>('[role="group"][aria-label="Harness"] button')].find((b) => b.textContent === name)!;
    // The first card, folded; no 管理员 in it.
    expect(el.querySelector("[data-member]")).toBe(card("*"));
    for (const who of ["*", "alice", "bob"]) await click(card(who).querySelector('[role="button"]'));
    expect(line("*")).toContain(t("members.defaultAccess"));
    expect(card("*").querySelector('[role="switch"]')).toBeNull();
    expect(line("alice")).toContain(t("members.default"));
    expect(harness("alice", "Claude").getAttribute("aria-checked")).toBe("true");
    expect(keyOf(card("alice"), t("members.reset"))).toBeUndefined();
    expect(line("bob")).toContain(t("members.noHarness"));
    expect(line("bob")).not.toContain(t("members.default"));

    const pickHarness = async (login: string, label: string) => {
      const more = card(login).querySelector<HTMLButtonElement>(`button[aria-label="Harness ${t("top.more")}"]`);
      await click(more);
      const item = [...document.querySelectorAll<HTMLButtonElement>('[role="checkbox"]')].find((b) => b.textContent?.trim() === label);
      await click(item);
      await click(more);
    };
    await pickHarness("*", "Codex");
    expect(setAccess.mock.calls).toEqual([["link:l1", "ir_bee/*", expect.objectContaining({ admin: false, guilds: [1], harness: ["claude", "codex"] })]]);
    expect(harness("alice", "Codex").getAttribute("aria-checked")).toBe("true");
    expect(harness("bob", "Codex")).toBeUndefined();

    // Alice changed: hers alone is written, from what the default gave.
    await click(harness("alice", "Claude"));
    expect(setAccess).toHaveBeenCalledTimes(2);
    expect(setAccess).toHaveBeenLastCalledWith("link:l1", "ir_bee/alice", expect.objectContaining({ guilds: [1], harness: ["codex"] }));
    expect(revoke).not.toHaveBeenCalled();
    expect(line("alice")).not.toContain(t("members.default"));
    await click(keyOf(card("alice"), t("members.reset")));
    expect(revoke.mock.calls).toEqual([["link:l1", "ir_bee/alice"]]);
    expect(line("alice")).toContain(t("members.default"));
    expect(harness("alice", "Claude").getAttribute("aria-checked")).toBe("true");
  });

  test("a person's own card has the same: 默认 with no row, 恢复默认 with one", async () => {
    queryClient.setQueryData(accessQ("link:l1").queryKey, { master: "", users: [{ who: "ir_bee/*", admin: false, bash: false, harness: ["claude"] }, { who: "ir_bee/bob", admin: false, bash: false, harness: ["codex"] }] });
    const revoke = vi.spyOn(api, "revokeAccess").mockResolvedValue({ ok: true });
    const alice = await draw(<AccessRights machine="link:l1" who="ir_bee/alice" />);
    expect(alice.textContent).toContain(t("members.default"));
    expect(keyOf(alice, t("members.reset"))).toBeUndefined();
    const bob = await draw(<AccessRights machine="link:l1" who="ir_bee/bob" />);
    await click(keyOf(bob, t("members.reset")));
    expect(revoke).toHaveBeenCalledWith("link:l1", "ir_bee/bob");
    const here = await draw(<AccessRights machine="host" who="home/k2" />);
    expect(keyOf(here, t("members.reset"))).toBeUndefined();
  });

  test("merges live peer logins from api.nodeLogins and explicit access rows", async () => {
    queryClient.setQueryData(peerLoginsQ("ir_bee").queryKey, [
      { id: "carol", app: "ir_bee", name: "Carol", online: true, approvedAt: 1 } as Login,
    ]);
    queryClient.setQueryData(accessQ("link:l1").queryKey, {
      master: "",
      users: [{ who: "ir_bee/dave", admin: true, bash: true, all: true, harness: ["*"] }],
    });
    const el = await draw(<LinkMembers l={LINK} peerLogins={PEER_LOGINS} manage />);
    expect(el.querySelector('[data-member="ir_bee/alice"]')).toBeTruthy();
    expect(el.querySelector('[data-member="ir_bee/carol"]')).toBeTruthy();
    expect(el.querySelector('[data-member="ir_bee/dave"]')).toBeTruthy();
  });

  test("local placeholder login is hidden from LinkMembers", async () => {
    const withLocal = [
      ...PEER_LOGINS,
      { id: "local", app: "ir_bee", name: "Iridium", online: false, approvedAt: 1 },
    ] as never[];
    const el = await draw(<LinkMembers l={LINK} peerLogins={withLocal} manage />);
    expect(el.querySelector('[data-member="ir_bee/alice"]')).toBeTruthy();
    expect(el.querySelector('[data-member="ir_bee/bob"]')).toBeTruthy();
    expect(el.querySelector('[data-member="ir_bee/local"]')).toBeNull();
    expect(el.textContent).not.toContain("Iridium");
  });

});

describe("another Iridium's pairing card", () => {
  const need: Need = { id: "n1", kind: "app_join", name: "east", code: "123456", createdAt: 1, expiresAt: 2, pair: { name: "east", type: "iridium", back: "https://east" } } as Need;

  test("confirms connection without scope pickers", async () => {
    const answer = vi.spyOn(api, "answerConfirm").mockResolvedValue({ id: "n1", kind: "app_join", state: "allowed" } as never);
    const el = await draw(<ConfirmCard c={need} at="x" />);
    expect(el.querySelector('[data-link-groups-more]')).toBeNull();
    await click(keyOf(el, t("confirm.allow")));
    expect(answer).toHaveBeenLastCalledWith("n1", true, undefined);
  });
});
