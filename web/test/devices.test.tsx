// DevicesFold: App badge + Ir mark for desktop app logins, remaining days display,
// and admin-only 180-day renewal (with Master protection and unbound exclusion).
import { QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { queryClient } from "../src/api/client";
import type { Devices, Login, Me } from "../src/api/types.gen";
import { DevicesFold } from "../src/devices";
import { setLang, t } from "../src/i18n";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const DAY = 86_400_000;
const now = Date.now();

let currentMe: Me;
let currentDevices: Devices;
let renewed: string[] = [];

const json = (v: unknown) => new Response(JSON.stringify(v), { status: 200, headers: { "content-type": "application/json" } });

const loginOf = (p: Partial<Login>): Login => ({
  app: "n1",
  id: "u1",
  name: "kumo",
  online: true,
  usedToday: 0,
  ...p,
});

beforeEach(() => {
  queryClient.clear();
  localStorage.clear();
  setLang("zh");
  renewed = [];
  currentMe = { id: "n1/u1", name: "kumo", app: "n1", node: "n1", login: "u1", web: true, admin: true, master: true, bash: true, public: true, usedToday: 0 };
  currentDevices = {
    devices: [
      { id: "d-app", platform: "kumodeMac", device: "computer", via: "device", app: true, place: "JP", bound: true, current: true, createdAt: now - 10 * DAY, lastSeenAt: now, expiresAt: now + 170 * DAY },
      { id: "d-exp", platform: "Mac · Safari", device: "computer", via: "passkey", bound: true, expired: true, createdAt: now - 190 * DAY, lastSeenAt: now - 14 * DAY, expiresAt: now - 10 * DAY },
      { id: "d-unbound", platform: "浏览器", device: "computer", via: "issue", bound: false, createdAt: now, lastSeenAt: now, expiresAt: now + 12 * 3600_000 },
    ],
    links: [],
    mayBind: true,
  };
  vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
    const u = String(url);
    if (u.endsWith("/v1/internal/me")) return json(currentMe);
    if (u.endsWith("/devices")) return json(currentDevices);
    const m = /\/devices\/([^/]+)\/renew$/.exec(u);
    if (m && init?.method === "POST") {
      renewed.push(m[1]!);
      const nextExp = Date.now() + 180 * DAY;
      currentDevices = {
        ...currentDevices,
        devices: currentDevices.devices.map((d) => (d.id === m[1] ? { ...d, expired: false, expiresAt: nextExp } : d)),
      };
      return json({ ok: true, expiresAt: nextExp });
    }
    return new Response("{}", { status: 404, headers: { "content-type": "application/json" } });
  });
});

afterEach(() => {
  vi.unstubAllGlobals();
});

async function mount(login: Login) {
  const host = document.createElement("div");
  document.body.appendChild(host);
  const root = createRoot(host);
  await act(async () =>
    root.render(
      <QueryClientProvider client={queryClient}>
        <DevicesFold login={login} />
      </QueryClientProvider>,
    ),
  );
  await vi.waitFor(() => expect(host.textContent).toContain("kumodeMac"));
  return {
    host,
    unmount: () => {
      act(() => root.unmount());
      host.remove();
    },
  };
}

test("marks App devices, shows days remaining, and lets admins renew active and expired devices", async () => {
  const { host, unmount } = await mount(loginOf({ id: "u1", master: true }));
  // App badge appears once (only for d-app) and days remaining is shown.
  expect(host.textContent).toContain(t("devices.app"));
  expect(host.textContent).toContain(t("devices.left", { n: 170 }));
  expect(host.textContent).toContain(t("devices.expired"));
  expect(host.textContent).toContain(t("devices.unbound"));

  // Admin sees renew buttons for d-app and d-exp, NOT for d-unbound.
  const renewBtn = host.querySelector<HTMLButtonElement>(`button[aria-label="${t("devices.renew")}"]`);
  const restoreBtn = host.querySelector<HTMLButtonElement>(`button[aria-label="${t("devices.renewExpired")}"]`);
  expect(renewBtn).not.toBeNull();
  expect(restoreBtn).not.toBeNull();
  expect(host.querySelectorAll(`button[aria-label="${t("devices.renew")}"], button[aria-label="${t("devices.renewExpired")}"]`).length).toBe(2);

  // Clicking renew on d-app calls renewDevice and switches to full-180 disabled state.
  await act(async () => renewBtn!.click());
  expect(renewed).toEqual(["d-app"]);
  await vi.waitFor(() => expect(host.querySelector(`button[aria-label="${t("devices.renewFull")}"]`)?.hasAttribute("disabled")).toBe(true));

  // Clicking renew on expired device restores it.
  await act(async () => restoreBtn!.click());
  expect(renewed).toEqual(["d-app", "d-exp"]);
  unmount();
});

test("hides renew buttons for non-admins and for non-Master admins viewing Master", async () => {
  // Non-admin viewing own devices: no renew button.
  currentMe = { ...currentMe, admin: false, master: false, bash: false };
  const a = await mount(loginOf({ id: "u1" }));
  expect(a.host.querySelector(`button[aria-label="${t("devices.renew")}"]`)).toBeNull();
  expect(a.host.querySelector(`button[aria-label="${t("devices.renewExpired")}"]`)).toBeNull();
  a.unmount();

  // Another admin viewing Master's login: no renew button.
  queryClient.clear();
  currentMe = { ...currentMe, id: "n1/u2", login: "u2", admin: true, master: false, bash: true };
  const b = await mount(loginOf({ id: "u1", master: true }));
  expect(b.host.querySelector(`button[aria-label="${t("devices.renew")}"]`)).toBeNull();
  expect(b.host.querySelector(`button[aria-label="${t("devices.renewExpired")}"]`)).toBeNull();
  b.unmount();
});
