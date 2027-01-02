import { Menu } from "@base-ui/react/menu";
import { SaveCards } from "../src/chat/channel/savecards";
import { Paged } from "../src/chat/channel/pages";
import { profileQ } from "../src/chat/channel/gate";
import { QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { api, queryClient } from "../src/api/client";
import type { Me, MemberCard, Template } from "../src/api/types.gen";
import { PersonCard } from "../src/chat/channel/person";
import { t } from "../src/i18n";
import { accessQ, HostRoster, linkAccessQ } from "../src/machineroster";
import { SettingsWindow } from "../src/manage";
import { RoleBoard } from "../src/roleboard";
import { showRole } from "../src/rolesopen";
import { setCarried } from "../src/store";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const ME: Me = {
  id: "home/k1",
  name: "kumo",
  app: "home",
  node: "home",
  login: "k1",
  web: true,
  master: true,
  admin: true,
  bash: true,
  all: true,
  public: true,
  usedToday: 0,
};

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

test("agent menus offer only savable data and overwrite the matching template by ID", async () => {
  const template = { id: "review", name: "Reviewer", persona: "Check the work" };
  queryClient.setQueryData(["templates", 0, "", ""], [template]);
  queryClient.setQueryData(["appearances", 0, "", ""], []);
  queryClient.setQueryData(profileQ("ch", "one").queryKey, { name: "Mio", persona: " ", face: { from: "model" } });
  queryClient.setQueryData(profileQ("ch", "two").queryKey, { name: "Sora", role: template.name, persona: "Verify", face: { from: "model" } });
  const save = vi.spyOn(api, "newTemplate").mockResolvedValue(template);
  await draw(
    <Menu.Root open>
      <Menu.Portal>
        <Menu.Positioner>
          <Menu.Popup>
            <Paged force>
              <SaveCards session="one" channel="ch" />
              <SaveCards session="two" channel="ch" />
            </Paged>
          </Menu.Popup>
        </Menu.Positioner>
      </Menu.Portal>
    </Menu.Root>,
  );
  const items = () => [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')];
  expect(items().map((x) => x.textContent)).toEqual([t("profile.roleSave")]);
  await act(async () => items()[0]!.click());
  const overwrite = items().find((x) => x.textContent === t("profile.roleOver", { name: template.name }))!;
  await act(async () => overwrite.click());
  expect(save).toHaveBeenCalledWith({ session: "two", over: template.id });
});

test("a newly saved template opened before the list arrives fills its editor", async () => {
  const key = ["templates", 0, "", ""];
  queryClient.setQueryData(key, []);
  queryClient.setQueryData(["appearances", 0, "", ""], []);
  queryClient.setQueryData(["personas"], []);
  showRole("templates:newly-saved");
  const host = await draw(<RoleBoard />);
  const entry = { id: "newly-saved", name: "Reviewer", persona: "Review carefully" };
  await act(async () => {
    queryClient.setQueryData(key, [entry]);
  });
  await vi.waitFor(() => expect(host.querySelector("textarea")?.value).toBe(entry.persona));
  expect(host.querySelector<HTMLInputElement>("label input")?.value).toBe(entry.name);
});

test("editing a migrated appearance leaves its namesake template alone", async () => {
  const template = { id: "same", name: "Review", persona: "Check the work" };
  const appearance = { id: "same", name: "Review", avatar: "/cake.png" };
  queryClient.setQueryData(["templates", 0, "", ""], [template]);
  queryClient.setQueryData(["appearances", 0, "", ""], [appearance]);
  const patch = vi.spyOn(api, "patchAppearance").mockResolvedValue(appearance);
  const edit = vi.spyOn(api, "patchTemplate").mockResolvedValue(template);
  vi.spyOn(api, "appearances").mockResolvedValue([appearance]);
  const el = await draw(<RoleBoard />);
  await act(async () => el.querySelector<HTMLButtonElement>('[data-card-section="appearances"] [data-library-card="same"]')!.click());
  const field = el.querySelector<HTMLInputElement>("input[list]")!;
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(field, " Pictures / Cakes ");
    field.dispatchEvent(new Event("input", { bubbles: true }));
  });
  const save = [...el.querySelectorAll("button")].find((b) => b.textContent === t("manage.save"))!;
  await act(async () => save.click());
  expect(patch).toHaveBeenCalledWith("same", { name: "Review", folder: "Pictures/Cakes" }, undefined);
  expect(edit).not.toHaveBeenCalled();
});

test("RoleBoard readOnly linked node hides create card, shows its card with nothing to change", async () => {
  const sharedRole: Template = {
    id: "r1",
    name: "Reviewer",
    persona: "Keep code minimal.",
    used: 0,
  };
  queryClient.setQueryData(["templates", 0, "peer", ""], [sharedRole]);

  const el = await draw(<RoleBoard node="peer" readOnly />);
  expect(el.textContent).toContain("Reviewer");
  expect(el.textContent).not.toContain(t("role.new"));

  const cardBtn = el.querySelector<HTMLButtonElement>('button[data-library-card="r1"]')!;
  await act(async () => cardBtn.click());

  expect(el.textContent).toContain(t("role.readOnly"));
  expect(el.textContent).toContain("Keep code minimal.");
  expect(el.textContent).not.toContain(t("role.delete"));
  expect(el.querySelector("textarea")?.readOnly).toBe(true);
});

