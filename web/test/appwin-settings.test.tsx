// Desktop settings live in the local console. The server page offers downloads in browsers
// and an upgrade path to desktop clients that still send the old settings request.
import { Tooltip } from "@base-ui/react/tooltip";
import { QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { INSTALL_PS1, INSTALL_SH, RELEASES_URL } from "../src/appdownload";
import { api, queryClient } from "../src/api/client";
import type { Me } from "../src/api/types.gen";
import type { ConsoleState } from "../src/appwin/console";
import { HomeRoot } from "../src/appwin/main";
import { setLang, t } from "../src/i18n";
import { SettingsWindow } from "../src/manage";
import { go, route, useRoute } from "../src/route";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const origMatchMedia = window.matchMedia;
const LOCAL_ME: Me = {
  id: "home/o1",
  name: "kumo",
  app: "home",
  node: "home",
  login: "o1",
  local: true,
  public: false,
  admin: true,
  bash: true,
  usedToday: 0,
};

function installMatchMedia(wide = true) {
  window.matchMedia = vi.fn().mockImplementation((q: string) => ({
    matches: q.includes("max-width") ? !wide : wide,
    media: q,
    addEventListener: () => {},
    removeEventListener: () => {},
  })) as unknown as typeof window.matchMedia;
}

const tell = (detail: unknown) => window.dispatchEvent(new CustomEvent("ir-app", { detail }));

function sampleConsoleState(overrides?: Partial<ConsoleState>): ConsoleState {
  return {
    host: "workstation",
    version: "v0.3.2",
    os: "darwin",
    theme: "light",
    lang: "zh",
    mod: {
      shell: { on: true, exec: true, allRoots: false, roots: ["/data/repo"] },
      icu: { on: true, tccOk: true },
      agent: { on: true, picked: ["claude", "codex"], activeTurns: 0 },
      web: { on: true, addr: "127.0.0.1:7810", publicOn: false },
    },
    agents: [
      { id: "claude", name: "Claude", color: "#d97757", ready: true },
      { id: "codex", name: "Codex", color: "#10a37f", ready: true },
    ],
    peers: [
      {
        url: "https://beta.example",
        name: "Beta",
        title: "Beta",
        host: "beta.example",
        rtt: 42,
        online: true,
        loggedIn: true,
        userName: "kumo",
        computer: "workstation",
        nameNote: "",
        alwaysAllow: false,
        roots: ["/data/repo"],
        approvalReminder: "popup",
        mentionReminder: "notification",
        shell: true,
        exec: true,
        icu: true,
        agent: false,
      },
    ],
    prefs: {
      theme: "light",
      fun: false,
      lang: "zh",
      tint: "ink",
      railTint: "wave",
      faceRim: "",
      zoom: 1,
      railAt: "left",
      railTilt: "right",
      dnd: false,
      hideDock: false,
      menuBarIcon: true,
      menuBarBadge: "number",
      shortcuts: { previous: "Ctrl+Shift+Tab", next: "Ctrl+Tab", digits: "primary" },
      update: { canRestart: true, beta: false },
    },
    ...overrides,
  };
}

beforeEach(() => {
  setLang("zh");
  installMatchMedia(true);
  queryClient.clear();
  queryClient.setQueryData(["me"], LOCAL_ME);
  queryClient.setQueryData(["apps"], { apps: [], logins: [], invites: [], links: [] });
  queryClient.setQueryData(["agents"], []);
  queryClient.setQueryData(["settings"], {});
  queryClient.setQueryData(["update"], { available: false });
  vi.spyOn(api, "apps").mockResolvedValue({ apps: [], logins: [], invites: [], links: [] });
  vi.spyOn(api, "agents").mockResolvedValue([]);
  vi.spyOn(api, "settings").mockResolvedValue({} as never);
  vi.spyOn(api, "update").mockResolvedValue({ available: false } as never);
  vi.spyOn(api, "roles").mockResolvedValue([]);
  go({ name: "home" }, true);
});

afterEach(() => {
  window.matchMedia = origMatchMedia;
  delete (window as unknown as { _wails?: unknown })._wails;
  window.location.hash = "";
  document.body.innerHTML = "";
  vi.restoreAllMocks();
});

describe("local #console + #prefs & web Settings desktop injection removal", () => {
  test("local #console opens per-server detail via focusServer and dispatches server actions", async () => {
    const calls: string[] = [];
    (window as unknown as { _wails: { invoke: (m: string) => void } })._wails = {
      invoke: (m) => {
        calls.push(m);
        if (m === "ir:hello") {
          tell({ view: "console", console: sampleConsoleState(), focusServer: "https://beta.example" });
        }
      },
    };
    window.history.replaceState(null, "", "#add");

    const host = document.createElement("div");
    document.body.append(host);
    const root = createRoot(host);
    await act(async () => root.render(<HomeRoot />));

    expect(window.location.hash).toBe("#console");
    // Console header & capsule rendered
    expect(host.textContent).toContain("workstation");
    expect(host.textContent).toContain("终端与文件");
    expect(host.textContent).toContain("Computer Use");
    expect(host.textContent).toContain("Agent 驱动");
    expect(host.textContent).toContain("网页服务");
    expect(host.textContent).toContain("应用偏好");

    // Per-server detail PopSurface opened immediately by focusServer (in portal on document.body)
    expect(document.body.textContent).toContain("beta.example");
    expect(document.body.textContent).toContain("/data/repo");
    expect(document.body.textContent).toContain("提醒方式");
    expect(document.body.textContent).toContain("登录账号");

    const addFolder = Array.from(document.body.querySelectorAll("button")).find((b) =>
      b.textContent?.includes("添加文件夹"),
    )!;
    expect(addFolder).toBeTruthy();
    await act(async () => addFolder.click());
    expect(calls).toContain("ir:pickroot:https://beta.example");

    const allowAll = Array.from(document.body.querySelectorAll("button")).find((b) =>
      b.textContent?.includes("开放全部文件夹"),
    )!;
    expect(allowAll).toBeTruthy();
    await act(async () => allowAll.click());
    expect(calls).toContain('ir:set:{"url":"https://beta.example","all":true}');

    // Clicking the peer chevron trigger closes the open popover instead of reopening it.
    const peerButton = () => host.querySelector<HTMLButtonElement>('button[aria-label="服务器详情"]')!;
    const peerChevron = peerButton();
    expect(peerChevron).toBeTruthy();
    expect(peerChevron.getAttribute("aria-expanded")).toBe("true");
    await act(async () => {
      peerChevron.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, button: 0 }));
      peerChevron.click();
    });
    expect(peerChevron.getAttribute("aria-expanded")).toBe("false");

    // A consumed focus request must not reopen the dismissed detail when the console remounts.
    const prefs = Array.from(host.querySelectorAll("button")).find((b) => b.textContent?.includes("应用偏好"))!;
    await act(async () => prefs.click());
    const back = Array.from(host.querySelectorAll("button")).find((b) => b.textContent?.includes("本机控制台"))!;
    await act(async () => back.click());
    const returnedPeer = peerButton();
    expect(returnedPeer.getAttribute("aria-expanded")).toBe("false");

    // Reopen peer detail, then verify two-step server removal
    await act(async () => {
      returnedPeer.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, button: 0 }));
      returnedPeer.click();
    });
    expect(returnedPeer.getAttribute("aria-expanded")).toBe("true");
    const rmBtn = Array.from(document.body.querySelectorAll("button")).find((b) =>
      b.textContent?.includes("移除服务器"),
    )!;
    const beforeRm = calls.length;
    await act(async () => rmBtn.click());
    expect(calls.slice(beforeRm)).toEqual([]);
    await act(async () => rmBtn.click());
    expect(calls.slice(beforeRm)).toContain("ir:remove:https://beta.example");

    // Top bar DND quick toggle dispatches ir:dnd:on
    const dndBtn = host.querySelector<HTMLButtonElement>('button[aria-label="勿扰模式"]')!;
    expect(dndBtn).toBeTruthy();
    await act(async () => dndBtn.click());
    expect(calls).toContain("ir:dnd:on");

    // Clicking a capsule chevron trigger opens then cleanly closes its popover.
    const shellTrigger = Array.from(host.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.includes("1 处") && b.hasAttribute("aria-expanded"),
    )!;
    expect(shellTrigger).toBeTruthy();
    await act(async () => {
      shellTrigger.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, button: 0 }));
      shellTrigger.click();
    });
    expect(shellTrigger.getAttribute("aria-expanded")).toBe("true");
    await act(async () => {
      shellTrigger.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, button: 0 }));
      shellTrigger.click();
    });
    expect(shellTrigger.getAttribute("aria-expanded")).toBe("false");

    await act(async () => root.unmount());
  });

  test("local #console switches 0ms to #prefs and covers appearance, system/updates, and shortcuts", async () => {
    const calls: string[] = [];
    (window as unknown as { _wails: { invoke: (m: string) => void } })._wails = {
      invoke: (m) => calls.push(m),
    };
    window.location.hash = "#console";

    const host = document.createElement("div");
    document.body.append(host);
    const root = createRoot(host);
    await act(async () => root.render(<HomeRoot />));
    await act(async () => {
      tell({ view: "console", console: sampleConsoleState() });
    });

    const prefsBtn = Array.from(host.querySelectorAll("button")).find((b) => b.textContent?.includes("应用偏好"))!;
    expect(prefsBtn).toBeTruthy();
    await act(async () => prefsBtn.click());

    expect(window.location.hash).toBe("#prefs");
    await act(async () => root.render(<HomeRoot key="reload" />));
    expect(calls.at(-1)).toBe("ir:console:hello");
    await act(async () => tell({ console: sampleConsoleState() }));

    // Three flat sections in #prefs
    expect(host.textContent).toContain("外观与窗口栏");
    expect(host.textContent).toContain("系统栏、勿扰与更新");
    expect(host.textContent).toContain("快捷键");
    expect(host.textContent).toContain("隐藏程序坞图标");

    // Zoom in -> ir:zoom:in
    const zoomIn = host.querySelector<HTMLButtonElement>('button[aria-label="放大"]')!;
    await act(async () => zoomIn.click());
    expect(calls).toContain("ir:zoom:in");

    // Beta toggle -> ir:beta:on
    const betaSwitch = host.querySelector<HTMLButtonElement>('button[aria-label="Beta 更新"]')!;
    await act(async () => betaSwitch.click());
    expect(calls).toContain("ir:beta:on");

    // Plain restart requires two presses
    const restart = Array.from(host.querySelectorAll("button")).find((b) => b.textContent === "重启应用")!;
    const beforeRestart = calls.length;
    await act(async () => restart.click());
    expect(calls.slice(beforeRestart)).toEqual([]);
    await act(async () => restart.click());
    expect(calls.slice(beforeRestart)).toEqual(["ir:restart"]);

    // Ready update button dispatches ir:update:restart
    const withUpdate = sampleConsoleState();
    withUpdate.prefs!.update = { available: "b.1234567", canRestart: true, beta: false };
    await act(async () => tell({ console: withUpdate }));
    const apply = Array.from(host.querySelectorAll("button")).find((b) => b.textContent === "更新并重启")!;
    await act(async () => apply.click());
    expect(calls.at(-1)).toBe("ir:update:restart");

    // Shortcut conflict error alert
    await act(async () => tell({ shortcutError: true }));
    expect(host.querySelector('[role="alert"]')?.textContent).toContain("快捷键");

    // Back button returns 0ms to #console
    const backBtn = Array.from(host.querySelectorAll("button")).find((b) => b.textContent?.includes("本机控制台"))!;
    await act(async () => backBtn.click());
    expect(window.location.hash).toBe("#console");
    expect(host.textContent).toContain("终端与文件");

    await act(async () => root.unmount());
  });

  test("SettingsWindow keeps App Download page outside desktop app (!appState)", async () => {
    const host = document.createElement("div");
    document.body.append(host);
    const root = createRoot(host);
    await act(async () =>
      root.render(
        <QueryClientProvider client={queryClient}>
          <Tooltip.Provider>
            <SettingsWindow fullPage tab="app" theme="light" setTheme={() => {}} onClose={() => {}} />
          </Tooltip.Provider>
        </QueryClientProvider>,
      ),
    );

    expect(host.querySelector('[data-flip="settings:app"]')).not.toBeNull();
    expect(host.textContent).toContain(t("app.settings"));
    expect(host.textContent).toContain(t("app.notInApp"));

    const releasesLink = host.querySelector<HTMLAnchorElement>(`a[href="${RELEASES_URL}"]`);
    expect(releasesLink).not.toBeNull();
    expect(releasesLink!.target).toBe("_blank");

    expect(host.textContent).toContain(`curl -fsSL ${INSTALL_SH} | sh`);
    expect(host.querySelector(`a[href="${INSTALL_SH}"]`)).not.toBeNull();

    const winBtn = Array.from(host.querySelectorAll<HTMLButtonElement>("button")).find((b) => b.textContent === "Windows")!;
    await act(async () => winBtn.click());
    expect(host.textContent).toContain(`irm ${INSTALL_PS1} | iex`);
    expect(host.querySelector(`a[href="${INSTALL_PS1}"]`)).not.toBeNull();

    await act(async () => root.unmount());
  });

  test("SettingsWindow strips all desktop App Settings injection when inside desktop app (appState present)", async () => {
    (window as unknown as { _wails: { invoke: (m: string) => void } })._wails = {
      invoke: () => {},
    };
    await act(async () => {
      tell({
        app: "ir-app",
        version: "0.3.2",
        name: "workstation",
        hostName: "workstation",
        os: "darwin",
        rail: true,
        hasLocal: true,
        server: true,
        hideDock: false,
        dnd: false,
        zoom: 1,
        update: "",
        canRestart: true,
        beta: false,
        servers: [
          {
            url: "http://127.0.0.1:7810",
            host: "127.0.0.1:7810",
            current: true,
            local: true,
            loggedIn: true,
            joined: false,
            status: "运行中",
            shell: false,
            roots: [],
          },
        ],
      });
    });

    const host = document.createElement("div");
    document.body.append(host);
    const root = createRoot(host);
    await act(async () =>
      root.render(
        <QueryClientProvider client={queryClient}>
          <Tooltip.Provider>
            <SettingsWindow fullPage tab="looks" theme="light" setTheme={() => {}} onClose={() => {}} />
          </Tooltip.Provider>
        </QueryClientProvider>,
      ),
    );

    // No App Settings tab in sidebar inside desktop app
    expect(host.querySelector('[data-flip="settings:app"]')).toBeNull();
    // No injected desktop zoom / rail controls in Looks
    expect(host.querySelector(`button[aria-label="${t("app.zoomIn")}"]`)).toBeNull();
    expect(host.textContent).not.toContain(t("looks.rail"));
    expect(host.textContent).not.toContain(t("looks.frame"));

    // No injected desktop local server control in Node › Iridium
    await act(async () => host.querySelector<HTMLElement>('[data-flip="settings:ir"]')!.click());
    expect(host.textContent).not.toContain(t("app.localServer"));

    await act(async () => root.unmount());
  });

  test("legacy desktop settings opens the upgrade page and uses the desktop updater", async () => {
    const invoke = vi.fn();
    Object.assign(window, { _wails: { invoke } });
    const app = { app: "ir-app", version: "b.76cfc7b", os: "windows", servers: [], update: "" };
    const press = () => tell({ openSettings: { tab: "app", toggle: true } });
    function Settings() {
      const r = useRoute();
      return r.name === "settings" ? (
        <SettingsWindow fullPage tab={r.tab} theme="light" setTheme={() => {}} onClose={() => {}} />
      ) : null;
    }

    const host = document.createElement("div");
    document.body.append(host);
    const root = createRoot(host);
    await act(async () => {
      tell({ ...app, updateError: "context deadline exceeded" });
      root.render(
        <QueryClientProvider client={queryClient}>
          <Tooltip.Provider>
            <Settings />
          </Tooltip.Provider>
        </QueryClientProvider>,
      );
    });
    await act(async () => press());
    expect(host.textContent).toContain(app.version);
    expect(host.textContent).toContain("context deadline exceeded");
    expect(host.textContent).toContain(`irm ${INSTALL_PS1} | iex`);
    expect(host.querySelector('[data-flip="settings:app"]')).toBeNull();
    const button = (label: string) => Array.from(host.querySelectorAll("button")).find((b) => b.textContent === label)!;
    await act(async () => button(t("app.check")).click());
    expect(invoke).toHaveBeenLastCalledWith("ir:update");
    await act(async () => tell({ ...app, updatePct: 37 }));
    expect(host.textContent).toContain(t("app.downloadingPct", { n: 37 }));

    await act(async () => tell({ ...app, update: "b.219b88d" }));
    await act(async () => button(t("app.restartTo", { v: "b.219b88d" })).click());
    expect(invoke).toHaveBeenLastCalledWith("ir:update:restart");
    await act(async () => press());
    expect(route().name).toBe("home");
    expect(host.textContent).toBe("");
    await act(async () => root.unmount());
  });
});
