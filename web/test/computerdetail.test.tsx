// A computer's page in 设置 (manage.tsx ComputerDetail): its owner, and who manages, change its
// face, its command lines and its folders by pressing them, connected now or not; anyone else reads
// them as text (kumo, 2026-12-08: one's own computer drawn as text, nothing to press).
import { Dialog } from "@base-ui/react/dialog";
import { Tooltip } from "@base-ui/react/tooltip";
import { QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { api, queryClient } from "../src/api/client";
import type { App, Computer, Login, Me } from "../src/api/types.gen";
import { t } from "../src/i18n";
import { ComputerDetail, SettingsWindow } from "../src/manage";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// kumo-test, a guest here (who manages nothing), owner of the Mac; and another guest, not.
const OWNER: Me = { id: "home/k1", name: "kumo-test", app: "home", node: "home", login: "k1", web: true, admin: false, bash: false, public: true, usedToday: 0 };
const OTHER: Me = { ...OWNER, id: "home/k2", name: "other", login: "k2" };
const ADMIN: Me = { ...OWNER, id: "home/k3", name: "admin", login: "k3", admin: true, bash: true };
// Each as a login of this node in GET internal/apps (Login.id: its login ID).
const loginOf = (m: Me): Login => ({ app: m.app, id: m.login!, name: m.name, online: true, usedToday: 0 });
const MAC_M: Computer = { os: "darwin", arch: "arm64", home: "/Users/kumo", sep: "/", agents: [], seenAt: 1, shell: true, grant: true };
// Away now: what is pressed is told it is not connected, the keys there all the same.
const MAC: App = { id: "mac", name: "kumodeMacBoo", type: "computer", online: false, owner: { id: "k1", name: "kumo-test" }, computer: MAC_M } as App;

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
const as = (me: Me) => queryClient.setQueryData(["me"], me);
const shellSwitch = (el: HTMLElement) => el.querySelector<HTMLButtonElement>(`button[role="switch"][aria-label="${t("apps.shell")}"]`);
const foldersLine = (el: HTMLElement) => [...el.querySelectorAll<HTMLButtonElement>("button[aria-expanded]")].find((b) => b.textContent?.startsWith(t("manage.folders")));
// 共享给: the settings' picker's line (guest.tsx GrantPicker), its rows in the page's portal.
const sharedLine = (el: HTMLElement) => [...el.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.startsWith(t("share.with")));
const keyOf = (el: HTMLElement, words: string) => [...el.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.trim() === words);
const faceKey = (el: HTMLElement) => el.querySelector<HTMLButtonElement>(`button[aria-label="${t("term.avatar")}"]`);
const deleteKey = (el: HTMLElement) => [...el.querySelectorAll("button")].find((b) => b.textContent?.includes(t("apps.deleteComputer")));

beforeEach(() => {
  queryClient.clear();
  localStorage.clear();
  queryClient.setQueryData(["apps"], { apps: [MAC], logins: [], invites: [] });
  vi.stubGlobal("fetch", async () => new Response("{}", { status: 404, headers: { "content-type": "application/json" } }));
});
afterEach(() => {
  for (const r of roots.splice(0)) act(() => r.unmount());
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  document.body.innerHTML = "";
});

describe("a computer's page", () => {
  test("its owner: its face, command lines and folders are keys, away or not", async () => {
    as(OWNER);
    const el = await draw(<ComputerDetail a={MAC} />);
    expect(faceKey(el)).toBeTruthy();
    expect(shellSwitch(el)?.getAttribute("aria-checked")).toBe("true");
    expect(foldersLine(el)?.textContent).toContain(t("grant.allFolders"));
    expect(deleteKey(el)).toBeTruthy();
  });

  test("the owner can transfer or release a computer through a single owner row", async () => {
    as(OWNER);
    queryClient.setQueryData(["apps"], { apps: [MAC], logins: [loginOf(OWNER), loginOf(OTHER)], invites: [] });
    const set = vi.spyOn(api, "setMaster").mockResolvedValue({ ok: true });
    const el = await draw(<ComputerDetail a={MAC} />);
    const owner = [...el.querySelectorAll("button")].filter((b) => b.textContent?.startsWith(t("manage.owner")));
    expect(owner).toHaveLength(1);
    expect(keyOf(el, t("apps.notMine"))).toBeTruthy();
    await act(async () => owner[0]!.click());
    await act(async () => el.querySelector<HTMLButtonElement>(`button[aria-label="${t("machines.login")}"]`)!.click());
    await act(async () => keyOf(document.body, OTHER.name)!.click());
    const transfer = el.querySelector<HTMLButtonElement>(`button[aria-label="${t("access.master")}"]`)!;
    await act(async () => transfer.click());
    expect(set).not.toHaveBeenCalled();
    await act(async () => transfer.click());
    expect(set).toHaveBeenCalledExactlyOnceWith(MAC.id, OTHER.id);
  });

  test("a connection admin can remove the connection but cannot open folders, grant a shell or share it", async () => {
    as(ADMIN);
    const el = await draw(<ComputerDetail a={MAC} />);
    expect(deleteKey(el)).toBeTruthy();
    expect(shellSwitch(el)).toBeNull();
    expect(foldersLine(el)).toBeUndefined();
    expect(sharedLine(el)).toBeUndefined();
  });

  test("anyone else: text, nothing to press", async () => {
    as(OTHER);
    const shared = { ...MAC, users: [OTHER.login!] };
    queryClient.setQueryData(["apps"], { apps: [shared], logins: [loginOf(OTHER)], invites: [] });
    const el = await draw(<ComputerDetail a={shared} />);
    expect(sharedLine(el)).toBeUndefined();
    expect(el.textContent).toContain(OTHER.name);
    expect(faceKey(el)).toBeNull();
    expect(shellSwitch(el)).toBeNull();
    expect(foldersLine(el)).toBeUndefined();
    expect(deleteKey(el)).toBeUndefined();
    expect(el.textContent).toContain(t("manage.on"));
    expect(el.textContent).toContain(t("grant.allFolders"));
  });

  test("its owner, a guest: 电脑 in 设置, shared there with the logins it sees", async () => {
    as(OWNER);
    // One shared with that the guest does not see stays shared.
    const hidden = "outside-channel";
    const unrelated = { ...MAC, id: "unrelated", owner: { id: "elsewhere", name: "someone else" } };
    queryClient.setQueryData(["apps"], { apps: [{ ...MAC, users: [hidden] }, unrelated], logins: [loginOf(OWNER), loginOf(OTHER), { ...loginOf(ADMIN), app: "another-app" }], invites: [] });
    const share = vi.spyOn(api, "setAccess").mockResolvedValue({ who: OTHER.id, admin: false, bash: true });
    const el = await draw(<Dialog.Root open><SettingsWindow tab="computers" theme="auto" setTheme={() => {}} /></Dialog.Root>);
    const row = el.querySelector<HTMLElement>(`[aria-label="${MAC.name} · ${t("machines.private")}"]`)!;
    expect(row.matches('[aria-current="true"],[aria-selected="true"]')).toBe(true);
    expect(el.querySelectorAll(`[aria-label="${MAC.name} · ${t("machines.private")}"]`)).toHaveLength(1);
    expect(el.querySelector(`[aria-label="${t("nav.back")}"]`)).toBeNull();
    await act(async () => sharedLine(el)!.click());
    const rows = [...document.body.querySelectorAll<HTMLButtonElement>('[role="group"] button[role="checkbox"]')];
    expect(rows.length).toBe(1);
    expect(rows[0].textContent).toContain(OTHER.name);
    expect(document.body.textContent).not.toContain(hidden);
    await act(async () => rows[0].click());
    await act(async () => keyOf(document.body, t("guest.pick"))!.click());
    expect(share).toHaveBeenCalledExactlyOnceWith("mac", OTHER.id, { bash: true });
  });

  test("an incoming Link's Master edits its roster independently of a computer with the same name", async () => {
    as(OWNER);
    const incoming: App = {
      id: "east",
      name: MAC.name,
      type: "iridium",
      online: true,
      usedToday: 0,
      linkGrant: { admin: true, bash: true },
      received: { on: true, master: OWNER.id, users: [], offered: [], all: true, groups: [] },
    };
    queryClient.setQueryData(["apps"], { apps: [MAC, incoming], logins: [loginOf(OWNER), loginOf(OTHER)], invites: [] });
    const grant = vi.spyOn(api, "setAccess").mockResolvedValue({ who: OTHER.id, admin: false, bash: true });
    const el = await draw(
      <Dialog.Root open>
        <SettingsWindow tab="machines" theme="auto" setTheme={() => {}} />
      </Dialog.Root>,
    );
    const group = el.querySelector(`section[aria-label="${t("machines.title")}"]`)!;
    const rows = [...group.querySelectorAll<HTMLElement>("[aria-label]")].filter((r) => r.getAttribute("aria-label")?.startsWith(MAC.name));
    expect(rows).toHaveLength(2);
    const peer = rows.find((r) => r.getAttribute("aria-label")?.includes(t("machines.in")))!;
    await act(async () => peer.click());
    expect(peer.matches('[aria-current="true"],[aria-selected="true"]')).toBe(true);
    expect(el.querySelector(`[aria-label="${t("nav.back")}"]`)).toBeNull();
    const pick = el.querySelector<HTMLButtonElement>(`button[aria-label="${t("machines.addUser")}"]`)!;
    await act(async () => pick.click());
    await act(async () => keyOf(document.body, OTHER.name)!.click());
    await act(async () => el.querySelector<HTMLElement>(`[role="switch"][aria-label="${t("access.bash")}"]`)!.click());
    await act(async () => keyOf(el, t("manage.save"))!.click());
    expect(grant).toHaveBeenCalledExactlyOnceWith("east/link", OTHER.id, expect.objectContaining({ bash: true }));
  });

  test("its folders: one taken off (not its last), or all of them again", async () => {
    as(OWNER);
    const grant = vi.spyOn(api, "grantMachine").mockResolvedValue(MAC_M);
    const two = { ...MAC, computer: { ...MAC_M, roots: ["/Users/kumo/a", "/Users/kumo/b"] } } as App;
    queryClient.setQueryData(["apps"], { apps: [two], logins: [], invites: [] });
    const el = await draw(<ComputerDetail a={two} />);
    await act(async () => foldersLine(el)!.click());
    const offs = el.querySelectorAll<HTMLButtonElement>(`button[aria-label="${t("grant.takeOff")}"]`);
    expect(offs.length).toBe(2);
    await act(async () => offs[1].click());
    expect(grant).toHaveBeenLastCalledWith("mac", { roots: ["/Users/kumo/a"], only: true });
    const all = [...el.querySelectorAll<HTMLElement>("[role=treeitem]")].find((b) => b.textContent === t("grant.allFolders"));
    expect(all).toBeTruthy();
    await act(async () => all!.click());
    expect(grant).toHaveBeenLastCalledWith("mac", { roots: [], only: true });
  });
});
