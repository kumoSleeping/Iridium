import { QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { api, queryClient } from "../src/api/client";
import type { Role } from "../src/api/types.gen";
import { keepQuery, setQueryShelf } from "../src/data";
import { t } from "../src/i18n";
import { Hand } from "../src/chat/channel/hand";
import { dropPicks, takePicks } from "../src/chat/channel/picks";
import { setCarried } from "../src/store";
import { farKindsUsedQ, recentKindsQ } from "../src/roles";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;

beforeEach(() => {
  localStorage.clear();
  queryClient.clear();
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  vi.restoreAllMocks();
});

test("omits persona prompt text on cards, preserves Mac horizontal wheel, converts vertical wheel, and never resets scrollLeft on hover", async () => {
  const RO = globalThis.ResizeObserver;
  const width = 390;
  globalThis.ResizeObserver = class {
    cb: ResizeObserverCallback;
    constructor(cb: ResizeObserverCallback) {
      this.cb = cb;
    }
    observe(el: Element) {
      Object.defineProperty(el, "clientWidth", { configurable: true, get: () => width });
      this.cb([], this as unknown as ResizeObserver);
    }
    unobserve() {}
    disconnect() {}
  } as unknown as typeof ResizeObserver;

  try {
    queryClient.setQueryData(["me"], { id: "home/o1", name: "kumo", app: "home", node: "home", login: "o1", local: true, admin: true, bash: true, usedToday: 0 });
    queryClient.setQueryData(["apps"], { ownName: "Kumo-2", apps: [{ id: "h1", name: "Kumo-2", host: true, online: true, usedToday: 0 }], logins: [], invites: [] });
    queryClient.setQueryData(["agents"], [
      { agent: "claude", name: "Claude" },
      { agent: "codex", name: "Codex" },
      { agent: "pi", name: "Pi" },
    ]);
    queryClient.setQueryData(["roles", 0], [
      { id: "r1", name: "RoleA", agent: "claude", used: 30, persona: "你负责监督整个项目" },
      { id: "r2", name: "RoleB", agent: "codex", used: 20 },
      { id: "r3", name: "RoleC", agent: "pi", used: 10 },
    ]);
    setCarried("list", [{ id: "ch1", title: "", cwd: "/home/kumo/Iridium", updatedAt: 1, agent: "claude", status: "idle", hosted: false, live: false, channel: true } as never]);

    await act(async () => {
      root.render(
        <QueryClientProvider client={queryClient}>
          <Hand channel="ch1" show />
        </QueryClientProvider>,
      );
    });

    // Persona prompt line must not appear on the card face.
    expect(host.textContent).not.toContain("你负责监督");

    const strip = host.querySelector<HTMLDivElement>(".overflow-x-auto")!;
    expect(strip).not.toBeNull();
    Object.defineProperty(strip, "scrollWidth", { configurable: true, value: 900 });
    Object.defineProperty(strip, "clientWidth", { configurable: true, value: 390 });

    const scrollSpy = vi.spyOn(strip, "scrollTo").mockImplementation((opts?: ScrollToOptions | number) => {
      if (typeof opts === "object" && opts && typeof opts.left === "number") strip.scrollLeft = opts.left;
    });

    // Horizontal trackpad swipe (deltaX) and vertical mouse wheel (deltaY) BOTH smoothly move
    // scrollLeft horizontally without browser back/forward hijack (kumo #57).
    const macHoriz = new WheelEvent("wheel", { deltaX: 24, deltaY: 6, cancelable: true });
    strip.dispatchEvent(macHoriz);
    expect(macHoriz.defaultPrevented).toBe(true);
    expect(strip.scrollLeft).toBe(24);

    // Pure vertical mouse wheel is prevented and smoothly moves scrollLeft horizontally.
    const mouseVert = new WheelEvent("wheel", { deltaX: 0, deltaY: 120, cancelable: true });
    strip.dispatchEvent(mouseVert);
    expect(mouseVert.defaultPrevented).toBe(true);
    expect(strip.scrollLeft).toBe(144);

    // Simulate scrolling further and hovering cards with mouse: scrollLeft never resets.
    strip.scrollLeft = 220;
    act(() => strip.dispatchEvent(new Event("scroll")));
    scrollSpy.mockClear();

    const cards = host.querySelectorAll<HTMLButtonElement>("[data-card-pick]");
    expect(cards.length).toBeGreaterThanOrEqual(3);
    act(() => {
      cards[1]!.parentElement!.dispatchEvent(new PointerEvent("pointerenter", { bubbles: true, pointerType: "mouse" }));
    });
    act(() => {
      cards[2]!.parentElement!.dispatchEvent(new PointerEvent("pointerenter", { bubbles: true, pointerType: "mouse" }));
    });

    expect(scrollSpy).not.toHaveBeenCalled();
    expect(strip.scrollLeft).toBe(220);

    // A card pressed stays where it is: the strip is not scrolled to it (kumo, 2026-12-15).
    act(() => cards[2]!.click());
    expect(scrollSpy).not.toHaveBeenCalled();
    expect(strip.scrollLeft).toBe(220);
  } finally {
    globalThis.ResizeObserver = RO;
  }
});

test("right-clicking a role card opens context menu with two-step Delete role", async () => {
  const RO = globalThis.ResizeObserver;
  globalThis.ResizeObserver = class {
    cb: ResizeObserverCallback;
    constructor(cb: ResizeObserverCallback) { this.cb = cb; }
    observe(el: Element) {
      Object.defineProperty(el, "clientWidth", { configurable: true, get: () => 900 });
      this.cb([], this as unknown as ResizeObserver);
    }
    unobserve() {}
    disconnect() {}
  } as unknown as typeof ResizeObserver;

  try {
    queryClient.setQueryData(["me"], { id: "home/o1", name: "kumo", app: "home", node: "home", login: "o1", local: true, admin: true, bash: true, usedToday: 0 });
    queryClient.setQueryData(["apps"], { ownName: "Kumo-2", apps: [{ id: "h1", name: "Kumo-2", host: true, online: true, usedToday: 0 }], logins: [], invites: [] });
    queryClient.setQueryData(["agents"], [{ agent: "claude", name: "Claude" }]);
    queryClient.setQueryData(["roles", 0], [{ id: "r1", name: "RoleA", agent: "claude", used: 30 }]);
    setCarried("list", [{ id: "ch1", title: "", cwd: "/home/kumo/Iridium", updatedAt: 1, agent: "claude", status: "idle", hosted: false, live: false, channel: true } as never]);
    const del = vi.spyOn(api, "deleteRole").mockResolvedValue({ ok: true });

    await act(async () => {
      root.render(
        <QueryClientProvider client={queryClient}>
          <Hand channel="ch1" show />
        </QueryClientProvider>,
      );
    });

    const card = host.querySelector<HTMLButtonElement>('[data-card-pick][aria-label="Claude · RoleA"]')!;
    expect(card).not.toBeNull();
    act(() => {
      card.parentElement!.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true, clientX: 120, clientY: 160 }));
    });

    const delItem = [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find((el) => el.textContent?.includes(t("role.delete")))!;
    expect(delItem).toBeDefined();
    // First click arms confirmation; second click deletes.
    act(() => delItem.click());
    expect(del).not.toHaveBeenCalled();
    const confirmItem = [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find((el) => el.textContent?.includes(t("role.deleteSure")))!;
    expect(confirmItem).toBeDefined();
    await act(async () => {
      confirmItem.click();
    });
    expect(del).toHaveBeenCalledWith("r1");
  } finally {
    globalThis.ResizeObserver = RO;
  }
});

