// Cross-node member rights in one person card, standby classification, and Link same-machine dedup (kumo #14, #55, #114).
import { Dialog } from "@base-ui/react/dialog";
import { Tooltip } from "@base-ui/react/tooltip";
import { QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { api, apiAt, clientAt, queryClient } from "../src/api/client";
import type { App, Apps, Login, Me, ServerLink } from "../src/api/types.gen";
import { setLang, t } from "../src/i18n";
import { isStandbyComputer } from "../src/machines";
import { NewInvite, SettingsWindow } from "../src/manage";
import { LocalMembers } from "../src/members";
import { MyDevicesKey } from "../src/mydevices";
import { MemberNodeRights } from "../src/peermembers";
import { openHome, route } from "../src/route";
import { HOST_DEFAULT } from "../src/memberparts";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const HERE = "mtpequv7ss2tfzzv";
const PEER = "bezws27lqpb3rnkp";
const PEER2 = "aaaaaaaaaaaaaaaa";
const OFFLINE_PEER = "qcucng4ctbuimkpy";
const NO_ADMIN_PEER = "zzzzzzzzzzzzzzzz";

const ME: Me = {
  id: `${HERE}/kumo`,
  name: "kumo",
  app: HERE,
  node: HERE,
  login: "kumo",
  web: true,
  master: true,
  admin: true,
  bash: true,
  all: true,
  public: true,
  usedToday: 0,
};

const PEER_ONLINE: App = {
  id: PEER,
  name: "StarFX",
  type: "iridium",
  online: true,
  usedToday: 0,
  linkGrant: { admin: true, bash: true },
  received: { on: true, users: [], offered: ["claude", "agy"], all: false, groups: [] },
};
const PEER_ONLINE_2: App = {
  id: PEER2,
  name: "Winsov8",
  type: "iridium",
  online: true,
  usedToday: 0,
  linkGrant: { admin: true, bash: true },
  received: { on: true, users: [], offered: ["claude"], all: false, groups: [] },
};
const PEER_OFFLINE: App = {
  id: OFFLINE_PEER,
  name: "OfflinePeer",
  type: "iridium",
  online: false,
  usedToday: 0,
  linkGrant: { admin: true, bash: true },
};
const PEER_NO_ADMIN: App = {
  id: NO_ADMIN_PEER,
  name: "ReadOnlyPeer",
  type: "iridium",
  online: true,
  usedToday: 0,
  linkGrant: { admin: false, bash: true },
};

const roots: ReturnType<typeof createRoot>[] = [];
async function draw(node: ReactNode) {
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
const click = (el: Element | null | undefined) => act(async () => (el as HTMLElement).click());
const flush = () => act(async () => void (await new Promise((r) => setTimeout(r, 0))));

beforeEach(() => {
  setLang("zh");
  localStorage.clear();
  queryClient.clear();
  clientAt(PEER).clear();
  clientAt(PEER2).clear();
  queryClient.setDefaultOptions({ queries: { staleTime: Infinity, retry: false } });
  clientAt(PEER).setDefaultOptions({ queries: { staleTime: Infinity, retry: false } });
  clientAt(PEER2).setDefaultOptions({ queries: { staleTime: Infinity, retry: false } });
  queryClient.setQueryData(["me"], ME);
  queryClient.setQueryData(["settings"], { linkOrder: [] });
  queryClient.setQueryData(["agents"], [{ agent: "claude", name: "Claude" }, { agent: "agy", name: "Antigravity" }]);
  queryClient.setQueryData(["workspaces"], [{ id: 1, name: "proj", path: "/srv/proj" }]);
  queryClient.setQueryData(["phones"], { phones: [] });
  queryClient.setQueryData(["joincode"], { code: "ABCD", expiresAt: Date.now() + 600_000 });
  vi.stubGlobal("matchMedia", (q: string) => ({ matches: false, media: q, addEventListener() {}, removeEventListener() {} }));
  vi.stubGlobal("fetch", async () => new Response("{}", { status: 404, headers: { "content-type": "application/json" } }));
});

afterEach(() => {
  for (const r of roots.splice(0)) act(() => r.unmount());
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  document.body.innerHTML = "";
});

describe("isStandbyComputer", () => {
  const basePC = (patch: Partial<NonNullable<App["computer"]>>, appPatch: Partial<App> = {}): App => ({
    id: "pc1",
    name: "Mac",
    type: "computer",
    online: true,
    usedToday: 0,
    computer: { os: "darwin", arch: "arm64", home: "/Users/kumo", sep: "/", agents: [], seenAt: 1, shell: false, cu: false, grant: true, program: "iridium 0.3", ...patch },
    ...appPatch,
  });

  test("only 0-privilege no-fs desktop connections qualify as standby, never file-sharing or script PCs", () => {
    // True 0-privilege standby: no shell, no CU, empty no-fs sentinel root.
    expect(isStandbyComputer(basePC({ roots: ["/Users/kumo/.local/state/iridium/k/no-fs"] }))).toBe(true);
    expect(isStandbyComputer(basePC({ roots: ["C:\\Users\\kumo\\iridium\\k\\no-fs"] }))).toBe(true);
    // Shell off but sharing all folders (empty roots) or specific folders -> NOT standby.
    expect(isStandbyComputer(basePC({ roots: undefined }))).toBe(false);
    expect(isStandbyComputer(basePC({ roots: [] }))).toBe(false);
    expect(isStandbyComputer(basePC({ roots: ["/Users/kumo/work"] }))).toBe(false);
    // Shell on, CU on, Lite Script, offline, or linked node -> NOT standby.
    expect(isStandbyComputer(basePC({ shell: true, roots: ["/x/no-fs"] }))).toBe(false);
    expect(isStandbyComputer(basePC({ cu: true, roots: ["/x/no-fs"] }))).toBe(false);
    expect(isStandbyComputer(basePC({ program: "ir-script 1", roots: ["/x/no-fs"] }))).toBe(false);
    expect(isStandbyComputer(basePC({ roots: ["/x/no-fs"] }, { online: false }))).toBe(false);
    expect(isStandbyComputer(basePC({ roots: ["/x/no-fs"], link: true }))).toBe(false);
    expect(isStandbyComputer(basePC({ roots: ["/x/no-fs"], link: false }, { node: PEER }))).toBe(true);
  });
});

describe("cross-node member rights & invites", () => {
  beforeEach(() => {
    queryClient.setQueryData(["apps"], {
      ownName: "Kumo-2",
      apps: [PEER_OFFLINE, PEER_ONLINE, PEER_ONLINE_2, PEER_NO_ADMIN],
      logins: [{ app: HERE, id: "alice", name: "alice", online: true, usedToday: 0 } as Login],
      invites: [],
      links: [],
    } as unknown as Apps);

    for (const [peerId, linkId] of [[PEER, "lk_here"], [PEER2, "lk_here2"]] as const) {
      const peerClient = clientAt(peerId);
      peerClient.setQueryData(["apps"], {
        ownName: peerId === PEER ? "StarFX" : "Winsov8",
        apps: [],
        logins: [],
        invites: [],
        links: [{ id: linkId, on: true, name: "Kumo-2", url: "https://kumo.example", app: HERE, connected: true, offered: ["agy", "claude"] }],
      });
      peerClient.setQueryData(["agents"], [{ agent: "agy", name: "Antigravity" }, { agent: "claude", name: "Claude" }]);
      peerClient.setQueryData(["guilds"], { guilds: [{ id: 10, name: "fxproj", path: "/srv/fxproj" }] });
      peerClient.setQueryData(["machineAccess", `link:${linkId}`], {
        master: `${peerId}/fx`,
        users: [{ who: `${HERE}/*`, admin: false, bash: false, all: false, guilds: [], harness: peerId === PEER ? ["claude"] : [] }],
      });
    }
  });

  test("MemberNodeRights orders online peers before offline, marks custom vs default tabs, waits silently while loading, saves without stale flash, and surfaces hidden sync alerts", async () => {
    const setAccess = vi.spyOn(apiAt(PEER), "setAccess").mockResolvedValue({ who: `${HERE}/alice`, admin: false, bash: false, harness: ["claude", "agy"] });
    const cancelGrant = vi.spyOn(api, "cancelPeerGrant").mockResolvedValue({ ok: true });
    const appsPayload = {
      ownName: "Kumo-2",
      apps: [PEER_OFFLINE, PEER_ONLINE, PEER_ONLINE_2, PEER_NO_ADMIN],
      logins: [{ app: HERE, id: "alice", name: "alice", online: true, usedToday: 0 } as Login],
      invites: [],
      links: [],
      pendingPeerGrants: [
        { who: `${HERE}/alice`, node: OFFLINE_PEER, grant: { node: OFFLINE_PEER, admin: true, harness: ["claude", "codex"] }, state: "pending", createdAt: 1 },
        { who: `${HERE}/alice`, node: NO_ADMIN_PEER, grant: { node: NO_ADMIN_PEER, harness: ["agy"] }, state: "failed", error: "no_admin", createdAt: 2 },
      ],
    } as unknown as Apps;
    queryClient.setQueryData(["apps"], appsPayload);
    vi.spyOn(api, "apps").mockResolvedValue(appsPayload);
    const el = await draw(<MemberNodeRights who={`${HERE}/alice`} row={HOST_DEFAULT} kinds={["claude", "agy"]} groups={[]} />);
    await flush();

    // Online manageable peers first, offline peer next, and orphaned failed peer (even without admin) still visible.
    const tabIds = [...el.querySelectorAll<HTMLElement>("[data-node-tab]")].map((n) => n.dataset.nodeTab);
    expect(tabIds).toEqual(["local", PEER, PEER2, OFFLINE_PEER, NO_ADMIN_PEER]);
    // PEER has only default access -> shows 默认 badge before editing; PEER2 has no link loaded yet -> never shows fake no_link.
    expect(el.querySelector<HTMLElement>(`[data-node-tab="${PEER}"]`)?.dataset.nodeBadge).toBe("default");

    // Pending banner on offline peer shows the queued grant summary even while on local tab and is cancellable.
    const pendingBanner = el.querySelector<HTMLElement>(`[data-pending-peer-grant="${OFFLINE_PEER}"][data-pending-state="pending"]`)!;
    expect(pendingBanner.textContent).toContain("Claude");
    expect(pendingBanner.textContent).toContain("Codex");
    await click(pendingBanner.querySelector("button"));
    expect(cancelGrant).toHaveBeenCalledWith(OFFLINE_PEER, "alice");

    // Failed banner on a peer where caller lost admin is still shown with localized reason and dismissible.
    const failedBanner = el.querySelector<HTMLElement>(`[data-pending-peer-grant="${NO_ADMIN_PEER}"][data-pending-state="failed"]`)!;
    expect(failedBanner.textContent).toContain(t("members.peerSyncErr.no_admin"));
    expect(failedBanner.textContent).toContain("Antigravity");
    await click(failedBanner.querySelector("button"));
    expect(cancelGrant).toHaveBeenCalledWith(NO_ADMIN_PEER, "alice");

    // Switching to PEER2 while its peerApps has not arrived stays silent instead of showing a fake "no link" error.
    clientAt(PEER2).removeQueries({ queryKey: ["apps"] });
    await click(el.querySelector<HTMLButtonElement>(`[data-node-tab="${PEER2}"]`));
    expect(el.textContent).not.toContain(t("members.peerSyncErr.no_link"));

    // Switch to PEER and add Antigravity: saves cleanly and flips PEER tab badge from default to custom (green dot).
    await click(el.querySelector<HTMLButtonElement>(`[data-node-tab="${PEER}"]`));
    await flush();
    const onlineBlock = el.querySelector<HTMLElement>(`[data-peer-rights="${PEER}"]`)!;
    const harnessMore = onlineBlock.querySelector<HTMLButtonElement>(`button[aria-label="Harness ${t("top.more")}"]`)!;
    await click(harnessMore);
    const agyOpt = [...document.querySelectorAll<HTMLButtonElement>('[data-pick-list] [role="checkbox"]')].find((b) => b.textContent?.includes("Antigravity"))!;
    await click(agyOpt);
    await click(harnessMore);
    await flush();

    expect(setAccess).toHaveBeenCalledWith("link:lk_here", `${HERE}/alice`, {
      admin: false,
      bash: false,
      all: false,
      guilds: [],
      harness: ["claude", "agy"],
    });
    expect(el.querySelector<HTMLElement>(`[data-node-tab="${PEER}"]`)?.dataset.nodeBadge).toBe("custom");
    // Cache updated immediately: with both offered harnesses selected, strip collapses cleanly to single 全部 chip.
    const harnessChips = [...onlineBlock.querySelectorAll<HTMLButtonElement>('[role="group"][aria-label="Harness"] button[role="checkbox"]')];
    expect(harnessChips.map((b) => b.textContent)).toEqual([t("members.all")]);
    expect(harnessChips[0]?.getAttribute("aria-checked")).toBe("true");
  });

  test("NewInvite uses top node switcher, starts from peer default access (never drops default Harness when adding a group), and resets back to default", async () => {
    const invite = vi.spyOn(api, "invite").mockResolvedValue({ id: "i1", url: "https://kumo.example/_ir/join#t", expiresAt: 1 });
    const el = await draw(<NewInvite done={() => {}} />);
    await flush();

    // Node switcher renders local + manageable peers, showing one node at a time.
    expect(el.querySelector('[data-node-tab="local"]')?.getAttribute("aria-selected")).toBe("true");
    expect(el.querySelector(`[data-invite-peer="${PEER}"]`)).toBeNull();

    const localHarnessMore = el.querySelector<HTMLButtonElement>(`button[aria-label="Harness ${t("top.more")}"]`)!;
    await click(localHarnessMore);
    await click([...document.querySelectorAll<HTMLButtonElement>('[role="checkbox"]')].find((b) => b.textContent?.trim() === "Claude"));
    await click(localHarnessMore);

    // Switch to PEER tab: default already includes Claude; checking a group preserves Claude instead of wiping it out.
    await click(el.querySelector<HTMLButtonElement>(`[data-node-tab="${PEER}"]`));
    await flush();
    const peerBlock = el.querySelector<HTMLElement>(`[data-invite-peer="${PEER}"]`)!;
    const peerClaude = [...peerBlock.querySelectorAll<HTMLButtonElement>('[role="group"][aria-label="Harness"] button')].find((b) => b.textContent?.trim() === "Claude")!;
    expect(peerClaude.getAttribute("aria-checked")).toBe("true");

    const peerGroupsMore = peerBlock.querySelector<HTMLButtonElement>(`button[aria-label="${t("members.groups")} ${t("top.more")}"]`)!;
    await click(peerGroupsMore);
    await click([...document.querySelectorAll<HTMLButtonElement>('[role="checkbox"]')].find((b) => b.textContent?.includes("fxproj")));
    await click(peerGroupsMore);

    const createBtn = [...el.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.trim() === t("manage.makeLink"));
    await click(createBtn);
    expect(invite).toHaveBeenCalledWith("", {
      admin: false,
      all: false,
      guilds: [],
      harness: ["claude"],
      peers: [{ node: PEER, admin: false, bash: false, all: false, guilds: [10], harness: ["claude"] }],
    });
  });
});


  test("LocalMembers renders top node switcher editing one node at a time while keeping hidden peer sync alerts visible", async () => {
    const appsPayload = {
      ownName: "Kumo-2",
      apps: [PEER_OFFLINE, PEER_ONLINE],
      logins: [{ app: HERE, id: "alice", name: "alice", online: true, usedToday: 0 } as Login],
      invites: [],
      links: [],
      pendingPeerGrants: [
        { who: `${HERE}/alice`, node: OFFLINE_PEER, grant: { node: OFFLINE_PEER, harness: ["claude"] }, state: "failed", error: "no_admin", createdAt: 1 },
      ],
    } as unknown as Apps;
    queryClient.setQueryData(["apps"], appsPayload);
    queryClient.setQueryData(["machineAccess", "host"], {
      master: `${HERE}/kumo`,
      users: [{ who: `${HERE}/alice`, admin: false, bash: true, all: true, guilds: [], harness: ["*"] }],
    });
    vi.spyOn(api, "apps").mockResolvedValue(appsPayload);
    vi.spyOn(api, "access").mockResolvedValue({
      master: `${HERE}/kumo`,
      users: [{ who: `${HERE}/alice`, admin: false, bash: true, all: true, guilds: [], harness: ["*"] }],
    } as never);

    const el = await draw(<LocalMembers logins={appsPayload.logins} />);
    await flush();
    const card = el.querySelector<HTMLElement>(`[data-member="${HERE}/alice"]`)!;
    await click(card.querySelector('[role="button"]'));

    // Top switcher starts on local node, showing only 1 全部 chip per strip (never all unselected chips).
    expect(card.querySelector('[data-node-tab="local"]')?.getAttribute("aria-selected")).toBe("true");
    expect(card.querySelector(`[data-peer-rights="${PEER}"]`)).toBeNull();
    expect([...card.querySelectorAll('[role="group"][aria-label="Harness"] button[role="checkbox"]')].map((b) => b.textContent)).toEqual([t("members.all")]);
    expect([...card.querySelectorAll(`[role="group"][aria-label="${t("members.groups")}"] button[role="checkbox"]`)].map((b) => b.textContent)).toEqual([t("members.all")]);
    // Hidden peer failed sync alert stays visible immediately on expand.
    expect(card.querySelector(`[data-pending-peer-grant="${OFFLINE_PEER}"][data-pending-state="failed"]`)?.textContent).toContain("OfflinePeer");

    // Switching to PEER tab swaps the active panel cleanly without stacking.
    await click(card.querySelector<HTMLButtonElement>(`[data-node-tab="${PEER}"]`));
    await flush();
    expect(card.querySelector("[data-local-rights]")).toBeNull();
    expect(card.querySelector(`[data-peer-rights="${PEER}"]`)).not.toBeNull();
  });

describe("pure Link vs Account desktop direct-connect vs Lite Bash separation", () => {
  test("Account hosts ir-app devices (desktop app & ir computer join); Lite Bash hosts ir-script; Link hosts servers only", async () => {
    const deskStandby: App = {
      id: "pc_desk_1",
      type: "app",
      name: "kumodeMacBoo",
      node: PEER,
      online: true,
      usedToday: 0,
      owner: { id: "kumo", name: "kumo" },
      computer: { os: "darwin", arch: "arm64", home: "/Users/kumo", sep: "/", agents: [], seenAt: 1, shell: false, cu: false, link: false, roots: ["/tmp/no-fs"], grant: true, grantFiles: true, program: "ir-app 0.4.0" },
    };
    const deskOpen: App = {
      id: "pc_desk_2",
      type: "app",
      name: "luomansideMa",
      online: true,
      usedToday: 0,
      owner: { id: "kumo", name: "kumo" },
      computer: { os: "darwin", arch: "arm64", home: "/Users/kumo", sep: "/", agents: [], seenAt: 1, shell: true, cu: false, link: false, roots: [], grant: true, grantFiles: true, program: "ir-app 0.4.0" },
    };
    const deskOld: App = {
      id: "pc_desk_old",
      type: "app",
      name: "oldMac",
      online: true,
      usedToday: 0,
      owner: { id: "kumo", name: "kumo" },
      computer: { os: "darwin", arch: "arm64", home: "/Users/kumo", sep: "/", agents: [], seenAt: 1, shell: true, cu: false, roots: ["/Users/kumo/work"], grant: true, grantFiles: false, program: "ir-app 0.3.9" },
    };
    const deskCU: App = {
      id: "pc_desk_cu",
      type: "app",
      name: "cuMac",
      online: true,
      usedToday: 0,
      owner: { id: "kumo", name: "kumo" },
      computer: { os: "darwin", arch: "arm64", home: "/Users/kumo", sep: "/", agents: [], seenAt: 1, shell: true, cu: true, link: false, roots: [], grant: true, grantFiles: true, program: "ir-app 0.4.0" },
    };
    // Joined with `ir computer join --cu --no-shell`: CU is on while shell is off.
    const deskCUNoShell: App = {
      id: "pc_desk_cu_noshell",
      type: "app",
      name: "cuFilesOnly",
      online: true,
      usedToday: 0,
      owner: { id: "kumo", name: "kumo" },
      computer: { os: "linux", arch: "amd64", home: "/home/kumo", sep: "/", agents: [], seenAt: 1, shell: false, cu: true, link: false, roots: [], grant: true, grantFiles: true, program: "ir-app 0.4.0" },
    };
    // Remote device whose global 终端与文件 module is off in its desktop app.
    const deskModOff: App = {
      id: "pc_desk_modoff",
      type: "app",
      name: "modOffMac",
      online: true,
      usedToday: 0,
      owner: { id: "kumo", name: "kumo" },
      computer: { os: "darwin", arch: "arm64", home: "/Users/kumo", sep: "/", agents: [], seenAt: 1, shell: false, cu: false, link: false, shellModOff: true, roots: ["/tmp/no-fs"], grant: true, grantFiles: true, program: "ir-app 0.4.0" },
    };
    const scriptPC: App = {
      id: "pc_script_1",
      type: "app",
      name: "BBBUNNY",
      online: true,
      usedToday: 0,
      owner: { id: "kumo", name: "kumo" },
      computer: { os: "windows", arch: "amd64", home: "C:\\Users\\kumo", sep: "\\", agents: [], seenAt: 1, shell: true, grant: true, program: "ir-script 1" },
    };
    const srvLink: ServerLink = { on: true, id: "lk1", name: "StarFX", url: "https://fx.example", app: PEER, connected: true, offered: [] };
    const grantSpy = vi.spyOn(api, "grantMachine").mockResolvedValue({ ...deskStandby.computer!, shell: true });
    const patchLinkSpy = vi.spyOn(api, "patchLink").mockResolvedValue({ ...srvLink, on: false });

    const payload = {
      ownName: "Kumo-2",
      apps: [deskStandby, deskOpen, deskOld, deskCU, deskCUNoShell, deskModOff, scriptPC, PEER_ONLINE],
      logins: [{ app: HERE, id: "kumo", name: "kumo", online: true, usedToday: 0 } as Login],
      invites: [],
      links: [srvLink],
    } as unknown as Apps;
    queryClient.setQueryData(["apps"], payload);
    vi.spyOn(api, "apps").mockResolvedValue(payload);

    const el = await draw(
      <Dialog.Root open>
        <SettingsWindow tab="me" theme="auto" setTheme={() => {}} />
      </Dialog.Root>,
    );
    await flush();

    // Account page shows ir-app devices (not ir-script).
    const standbyCard = el.querySelector<HTMLElement>('[data-direct-computer="pc_desk_1"]')!;
    const openCard = el.querySelector<HTMLElement>('[data-direct-computer="pc_desk_2"]')!;
    expect(standbyCard).not.toBeNull();
    expect(openCard).not.toBeNull();
    expect(el.querySelector('[data-flip="item:computer:pc_script_1"]')).toBeNull();

    // Even when a.node is set (another Iridium runs on the machine), m.link=false means Link is OFF
    // and neither 终端与文件 nor Computer Use is grayed out.
    const standbyShellSw = standbyCard.querySelector<HTMLButtonElement>(`button[role="switch"][aria-label="${t("computers.shellMod")}"]`)!;
    const standbyCUSw = standbyCard.querySelector<HTMLButtonElement>(`button[role="switch"][aria-label="${t("computers.cuMod")}"]`)!;
    const remoteLinkSw = standbyCard.querySelector<HTMLButtonElement>('button[role="switch"][aria-label="Link"]')!;
    expect(remoteLinkSw.getAttribute("aria-checked")).toBe("false");
    expect(remoteLinkSw.disabled).toBe(true);
    expect(standbyShellSw.disabled).toBe(false);
    expect(standbyCUSw.disabled).toBe(false);

    // Toggling 终端与文件 ON from standby calls { files: true }; toggling OFF calls { files: false }.
    await click(standbyShellSw);
    expect(grantSpy).toHaveBeenCalledWith("pc_desk_1", { files: true });
    await click(openCard.querySelector<HTMLButtonElement>(`button[role="switch"][aria-label="${t("computers.shellMod")}"]`)!);
    expect(grantSpy).toHaveBeenCalledWith("pc_desk_2", { files: false });
    await click(remoteLinkSw);
    expect(patchLinkSpy).not.toHaveBeenCalled();

    // Older desktop app (grantFiles=false, link=undefined) disables 终端与文件 switch and does NOT claim Link is "关".
    const oldCard = el.querySelector<HTMLElement>('[data-direct-computer="pc_desk_old"]')!;
    expect(oldCard.querySelector<HTMLButtonElement>(`button[role="switch"][aria-label="${t("computers.shellMod")}"]`)!.disabled).toBe(true);
    expect(oldCard.textContent).toContain(t("computers.oldUnknown"));

    // Remote device with ShellModOff=true disables 终端与文件 switch and shows 应用未开启.
    const modOffCard = el.querySelector<HTMLElement>('[data-direct-computer="pc_desk_modoff"]')!;
    expect(modOffCard.querySelector<HTMLButtonElement>(`button[role="switch"][aria-label="${t("computers.shellMod")}"]`)!.disabled).toBe(true);
    expect(modOffCard.textContent).toContain(t("computers.modAppOff"));

    // When CU is on and shell is on, inner 命令行 switch is disabled (interlocked).
    const cuCard = el.querySelector<HTMLElement>('[data-direct-computer="pc_desk_cu"]')!;
    expect(cuCard.querySelector<HTMLButtonElement>(`button[role="switch"][aria-label="${t("computers.shellMod")}"]`)!.disabled).toBe(true);
    await click(cuCard.querySelector<HTMLElement>(`button[aria-label="${t("computers.shellMod")}"]`)!);
    const cuShellInner = cuCard.querySelector<HTMLButtonElement>(`button[role="switch"][aria-label="${t("apps.shell")}"]`)!;
    expect(cuShellInner.getAttribute("aria-checked")).toBe("true");
    expect(cuShellInner.disabled).toBe(true);

    // When CU is on and shell is OFF (--cu --no-shell), inner 命令行 switch truthfully shows OFF and can be turned ON.
    const cuNoShellCard = el.querySelector<HTMLElement>('[data-direct-computer="pc_desk_cu_noshell"]')!;
    await click(cuNoShellCard.querySelector<HTMLElement>(`button[aria-label="${t("computers.shellMod")}"]`)!);
    const cuNoShellInner = cuNoShellCard.querySelector<HTMLButtonElement>(`button[role="switch"][aria-label="${t("apps.shell")}"]`)!;
    expect(cuNoShellInner.getAttribute("aria-checked")).toBe("false");
    expect(cuNoShellInner.disabled).toBe(false);

    // Clicking 终端与文件 tile when files are off opens device detail (never a dead click),
    // never leaks internal no-fs placeholder path, keeps no unasked-for 终端与文件 switch, and
    // allows toggling 命令行 directly.
    grantSpy.mockClear();
    await click(standbyCard.querySelector<HTMLElement>(`button[aria-label="${t("computers.shellMod")}"]`)!);
    expect(el.textContent).not.toContain("no-fs");
    expect(el.querySelector(`button[role="switch"][aria-label="${t("computers.shellMod")}"]`)).toBeNull();
    expect(el.querySelector(`button[role="switch"][aria-label="${t("computers.cuMod")}"]`)).not.toBeNull();
    const detailShellSw = el.querySelector<HTMLButtonElement>(`button[role="switch"][aria-label="${t("apps.shell")}"]`)!;
    expect(detailShellSw.disabled).toBe(false);
    await click(detailShellSw);
    expect(grantSpy).toHaveBeenCalledWith("pc_desk_1", { shell: true });

    // Link page shows ONLY StarFX server Link.
    await click(el.querySelector<HTMLElement>('[data-flip="settings:links"]'));
    expect(el.querySelector('[data-flip="item:computer:pc_desk_1"]')).toBeNull();
    expect(el.querySelector('[data-flip="item:computer:pc_script_1"]')).toBeNull();
    expect(el.querySelector('section[aria-label="Link"] [aria-label="StarFX"]')).not.toBeNull();

    // Lite Bash page shows ir-script (BBBUNNY), NOT ir-app.
    await click(el.querySelector<HTMLElement>('[data-flip="settings:computers"]'));
    expect(el.querySelector('[data-flip="item:computer:pc_script_1"]')).not.toBeNull();
    expect(el.querySelector('[data-flip="item:computer-add"]')).not.toBeNull();
    expect(el.querySelector('[data-flip="item:computer:pc_desk_1"]')).toBeNull();
  });
});

describe("top-right global MyDevicesKey popover (kumo #531, #583)", () => {
  test("hides when user has no own computers, switches between desktop 3-tile and Lite Bash 2-tile, and reuses DirectComputerMods grant toggles", async () => {
    // 1. No own computers -> renders nothing.
    queryClient.setQueryData(["apps"], { ownName: "Kumo-2", apps: [], logins: [], invites: [], links: [] } as unknown as Apps);
    const emptyEl = await draw(<MyDevicesKey />);
    expect(emptyEl.querySelector("[data-my-devices-key]")).toBeNull();

    // 2. Own desktop device (online) + own Lite Bash device (online) + another user's computer (excluded).
    const grantSpy = vi.spyOn(api, "grantMachine").mockResolvedValue({ os: "darwin", home: "/Users/kumo", sep: "/", agents: [], seenAt: 1, program: "ir-app", shell: false, cu: false, grantFiles: true, link: false } as never);
    const desk: App = {
      id: "pc_desk_me",
      type: "app",
      name: "kumodeMacBoo",
      online: true,
      usedToday: 0,
      owner: { id: "kumo", name: "kumo" },
      computer: { os: "darwin", home: "/Users/kumo", sep: "/", agents: [], seenAt: 1, program: "ir-app", shell: true, cu: false, grantFiles: true, link: false, roots: ["/Users/kumo"] },
    };
    const lite: App = {
      id: "pc_lite_me",
      type: "app",
      name: "BBBUNNY",
      online: true,
      usedToday: 0,
      owner: { id: "kumo", name: "kumo" },
      computer: { os: "windows", home: "C:/Users/kumo", sep: "\\", agents: [], seenAt: 1, program: "ir-script", shell: true, cu: false, grantFiles: true, roots: ["C:/work"] },
    };
    const other: App = {
      id: "pc_other",
      type: "app",
      name: "AlicePC",
      online: true,
      usedToday: 0,
      owner: { id: "alice", name: "alice" },
      computer: { os: "linux", home: "/home/alice", sep: "/", agents: [], seenAt: 1, program: "ir-app", shell: true, cu: false, grantFiles: true, link: false },
    };
    const payload = { ownName: "Kumo-2", apps: [desk, lite, other], logins: [], invites: [], links: [] } as unknown as Apps;
    queryClient.setQueryData(["apps"], payload);
    vi.spyOn(api, "apps").mockResolvedValue(payload);

    const el = await draw(<MyDevicesKey />);
    const trigger = el.querySelector<HTMLButtonElement>("[data-my-devices-key]")!;
    expect(trigger.textContent).toContain("kumodeMacBoo");
    expect(trigger.textContent).toContain("+1");
    await click(trigger);

    const pop = document.querySelector<HTMLElement>("[data-my-devices-pop]")!;
    expect(pop).not.toBeNull();
    // Only own devices appear in the switcher (never AlicePC).
    expect([...pop.querySelectorAll<HTMLElement>("[data-device-tab]")].map((n) => n.dataset.deviceTab)).toEqual(["pc_desk_me", "pc_lite_me"]);
    // Desktop device shows 3 tiles (including Link).
    expect(pop.querySelector('button[role="switch"][aria-label="Link"]')).not.toBeNull();
    await click(pop.querySelector<HTMLButtonElement>(`button[role="switch"][aria-label="${t("computers.shellMod")}"]`));
    expect(grantSpy).toHaveBeenCalledWith("pc_desk_me", { files: false });

    // Switch to Lite Bash device: shows 2 tiles only (no fake Link tile), detail link routes to that device.
    await click(pop.querySelector<HTMLButtonElement>('[data-device-tab="pc_lite_me"]'));
    expect(pop.querySelector('button[role="switch"][aria-label="Link"]')).toBeNull();
    expect(pop.querySelector(`button[role="switch"][aria-label="${t("computers.shellMod")}"]`)).not.toBeNull();

    openHome();
    await click(pop.querySelector<HTMLButtonElement>("[data-device-detail-link]")!);
    expect(route()).toEqual({ name: "settings", tab: "computers", item: "c:pc_lite_me" });

    // Compact (channel topbar) & phone icon triggers open the popover on click (Tip must wrap Popover.Trigger).
    openHome();
    const compactEl = await draw(<MyDevicesKey compact />);
    await click(compactEl.querySelector<HTMLButtonElement>("[data-my-devices-key]")!);
    const compactPop = document.querySelector<HTMLElement>("[data-my-devices-pop]")!;
    expect(compactPop).not.toBeNull();
    // Clicking Computer Use tile inside popover navigates straight to that device's detail.
    await click(compactPop.querySelector<HTMLButtonElement>(`button[aria-label="${t("computers.cuMod")}"]`)!);
    expect(route()).toEqual({ name: "settings", tab: "me", item: "c:pc_desk_me" });

    const phoneEl = await draw(<MyDevicesKey phone />);
    await click(phoneEl.querySelector<HTMLButtonElement>("[data-my-devices-key]")!);
    expect(document.querySelector<HTMLElement>("[data-my-devices-pop]")).not.toBeNull();

    // SettingsWindow opened with item="c:pc_desk_me" lands directly on that device's detail page.
    const detailEl = await draw(
      <SettingsWindow fullPage tab="me" item="c:pc_desk_me" theme="auto" setTheme={() => {}} onClose={() => {}} />,
    );
    expect(detailEl.querySelector(`button[role="switch"][aria-label="${t("apps.shell")}"]`)).not.toBeNull();
    expect(detailEl.textContent).toContain("kumodeMacBoo");
  });
});
