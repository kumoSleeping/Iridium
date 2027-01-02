// Desktop settings live in 应用设置. The server page offers downloads in browsers
// and an upgrade path to desktop clients that still send the old settings request.
import { Tooltip } from "@base-ui/react/tooltip";
import { QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { INSTALL_PS1, INSTALL_SH, RELEASES_URL } from "../src/appdownload";
import { api, queryClient } from "../src/api/client";
import type { Me } from "../src/api/types.gen";
import { defaultPrefs, type ConsoleState, type Roster } from "../src/appwin/state";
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

function sample(overrides?: Partial<ConsoleState>): ConsoleState {
  return {
    host: "workstation",
    version: "v0.3.2",
    os: "darwin",
    theme: "light",
    lang: "zh",
    mod: { shell: { on: true, exec: true, allRoots: true, roots: [] }, icu: { on: true }, agent: { on: false }, web: { on: false } },
    peers: [
      { url: "https://beta.example", name: "Beta", host: "beta.example", rtt: 42, online: true, given: true },
      { url: "https://seen.example", name: "Seen", host: "seen.example" },
    ],
    prefs: { ...defaultPrefs(), theme: "light", lang: "zh", update: { canRestart: true, beta: false } },
    ...overrides,
  };
}

const roster = (link = false): Roster => ({
  places: [
    {
      url: "https://beta.example",
      editPc: true,
      hasPc: true,
      hasNode: link,
      members: [
        { who: "b/kumo", name: "kumo", owner: true },
        { who: "b/ann", name: "Ann" },
        { who: "b/*", name: "*", every: true, ...(link ? { node: { harness: ["claude"] } } : {}) },
      ],
    },
  ],
  node: { groups: [{ id: 3, name: "日常" }], procs: [] },
});

/** The page as the app shows it: what it asks of the app in calls. */
async function open(view: Record<string, unknown>) {
  const calls: string[] = [];
  (window as unknown as { _wails: { invoke: (m: string) => void } })._wails = { invoke: (m) => void calls.push(m) };
  window.history.replaceState(null, "", "#console");
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  await act(async () => root.render(<HomeRoot />));
  await act(async () => tell({ view: "console", ...view }));
  const key = (name: string, at: ParentNode = document.body) => Array.from(at.querySelectorAll<HTMLElement>("button,[role=button],[role=treeitem]")).find((b) => (b.getAttribute("aria-label") ?? b.textContent) === name)!;
  const press = async (name: string, at?: ParentNode) => act(async () => key(name, at).click());
  const sent = (what: string) => calls.filter((c) => c.startsWith(`ir:console:${what}:`)).map((c) => JSON.parse(c.slice(what.length + 12)));
  return { host, calls, key, press, sent, close: () => act(async () => root.unmount()) };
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
  vi.spyOn(api, "templates").mockResolvedValue([]);
  go({ name: "home" }, true);
});

afterEach(() => {
  window.matchMedia = origMatchMedia;
  delete (window as unknown as { _wails?: unknown })._wails;
  window.location.hash = "";
  document.body.innerHTML = "";
  vi.restoreAllMocks();
});