test("bottom drill-down bar switches recommended -> server roles -> agent model cards while keeping picks across levels", async () => {
  const RO = globalThis.ResizeObserver;
  globalThis.ResizeObserver = class {
    cb: ResizeObserverCallback;
    constructor(cb: ResizeObserverCallback) { this.cb = cb; }
    observe(el: Element) {
      Object.defineProperty(el, "clientWidth", { configurable: true, get: () => 390 });
      this.cb([], this as unknown as ResizeObserver);
    }
    unobserve() {}
    disconnect() {}
  } as unknown as typeof ResizeObserver;

  try {
    dropPicks("ch-drill");
    queryClient.setQueryData(["me"], { id: "home/o1", name: "kumo", app: "home", node: "home", login: "o1", local: true, admin: true, bash: true, usedToday: 0 });
    queryClient.setQueryData(["apps"], {
      ownName: "Kumo-2",
      apps: [
        { id: "h1", name: "Kumo-2", host: true, online: true, usedToday: 0 },
        { id: "n1", name: "starfx", type: "iridium", online: true, far: true, shares: ["agy"], usedToday: 0 },
      ],
      logins: [
        { app: "n1", id: "agy", name: "Antigravity", online: true, approvedAt: 1, usedToday: 0 },
      ],
      invites: [],
    });
    queryClient.setQueryData(["agents"], [{ agent: "claude", name: "Claude" }]);
    queryClient.setQueryData(["roles", 0], [{ id: "r-local", name: "LocalRole", agent: "claude", used: 30 }]);
    queryClient.setQueryData(["roles", 0, "at", "n1"], [{ id: "r-far", name: "Naimao", agent: "agy", used: 40 }]);
    queryClient.setQueryData(["roles", 0, "used", "kinds"], {});
    queryClient.setQueryData(["agent-choices", "agy", "", "n1", "agy"], {
      efforts: ["low", "high"],
      models: [
        { value: "hydrogen", name: "Gemini 4 Hydrogen", default: true, efforts: ["low", "high"] },
        { value: "carbon", name: "Carbon", efforts: ["low", "high"] },
      ],
    });
    setCarried("list", [{ id: "ch-drill", title: "", cwd: "/home/kumo/Iridium", updatedAt: 1, agent: "claude", status: "idle", hosted: false, live: false, channel: true } as never]);

    await act(async () => {
      root.render(
        <QueryClientProvider client={queryClient}>
          <Hand channel="ch-drill" show />
        </QueryClientProvider>,
      );
    });

    // Level 0: Recommended + server chips (Kumo-2, starfx)
    const nav = () => host.querySelector<HTMLElement>("[data-hand-drill]")!;
    expect(nav().getAttribute("data-hand-drill")).toBe("recommended");
    const starfxBtn = host.querySelector<HTMLButtonElement>('[data-drill-server="n1"]')!;
    expect(starfxBtn).not.toBeNull();
    expect(starfxBtn.textContent).toContain("starfx");

    // Level 1: Click starfx -> wheel shows starfx's role cards (Naimao), bottom shows starfx's agents (Antigravity)
    act(() => starfxBtn.click());
    expect(nav().getAttribute("data-hand-drill")).toBe("server");
    const cardLabels = () => [...host.querySelectorAll<HTMLButtonElement>("[data-card-pick]")].map((b) => b.getAttribute("aria-label"));
    expect(cardLabels()).toEqual(["Antigravity · Naimao"]);

    // Level 2: Click Antigravity -> wheel shows Antigravity's model cards (Gemini 4 Hydrogen, Carbon)
    const agyBtn = host.querySelector<HTMLButtonElement>('[data-drill-agent="agy"]')!;
    expect(agyBtn).not.toBeNull();
    act(() => agyBtn.click());
    expect(nav().getAttribute("data-hand-drill")).toBe("agent");
    expect(cardLabels()).toEqual(["Gemini 4 Hydrogen", "Carbon"]);

    // Pick Carbon, then navigate back to Recommended: Carbon stays picked!
    const carbonCard = host.querySelector<HTMLButtonElement>('[data-card-pick][aria-label="Carbon"]')!;
    act(() => carbonCard.click());
    act(() => host.querySelector<HTMLButtonElement>('[data-drill-back="recommended"]')!.click());
    expect(nav().getAttribute("data-hand-drill")).toBe("recommended");

    const picked = takePicks("ch-drill");
    expect(picked).toHaveLength(1);
    expect(picked[0]!.body).toMatchObject({ node: "n1", agent: "agy", model: "carbon" });
  } finally {
    dropPicks("ch-drill");
    globalThis.ResizeObserver = RO;
  }
});

