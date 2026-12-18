import { QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { api, queryClient } from "../src/api/client";
import type { Me, MemberCard, Role } from "../src/api/types.gen";
import { PersonCard } from "../src/chat/channel/person";
import { t } from "../src/i18n";
import { HostRoster, linkAccessQ } from "../src/machineroster";
import { SettingsWindow } from "../src/manage";
import { RoleBoard } from "../src/roleboard";
import { showRole } from "../src/rolesopen";
import { setCarried } from "../src/store";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const ME: Me = { id: "home/k1", name: "kumo", app: "home", node: "home", login: "k1", web: true, master: true, admin: true, bash: true, all: true, public: true, usedToday: 0 };

const roots: ReturnType<typeof createRoot>[] = [];
async function draw(node: ReactNode): Promise<HTMLDivElement> {
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  roots.push(root);
  await act(async () => root.render(<QueryClientProvider client={queryClient}>{node}</QueryClientProvider>));
  return host;
}

beforeEach(() => {
  queryClient.clear();
  queryClient.setQueryData(["me"], ME);
  queryClient.setQueryData(["agents"], [{ agent: "claude", name: "Claude", missing: false, modes: [] }]);
  queryClient.setQueryData(["apps"], {
    apps: [{ id: "peer", name: "Otae", type: "iridium", far: true, shares: ["claude"] }],
    logins: [],
    invites: [],
    links: [{ id: "lk1", name: "Otae", app: "peer", url: "https://otae.example", all: true }],
  });
  queryClient.setQueryData(["workspaces"], []);
  showRole("");
});

afterEach(() => {
  vi.restoreAllMocks();
  for (const r of roots.splice(0)) act(() => r.unmount());
  document.body.innerHTML = "";
});

test("RoleBoard readOnly linked node hides create card, shows read-only detail, and uses no middle dots", async () => {
  const sharedRole: Role = {
    id: "r1",
    name: "Reviewer",
    agent: "claude",
    model: "claude-opus-4-7",
    effort: "high",
    persona: "Keep code minimal.",
    used: 0,
  };
  queryClient.setQueryData(["roles", 0, "at", "peer"], [sharedRole]);
  queryClient.setQueryData(["choices", "claude", "n:peer"], { models: [{ value: "claude-opus-4-7", name: "Opus 4.7", efforts: ["low", "medium", "high"] }], default: "claude-opus-4-7" });

  const el = await draw(<RoleBoard node="peer" readOnly offeredAgents={["claude"]} />);
  expect(el.textContent).toContain("Reviewer");
  expect(el.textContent).not.toContain(t("role.new"));
  expect(el.textContent).not.toContain("·");

  const cardBtn = el.querySelector<HTMLButtonElement>('button[aria-label="Claude · Reviewer"]')!;
  await act(async () => cardBtn.click());

  expect(el.textContent).toContain(t("role.readOnly"));
  expect(el.textContent).toContain("Keep code minimal.");
  expect(el.textContent).not.toContain(t("role.delete"));
  expect(el.querySelector("input, textarea")).toBeNull();
});

test("PersonCard uses shared AccessMenu for immediate apply and revokes when last guild is cleared", async () => {
  queryClient.setQueryData(["workspaces"], [{ id: 10, name: "Alpha", path: "" }, { id: 20, name: "Beta", path: "" }]);
  const card: MemberCard = {
    id: "peer/otae",
    kind: "person",
    name: "otae",
    access: { machine: "link:lk1", admin: false, bash: false, all: false, guilds: [10], manage: true },
  };
  queryClient.setQueryData(["card", "peer/otae"], card);
  const setAccess = vi.spyOn(api, "setAccess").mockResolvedValue({ who: "peer/otae", admin: true, bash: true, all: true });
  const revokeAccess = vi.spyOn(api, "revokeAccess").mockResolvedValue({ ok: true });

  const el = await draw(<PersonCard user="peer/otae" name="otae" />);
  expect(el.textContent).toContain(t("access.tier"));
  expect(el.textContent).toContain(`${t("access.user")} 1`);
  expect(el.textContent).toContain(t("access.caps"));
  expect(el.textContent).not.toContain("·");

  // Open AccessMenu -> User[Guild] -> uncheck last guild -> revokes access.
  const editTrigger = [...el.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.includes(t("access.tier")))!;
  await act(async () => editTrigger.click());
  const guildsItem = [...el.querySelectorAll<HTMLButtonElement>('button[role="menuitemradio"]')].find((b) => b.textContent?.includes(t("access.groupsOnly")))!;
  await act(async () => guildsItem.click());
  const alphaBox = [...el.querySelectorAll<HTMLButtonElement>('button[role="checkbox"]')].find((b) => b.textContent?.includes("Alpha"))!;
  await act(async () => alphaBox.click());
  expect(revokeAccess).toHaveBeenCalledWith("link:lk1", "peer/otae");

  // Reopen AccessMenu and pick Admin directly.
  const editTrigger2 = [...el.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.includes(t("access.tier")))!;
  await act(async () => editTrigger2.click());
  const adminItem = [...el.querySelectorAll<HTMLButtonElement>('button[role="menuitemradio"]')].find((b) => b.textContent?.includes(t("access.admin")))!;
  await act(async () => adminItem.click());
  expect(setAccess).toHaveBeenCalledWith("link:lk1", "peer/otae", { admin: true, bash: true, all: true });
});

test("Settings members' cards apply at once, and LoginDetail's tier menu never transfers host ownership", async () => {
  queryClient.setQueryData(["me"], { ...ME, local: true, login: undefined });
  queryClient.setQueryData(["apps"], {
    apps: [{ id: "peer", name: "Otae", type: "iridium", far: true, shares: ["claude"] }],
    logins: [
      { id: "k1", app: "home", name: "kumo", master: true, admin: true, bash: true, all: true, online: true, approvedAt: 1 },
      { id: "u1", app: "home", name: "sora", admin: false, bash: false, all: true, online: true, approvedAt: 1 },
      { id: "otae", app: "peer", name: "otae", online: true, approvedAt: 1 },
      { id: "rin", app: "peer", name: "rin", online: false, approvedAt: 1 },
    ],
    invites: [],
    links: [{ id: "lk1", name: "Otae", app: "peer", url: "https://otae.example", on: true, connected: true, all: true, offered: [{ agent: "claude" }] }],
  });
  queryClient.setQueryData(linkAccessQ("lk1").queryKey, {
    master: "",
    users: [
      { who: "peer/*", admin: false, bash: false, all: true },
      { who: "peer/otae", admin: true, bash: false, all: true },
    ],
  });
  const setAccess = vi.spyOn(api, "setAccess").mockResolvedValue({ who: "peer/rin", admin: true, bash: true, all: true });
  const setMaster = vi.spyOn(api, "setMaster").mockResolvedValue({ ok: true });

  const el = await draw(<SettingsWindow fullPage tab="members" theme="auto" setTheme={() => {}} />);

  // 本机: a card a member (members.tsx); the Master's crowned and fixed; another's 管理成员 applies at once.
  const card = (who: string) => el.querySelector<HTMLElement>(`[data-member="${who}"]`)!;
  expect(card("home/k1").querySelectorAll('[role="switch"]:not([disabled])').length).toBe(0);
  await act(async () => card("home/u1").querySelector<HTMLElement>('[role="button"]')!.click());
  await act(async () => card("home/u1").querySelector<HTMLButtonElement>(`[role="switch"][aria-label="${t("members.manage")}"]`)!.click());
  expect(setAccess).toHaveBeenCalledWith("host", "home/u1", { admin: true, bash: true, all: true, guilds: [], harness: ["*"], shareLink: false });

  // The Otae Link's page: its 全部账号 first; rin, with no row, has the default; a group taken from it is its own row.
  const otaeNav = el.querySelector<HTMLElement>('[data-flip="settings:m:lk1"]')!;
  await act(async () => otaeNav.click());
  expect(el.textContent).toContain(t("members.everyone", { node: "Otae" }));
  expect(el.textContent).toContain("otae");
  expect(card("peer/rin").textContent).toContain(t("members.default"));
  expect(el.textContent).not.toContain("·");
  await act(async () => card("peer/rin").querySelector<HTMLElement>('[role="button"]')!.click());
  await act(async () => card("peer/rin").querySelector<HTMLButtonElement>(`[role="switch"][aria-label="${t("members.manage")}"]`)!.click());
  expect(setAccess).toHaveBeenCalledWith("link:lk1", "peer/rin", { admin: true, bash: true, all: true, guilds: [], harness: ["*"], shareLink: false });

  // Switch back to 本机 and open sora's LoginDetail (its card's 账号详情), where ownership is also outside the tier menu.
  await act(async () => el.querySelector<HTMLElement>('[data-flip="settings:m:local"]')!.click());
  const soraCard = el.querySelector<HTMLElement>('[data-member="home/u1"]')!;
  if (soraCard.querySelector('[aria-expanded="false"]')) await act(async () => soraCard.querySelector<HTMLElement>('[role="button"]')!.click());
  const soraRow = [...soraCard.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.includes(t("members.detail")))!;
  await act(async () => soraRow.click());

  const detailTierBtn = [...el.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.includes(t("access.tier")) && b.textContent?.includes(t("access.user")))!;
  await act(async () => detailTierBtn.click());
  const tiers = [...document.body.querySelectorAll<HTMLButtonElement>('button[role="menuitemradio"]')];
  expect(tiers.some((b) => b.textContent?.includes(t("access.admin")))).toBe(true);
  expect(tiers.some((b) => b.textContent?.includes(t("access.owner")))).toBe(false);
  expect(setMaster).not.toHaveBeenCalled();
});

/** The tier key on the row that names who (and says what, if given). */
function keyOf(el: HTMLElement, who: string, says?: string) {
  const row = [...el.querySelectorAll<HTMLElement>('[role="treeitem"]')].find((r) => r.textContent?.includes(who) && (!says || r.querySelector("button")?.textContent === says))!;
  return row.querySelector<HTMLButtonElement>("button")!;
}

async function pressTrigger(el: HTMLElement, pointerType: "mouse" | "touch") {
  await act(async () => {
    el.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, cancelable: true, pointerType, button: 0, isPrimary: true }));
    el.dispatchEvent(new MouseEvent("mousedown", { bubbles: true, cancelable: true, button: 0 }));
    el.dispatchEvent(new PointerEvent("pointerup", { bubbles: true, cancelable: true, pointerType, button: 0, isPrimary: true }));
    el.dispatchEvent(new MouseEvent("mouseup", { bubbles: true, cancelable: true, button: 0 }));
    el.click();
  });
}

