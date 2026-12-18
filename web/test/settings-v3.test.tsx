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
import { linkAccessQ } from "../src/machineroster";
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
  all: false,
  groups: [1],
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
  vi.stubGlobal("fetch", async () => new Response("{}", { status: 404, headers: { "content-type": "application/json" } }));
});

afterEach(() => {
  for (const r of roots.splice(0)) act(() => r.unmount());
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  document.body.innerHTML = "";
});

describe("Settings v3 (S2)", () => {
  test("phone layout flips in place between Settings overview list and detail pages inside the unified bottom panel", async () => {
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

    // Renders root overview list directly inside the panel (no nested Sheet or custom dock).
    expect(el.querySelector("[data-settings-sheet]")).toBeNull();
    expect(el.querySelector("[data-settings-dock]")).toBeNull();
    expect(el.querySelector(`button[aria-label="${t("nav.back")}"]`)).toBeNull();
    expect(el.textContent).not.toContain("私人电脑");
    expect(el.querySelector(`section[aria-label="${t("manage.connectedComputers")}"]`)).toBeNull();
    expect(el.querySelector('section[aria-label="Link"]')).not.toBeNull();

    // Tap a Link row -> flips to Link detail inside the same panel with ‹ back key.
    const peerBtn = el.querySelector<HTMLElement>('section[aria-label="Link"] [aria-label="StarFX-GServ"]')!;
    await click(peerBtn);
    expect(el.textContent).toContain(t("link.dirOut", { name: "StarFX-GServ" }));
    const backBtn = () => el.querySelector<HTMLButtonElement>(`button[aria-label="${t("nav.back")}"]`)!;
    expect(backBtn()).not.toBeNull();

    // Back returns to overview list -> open Local Members under 成员与 Bot -> drill into member detail -> back twice to list.
    await click(backBtn());
    expect(el.querySelector(`button[aria-label="${t("nav.back")}"]`)).toBeNull();
    await click(el.querySelector<HTMLElement>('[data-flip="settings:m:local"]')!);
    const kumoCard = el.querySelector<HTMLElement>('[data-member$="/k1"]')!;
    await click(kumoCard.querySelector<HTMLElement>('[role="button"]'));
    await click([...kumoCard.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.includes(t("members.detail"))));
    expect(backBtn()).not.toBeNull();
    await click(backBtn());
    expect(backBtn()).not.toBeNull();
    await click(backBtn());
    expect(el.querySelector(`button[aria-label="${t("nav.back")}"]`)).toBeNull();
  });

  test("same peer merges outgoing and incoming Links into one row and single page with direct link:<ID> roster", async () => {
    const patchLink = vi.spyOn(api, "patchLink").mockImplementation(async (_id, p) => ({ ...OUT_LINK, ...p }) as typeof OUT_LINK);
    const el = await draw(<SettingsWindow tab="links" theme="auto" setTheme={() => {}} />);

    // Exactly ONE row for StarFX-GServ in the Link section with bidirectional arrow tooltip.
    const linkSection = el.querySelector('section[aria-label="Link"]')!;
    expect(linkSection.querySelectorAll('[aria-label="StarFX-GServ"]')).toHaveLength(1);
    expect(linkSection.querySelector(`[aria-label="${t("link.dirBoth", { name: "StarFX-GServ" })}"]`)).not.toBeNull();

    // Streamlined LinkDetail separates connection, outbound summary, and inbound summary (account binding and member permissions live in 成员与 Bot).
    const headings = [...el.querySelectorAll("section[data-settings-block]")]
      .map((s) => s.firstElementChild?.textContent?.trim());
    expect(headings).toEqual([
      t("link.connection"),
      t("link.dirOut", { name: "StarFX-GServ" }) + t("link.sharing"),
      t("link.dirIn", { name: "StarFX-GServ" }) + t("link.sharedHere"),
    ]);
    expect(el.textContent).toContain("Iridium 开发");
    expect(el.textContent).toContain(t("access.admin"));
    expect(el.textContent).not.toContain("Master");
    expect(el.textContent).not.toContain("/*");

    // Jump straight from LinkDetail to 成员与 Bot › StarFX-GServ for roster & sharing controls.
    const cfgMembersBtn = [...el.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.includes(t("link.configInMembers")))!;
    await click(cfgMembersBtn);

    // Its 全部账号 card, open for good: what the Link shares, each account's default; a group pressed is sent at once.
    expect(el.textContent).toContain(t("members.everyone", { node: "StarFX-GServ" }));
    expect(el.textContent).not.toContain("/*");
    const everyGroup = [...el.querySelectorAll<HTMLButtonElement>(`[role="group"][aria-label="${t("members.groups")}"] button[role="checkbox"]`)][0]!;
    expect(everyGroup.textContent).toBe(t("members.all"));
    await click(everyGroup);
    expect(patchLink).toHaveBeenCalled();

    // Account binding lives at the top of 成员与 Bot › 本机.
    await click(el.querySelector<HTMLElement>('[data-flip="settings:m:local"]')!);
    expect(el.textContent).toContain(t("bind.none", { node: "StarFX-GServ" }));
    const bindKey = [...el.querySelectorAll("button")].find((b) => b.textContent === t("bind.start"))!;
    await act(async () => bindKey.click());
    await flush();
    const people = [...document.querySelectorAll('[role="menu"] [role="menuitem"]')];
    expect(people.length).toBeGreaterThan(0);
    await act(async () => (people[0] as HTMLElement).click());
    await flush();
    expect(document.body.textContent).toContain(t("bind.note"));
  });

  test("New Link form drops both name inputs, uses one-way/two-way pills with descriptions and single-row group picker", async () => {
    const newLink = vi.spyOn(api, "newLink").mockResolvedValue({ ...OUT_LINK, id: "lk2", pairing: "pending" });
    const el = await draw(<SettingsWindow theme="auto" setTheme={() => {}} />);

    await click(el.querySelector<HTMLElement>(`section[aria-label="Link"] [aria-label="${t("link.add")}"]`)!);
    // Neither "名字" nor "在对方的名字" input exists in the simplified form.
    expect(el.querySelector(`input[aria-label="${t("term.name")}"]`)).toBeNull();
    expect(el.querySelector(`input[aria-label="${t("link.as")}"]`)).toBeNull();
    // Default one-way mode (recommended) shows its written description inside the mode card.
    expect(el.querySelector<HTMLButtonElement>(`button[role="radio"][aria-label="${t("link.oneWay")}"]`)?.getAttribute("aria-checked")).toBe("true");
    expect(el.textContent).toContain(t("link.twoWayDesc"));
    expect(el.textContent).toContain(t("link.oneWayDesc"));

    const urlInput = el.querySelector<HTMLInputElement>(`input[aria-label="${t("manage.endpoint")}"]`)!;
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(urlInput, "peer.example");
      urlInput.dispatchEvent(new Event("input", { bubbles: true }));
    });
    // Switch to two-way, back to one-way, then to two-way to verify both radio cards work.
    await click(el.querySelector<HTMLButtonElement>(`button[role="radio"][aria-label="${t("link.twoWay")}"]`)!);
    expect(el.querySelector<HTMLButtonElement>(`button[role="radio"][aria-label="${t("link.twoWay")}"]`)?.getAttribute("aria-checked")).toBe("true");
    await click(el.querySelector<HTMLButtonElement>(`button[role="radio"][aria-label="${t("link.oneWay")}"]`)!);
    expect(el.querySelector<HTMLButtonElement>(`button[role="radio"][aria-label="${t("link.oneWay")}"]`)?.getAttribute("aria-checked")).toBe("true");
    await click(el.querySelector<HTMLButtonElement>(`button[role="radio"][aria-label="${t("link.twoWay")}"]`)!);
    expect(el.querySelector<HTMLButtonElement>(`button[role="radio"][aria-label="${t("link.twoWay")}"]`)?.getAttribute("aria-checked")).toBe("true");

    // The groups flat: 全部 pressed.
    const allBox = [...el.querySelectorAll<HTMLButtonElement>(`[aria-label="${t("link.groups")}"] button[role="checkbox"]`)].find((b) => b.textContent === t("link.groupsAll"))!;
    await click(allBox);

    const createBtn = [...el.querySelectorAll<HTMLButtonElement>("button[type='submit']")].find((b) => b.textContent?.trim() === t("manage.create"))!;
    await click(createBtn);
    expect(newLink).toHaveBeenCalledWith({
      v: 2,
      url: "https://peer.example",
      offered: [],
      all: true,
      groups: [],
      back: {},
    });
  });

  test("crowns the Master's card among the members and omits Connected Computers sidebar", async () => {
    const el = await draw(<SettingsWindow tab="members" theme="auto" setTheme={() => {}} />);
    expect(el.querySelector(`section[aria-label="${t("manage.connectedComputers")}"]`)).toBeNull();
    expect(el.querySelector('[data-member$="/k1"] linearGradient')).toBeTruthy();
  });

  test("incoming-only Link renders read-only bottom block without outgoing controls", async () => {
    const el = await draw(<LinkDetail peer={PEER} />);
    expect(el.textContent).not.toContain(t("link.dirOut", { name: "StarFX-GServ" }));
    expect(el.textContent).toContain(t("link.dirIn", { name: "StarFX-GServ" }));
    expect(el.textContent).toContain("Claude");
    expect(el.textContent).toContain("Iridium 开发");
    expect(el.querySelector(`button[role="switch"][aria-label="${t("machines.on")}"]`)).toBeNull();
  });

  test("deleting a personal computer from Computers (under Credentials) works in two immediate clicks without 1s lock, and deleting a Link never falls back to SignOut", async () => {
    const revoke = vi.spyOn(api, "revoke").mockResolvedValue({} as never);
    const removeLink = vi.spyOn(api, "removeLink").mockResolvedValue({} as never);
    const el = await draw(<SettingsWindow theme="auto" setTheme={() => {}} />);

    // Personal computers moved from MeDetail to the top-level Computers tab under Credentials.
    expect(el.querySelector('[data-flip="item:computer:mac"]')).toBeNull();
    await click(el.querySelector<HTMLElement>('[data-flip="settings:computers"]')!);
    expect(el.textContent).toContain(t("concept.computerAsk"));
    await click(el.querySelector<HTMLElement>('[data-flip="item:computer:mac"]')!);
    const delBtn = [...el.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.trim() === t("apps.deleteComputer"))!;
    expect(delBtn).toBeTruthy();

    // First click arms immediately with no 1s aria-disabled lock.
    await click(delBtn);
    expect(delBtn.getAttribute("aria-disabled")).toBeNull();
    expect(delBtn.textContent?.trim()).toBe(t("term.revokeSure"));

    // Second immediate click executes revoke.
    await click(delBtn);
    expect(revoke).toHaveBeenCalledWith("mac");

    // Removing a top-level Link falls back to Looks instead of MeDetail/SignOut.
    await click(el.querySelector<HTMLElement>('section[aria-label="Link"] [aria-label="StarFX-GServ"]')!);
    const delLink = [...el.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.trim() === t("apps.delete"))!;
    await click(delLink);
    await click(delLink);
    expect(removeLink).toHaveBeenCalledWith("lk1");
    act(() => queryClient.setQueryData(["apps"], { apps: [HOST], logins: LOGINS, invites: [], links: [] }));
    await flush();
    expect(el.textContent).not.toContain(t("me.logout"));
  });

  test("desktop full-page settings uses 4 balanced groups, pure-expandable group rows, split storage, and bottom-left return pill", async () => {
    const onClose = vi.fn();
    const el = await draw(<SettingsWindow fullPage onClose={onClose} theme="auto" setTheme={() => {}} />);
    expect(el.querySelector('[data-settings-desktop]')).toBeTruthy();

    // Roles group expands to per-node child pages (local + peers).
    const rolesGroup = el.querySelector<HTMLElement>('[data-flip="settings:group:roles"]')!;
    expect(rolesGroup.getAttribute("aria-label")).toBe(t("settings.roles"));
    expect(rolesGroup.getAttribute("aria-expanded")).toBe("false");
    await click(rolesGroup);
    expect(rolesGroup.getAttribute("aria-expanded")).toBe("true");
    expect(el.querySelector('[data-flip="settings:r:local"]')).toBeTruthy();

    // Harness group expands to per-Harness child pages without mixed overview.
    const harnessGroup = el.querySelector<HTMLElement>('[data-flip="settings:group:harness"]')!;
    await click(harnessGroup);
    expect(harnessGroup.getAttribute("aria-expanded")).toBe("true");
    await click(el.querySelector<HTMLElement>('[data-flip="settings:h:claude"]')!);
    expect(el.textContent).toContain("Claude");
    expect(el.textContent).toContain(t("harness.inMembers"));

    // Server Storage (under Node) and Local Cache (under This Device) are cleanly separated.
    expect(el.querySelector('[data-flip="settings:storage"]')).toBeTruthy();
    expect(el.querySelector('[data-flip="settings:cache"]')).toBeTruthy();

    // Link is an expandable group row carrying its peer children.
    const linkSection = el.querySelector('section[aria-label="Link"]')!;
    expect(linkSection).toBeTruthy();
    expect(linkSection.querySelector('[data-flip="settings:group:link"]')?.getAttribute("aria-expanded")).toBe("true");
    expect(linkSection.querySelector('[aria-label="StarFX-GServ"]')).toBeTruthy();

    // Desktop full-page sidebar keeps the bottom-left account pill with return control.
    const ret = el.querySelector<HTMLButtonElement>("[data-settings-return]");
    expect(ret).toBeTruthy();

    // Header Guide icon opens Guide without an oversized hero wash card.
    const guideBtn = el.querySelector<HTMLButtonElement>(`button[aria-label="${t("guide.title")}"]`);
    expect(guideBtn).toBeTruthy();
    await click(guideBtn);
    expect(el.querySelector(".guide-hero-wash")).toBeNull();
    expect(el.textContent).toContain(t("guide.secWhat"));

    await click(ret);
    expect(onClose).toHaveBeenCalledTimes(1);
  });
});