test("Hand recommended wheel restores recent non-role model, effort and avatar", async () => {
  const RO = globalThis.ResizeObserver;
  globalThis.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  } as unknown as typeof ResizeObserver;
  try {
    queryClient.setQueryData(["me"], { id: "home/o1", name: "kumo", app: "home", node: "home", login: "o1", local: true, admin: true, bash: true, usedToday: 0 });
    queryClient.setQueryData(["apps"], {
      ownName: "Kumo-2",
      apps: [
        { id: "self", name: "Kumo-2", host: true, online: true },
        { id: "n1", name: "starfx", type: "iridium", online: true, far: true, shares: ["agy"], linkGrant: { bash: true } },
      ],
      logins: [
        { app: "n1", id: "agy", name: "Antigravity", online: true, approvedAt: 1, usedToday: 0 },
      ],
      invites: [],
    });
    queryClient.setQueryData(["agents"], [{ agent: "claude", name: "Claude" }]);
    queryClient.setQueryData(["roles", 0], []);
    queryClient.setQueryData(["roles", 0, "at", "n1"], []);
    queryClient.setQueryData(["roles", 0, "used", "kinds"], {});
    queryClient.setQueryData(["roles", 0, "used", "kinds"], { "n1/agy": 5000 });
    queryClient.setQueryData(["roles", 0, "used", "recent"], [
      {
        node: "n1",
        agent: "agy",
        model: "carbon",
        effort: "high",
        avatar: "/v1/internal/agents/agy/avatar?model=carbon&node=n1&v=v1",
        used: 9000,
      },
    ]);
    queryClient.setQueryData(["agent-choices", "agy", "", "n1", "agy"], {
      efforts: ["low", "high"],
      models: [
        { value: "hydrogen", name: "Gemini 4 Hydrogen", default: true, efforts: ["low", "high"] },
        { value: "carbon", name: "Carbon", avatar: "/v1/internal/agents/agy/avatar?model=carbon&node=n1&v=v1", efforts: ["low", "high"] },
      ],
    });
    setCarried("list", [{ id: "ch-recent", title: "", cwd: "/home/kumo/Iridium", updatedAt: 1, agent: "claude", status: "idle", hosted: false, live: false, channel: true } as never]);

    await act(async () => {
      root.render(
        <QueryClientProvider client={queryClient}>
          <Hand channel="ch-recent" show />
        </QueryClientProvider>,
      );
    });

    const cards = [...host.querySelectorAll<HTMLButtonElement>("[data-card-pick]")];
    expect(cards.length).toBeGreaterThan(0);
    // Restored Carbon card comes first ahead of bare default Antigravity.
    expect(cards[0]!.getAttribute("aria-label")).toBe("Carbon");
    const firstCard = cards[0]!.closest("div")!;
    expect(firstCard.textContent).toMatch(/High|高/);
    const img = firstCard.querySelector("img");
    expect(img?.getAttribute("src")).toBe("/v1/internal/agents/agy/avatar?model=carbon&node=n1&v=v1");

    act(() => cards[0]!.click());
    const picked = takePicks("ch-recent");
    expect(picked).toHaveLength(1);
    expect(picked[0]!.body).toMatchObject({ node: "n1", agent: "agy", model: "carbon", effort: "high" });
  } finally {
    dropPicks("ch-recent");
    globalThis.ResizeObserver = RO;
  }
});