test("PersonCard edits the person's row with the members page's own keys", async () => {
  setCarried("guilds", {
    guilds: [
      { id: 10, name: "Alpha", path: "" },
      { id: 20, name: "Beta", path: "" },
    ],
    folders: [],
  });
  const card: MemberCard = {
    id: "peer/otae",
    kind: "person",
    name: "otae",
    access: { machine: "link:lk1", admin: false, bash: false, all: false, guilds: [10], manage: true },
  };
  queryClient.setQueryData(["card", "peer/otae"], card);
  const roster = { master: "", users: [{ who: "peer/otae", admin: false, bash: false, guilds: [10], harness: ["claude"] }] };
  queryClient.setQueryData(linkAccessQ("lk1").queryKey, roster);
  vi.spyOn(api, "access").mockResolvedValue(roster as never);
  const setAccess = vi.spyOn(api, "setAccess").mockResolvedValue({ who: "peer/otae", admin: false, bash: false });

  const el = await draw(<PersonCard user="peer/otae" name="otae" />);
  expect(el.textContent).toContain("Alpha");
  expect(el.textContent).not.toContain(t("access.user"));
  await act(async () => [...el.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent === t("access.edit"))!.click());
  const chip = (name: string) => [...el.querySelectorAll<HTMLButtonElement>('[role="group"] button')].find((b) => b.textContent === name)!;
  expect(chip("Claude").getAttribute("aria-checked")).toBe("true");
  expect(chip("Alpha").getAttribute("aria-checked")).toBe("true");
  // The rest of the row stays as it was.
  const more = el.querySelector<HTMLButtonElement>(`button[aria-label="${t("members.groups")} ${t("top.more")}"]`)!;
  await act(async () => more.click());
  await act(async () => [...document.querySelectorAll<HTMLButtonElement>('[role="checkbox"]')].find((b) => b.textContent?.trim() === "Beta")!.click());
  expect(setAccess).toHaveBeenLastCalledWith("link:lk1", "peer/otae", { admin: false, all: false, guilds: [10, 20], harness: ["claude"], shareLink: false });
});

test("Settings members' cards apply at once", async () => {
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
  queryClient.setQueryData(accessQ("host").queryKey, { master: "home/k1", users: [] });
  const setAccess = vi.spyOn(api, "setAccess").mockResolvedValue({ who: "peer/rin", admin: true, bash: true, all: true });
  const revokeAccess = vi.spyOn(api, "revokeAccess").mockResolvedValue({ ok: true });

  const el = await draw(<SettingsWindow fullPage tab="members" theme="auto" setTheme={() => {}} />);

  // Expand 本机 inline under 成员: Master crowned and fixed; sora, with no row, starts at every Harness (perms.go hostDefault), 设为管理员 applies at once.
  await act(async () => el.querySelector<HTMLElement>('[data-flip="item:m:local"] [role="button"]')!.click());
  const card = (who: string) => el.querySelector<HTMLElement>(`[data-member="${who}"]`)!;
  await act(async () => card("home/k1").querySelector<HTMLElement>('[role="button"]')!.click());
  expect(card("home/k1").querySelectorAll('[role="switch"]:not([disabled])').length).toBe(0);
  await act(async () => card("home/u1").querySelector<HTMLElement>('[role="button"]')!.click());
  await act(async () =>
    card("home/u1")
      .querySelector<HTMLButtonElement>(`[role="switch"][aria-label="${t("members.manage")}"]`)!
      .click(),
  );
  expect(setAccess).toHaveBeenCalledWith("host", "home/u1", { admin: true, all: false, guilds: [], harness: ["*"], shareLink: true });

  // Collapse/expand Otae Link inline on the same page: one changed has a row of its own, from what 默认配置 (peer/*) gave it, which stays.
  await act(async () => el.querySelector<HTMLElement>('[data-flip="item:m:lk1"] [role="button"]')!.click());
  expect(el.textContent).toContain("otae");
  await act(async () => card("peer/rin").querySelector<HTMLElement>('[role="button"]')!.click());
  await act(async () =>
    card("peer/rin")
      .querySelector<HTMLButtonElement>(`[role="switch"][aria-label="${t("members.manage")}"]`)!
      .click(),
  );
  expect(revokeAccess).not.toHaveBeenCalled();
  expect(setAccess).toHaveBeenLastCalledWith("link:lk1", "peer/rin", { admin: true, all: true, guilds: [], harness: [], shareLink: false });
});

/** The tier key on the row that names who (and says what, if given). */
function keyOf(el: HTMLElement, who: string, says?: string) {
  const row = [...el.querySelectorAll<HTMLElement>('[role="treeitem"]')].find(
    (r) => r.textContent?.includes(who) && (!says || r.querySelector("button")?.textContent === says),
  )!;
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

    // The host roster's member row toggles cleanly.
    const hostRoster = await draw(<HostRoster />);
    await assertToggle(keyOf(hostRoster, "sora", t("access.user")));

    expect(setAccess).not.toHaveBeenCalled();
    expect(revokeAccess).not.toHaveBeenCalled();
    expect(setMaster).not.toHaveBeenCalled();
  });
}
