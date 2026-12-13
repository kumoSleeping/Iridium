// Settings v3 (S2): phone full-width overview -> drill-down detail, non-truncating Field labels,
// compact Head identity banner, merged single-page Link with direct link:<ID> roster, simplified
// New Link form, and 0.3.0 terminology (机主, 接入电脑, 双向连接, 全部群组; zero Master / 私人电脑).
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
import { ComputerDetail, LinkDetail, SettingsWindow } from "../src/manage";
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
  test("phone layout uses full-width overview -> drill-down detail with back navigation and no 66px rail", async () => {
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

    // Starts on full-width overview, no back button, no detail pane beside it.
    expect(el.querySelector("[data-settings-overview]")).not.toBeNull();
    expect(el.querySelector(`button[aria-label="${t("nav.back")}"]`)).toBeNull();
    expect(el.textContent).not.toContain("私人电脑");
    expect(el.querySelector(`section[aria-label="${t("manage.connectedComputers")}"]`)).not.toBeNull();

    // Tap a Link row -> pushes full-width detail with back key, hides overview.
    const peerRow = el.querySelector<HTMLElement>('section[aria-label="Link"] [aria-label="StarFX-GServ"]')!;
    await click(peerRow);
    expect(el.querySelector("[data-settings-overview]")).toBeNull();
    const backBtn = el.querySelector<HTMLButtonElement>(`button[aria-label="${t("nav.back")}"]`)!;
    expect(backBtn).not.toBeNull();
    expect(el.textContent).toContain(t("link.sharingTo", { name: "StarFX-GServ" }));

    // Tap back -> returns to full-width overview.
    await click(backBtn);
    expect(el.querySelector("[data-settings-overview]")).not.toBeNull();
  });

  test("Field labels never truncate and Head merges avatar inline without a separate avatar row", async () => {
    const el = await draw(<ComputerDetail a={MAC} />);

    // AvatarKey lives inside .page-head; no separate "头像" label row below it.
    const head = el.querySelector(".page-head")!;
    expect(head.querySelector(`button[aria-label="${t("term.avatar")}"]`)).not.toBeNull();
    expect(el.textContent).not.toContain("私人电脑");

    // Field labels like 命令行 / 目录 / 归属 / 共享给 keep shrink-0 whitespace-nowrap (never truncate).
    const shellLabel = [...el.querySelectorAll("span")].find((s) => s.textContent === t("apps.shell"))!;
    expect(shellLabel.className).toContain("shrink-0");
    expect(shellLabel.className).toContain("whitespace-nowrap");
    expect(shellLabel.className).not.toContain("truncate");
  });

  test("same peer merges outgoing and incoming Links into one row and single page with direct link:<ID> roster", async () => {
    const setAccess = vi.spyOn(api, "setAccess").mockImplementation(async (_m, who, g) => {
      const entry = { who, admin: !!g.admin, bash: !!g.bash, guilds: g.guilds };
      vi.spyOn(api, "access").mockResolvedValue({ master: "", users: [entry] });
      return entry;
    });
    const revokeAccess = vi.spyOn(api, "revokeAccess").mockImplementation(async () => {
      vi.spyOn(api, "access").mockResolvedValue({ master: "", users: [] });
      return { ok: true };
    });
    const el = await draw(<SettingsWindow tab="links" theme="auto" setTheme={() => {}} />);

    // Exactly ONE row for StarFX-GServ in the Link section (no separate Outgoing/Incoming rows).
    const linkSection = el.querySelector('section[aria-label="Link"]')!;
    expect(linkSection.querySelectorAll('[aria-label="StarFX-GServ"]')).toHaveLength(1);

    // Single page shows Connection, "共享给 StarFX-GServ" and "来自 StarFX-GServ".
    expect(el.textContent).toContain(t("link.connection"));
    expect(el.textContent).toContain(t("link.sharingTo", { name: "StarFX-GServ" }));
    expect(el.textContent).toContain(t("link.sharedFrom", { name: "StarFX-GServ" }));
    expect(el.textContent).toContain("Iridium 开发");
    expect(el.textContent).not.toContain("Master");
    expect(el.textContent).not.toContain("/*");

    // Toggle "StarFX-GServ 全体成员" switch ON -> PUT /v1/internal/machines/link:lk1/access/ir_starfx/*.
    const wildLabel = t("link.peerEveryone", { node: "StarFX-GServ" });
    const wildSwitch = el.querySelector<HTMLButtonElement>(`button[role="switch"][aria-label="${wildLabel}"]`)!;
    await click(wildSwitch);
    expect(setAccess).toHaveBeenCalledWith("link:lk1", "ir_starfx/*", { bash: true });

    // Simulate server updating query cache, then toggle OFF -> DELETE.
    act(() => queryClient.setQueryData(linkAccessQ(OUT_LINK.id).queryKey, { master: "", users: [{ who: "ir_starfx/*", admin: false, bash: true }] }));
    await flush();
    await click(el.querySelector<HTMLButtonElement>(`button[role="switch"][aria-label="${wildLabel}"]`)!);
    expect(revokeAccess).toHaveBeenCalledWith("link:lk1", "ir_starfx/*");

    // Add individual peer member via embedded LinkRoster -> PUT /v1/internal/machines/link:lk1/access/ir_starfx/alice.
    const addBtn = [...el.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.includes(t("machines.addUser")))!;
    await click(addBtn);
    // Link member editor exposes two-tier access (全部共享 / 仅群组) without admin or host-access jargon.
    expect(el.textContent).not.toContain(t("access.admin"));
    expect(el.textContent).not.toContain(t("access.bash"));
    const loginInput = el.querySelector<HTMLInputElement>(`input[aria-label="${t("link.peerAccount")}"]`)!;
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(loginInput, "alice");
      loginInput.dispatchEvent(new Event("input", { bubbles: true }));
    });
    const saveBtn = [...el.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.trim() === t("manage.save"))!;
    await click(saveBtn);
    expect(setAccess).toHaveBeenCalledWith("link:lk1", "ir_starfx/alice", { bash: true });
  });

  test("New Link form shows one-way/two-way mode with description line and unified group picker", async () => {
    const newLink = vi.spyOn(api, "newLink").mockResolvedValue({ ...OUT_LINK, id: "lk2", pairing: "pending" });
    const el = await draw(<SettingsWindow theme="auto" setTheme={() => {}} />);

    await click(el.querySelector<HTMLElement>(`section[aria-label="Link"] [aria-label="${t("link.add")}"]`)!);
    // Neither "名字" nor "在对方的名字" input exists in the simplified form.
    expect(el.querySelector(`input[aria-label="${t("term.name")}"]`)).toBeNull();
    expect(el.querySelector(`input[aria-label="${t("link.as")}"]`)).toBeNull();
    // Default one-way description shown; switching to two-way updates the description line.
    expect(el.textContent).toContain(t("link.oneWayDesc"));

    const urlInput = el.querySelector<HTMLInputElement>(`input[aria-label="${t("manage.endpoint")}"]`)!;
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(urlInput, "peer.example");
      urlInput.dispatchEvent(new Event("input", { bubbles: true }));
    });
    const twoWayBtn = [...el.querySelectorAll<HTMLButtonElement>('button[role="radio"]')].find((b) => b.textContent?.trim() === t("link.twoWay"))!;
    await click(twoWayBtn);
    expect(el.textContent).toContain(t("link.twoWayDesc"));

    // Unified group picker selects "全部群组" in one row.
    const groupTrigger = [...el.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.startsWith(t("guest.folders")))!;
    await click(groupTrigger);
    const allCheckbox = [...document.body.querySelectorAll<HTMLButtonElement>('button[role="checkbox"]')].find((b) => b.textContent?.trim() === t("link.all"))!;
    await click(allCheckbox);
    const okBtn = [...document.body.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.trim() === t("guest.pick"))!;
    await click(okBtn);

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

  test("replaces Master terminology with 机主 across MembersList and host ComputerDetail", async () => {
    const el = await draw(<SettingsWindow tab="members" theme="auto" setTheme={() => {}} />);
    expect(el.textContent).toContain("机主");
    expect(el.textContent).not.toContain("Master");

    await click(el.querySelector<HTMLElement>(`section[aria-label="${t("manage.connectedComputers")}"] [aria-label="${t("app.local")}"]`)!);
    expect(el.textContent).toContain("机主");
    expect(el.textContent).not.toContain("Master");
  });

  test("incoming-only Link renders read-only bottom block without outgoing controls", async () => {
    const el = await draw(<LinkDetail peer={PEER} />);
    expect(el.textContent).not.toContain(t("link.sharingTo", { name: "StarFX-GServ" }));
    expect(el.textContent).toContain(t("link.sharedFrom", { name: "StarFX-GServ" }));
    expect(el.textContent).toContain("Claude");
    expect(el.textContent).toContain("Iridium 开发");
    expect(el.querySelector(`button[role="switch"][aria-label="${t("machines.on")}"]`)).toBeNull();
  });
});