// A node's channel's hand is the hand that node draws (kumo, 2026-12-15): its roles and kinds,
// the Iridiums it links with their roles and shared kinds, this person's recent uses there, every
// read through the channel as the + panel reads there (docs/link.md "对方 agent 的操作" rule one).
test("Hand in another node's channel: that node's links and recent uses, read through the channel", async () => {
  const RO = globalThis.ResizeObserver;
  globalThis.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  } as unknown as typeof ResizeObserver;
  const ch = "nb/ch-far";
  try {
    queryClient.setQueryData(["me"], { id: "home/o1", name: "kumo", app: "home", node: "home", login: "o1", local: true, admin: true, bash: true, usedToday: 0 });
    const here = {
      ownName: "Kumo-2",
      apps: [
        { id: "self", name: "Kumo-2", host: true, online: true, usedToday: 0 },
        { id: "nb", name: "Otae", type: "iridium", online: true, far: true, usedToday: 0 },
      ],
      logins: [],
      invites: [],
    };
    // What B (nb) answers its channel's +: the Iridium it links (nc), what nc shares with it.
    const there = {
      ownName: "otae-host",
      apps: [{ id: "nc", name: "Cee", type: "iridium", online: true, far: true, shares: ["codex"], usedToday: 0 }],
      logins: [{ app: "nc", id: "codex", name: "Codex", online: true, approvedAt: 1, usedToday: 0 }],
      invites: [],
    };
    const apps = vi.spyOn(api, "apps").mockImplementation(async (channel?: string) => (channel === ch ? there : here) as never);
    const agents = vi.spyOn(api, "agents").mockImplementation(async (channel?: string) => (channel === ch ? [{ agent: "claude", name: "Claude" }] : [{ agent: "pi", name: "Pi" }]) as never);
    const roles = vi.spyOn(api, "roles").mockImplementation(async (node?: string, channel?: string) =>
      (node === "nb" && !channel ? [{ id: "rb", name: "Bee", agent: "claude", persona: "b", used: 10 }] : node === "nc" && channel === ch ? [{ id: "rc", name: "Sea", agent: "codex", persona: "c" }] : []) as never,
    );
    const recent = vi.spyOn(api, "recentKindsUsed").mockImplementation(async (channel?: string) =>
      (channel === ch ? [{ node: "nc", agent: "codex", model: "o9", effort: "high", used: 9000 }] : [{ agent: "pi", used: 99999 }]) as never,
    );
    const kindsUsed = vi.spyOn(api, "farKindsUsed").mockImplementation(async (channel?: string) => (channel === ch ? { "nc/codex": 9000 } : {}) as never);
    const choices = vi.spyOn(api, "agentChoices").mockImplementation(async (agent: string, at: { channel?: string; node?: string }) =>
      (agent === "codex" && at.node === "nc" && at.channel === ch
        ? { efforts: ["low", "high"], models: [{ value: "o8", name: "O8", default: true, efforts: ["low", "high"] }, { value: "o9", name: "O9 Max", efforts: ["low", "high"] }] }
        : { efforts: [], models: [] }) as never,
    );
    vi.spyOn(api, "namePool").mockResolvedValue({ entries: [], total: 0, active: 0, free: 0 });
    setCarried("list", [{ id: ch, title: "", cwd: "/srv/otae", updatedAt: 1, agent: "claude", status: "idle", hosted: false, live: false, channel: true } as never]);

    await act(async () => {
      root.render(
        <QueryClientProvider client={queryClient}>
          <Hand channel={ch} show />
        </QueryClientProvider>,
      );
    });
    // Its reads answered (each a tick or two apart: nc's roles once B's apps are in).
    for (let i = 0; i < 10; i++)
      await act(async () => {
        await new Promise((r) => setTimeout(r, 0));
      });

    // The same reads the + panel makes there.
    expect(apps).toHaveBeenCalledWith(ch);
    expect(agents).toHaveBeenCalledWith(ch);
    expect(roles).toHaveBeenCalledWith("nb");
    expect(roles).toHaveBeenCalledWith("nc", ch);
    expect(recent).toHaveBeenCalledWith(ch);
    expect(kindsUsed).toHaveBeenCalledWith(ch);
    expect(choices).toHaveBeenCalledWith("codex", { channel: ch, node: "nc" }, false);

    // The recent use first, then B's role, then the unused: nc's role, B's kind, nc's kind. None
    // of this Iridium's own (pi).
    const cards = () => [...host.querySelectorAll<HTMLButtonElement>("[data-card-pick]")];
    expect(cards().map((b) => b.getAttribute("aria-label"))).toEqual(["O9 Max", "Claude · Bee", "Codex · Sea", "Claude", "Codex"]);
    // Its servers: the channel's node by this side's name for it, then the one it links.
    expect([...host.querySelectorAll("[data-drill-server] .truncate")].map((b) => b.textContent)).toEqual(["Otae", "Cee"]);

    // Pressed, each adds what the + panel's row there adds (nc by B's ID for it).
    act(() => cards()[0]!.click());
    act(() => cards()[2]!.click());
    act(() => cards()[3]!.click());
    expect(takePicks(ch).map((p) => p.body)).toEqual([
      expect.objectContaining({ node: "nc", agent: "codex", model: "o9", effort: "high" }),
      expect.objectContaining({ node: "nc", agent: "codex", role: "rc" }),
      expect.objectContaining({ agent: "claude" }),
    ]);
  } finally {
    dropPicks(ch);
    globalThis.ResizeObserver = RO;
  }
});

