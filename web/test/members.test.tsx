// 成员与 Bot's cards (src/members.tsx): every chip pressed writes the row at once (kumo #897), 全部
// on as well: one pressed then is all but it.
import { Tooltip } from "@base-ui/react/tooltip";
import { notifyManager, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { api, queryClient } from "../src/api/client";
import type { Login, Me } from "../src/api/types.gen";
import { t } from "../src/i18n";
import { accessQ } from "../src/machineroster";
import { LocalMembers } from "../src/members";
import { setCarried } from "../src/store";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const ME: Me = { id: "home/k1", name: "kumo", app: "home", node: "home", login: "k1", web: true, public: true, admin: true, bash: true, master: true, usedToday: 0 };
const OC: Login = { id: "oc", app: "home", name: "OC", online: true, approvedAt: 1 } as Login;

beforeEach(() => {
  notifyManager.setScheduler(queueMicrotask);
  queryClient.clear();
  queryClient.setQueryData(["me"], ME);
  setCarried("guilds", { guilds: [{ id: 1, name: "proj", path: "/w" }, { id: 2, name: "side", path: "/s" }], folders: [] });
  setCarried("list", [
    { id: "c1", title: "A", agent: "", cwd: "/w", status: "idle", hosted: false, live: false, updatedAt: 1, channel: true, workspace: 1 },
    { id: "c2", title: "B", agent: "", cwd: "/s", status: "idle", hosted: false, live: false, updatedAt: 1, channel: true, workspace: 2 },
  ] as never);
  queryClient.setQueryData(accessQ("host").queryKey, { master: "home/k1", users: [{ who: "home/oc", admin: false, bash: true, all: false, guilds: [1, 2], harness: ["*"] }] });
  vi.stubGlobal("fetch", async () => new Response("{}", { status: 404, headers: { "content-type": "application/json" } }));
});
afterEach(() => {
  notifyManager.setScheduler((cb) => setTimeout(cb, 0));
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  document.body.innerHTML = "";
});

test("a chip pressed writes the row; with 全部 on, all but it", async () => {
  const set = vi.spyOn(api, "setAccess").mockResolvedValue({ who: "home/oc", admin: false, bash: true });
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  await act(async () =>
    root.render(
      <QueryClientProvider client={queryClient}>
        <Tooltip.Provider>
          <LocalMembers logins={[OC]} />
        </Tooltip.Provider>
      </QueryClientProvider>,
    ),
  );
  const card = host.querySelector<HTMLElement>('[data-member="home/oc"]')!;
  await act(async () => card.querySelector<HTMLElement>('[role="button"]')!.click());
  // Bash switch and Bash summary text are completely gone (kumo #897, #930).
  expect(card.textContent).not.toContain("Bash");
  expect(card.querySelector('[role="switch"][aria-label="Bash"]')).toBeNull();

  const chip = (group: string, name: string) => [...card.querySelectorAll<HTMLButtonElement>(`[role="group"][aria-label="${group}"] button`)].find((b) => b.textContent === name)!;
  await act(async () => chip("Harness", "Claude").click());
  expect(set).toHaveBeenLastCalledWith("host", "home/oc", expect.objectContaining({ harness: ["codex", "pi", "dsh", "agy", "opencode"] }));
  const groups = card.querySelectorAll(`[role="group"]`)[1]!.getAttribute("aria-label")!;
  // Each group picked: 全部 lit; unpick one, then 全部 picks every one, and 全部 again clears all.
  expect(chip(groups, t("members.all")).getAttribute("aria-checked")).toBe("true");
  await act(async () => chip(groups, "proj").click());
  expect(set).toHaveBeenLastCalledWith("host", "home/oc", expect.objectContaining({ all: false, guilds: [2] }));
  await act(async () => chip(groups, t("members.all")).click());
  expect(set).toHaveBeenLastCalledWith("host", "home/oc", expect.objectContaining({ all: true, guilds: [] }));
  await act(async () => chip(groups, t("members.all")).click());
  expect(set).toHaveBeenLastCalledWith("host", "home/oc", expect.objectContaining({ all: false, guilds: [] }));
  await act(async () => chip("Harness", t("members.all")).click());
  expect(set).toHaveBeenLastCalledWith("host", "home/oc", expect.objectContaining({ harness: ["*"] }));
  await act(async () => chip("Harness", t("members.all")).click());
  expect(set).toHaveBeenLastCalledWith("host", "home/oc", expect.objectContaining({ harness: [] }));

  // 管理成员 does not force 全部群组 or lock group chips (kumo #930, #935).
  await act(async () => chip(groups, t("members.all")).click());
  await act(async () => chip("Harness", t("members.all")).click());
  const adminCard = host.querySelector<HTMLElement>('[data-member="home/oc"]')!;
  await act(async () => adminCard.querySelector<HTMLButtonElement>(`[role="switch"][aria-label="${t("members.manage")}"]`)!.click());
  expect(set).toHaveBeenLastCalledWith("host", "home/oc", expect.objectContaining({ admin: true, all: true, guilds: [], harness: ["*"] }));
  await act(async () => chip(groups, "proj").click());
  expect(set).toHaveBeenLastCalledWith("host", "home/oc", expect.objectContaining({ admin: true, all: false, guilds: [2] }));

  // Chips have hover classes in both states and flip aria-checked optimistically before the network returns (kumo #950).
  let resolveSlow!: (v: { who: string; admin: boolean; bash: boolean }) => void;
  set.mockImplementationOnce(() => new Promise((r) => (resolveSlow = r)));
  expect(chip(groups, "proj").className).toContain("enabled:hover:bg-(--wash)");
  expect(chip(groups, "side").className).toContain("enabled:hover:bg-fill");
  expect(chip(groups, "proj").getAttribute("aria-checked")).toBe("false");
  await act(async () => chip(groups, "proj").click());
  // Lit immediately while the PUT promise is still pending!
  expect(chip(groups, "proj").getAttribute("aria-checked")).toBe("true");
  await act(async () => resolveSlow({ who: "home/oc", admin: true, bash: true }));
  act(() => root.unmount());
});