for (const pointerType of ["mouse", "touch"] as const) {
  test(`AccessPopover closes cleanly on second ${pointerType} press without reopening or writing across all triggers`, async () => {
    queryClient.setQueryData(["me"], { ...ME, local: true, login: undefined });
    queryClient.setQueryData(["workspaces"], [{ id: 10, name: "Alpha", path: "" }]);
    setCarried("guilds", { guilds: [{ id: 10, name: "Alpha", path: "" }], folders: [] });
    queryClient.setQueryData(["apps"], {
      apps: [{ id: "peer", name: "Otae", type: "iridium", far: true, shares: ["claude"] }],
      logins: [
        { id: "k1", app: "home", name: "kumo", master: true, admin: true, bash: true, all: true, online: true, approvedAt: 1 },
        { id: "u1", app: "home", name: "sora", admin: false, bash: false, all: true, online: true, approvedAt: 1 },
        { id: "otae", app: "peer", name: "otae", online: true, approvedAt: 1 },
        { id: "rin", app: "peer", name: "rin", online: false, approvedAt: 1 },
      ],
      invites: [],
      links: [{ id: "lk1", name: "Otae", app: "peer", url: "https://otae.example", on: true, connected: true, all: true, offered: [{ agent: "claude" }] }],
    });
    queryClient.setQueryData(linkAccessQ("lk1").queryKey, {
      master: "",
      users: [
        { who: "peer/*", admin: false, bash: false, all: true },
        { who: "peer/otae", admin: true, bash: false, all: true },
      ],
    });
    const setAccess = vi.spyOn(api, "setAccess").mockResolvedValue({ who: "peer/rin", admin: true, bash: false, all: true });
    const revokeAccess = vi.spyOn(api, "revokeAccess").mockResolvedValue({ ok: true });
    const setMaster = vi.spyOn(api, "setMaster").mockResolvedValue({ ok: true });

    const menuOpen = () => !!document.body.querySelector('[role="menu"]');
    const assertToggle = async (trigger: HTMLElement) => {
      expect(menuOpen()).toBe(false);
      await pressTrigger(trigger, pointerType);
      expect(menuOpen()).toBe(true);
      await pressTrigger(trigger, pointerType);
      expect(menuOpen()).toBe(false);
    };

    const el = await draw(<SettingsWindow fullPage tab="members" theme="auto" setTheme={() => {}} />);

    // 3. LoginDetail's LoginAccess Field (from sora's card, 账号详情) toggles cleanly.
    const soraCard = el.querySelector<HTMLElement>('[data-member="home/u1"]')!;
    await act(async () => soraCard.querySelector<HTMLElement>('[role="button"]')!.click());
    const soraRow = [...soraCard.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.includes(t("members.detail")))!;
    await act(async () => soraRow.click());
    const detailTierBtn = [...el.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.includes(t("access.tier")) && b.textContent?.includes(t("access.user")))!;
    await assertToggle(detailTierBtn);

    // 4. The host roster's member row toggles cleanly.
    const hostRoster = await draw(<HostRoster />);
    await assertToggle(keyOf(hostRoster, "sora", t("access.user")));

    expect(setAccess).not.toHaveBeenCalled();
    expect(revokeAccess).not.toHaveBeenCalled();
    expect(setMaster).not.toHaveBeenCalled();
  });
}