// One server alone, here or at another node's channel: its kinds at once, no row of servers.
test("Hand drill bar: one server shows its kinds straight away, local and far", async () => {
  const RO = globalThis.ResizeObserver;
  globalThis.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  } as unknown as typeof ResizeObserver;
  const far = "nb/ch-one";
  try {
    queryClient.setQueryData(["me"], { id: "home/o1", name: "kumo", app: "home", node: "home", login: "o1", local: true, admin: true, bash: true, usedToday: 0 });
    vi.spyOn(api, "apps").mockImplementation(async (channel?: string) =>
      (channel
        ? { ownName: "otae-host", apps: [], logins: [], invites: [] }
        : { ownName: "Kumo-2", apps: [{ id: "self", name: "Kumo-2", host: true, online: true, usedToday: 0 }, { id: "nb", name: "Otae", type: "iridium", online: true, far: true, usedToday: 0 }], logins: [], invites: [] }) as never,
    );
    // nb shares nothing here: no linked server in the local hand either.
    vi.spyOn(api, "agents").mockImplementation(async (channel?: string) => (channel ? [{ agent: "codex", name: "Codex" }] : [{ agent: "claude", name: "Claude" }, { agent: "pi", name: "Pi" }]) as never);
    vi.spyOn(api, "roles").mockResolvedValue([]);
    vi.spyOn(api, "recentKindsUsed").mockResolvedValue([]);
    vi.spyOn(api, "farKindsUsed").mockResolvedValue({});
    vi.spyOn(api, "agentChoices").mockResolvedValue({ efforts: [], models: [] } as never);
    vi.spyOn(api, "namePool").mockResolvedValue({ entries: [], total: 0, active: 0, free: 0 });
    setCarried("list", [
      { id: "ch-one", title: "", cwd: "/home/kumo/Iridium", updatedAt: 1, agent: "claude", status: "idle", hosted: false, live: false, channel: true } as never,
      { id: far, title: "", cwd: "/srv/otae", updatedAt: 1, agent: "codex", status: "idle", hosted: false, live: false, channel: true } as never,
    ]);
    const settle = async () => {
      for (let i = 0; i < 10; i++)
        await act(async () => {
          await new Promise((r) => setTimeout(r, 0));
        });
    };
    const chips = () => [...host.querySelectorAll("[data-drill-agent]")].map((b) => b.getAttribute("data-drill-agent"));
    for (const [ch, kinds] of [["ch-one", ["claude", "pi"]], [far, ["codex"]]] as const) {
      await act(async () => {
        root.render(
          <QueryClientProvider client={queryClient}>
            <Hand key={ch} channel={ch} show />
          </QueryClientProvider>,
        );
      });
      await settle();
      expect(host.querySelector("[data-drill-server]")).toBeNull();
      expect(chips()).toEqual(kinds);
      // Pressed: that kind's models, with no server to go back to.
      act(() => host.querySelector<HTMLButtonElement>(`[data-drill-agent="${kinds[0]}"]`)!.click());
      expect(host.querySelector("[data-hand-drill]")!.getAttribute("data-hand-drill")).toBe("agent");
      expect(host.querySelector('[data-drill-back="server"]')).toBeNull();
    }
  } finally {
    globalThis.ResizeObserver = RO;
  }
});

