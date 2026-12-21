// Per-person Link sharing without a Link-level ceiling (members.tsx LinkMembers, manage.tsx LinkDetail):
// no total scope card or capped markers; each peer login is configured directly on its card, live peer
// logins from api.nodeLogins merge in, and pairing cards confirm without scope pickers.
import { Tooltip } from "@base-ui/react/tooltip";
import { QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { api, queryClient } from "../src/api/client";
import type { App, Login, Me, Need, ServerLink, Session } from "../src/api/types.gen";
import { ConfirmCard } from "../src/confirms";
import { t } from "../src/i18n";
import { accessQ, peerLoginsQ } from "../src/machineroster";
import { LinkDetail } from "../src/manage";
import { LinkMembers } from "../src/members";
import { setCarried } from "../src/store";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const FULL: Me = { id: "home/k1", name: "kumo", app: "home", node: "home", login: "k1", web: true, public: true, admin: true, bash: true, usedToday: 0 };
const LINK: ServerLink = { on: true, id: "l1", name: "Bee", url: "https://bee", app: "ir_bee", connected: true, offered: [{ login: "claude", agent: "claude", state: "ok" }] };
const BEE: App = { id: "ir_bee", name: "Bee", type: "iridium", online: true } as App;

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
const chipOf = (el: HTMLElement, name: string) => chips(el).find((b) => b.textContent === name);

beforeEach(() => {
  queryClient.clear();
  localStorage.clear();
  queryClient.setQueryData(["me"], FULL);
  queryClient.setQueryData(["agents"], [{ agent: "claude", modes: [] }]);
  queryClient.setQueryData(peerLoginsQ("ir_bee").queryKey, []);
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
  test("renders no total scope card and lets each member toggle Harness and groups directly", async () => {
    const setAccess = vi.spyOn(api, "setAccess").mockImplementation(async (_m, who, g) => ({ who, admin: !!g.admin, bash: !!g.admin, ...g }));
    const el = await draw(<LinkMembers l={LINK} peerLogins={PEER_LOGINS} manage />);
    expect(el.querySelector('[data-member="scope"]')).toBeNull();

    const aliceCard = el.querySelector<HTMLElement>('[data-member="ir_bee/alice"]')!;
    await click(aliceCard.querySelector('[role="button"]'));
    expect(chips(aliceCard).map((r) => [r.textContent, r.getAttribute("aria-checked")])).toEqual([[t("members.all"), "false"], ["proj", "false"], ["side", "false"]]);
    expect(chipOf(aliceCard, "side")!.disabled).toBe(false);
    await click(chipOf(aliceCard, "proj"));
    expect(setAccess).toHaveBeenLastCalledWith("link:l1", "ir_bee/alice", expect.objectContaining({ all: false, guilds: [1] }));

    const hGroup = aliceCard.querySelector<HTMLElement>('[role="group"][aria-label="Harness"]')!;
    await click([...hGroup.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent === "OpenCode"));
    expect(setAccess).toHaveBeenLastCalledWith("link:l1", "ir_bee/alice", expect.objectContaining({ harness: ["opencode"] }));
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

  test("group chips show custom group avatar and folder colour tags via FolderMark", async () => {
    setCarried("guilds", {
      guilds: [
        { id: 1, name: "proj", path: "/w", avatar: "/v1/internal/guilds/1/avatar?v=1" },
        { id: 2, name: "side", path: "/s" },
      ],
      folders: [{ path: "/s", color: "blue" }],
    });
    const el = await draw(<LinkMembers l={LINK} peerLogins={PEER_LOGINS} manage />);
    const aliceCard = el.querySelector<HTMLElement>('[data-member="ir_bee/alice"]')!;
    await click(aliceCard.querySelector('[role="button"]'));
    const projRow = chipOf(aliceCard, "proj")!;
    const sideRow = chipOf(aliceCard, "side")!;
    expect(projRow.querySelector<HTMLImageElement>("img")?.getAttribute("src")).toBe("/v1/internal/guilds/1/avatar?v=1");
    expect(sideRow.querySelector("img")).toBeNull();
    expect(sideRow.querySelector<HTMLElement>(".g-swap")?.style.color).toBe("var(--tag-blue)");
    expect(sideRow.querySelector(".lucide-folder")).toBeTruthy();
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

  test("received groups carry their avatar and folder colour", async () => {
    const peer = { ...BEE, received: { offered: ["codex"], on: true, all: false, groups: [7, 8], folders: [{ id: 7, name: "far", avatar: "/v1/internal/nodes/ir_bee/avatar?src=x" }, { id: 8, name: "tinted", color: "green" }], users: [] } } as App;
    const el = await draw(<LinkDetail peer={peer} />);
    const far = [...el.querySelectorAll("span")].find((x) => x.textContent === "far" && x.querySelector("img"));
    expect(far?.querySelector("img")?.getAttribute("src")).toBe("/v1/internal/nodes/ir_bee/avatar?src=x");
    const tinted = [...el.querySelectorAll("span")].find((x) => x.textContent === "tinted" && x.querySelector(".g-swap"));
    expect(tinted?.querySelector<HTMLElement>(".g-swap")?.style.color).toBe("var(--tag-green)");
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