describe("应用设置", () => {
  test("Link holds the terminal and Computer Use on; a member gets each of the two by itself", async () => {
    const p = await open({ console: sample(), roster: roster(), focusServer: "https://beta.example" });
    // Asked for by the rail's menu: its card is open.
    expect(p.host.querySelector("main h1")?.textContent).toBe("权限配置");
    const ann = p.host.querySelector<HTMLElement>('[data-member="b/ann"]')!;
    await act(async () => ann.querySelector<HTMLElement>("[role=button]")!.click());
    await p.press("Computer Use", ann);
    await p.press("Computer Use", ann);
    await p.press("终端与文件", ann);
    expect(p.sent("grant").map((g) => g.rows[0])).toEqual([
      { who: "b/ann", shell: true, icu: true },
      { who: "b/ann", shell: true, icu: false },
      { who: "b/ann", shell: false, icu: false },
    ]);
    // Refused: said, and drawn as the app reads it again.
    await act(async () => tell({ rosterError: "未登录" }));
    expect(p.host.querySelector("[role=alert]")?.textContent).toBe("未登录");

    await p.press("概览");
    const sw = (name: string) => p.host.querySelector<HTMLButtonElement>(`[role=switch][aria-label="${name}"]`)!;
    expect(sw("终端与文件").disabled).toBe(true);
    expect(sw("Computer Use").disabled).toBe(false);
    await act(async () => sw("Link").click());
    expect(p.sent("mod")).toEqual([{ mod: "agent", on: true }]);
    expect(sw("Computer Use").disabled && sw("Computer Use").getAttribute("aria-checked") === "true").toBe(true);
    await p.close();
  });

  test("the people of an Iridium linked there have a card in it: given the computer, not the Link's rights; a bound one follows its account there", async () => {
    const whole = roster(true);
    const place = whole.places![0]!;
    place.members[1]!.pc = {};
    place.peers = [{ id: "c", name: "Gamma" }, { id: "d", name: "Empty" }];
    place.members.push({ who: "c/zoe", name: "Zoe", of: "c" }, { who: "c/ann", name: "Ann C", of: "c", as: "b/ann" });
    const p = await open({ console: sample({ mod: { ...sample().mod, agent: { on: true } } }), roster: whole, focusServer: "https://beta.example" });
    const main = p.host.querySelector("main")!;
    expect(main.textContent).toContain("来自 Gamma 的成员");
    expect(main.textContent).not.toContain("Empty");
    expect(p.host.querySelector('main [aria-label="Beta"] [role=button]')!.textContent).toContain("2 个");
    const card = p.host.querySelector<HTMLElement>('[data-member="of:c"]')!;
    await act(async () => card.querySelector<HTMLElement>("[role=button]")!.click());
    const at = async (who: string) => {
      const el = card.querySelector<HTMLElement>(`[data-member="${who}"]`)!;
      await act(async () => el.querySelector<HTMLElement>("[role=button]")!.click());
      return el;
    };
    const zoe = await at("c/zoe");
    expect(zoe.textContent).toContain("无权限");
    expect(p.key("Claude", zoe)).toBeUndefined();
    await p.press("终端与文件", zoe);
    expect(p.sent("grant")).toEqual([{ url: "https://beta.example", pc: true, rows: [{ who: "c/zoe", shell: true, icu: false }] }]);
    expect(zoe.textContent).not.toContain("无权限");
    const ann = await at("c/ann");
    expect(ann.textContent).toContain("已绑定的账号BetaAnn");
    expect((p.key("终端与文件", ann) as HTMLButtonElement).disabled).toBe(true);
    expect(ann.querySelector('[role=button] [aria-label="终端与文件"]')).toBeTruthy();
    await p.close();
  });

  test("a roster still to come says so, not that nobody has access; it fills as it comes", async () => {
    const whole = roster();
    const early = { ...whole, places: whole.places!.map((x) => ({ ...x, hasPc: false, editPc: false, waiting: true, members: [{ who: "b/ann", name: "Ann" }] })) };
    const p = await open({ console: sample(), roster: early, focusServer: "https://beta.example" });
    const main = p.host.querySelector("main")!;
    expect(main.textContent).toContain("连接中");
    expect(main.textContent).not.toContain("无权限");
    await act(async () => tell({ roster: whole }));
    expect(main.textContent).not.toContain("连接中");
    expect(p.host.querySelector('[data-member="b/ann"]')?.textContent).toContain("无权限");
    await p.close();
  });

  test("a card opens whole: pressed before its members are read it shows a ring, and opens as they come", async () => {
    const whole = roster();
    const p = await open({ console: sample(), roster: { ...whole, places: null } });
    const head = () => p.host.querySelector<HTMLElement>('main [aria-label="Beta"] [role=button]')!;
    expect(head().getAttribute("aria-busy")).toBe("true");
    expect(head().textContent).toContain("读取中");
    await act(async () => head().click());
    expect(head().getAttribute("aria-expanded")).toBe("false");
    await act(async () => tell({ roster: whole }));
    expect(head().getAttribute("aria-busy")).toBeNull();
    expect(head().getAttribute("aria-expanded")).toBe("true");
    // Not reached yet, nobody known: a ring still, nothing to open. Refused: no ring.
    const none = (x: object) => ({ ...whole, places: whole.places!.map((y) => ({ ...y, members: [], ...x })) });
    await act(async () => tell({ roster: none({ waiting: true }) }));
    expect([head().getAttribute("aria-busy"), head().getAttribute("aria-expanded")]).toEqual(["true", "false"]);
    await act(async () => tell({ roster: none({ error: "未登录" }) }));
    expect(p.host.querySelector('main [aria-label="Beta"] [role=button]')).toBeNull();
    expect(p.host.querySelector('main [aria-label="Beta"] [aria-busy]')).toBeNull();
    await p.close();
  });

  test("over a Link, one member's rights changed: its row alone; 默认配置 has a card, 恢复默认 gives a row up", async () => {
    const p = await open({ console: sample({ mod: { ...sample().mod, agent: { on: true } } }), roster: roster(true), focusServer: "https://beta.example" });
    const ann = p.host.querySelector<HTMLElement>('[data-member="b/ann"]')!;
    const pickIn = async (scope: HTMLElement, group: string, label: string) => {
      const more = scope.querySelector<HTMLButtonElement>(`button[aria-label="${group} 更多"]`)!;
      await act(async () => more.click());
      const item = [...document.querySelectorAll<HTMLButtonElement>('[role="checkbox"]')].find((b) => b.textContent?.trim() === label)!;
      await act(async () => item.click());
      await act(async () => more.click());
    };
    await act(async () => ann.querySelector<HTMLElement>("[role=button]")!.click());
    await pickIn(ann, "群组", "日常");
    expect(p.sent("grant")).toEqual([
      { url: "https://beta.example", pc: false, rows: [{ who: "b/ann", admin: false, all: false, guilds: [3], harness: ["claude"] }] },
    ]);
    const kumo = p.host.querySelector<HTMLElement>('[data-member="b/kumo"]')!;
    expect(kumo.textContent).toContain("默认");
    expect(ann.querySelector("[role=button]")!.textContent).not.toContain("默认");
    // All of it taken: 日常 is the only group so strip collapses to 全部; unpick via dropdown or chip.
    await pickIn(ann, "群组", "日常");
    await p.press("Claude", ann);
    expect(p.sent("grant").at(-1).rows).toEqual([{ who: "b/ann", admin: false, all: false, guilds: [], harness: [] }]);
    expect(ann.querySelector("[role=button]")!.textContent).toContain("无 Harness");
    await p.press("恢复默认", ann);
    expect(p.sent("grant").at(-1).rows).toEqual([{ who: "b/ann" }]);
    expect(ann.querySelector("[role=button]")!.textContent).toContain("默认");

    const all = p.host.querySelector<HTMLElement>('[data-member="default:b/*"]')!;
    await act(async () => all.querySelector<HTMLElement>("[role=button]")!.click());
    await pickIn(all, "Harness", "Codex");
    expect(p.sent("grant").at(-1).rows).toEqual([{ who: "b/*", admin: false, all: false, guilds: [], harness: ["claude", "codex"] }]);
    expect(kumo.querySelector('[aria-label="Codex"]')).toBeTruthy();
    await p.close();
  });

  test("what macOS has not given is told in the list and on the part's card, and asked for from its page", async () => {
    const rights = [{ key: "screen", name: "录屏与系统录音", ok: true }, { key: "access", name: "设备控制和数据访问", ok: false }] as const;
    const p = await open({ console: sample({ mod: { ...sample().mod, icu: { on: true, rights: [...rights] } } }) });
    expect(p.key("Computer Use", p.host.querySelector("nav")!).textContent).toContain("缺 1 项");
    expect(p.host.querySelector("main")!.textContent).toContain("缺 1 项授权");
    await p.press("Computer Use", p.host.querySelector("nav")!);
    expect(p.host.querySelector("main h1")?.textContent).toBe("Computer Use");
    await p.press("授权");
    await p.press("打开");
    expect(p.calls.filter((c) => c.startsWith("ir:console:right:"))).toEqual(["ir:console:right:access", "ir:console:right:screen"]);
    await p.close();
  });

  test("a setting changed is told to the app; the update is one press from the foot; the head and the foot go back", async () => {
    const p = await open({ console: sample() });
    // Its foot is this computer's name alone till there is a newer version.
    const [head, host] = p.host.querySelectorAll<HTMLButtonElement>('aside button[aria-label="返回"]');
    const foot = () => host.parentElement!.textContent;
    expect(foot()).toBe("workstation");
    for (const key of [head, host]) {
      await act(async () => key.click());
      expect(p.calls.pop()).toBe("ir:back");
    }
    await p.press("外观");
    await act(async () => p.host.querySelector<HTMLButtonElement>('[role=radio][aria-label="深色"]')!.click());
    expect(p.calls).toContain("ir:theme:dark");
    await p.press("更新");
    await p.press("重启");
    expect(p.calls).not.toContain("ir:restart");
    await p.press("确认重启");
    expect(p.calls).toContain("ir:restart");
    await act(async () => tell({ console: sample({ prefs: { ...defaultPrefs(), update: { available: "b.1234567" } } }) }));
    expect(foot()).toContain("b.1234567");
    await p.press("更新并重启");
    expect(p.calls.at(-1)).toBe("ir:update:restart");
    await p.press("快捷键");
    await act(async () => tell({ shortcutError: true }));
    expect(p.host.querySelector("[role=alert]")?.textContent).toContain("快捷键");
    // Asked for once: come back to, the page is at its first.
    await act(async () => tell({ focusServer: "update" }));
    expect(p.host.querySelector("main h1")?.textContent).toBe("更新");
    await act(async () => tell({ view: "add" }));
    await act(async () => tell({ view: "console" }));
    expect(p.host.querySelector("main h1")?.textContent).toBe("概览");
    await p.close();
  });
});

describe("the web page's Settings", () => {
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