// A node's channel's recent uses are kept in this browser too, apart from this Iridium's own and
// from another node. A second channel there starts with the same hand.
test("recent uses are reused across channels on one linked node", async () => {
  const ch = "nb/ch-kept";
  vi.spyOn(api, "recentKindsUsed").mockImplementation(async (channel?: string) => (channel ? [{ node: "nc", agent: "codex", used: 9 }] : [{ agent: "pi", used: 1 }]) as never);
  vi.spyOn(api, "farKindsUsed").mockImplementation(async (channel?: string) => (channel ? { "nc/codex": 9 } : { "nb/claude": 1 }) as never);
  await recentKindsQ(0, ch).queryFn();
  await farKindsUsedQ(0, ch).queryFn();
  await recentKindsQ(0).queryFn();
  await farKindsUsedQ(0).queryFn();
  expect(recentKindsQ(0, ch).initialData()).toEqual([{ node: "nc", agent: "codex", used: 9 }]);
  expect(farKindsUsedQ(0, ch).initialData()).toEqual({ "nc/codex": 9 });
  expect(recentKindsQ(0).initialData()).toEqual([{ agent: "pi", used: 1 }]);
  expect(recentKindsQ(0, "nb/other").initialData()).toEqual([{ node: "nc", agent: "codex", used: 9 }]);
  expect(farKindsUsedQ(0, "nb/other").initialData()).toEqual({ "nc/codex": 9 });
  expect(recentKindsQ(0, "nc/other").initialData()).toBeUndefined();
});

