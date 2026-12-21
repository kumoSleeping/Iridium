// Settings v3 (S2): phone full-width overview -> drill-down detail, non-truncating Field labels,
// compact Head identity banner, merged single-page Link with direct link:<ID> roster, simplified
// New Link form, and 0.3.0 terminology (Master, 接入电脑, 双向连接, 全部群组; zero 私人电脑).
import { Dialog } from "@base-ui/react/dialog";
import { Tooltip } from "@base-ui/react/tooltip";
import { QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { api, queryClient } from "../src/api/client";
import type { App, Login, Me, ServerLink } from "../src/api/types.gen";
import { setLang, t } from "../src/i18n";
import { linkAccessQ, peerLoginsQ } from "../src/machineroster";
import { LinkDetail, SettingsWindow } from "../src/manage";
import { setCarried } from "../src/store";
import { PHONE } from "../src/ui";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const ME: Me = {
  id: "home/k1",
  name: "kumo",
  app: "home",
  node: "home",
  login: "k1",
  local: true,
  web: true,
  public: true,
  admin: true,
  bash: true,
  master: true,
  usedToday: 0,
};
const HOST: App = { id: "host", name: "Host", type: "host", host: true, online: true, usedToday: 0 } as App;
const MAC: App = {
  id: "mac",
  name: "kumodeMac",
  type: "computer",
  online: true,
  owner: { id: "k1", name: "kumo" },
  computer: { id: "mac", name: "kumodeMac", os: "darwin", online: true, shell: true, agents: [], roots: [], only: false, home: "/Users/kumo", sep: "/", seenAt: 1 },
  usedToday: 0,
} as App;
const PEER: App = {
  id: "ir_starfx",
  name: "StarFX-GServ",
  type: "iridium",
  far: true,
  shares: ["claude"],
  online: true,
  version: "v0.3.0",
  usedToday: 0,
  received: {
    on: true,
    offered: ["claude", "codex"],
    all: false,
    groups: [10],
    folders: [{ id: 10, name: "Iridium 开发" }],
    users: [{ who: "home/k1", admin: false, bash: true }],
  },
} as App;
const OUT_LINK: ServerLink = {
  id: "lk1",
  name: "StarFX-GServ",
  url: "https://starfx.example",
  app: "ir_starfx",
  on: true,
  connected: true,
  offered: [{ login: "claude", agent: "claude", state: "ok" }],
};
const LOGINS: Login[] = [
  { id: "k1", name: "kumo", app: "home", web: true, online: true, master: true, admin: true, bash: true, approvedAt: 1, createdAt: 1, lastSeenAt: 1, usedToday: 0 } as Login,
  { id: "alice", name: "Alice", app: "ir_starfx", online: true, approvedAt: 1, createdAt: 1, lastSeenAt: 1, usedToday: 0 } as Login,
];

const roots: ReturnType<typeof createRoot>[] = [];
async function draw(node: ReactNode): Promise<HTMLDivElement> {
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  roots.push(root);
  await act(async () =>
    root.render(
      <QueryClientProvider client={queryClient}>
        <Tooltip.Provider>
          <Dialog.Root open>{node}</Dialog.Root>
        </Tooltip.Provider>
      </QueryClientProvider>,
    ),
  );
  return host;
}

const flush = () => act(async () => void (await new Promise((r) => setTimeout(r, 0))));
const click = async (el: Element | null | undefined) => {
  expect(el).toBeTruthy();
  await act(async () => (el as HTMLElement).click());
  await flush();
};

beforeEach(() => {
  setLang("zh");
  queryClient.clear();
  queryClient.setQueryData(["me"], ME);
  queryClient.setQueryData(["update"], { source: "github", version: "0.3.0" });
  queryClient.setQueryData(["public"], {});
  queryClient.setQueryData(["secrets"], { secrets: [] });
  queryClient.setQueryData(["agents"], [{ agent: "claude", modes: [] }, { agent: "codex", modes: [] }]);
  queryClient.setQueryData(["workspaces"], [{ id: 1, name: "proj", path: "/w" }]);
  queryClient.setQueryData(["joincode"], { code: "ABCD", expiresAt: Date.now() + 600_000 });
  queryClient.setQueryData(["apps"], { apps: [HOST, MAC, PEER], logins: LOGINS, invites: [], links: [OUT_LINK] });
  queryClient.setQueryData(linkAccessQ(OUT_LINK.id).queryKey, { master: "", users: [] });
  vi.spyOn(api, "apps").mockResolvedValue({ apps: [HOST, MAC, PEER], logins: LOGINS, invites: [], links: [OUT_LINK] } as never);
  vi.spyOn(api, "access").mockResolvedValue({ master: "", users: [] });
  setCarried("guilds", { guilds: [{ id: 1, name: "proj", path: "/w" }], folders: [] });
  setCarried("list", [{ id: "c1", title: "Alpha", agent: "", cwd: "/w", status: "idle", hosted: false, live: false, updatedAt: 1, channel: true, workspace: 1 }] as never);
  vi.stubGlobal("fetch", async () => new Response("{}", { status: 404, headers: { "content-type": "application/json" } }));
});

afterEach(() => {
  for (const r of roots.splice(0)) act(() => r.unmount());
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  document.body.innerHTML = "";
});

describe("Settings v3 (S2)", () => {
  test("phone layout flips in place between single-line Settings overview list and detail pages inside the unified bottom panel", async () => {
    vi.stubGlobal("matchMedia", (q: string) => ({
      matches: q === PHONE,
      media: q,
      onchange: null,
      addEventListener() {},
      removeEventListener() {},
      addListener() {},
      removeListener() {},
      dispatchEvent: () => false,
    }));
    const el = await draw(<SettingsWindow theme="auto" setTheme={() => {}} />);

    // Renders single-line root overview list directly inside the panel (no nested Sheet, no expandable tree groups).
    expect(el.querySelector("[data-settings-sheet]")).toBeNull();
    expect(el.querySelector("[data-settings-dock]")).toBeNull();
    expect(el.querySelector('[data-flip^="settings:group:"]')).toBeNull();
    expect(el.querySelector(`button[aria-label="${t("nav.back")}"]`)).toBeNull();
    expect(el.textContent).not.toContain("私人电脑");
    expect(el.querySelector('[data-flip="settings:links"]')).not.toBeNull();

    // Tap Link row -> flips to single-page LinksPage (cards default-collapsed) -> unfold StarFX-GServ.
    await click(el.querySelector<HTMLElement>('[data-flip="settings:links"]')!);
    const peerCard = el.querySelector<HTMLElement>('section[aria-label="Link"] [aria-label="StarFX-GServ"]')!;
    expect(el.textContent).not.toContain(OUT_LINK.url);
    await click(peerCard.querySelector<HTMLElement>('[role="button"]'));
    expect(el.textContent).toContain(OUT_LINK.url);
    expect(el.textContent).not.toContain(t("link.dirOut", { name: "StarFX-GServ" }));
    const backBtn = () => el.querySelector<HTMLButtonElement>(`button[aria-label="${t("nav.back")}"]`)!;
    expect(backBtn()).not.toBeNull();

    // Back returns to overview list -> open 成员 -> expand 本机 inline (no second-level jump) -> back once to list.
    await click(backBtn());
    expect(el.querySelector(`button[aria-label="${t("nav.back")}"]`)).toBeNull();
    await click(el.querySelector<HTMLElement>('[data-flip="settings:members"]')!);
    expect(backBtn()).not.toBeNull();
    await click(el.querySelector<HTMLElement>('[data-flip="item:m:local"] > [role="button"]')!);
    expect(el.querySelector('[data-member$="/k1"]')).not.toBeNull();
    await click(backBtn());
    expect(el.querySelector(`button[aria-label="${t("nav.back")}"]`)).toBeNull();
  });

  test("single-page Link merges outgoing and incoming into default-collapsed card, jumps to per-person Members, and keeps MyAccounts on personal page", async () => {
    const setAccess = vi.spyOn(api, "setAccess").mockImplementation(async (_m, who, g) => ({ who, admin: !!g.admin, bash: !!g.admin, ...g }));
    const el = await draw(<SettingsWindow tab="links" theme="auto" setTheme={() => {}} />);

    // Exactly ONE card for StarFX-GServ on LinksPage with bidirectional arrow tooltip, collapsed by default.
    const linkSection = el.querySelector('section[aria-label="Link"]')!;
    const card = linkSection.querySelector<HTMLElement>('[aria-label="StarFX-GServ"]')!;
    expect(linkSection.querySelectorAll('[aria-label="StarFX-GServ"]')).toHaveLength(1);
    expect(linkSection.querySelector(`[aria-label="${t("link.dirBoth", { name: "StarFX-GServ" })}"]`)).not.toBeNull();
    expect(el.textContent).not.toContain(OUT_LINK.url);

    // Unfold card -> clean connection controls (address, route, sync update, request access, delete; no sharing toggle or inbound scope summary).
    await click(card.querySelector<HTMLElement>('[role="button"]'));
    expect(el.textContent).toContain(OUT_LINK.url);
    expect(el.textContent).toContain(t("link.askAccess"));
    expect(el.textContent).not.toContain(t("link.dirOut", { name: "StarFX-GServ" }));
    expect(el.textContent).not.toContain(t("link.dirIn", { name: "StarFX-GServ" }));
    expect(el.textContent).not.toContain("Iridium 开发");
    expect(el.textContent).not.toContain("/*");

    // Members › StarFX-GServ configures per-person rows directly with no ceiling card.
    await click(el.querySelector<HTMLElement>('[data-flip="settings:members"]')!);
    await click(el.querySelector<HTMLElement>('[data-flip="item:m:lk1"] > [role="button"]')!);
    expect(el.querySelector('[data-member="scope"]')).toBeNull();
    const aliceCard = el.querySelector<HTMLElement>('[data-member="ir_starfx/alice"]')!;
    await click(aliceCard.querySelector<HTMLElement>('[role="button"]'));
    const everyGroup = [...aliceCard.querySelectorAll<HTMLButtonElement>(`[role="group"][aria-label="${t("members.groups")}"] button[role="checkbox"]`)][0]!;
    expect(everyGroup.textContent).toBe(t("members.all"));
    await click(everyGroup);
    expect(setAccess).toHaveBeenCalledWith("link:lk1", "ir_starfx/alice", expect.objectContaining({ all: true, guilds: [] }));

    // Account binding (我的账号) lives on the user's own kumo (me) personal page.
    await click(el.querySelector<HTMLElement>('[data-flip="settings:me"]')!);
    const mine = [...el.querySelectorAll<HTMLElement>('[role="button"][aria-expanded]')].find((b) => b.textContent?.includes(t("bind.unbound")))!;
    await click(mine);
    const bindKey = [...el.querySelectorAll("button")].find((b) => b.textContent === t("bind.start"))!;
    await act(async () => bindKey.click());
    await flush();
    const people = [...document.querySelectorAll('[role="menu"] [role="menuitem"]')];
    expect(people.length).toBeGreaterThan(0);
    await act(async () => (people[0] as HTMLElement).click());
    await flush();
    expect(document.body.textContent).toContain(t("bind.note"));
  });

  test("New Link form opens from LinksPage AddItemRow, drops both name inputs, picks one of three directions and gives Member only as asked", async () => {
    const newLink = vi.spyOn(api, "newLink").mockResolvedValue({ ...OUT_LINK, id: "lk2", pairing: "pending" });
    const el = await draw(<SettingsWindow tab="links" theme="auto" setTheme={() => {}} />);

    // Add entry lives inside the Link list section rather than the top-right header.
    const addRow = el.querySelector<HTMLElement>(`section[aria-label="Link"] [aria-label="${t("link.add")}"]`);
    expect(addRow).not.toBeNull();
    await click(addRow!);
    // Neither "名字" nor "在对方的名字" input exists in the simplified form.
    expect(el.querySelector(`input[aria-label="${t("term.name")}"]`)).toBeNull();
    expect(el.querySelector(`input[aria-label="${t("link.as")}"]`)).toBeNull();
    const way = (w: "use" | "share" | "both") => [...el.querySelectorAll<HTMLButtonElement>('button[role="radio"]')].find((b) => b.textContent === t(`link.way.${w}`))!;
    const grant = () => el.querySelector<HTMLElement>("[data-member-grant] [role=switch]");
    // Using the other, the default, gives nothing here: no Member to give.
    expect(way("use").getAttribute("aria-checked")).toBe("true");
    expect(grant()).toBeNull();

    const urlInput = el.querySelector<HTMLInputElement>(`input[aria-label="${t("manage.endpoint")}"]`)!;
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(urlInput, "peer.example");
      urlInput.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await click(way("both"));
    expect(way("both").getAttribute("aria-checked")).toBe("true");
    expect(grant()?.getAttribute("aria-checked")).toBe("false");
    await click(grant()!);
    expect(el.querySelector(`[aria-label="${t("link.groups")}"]`)).toBeNull();

    const createBtn = [...el.querySelectorAll<HTMLButtonElement>("button[type='submit']")].find((b) => b.textContent?.trim() === t("manage.create"))!;
    await click(createBtn);
    expect(newLink).toHaveBeenCalledWith({
      v: 2,
      url: "https://peer.example",
      back: {},
      member: true,
    });
  });

  test("crowns the Master's card among local members, omits ShareLink switch, and supports inline two-click member removal", async () => {
    const revokeSpy = vi.spyOn(api, "revoke").mockResolvedValue({} as never);
    const guestLogin: Login = { id: "g1", name: "Sora", app: "home", web: true, online: false, approvedAt: 1, createdAt: 1, lastSeenAt: 1, usedToday: 0 } as Login;
    const guestPayload = { apps: [HOST, MAC, PEER], logins: [...LOGINS, guestLogin], invites: [], links: [OUT_LINK] };
    queryClient.setQueryData(["apps"], guestPayload);
    vi.spyOn(api, "apps").mockResolvedValue(guestPayload as never);
    const el = await draw(<SettingsWindow tab="members" theme="auto" setTheme={() => {}} />);
    expect(el.querySelector(`section[aria-label="${t("manage.connectedComputers")}"]`)).toBeNull();
    const peerHead = el.querySelector<HTMLElement>('[data-flip="item:m:lk1"] > [role="button"]')!;
    expect(peerHead.textContent).toContain(t("manage.count", { n: 1 }));
    expect(peerHead.textContent).not.toContain(t("members.groupCount", { n: 1 }));
    expect(peerHead.textContent).not.toContain(t("members.allGroups"));
    expect(peerHead.textContent).not.toContain(t("members.noGroups"));
    await click(el.querySelector<HTMLElement>('[data-flip="item:m:local"] > [role="button"]')!);
    expect(el.querySelector('[data-member$="/k1"] linearGradient')).toBeTruthy();

    const soraCard = el.querySelector<HTMLElement>('[data-member="home/g1"]')!;
    await click(soraCard.querySelector<HTMLElement>('[role="button"]'));
    expect(soraCard.textContent).toContain(t("members.manage"));
    expect(soraCard.textContent).not.toContain("ShareLink");
    const rmBtn = [...soraCard.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.trim() === t("apps.removeLogin"))!;
    await click(rmBtn);
    expect(rmBtn.textContent?.trim()).toBe(t("term.revokeSure"));
    await click(rmBtn);
    expect(revokeSpy).toHaveBeenCalledWith("g1");
  });

  test("incoming-only Link omits sharing toggle and inbound scope summary", async () => {
    const el = await draw(<LinkDetail peer={PEER} />);
    expect(el.textContent).toContain("StarFX-GServ");
    expect(el.textContent).not.toContain(t("link.dirOut", { name: "StarFX-GServ" }));
    expect(el.textContent).not.toContain(t("link.dirIn", { name: "StarFX-GServ" }));
    expect(el.textContent).not.toContain("Iridium 开发");
    expect(el.querySelectorAll('button[role="switch"]')).toHaveLength(0);
  });

  test("deleting a personal computer works in two clicks, LinksPage supports 申请权限 & 开放给对方, and Bot/Scripts show live RunPill holder without static permissions", async () => {
    const revokeSpy = vi.spyOn(api, "revoke").mockResolvedValue({} as never);
    const removeLink = vi.spyOn(api, "removeLink").mockResolvedValue({} as never);
    const askAccess = vi.spyOn(api, "askLinkAccess").mockResolvedValue({ peer: "ir_starfx", node: "StarFX-GServ", who: "home/k1", whoName: "kumo", at: 1 });
    const offerBack = vi.spyOn(api, "offerReverseLink").mockResolvedValue({ peer: "ir_in", node: "MacIn", who: "home/k1", whoName: "kumo", all: true, at: 1 });
    const inboundOnlyPeer: App = {
      id: "ir_in",
      name: "MacIn",
      type: "iridium",
      online: true,
      usedToday: 0,
      received: { on: true, offered: ["claude"], all: false, groups: [], folders: [], users: [] },
    } as App;
    const runningBot: App = {
      id: "bot_k",
      name: "koishi",
      type: "app",
      online: true,
      owner: { id: "k1", name: "kumo" },
      runAs: { who: "home/k1", name: "kumo", channel: "general" },
      usedToday: 0,
    } as App;
    const richPayload = { apps: [HOST, MAC, PEER, inboundOnlyPeer, runningBot], logins: LOGINS, invites: [], links: [OUT_LINK] };
    queryClient.setQueryData(["apps"], richPayload);
    vi.spyOn(api, "apps").mockResolvedValue(richPayload as never);
    const actorsPayload = {
      bots: [],
      scripts: [{ who: "home/script:deploy", name: "deploy", channel: "ops", enabled: true, owner: { id: "home/k1", name: "kumo" }, runAs: { who: "home/k1", name: "kumo" } }],
      crons: [{ who: "home/script:cron:nightly", name: "nightly", channel: "ops", cron: "0 3 * * *", enabled: false }],
    };
    queryClient.setQueryData(["actors", ""], actorsPayload);
    vi.spyOn(api, "actors").mockResolvedValue(actorsPayload as never);

    const el = await draw(<SettingsWindow theme="auto" setTheme={() => {}} />);

    // 1. Delete personal computer in two immediate clicks.
    await click(el.querySelector<HTMLElement>('[data-flip="settings:computers"]')!);
    await click(el.querySelector<HTMLElement>('[data-flip="item:computer:mac"]')!);
    const delBtn = [...el.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.trim() === t("apps.deleteComputer"))!;
    await click(delBtn);
    expect(delBtn.textContent?.trim()).toBe(t("term.revokeSure"));
    await click(delBtn);
    expect(revokeSpy).toHaveBeenCalledWith("mac");

    // 2. LinksPage: 申请权限 on StarFX-GServ, 开放给对方 on inbound-only MacIn, and deleting a Link stays on LinksPage (never SignOut).
    await click(el.querySelector<HTMLElement>('[data-flip="settings:links"]')!);
    const starCard = el.querySelector<HTMLElement>('section[aria-label="Link"] [aria-label="StarFX-GServ"]')!;
    await click(starCard.querySelector<HTMLElement>('[role="button"]'));
    await click([...starCard.querySelectorAll("button")].find((b) => b.textContent?.trim() === t("link.askAccess")));
    await click([...starCard.querySelectorAll("button")].find((b) => b.textContent?.trim() === t("link.askAdmin")));
    await click([...starCard.querySelectorAll("button")].find((b) => b.textContent?.trim() === t("link.askSend")));
    expect(askAccess).toHaveBeenCalledWith("ir_starfx", { admin: true });

    const macInCard = el.querySelector<HTMLElement>('section[aria-label="Link"] [aria-label="MacIn"]')!;
    await click(macInCard.querySelector<HTMLElement>('[role="button"]'));
    await click([...macInCard.querySelectorAll("button")].find((b) => b.textContent?.trim() === t("link.offerBack")));
    expect(offerBack).toHaveBeenCalledWith("ir_in", {});

    const delLink = [...starCard.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.trim() === t("apps.delete"))!;
    await click(delLink);
    await click(delLink);
    expect(removeLink).toHaveBeenCalledWith("lk1");
    expect(el.textContent).not.toContain(t("me.logout"));

    // 3. Bot page & Scripts page: zero static permission capsules, zero 长期授权, creator + live RunPill holder shown.
    await click(el.querySelector<HTMLElement>('[data-flip="settings:bots"]')!);
    expect(el.textContent).toContain("koishi");
    expect(el.textContent).toContain(t("actors.creator", { name: "kumo" }));
    expect(el.querySelector('[data-run-holder="home/k1"]')).not.toBeNull();
    expect(el.textContent).not.toContain("长期授权");

    await click(el.querySelector<HTMLElement>('[data-flip="settings:scripts"]')!);
    expect(el.textContent).toContain("deploy");
    expect(el.textContent).toContain("#ops");
    expect(el.querySelector('[data-run-holder="home/k1"]')).not.toBeNull();
    expect(el.querySelector('[data-flip="item:actor:home/script:cron:nightly"] .grayscale')).not.toBeNull();
  });

  test("desktop full-page settings uses single-line flat sidebar across 4 balanced groups, bottom-left avatar/return bar, and no top-left back arrow", async () => {
    queryClient.setQueryData(["apps"], { ownName: "Kumo-2", apps: [HOST, MAC, PEER], logins: LOGINS, invites: [], links: [OUT_LINK] });
    vi.spyOn(api, "apps").mockResolvedValue({ ownName: "Kumo-2", apps: [HOST, MAC, PEER], logins: LOGINS, invites: [], links: [OUT_LINK] } as never);
    const onClose = vi.fn();
    const el = await draw(<SettingsWindow fullPage onClose={onClose} theme="auto" setTheme={() => {}} />);
    expect(el.querySelector("[data-settings-desktop]")).toBeTruthy();

    // Zero expandable tree folders in left sidebar; single profile entry sits in the bottom-left bar (no duplicate top row).
    expect(el.querySelector('[data-flip^="settings:group:"]')).toBeNull();
    expect(el.querySelectorAll('[data-flip="settings:me"]')).toHaveLength(1);
    const footer = el.querySelector("[data-settings-footer]");
    expect(footer).toBeTruthy();
    expect(footer?.querySelector('[data-flip="settings:me"]')).toBeTruthy();
    expect(el.querySelector("[data-app-drag] [data-settings-return]")).toBeNull();
    const treeItems = [...el.querySelectorAll<HTMLElement>('[role="treeitem"]')];
    expect(treeItems[0]?.getAttribute("data-flip")).toBe("settings:ir");
    expect(treeItems[0]?.textContent).toContain(t("settings.nodeRow"));
    expect(treeItems[0]?.textContent).toContain("Kumo-2");
    expect(el.textContent).toContain(t("settings.group.node"));

    // Roles shows default-collapsed node cards -> expands Local RoleBoard inline.
    await click(el.querySelector<HTMLElement>('[data-flip="settings:roles"]')!);
    expect(el.querySelector('[data-flip="item:r:local"]')).toBeTruthy();
    expect(el.querySelector('[data-flip="item:r:ir_starfx"]')).toBeTruthy();

    // Harness shows default-collapsed cards -> expands Claude inline.
    await click(el.querySelector<HTMLElement>('[data-flip="settings:harness"]')!);
    await click(el.querySelector<HTMLElement>('[data-flip="item:h:claude"] > [role="button"]')!);
    expect(el.textContent).toContain("Claude");
    expect(el.textContent).toContain(t("harness.inMembers"));

    // Server Storage (under Node) and Local Cache (under This Device) are cleanly separated.
    expect(el.querySelector('[data-flip="settings:storage"]')).toBeTruthy();
    expect(el.querySelector('[data-flip="settings:cache"]')).toBeTruthy();

    // Bottom-left return control closes full-page Settings.
    const ret = footer?.querySelector<HTMLButtonElement>("[data-settings-return]");
    expect(ret).toBeTruthy();

    const guideBtn = el.querySelector<HTMLButtonElement>(`button[aria-label="${t("guide.title")}"]`);
    expect(guideBtn).toBeTruthy();
    await click(guideBtn);
    expect(el.querySelector(".guide-hero-wash")).toBeNull();
    expect(el.textContent).toContain(t("guide.secWhat"));

    await click(ret!);
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  test("My account on personal page drops unbound count when bound, and disconnected Links/computers grey out across Settings", async () => {
    const offlinePeer: App = { id: "ir_otae", name: "otae", type: "iridium", online: false, usedToday: 0, received: { on: true, offered: ["claude"], all: false, groups: [], folders: [], users: [] } } as App;
    const offlineLink: ServerLink = { id: "lk_off", name: "otae", url: "https://otae.example", app: "ir_otae", on: true, connected: false, offered: [] };
    const offlineMac: App = { ...MAC, online: false };
    const appsPayload = { apps: [HOST, offlineMac, PEER, offlinePeer], logins: LOGINS, invites: [], links: [OUT_LINK, offlineLink] };
    queryClient.setQueryData(["apps"], appsPayload);
    vi.spyOn(api, "apps").mockResolvedValue(appsPayload as never);
    setCarried("binds", {
      binds: [{ here: "home/k1", there: "ir_starfx/alice", peer: "ir_starfx", peerName: "StarFX-GServ", state: "bound", name: "kumo", hereName: "kumo", thereName: "Alice" }],
    } as never);

    // Default desktop page is me (kumo) -> 我的账号 shows only bound peer name ("已绑定 StarFX-GServ") with no "N 个未绑定".
    const el = await draw(<SettingsWindow theme="auto" setTheme={() => {}} />);
    expect(el.textContent).toContain(t("bind.boundTo", { names: "StarFX-GServ" }));
    expect(el.textContent).not.toContain("个未绑定");

    // Disconnected Link in Members overview and LinksPage has greyscale avatar.
    await click(el.querySelector<HTMLElement>('[data-flip="settings:members"]')!);
    expect(el.querySelector('[data-flip="item:m:lk_off"] .grayscale')).not.toBeNull();
    await click(el.querySelector<HTMLElement>('[data-flip="settings:links"]')!);
    expect(el.querySelector('[data-flip="settings:k:lk_off"] .grayscale')).not.toBeNull();

    // Disconnected Lite Bash computer also greys its avatar in Settings › Lite Bash.
    await click(el.querySelector<HTMLElement>('[data-flip="settings:computers"]')!);
    expect(el.querySelector('[data-flip="item:computer:mac"] .grayscale')).not.toBeNull();
  });

  test("LinksPage places LAN direct collapsed below Link list and hides raw direct IP behind route tooltip", async () => {
    const directLink: ServerLink = { ...OUT_LINK, path: "direct", latency: 3, via: { addr: "192.168.50.12", if: "en0" } };
    const appsPayload = { apps: [HOST, MAC, PEER], logins: LOGINS, invites: [], links: [directLink] };
    queryClient.setQueryData(["apps"], appsPayload);
    vi.spyOn(api, "apps").mockResolvedValue(appsPayload as never);
    queryClient.setQueryData(["settings"], {
      linkDirect: {
        on: true,
        anynet: false,
        nets: [{ gw: "192.168.50.1", name: "Kumo-Office-5G" }],
        current: [{ gw: "192.168.50.1", name: "Kumo-Office-5G", addrs: ["192.168.50.0/24"], if: "en0" }],
      },
    });

    const el = await draw(<SettingsWindow tab="links" theme="auto" setTheme={() => {}} />);

    // Link list section appears before LAN direct summary, and raw CIDR is collapsed by default.
    const linkSection = el.querySelector('section[aria-label="Link"]')!;
    const lanToggle = el.querySelector<HTMLButtonElement>(`button[aria-label="${t("link.allowNet")}"]`)!;
    expect(lanToggle.getAttribute("aria-expanded")).toBe("false");
    expect(linkSection.compareDocumentPosition(lanToggle) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(el.textContent).toContain(t("link.directAllowed", { n: 1 }));
    expect(el.textContent).not.toContain("192.168.50.0/24");

    // Expanding LAN direct reveals human-readable network name with CIDR as secondary metadata.
    await click(lanToggle);
    expect(el.textContent).toContain("Kumo-Office-5G");
    expect(el.textContent).toContain("192.168.50.0/24");

    // Unfolding the direct Link card shows concise latency text without dumping raw IP inline.
    const card = linkSection.querySelector<HTMLElement>('[aria-label="StarFX-GServ"]')!;
    await click(card.querySelector<HTMLElement>('[role="button"]'));
    expect(el.textContent).toContain(t("link.directMs", { ms: 3 }));
    expect(el.textContent).not.toContain("192.168.50.12");
  });

  test("MembersPage clarifies remote access direction and counts merged live peer logins", async () => {
    const liveLogins = [
      { id: "alice", name: "Alice" },
      { id: "bob", name: "Bob" },
      { id: "carol", name: "Carol" },
    ];
    queryClient.setQueryData(peerLoginsQ("ir_starfx").queryKey, liveLogins);
    vi.spyOn(api, "nodeLogins").mockResolvedValue(liveLogins as Login[]);

    const el = await draw(<SettingsWindow tab="members" theme="auto" setTheme={() => {}} />);
    const card = el.querySelector<HTMLElement>('[data-flip="item:m:lk1"]')!;
    expect(card.textContent).toContain(t("members.fromPeer", { name: "StarFX-GServ" }));
    expect(card.textContent).toContain(t("members.accessLocal"));
    expect(card.textContent).toContain(t("manage.count", { n: 3 }));

    await click(card.querySelector<HTMLElement>('[role="button"]'));
    expect(card.querySelectorAll('[data-member^="ir_starfx/"]')).toHaveLength(3);
  });
});