test("clicking a bare harness card expands selectable models with provider filters and updates the picked card", async () => {
  const RO = globalThis.ResizeObserver;
  globalThis.ResizeObserver = class {
    cb: ResizeObserverCallback;
    constructor(cb: ResizeObserverCallback) { this.cb = cb; }
    observe(el: Element) {
      Object.defineProperty(el, "clientWidth", { configurable: true, get: () => 960 });
      this.cb([], this as unknown as ResizeObserver);
    }
    unobserve() {}
    disconnect() {}
  } as unknown as typeof ResizeObserver;

  try {
    queryClient.setQueryData(["me"], { id: "home/o1", name: "kumo", app: "home", node: "home", login: "o1", local: true, admin: true, bash: true, usedToday: 0 });
    queryClient.setQueryData(["apps"], { ownName: "Kumo-2", apps: [{ id: "h1", name: "Kumo-2", host: true, online: true, usedToday: 0 }], logins: [], invites: [] });
    queryClient.setQueryData(["agents"], [{ agent: "pi", name: "pi" }]);
    queryClient.setQueryData(["roles", 0], []);
    queryClient.setQueryData(["roles", 0, "used", "kinds"], {});
    queryClient.setQueryData(["roles", 0, "used", "recent"], []);
    queryClient.setQueryData(["agent-choices", "pi", ""], {
      efforts: ["low", "high"],
      models: [
        { value: "deepseek/v4.1-flash", name: "DeepSeek V4.1-Flash", group: "deepseek", default: true, efforts: ["low", "high"] },
        { value: "deepseek/v4.1-pro", name: "DeepSeek V4.1-Pro", group: "deepseek", efforts: ["low", "high"] },
        { value: "mistral/codestral", name: "Codestral (latest)", group: "mistral", efforts: ["low", "high"] },
      ],
    });
    queryClient.setQueryData(["namepool", ""], { entries: [{ name: "Ayami", builtin: true }], total: 1, active: 0, free: 1 });
    vi.spyOn(api, "namePool").mockResolvedValue({ entries: [{ name: "Ayami", builtin: true }], total: 1, active: 0, free: 1 } as never);
    setCarried("list", [{ id: "ch-model-expand", title: "", cwd: "/home/kumo/Iridium", updatedAt: 1, agent: "pi", status: "idle", hosted: false, live: false, channel: true } as never]);

    await act(async () => {
      root.render(
        <QueryClientProvider client={queryClient}>
          <Hand channel="ch-model-expand" show />
        </QueryClientProvider>,
      );
    });

    // Click the recommended pi card -> immediately picks it with its fixed default model,
    // never rendering "选模型" and never opening a behind-card model picker (kumo #110).
    expect(host.textContent).not.toContain("选模型");
    const piCard = host.querySelector<HTMLButtonElement>("[data-card-pick]")!;
    expect(piCard).not.toBeNull();
    act(() => piCard.click());

    expect(host.querySelector("[data-hand-model-bar]")).toBeNull();
    expect(host.querySelector("[data-model-card]")).toBeNull();
    expect(host.querySelector("[data-card-model]")).toBeNull();
    expect(host.textContent).toContain("DeepSeek V4.1-Flash");
    expect(takePicks("ch-model-expand")[0]!.body).toMatchObject({ agent: "pi", model: "deepseek/v4.1-flash" });
  } finally {
    dropPicks("ch-model-expand");
    globalThis.ResizeObserver = RO;
  }
});

test("deleting a hand role card never flashes back from stale persisted roles and keeps exiting card in viewport coords", async () => {
  const RO = globalThis.ResizeObserver;
  const emptyShelf = () => ({ all: async () => [], put: async () => {} });
  setQueryShelf(emptyShelf());
  globalThis.ResizeObserver = class {
    cb: ResizeObserverCallback;
    constructor(cb: ResizeObserverCallback) { this.cb = cb; }
    observe(el: Element) {
      Object.defineProperty(el, "clientWidth", { configurable: true, get: () => 500 });
      this.cb([], this as unknown as ResizeObserver);
    }
    unobserve() {}
    disconnect() {}
  } as unknown as typeof ResizeObserver;

  try {
    const list: Role[] = [
      { id: "r1", name: "RoleA", agent: "claude", used: 50 },
      { id: "r2", name: "RoleB", agent: "codex", used: 40 },
      { id: "r3", name: "RoleC", agent: "pi", used: 30 },
      { id: "r4", name: "RoleD", agent: "dsh", used: 20 },
      { id: "r5", name: "RoleE", agent: "claude", used: 10 },
    ];
    keepQuery("roles", list);
    setCarried("roles", 0);
    queryClient.setQueryData(["me"], { id: "home/o1", name: "kumo", app: "home", node: "home", login: "o1", local: true, admin: true, bash: true, usedToday: 0 });
    queryClient.setQueryData(["apps"], { ownName: "Kumo-2", apps: [{ id: "h1", name: "Kumo-2", host: true, online: true, usedToday: 0 }], logins: [], invites: [] });
    queryClient.setQueryData(["agents"], [
      { agent: "claude", name: "Claude" },
      { agent: "codex", name: "Codex" },
      { agent: "pi", name: "Pi" },
      { agent: "dsh", name: "DeepSeek" },
    ]);
    queryClient.setQueryData(["roles", 0], list);
    setCarried("list", [{ id: "ch-del-jitter", title: "", cwd: "/home/kumo/Iridium", updatedAt: 1, agent: "claude", status: "idle", hosted: false, live: false, channel: true } as never]);

    let resolveRefetch!: (v: typeof list) => void;
    vi.spyOn(api, "roles").mockImplementation(() => new Promise((r) => (resolveRefetch = r)));
    vi.spyOn(api, "deleteRole").mockResolvedValue({ ok: true });

    await act(async () => {
      root.render(
        <QueryClientProvider client={queryClient}>
          <Hand channel="ch-del-jitter" show />
        </QueryClientProvider>,
      );
    });

    const strip = host.querySelector<HTMLDivElement>("[data-hand-left-strip]")!;
    Object.defineProperty(strip, "scrollWidth", { configurable: true, value: 900 });
    Object.defineProperty(strip, "clientWidth", { configurable: true, value: 500 });
    strip.scrollLeft = 200;
    act(() => strip.dispatchEvent(new Event("scroll")));

    const card = host.querySelector<HTMLButtonElement>('[data-card-pick][aria-label="Claude · RoleA"]')!;
    const slot = card.closest<HTMLDivElement>(".will-change-transform")!;
    const beforeX = Number(/translate3d\(([-\d.]+)px/.exec(slot.style.transform)?.[1] ?? "NaN");
    act(() => {
      card.parentElement!.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true, clientX: 120, clientY: 160 }));
    });
    const delItem = [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find((el) => el.textContent?.includes(t("role.delete")))!;
    act(() => delItem.click());
    const confirmItem = [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find((el) => el.textContent?.includes(t("role.deleteSure")))!;
    await act(async () => confirmItem.click());

    // Exiting card is rendered outside the scrolling strip at viewport-relative x (beforeX - 200).
    const exiting = host.querySelector<HTMLDivElement>("[data-card-exiting]")!;
    expect(exiting).not.toBeNull();
    expect(strip.contains(exiting)).toBe(false);
    const exitX = Number(/translate3d\(([-\d.]+)px/.exec(exiting.style.transform)?.[1] ?? "NaN");
    expect(exitX).toBeCloseTo(beforeX - 200, 1);

    // Deleted card disappears immediately and does NOT come back when SSE bumps roles to 1.
    const labels = () => [...host.querySelectorAll<HTMLButtonElement>("[data-card-pick]")].map((b) => b.getAttribute("aria-label"));
    expect(labels()).not.toContain("Claude · RoleA");
    act(() => setCarried("roles", 1));
    expect(labels()).not.toContain("Claude · RoleA");

    await act(async () => resolveRefetch(list.slice(1)));
    expect(labels()).not.toContain("Claude · RoleA");

    // Pre-delete stale persisted snapshots in recentKindsQ / farKindsUsedQ are also shadowed.
    const staleRecent = [{ agent: "claude" as const, model: "opus", used: 10 }];
    keepQuery("roles:used:recent", staleRecent);
    queryClient.setQueryData(["roles", 1, "used", "recent"], []);
    expect(recentKindsQ(2).initialData()).toEqual([]);
    keepQuery("roles:used:kinds", { "n1/claude": 1 });
    queryClient.setQueryData(["roles", 1, "used", "kinds"], { "n1/claude": 2 });
    expect(farKindsUsedQ(2).initialData()).toEqual({ "n1/claude": 2 });
  } finally {
    setCarried("roles", 0);
    setQueryShelf(emptyShelf());
    globalThis.ResizeObserver = RO;
  }
});
