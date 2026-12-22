import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { api } from "../src/api/client";
import type { WebPage } from "../src/api/types.gen";
import { StageKey, StageOverlay } from "../src/chat/channel/stage";
import { openInlineWebPage, reloadStageStateForTest, resetStageStateForTest } from "../src/chat/channel/stagestate";
import { resetCUScreenMemoryForTest } from "../src/chat/channel/custream";
import { setCarried } from "../src/store";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let box: HTMLDivElement;
let root: Root;

function setViewport(phone: boolean) {
  Object.defineProperty(window, "matchMedia", {
    writable: true,
    value: (query: string) => ({
      matches: phone && query.includes("max-width"),
      media: query,
      onchange: null,
      addEventListener: () => {},
      removeEventListener: () => {},
      addListener: () => {},
      removeListener: () => {},
      dispatchEvent: () => false,
    }),
  });
}

function makeQC() {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  });
  qc.setQueryData(["me"], { id: "node/kumo", name: "kumo", host: true, admin: true });
  qc.setQueryData(["apps"], { apps: [], logins: [] });
  qc.setQueryData(["cu-hosts"], []);
  return qc;
}

beforeEach(() => {
  box = document.createElement("div");
  document.body.appendChild(box);
  root = createRoot(box);
  resetStageStateForTest();
  resetCUScreenMemoryForTest();
  setCarried("cu:ch-stage", null);
  setCarried("webpages:ch-stage", null);
});

afterEach(() => {
  act(() => root.unmount());
  box.remove();
  vi.restoreAllMocks();
});

describe("Unified StageKey & StageOverlay (ICU + interactive web pages)", () => {
  test("StageKey hides on phone when idle, and shows code-on-monitor when web pages exist", async () => {
    setViewport(true);
    const qc = makeQC();
    qc.setQueryData(["webpages", "ch-stage"], { pages: [] });
    const spy = vi.spyOn(api, "webpages").mockResolvedValue({ pages: [] });

    await act(async () => {
      root.render(
        <QueryClientProvider client={qc}>
          <StageKey id="ch-stage" />
        </QueryClientProvider>,
      );
    });
    expect(box.querySelector("button")).toBeNull();

    // Mounting a web page makes StageKey appear with MonitorCodeIcon.
    const page: WebPage = {
      id: "wp_demo",
      scope: "channel",
      target: "ch-stage",
      title: "进程看板",
      kind: "service",
      port: 3001,
      proc_state: "running",
      access: "all",
      allowed: true,
      can_manage: true,
      serve_url: "/w/tok123/",
      created_at: 1000,
      updated_at: 2000,
    };
    spy.mockResolvedValue({ pages: [page] });
    await act(async () => {
      qc.setQueryData(["webpages", "ch-stage"], { pages: [page] });
      await qc.invalidateQueries({ queryKey: ["webpages", "ch-stage"] });
    });
    const btn = box.querySelector("button");
    expect(btn).not.toBeNull();
    expect(btn?.querySelector("svg")).not.toBeNull();
  });

  test("StageOverlay opens live right-side panel directly on desktop, remembers maximize per channel, separates guild pages, and opens inline HTML", async () => {
    setViewport(false);
    const qc = makeQC();
    const channelPage: WebPage = {
      id: "wp_board",
      scope: "channel",
      target: "ch-stage",
      title: "任务面板",
      kind: "static",
      access: "all",
      allowed: true,
      can_manage: true,
      serve_url: "/w/tok_static/",
      created_at: 1000,
      updated_at: 3000,
    };
    const guildPage: WebPage = {
      id: "wp_guild",
      scope: "guild",
      target: "guild-1",
      title: "群组组件库",
      kind: "service",
      port: 6006,
      proc_state: "running",
      access: "all",
      allowed: true,
      can_manage: false,
      serve_url: "/w/tok_guild/",
      created_at: 1000,
      updated_at: 2500,
    };
    qc.setQueryData(["webpages", "ch-stage"], { pages: [channelPage, guildPage] });
    vi.spyOn(api, "webpages").mockResolvedValue({ pages: [channelPage, guildPage] });

    await act(async () => {
      root.render(
        <QueryClientProvider client={qc}>
          <StageKey id="ch-stage" />
          <StageOverlay id="ch-stage" />
        </QueryClientProvider>,
      );
    });

    // Opens directly into right-side floating panel with isolated sandbox iframe (zero mini stub card).
    const aside = box.querySelector("aside");
    expect(aside).not.toBeNull();
    expect(aside?.className).toContain("right-3");
    const iframe = box.querySelector("iframe");
    expect(iframe).not.toBeNull();
    expect(iframe?.getAttribute("sandbox")).toContain("allow-scripts");
    expect(iframe?.getAttribute("sandbox")).not.toContain("allow-same-origin");
    expect(iframe?.getAttribute("src")).toContain("/w/tok_static/");

    // Guild shared page is clearly marked as guild scope in tabs, and never mixed with Desktop (小电脑).
    expect(box.textContent).toContain("群组组件库");
    expect(box.textContent).not.toContain("小电脑");

    // Click Maximize -> switches to expanded layout and remembers preference per channel across close & reopen.
    const maxBtn = box.querySelector<HTMLButtonElement>('button[aria-label="放大"], button[aria-label="Maximize"]');
    expect(maxBtn).not.toBeNull();
    await act(async () => {
      maxBtn!.click();
    });
    expect(box.querySelector("aside")?.className).toContain("w-[calc(100%-1.5rem)]");
    expect(box.querySelector("aside")?.className).toContain("right-3");

    // Close via StageKey and reopen -> still maximized!
    const trigger = box.querySelector<HTMLButtonElement>("[data-stage-trigger]")!;
    await act(async () => {
      trigger.click();
    });
    expect(box.querySelector("aside")).toBeNull();

    await act(async () => {
      trigger.click();
    });
    expect(box.querySelector("aside")?.className).toContain("w-[calc(100%-1.5rem)]");

    // Opening an inline HTML card switches stage directly to it while keeping remembered size.
    await act(async () => {
      openInlineWebPage("ch-stage", { id: "ref1", title: "交互图表", url: "/v1/internal/sessions/ch-stage/files/ref1?preview=html" });
    });
    const iframe2 = box.querySelector("iframe");
    expect(iframe2?.getAttribute("title")).toBe("交互图表");
    expect(iframe2?.getAttribute("src")).toContain("ref1");
    expect(box.querySelector("aside")?.className).toContain("w-[calc(100%-1.5rem)]");
  });

  test("a closed panel stays closed after a reload, and shows again only for a newer update", async () => {
    setViewport(false);
    const qc = makeQC();
    const page: WebPage = {
      id: "wp_board",
      scope: "channel",
      target: "ch-stage",
      title: "任务面板",
      kind: "static",
      access: "all",
      allowed: true,
      serve_url: "/w/tok_static/",
      created_at: 1000,
      updated_at: 3000,
    };
    const spy = vi.spyOn(api, "webpages").mockResolvedValue({ pages: [page] });
    qc.setQueryData(["webpages", "ch-stage"], { pages: [page] });
    await act(async () => {
      root.render(
        <QueryClientProvider client={qc}>
          <StageKey id="ch-stage" />
          <StageOverlay id="ch-stage" />
        </QueryClientProvider>,
      );
    });
    expect(box.querySelector("aside")).not.toBeNull();
    await act(async () => box.querySelector<HTMLButtonElement>("[data-stage-trigger]")!.click());
    expect(box.querySelector("aside")).toBeNull();

    await act(async () => reloadStageStateForTest());
    expect(box.querySelector("aside")).toBeNull();

    const newer = { pages: [{ ...page, updated_at: 4000 }] };
    spy.mockResolvedValue(newer);
    await act(async () => {
      qc.setQueryData(["webpages", "ch-stage"], newer);
      await qc.invalidateQueries({ queryKey: ["webpages", "ch-stage"] });
      // The query tells its readers in a later task.
      await vi.waitFor(() => expect(qc.isFetching()).toBe(0));
      await new Promise((r) => setTimeout(r, 20));
    });
    expect(box.querySelector("aside")).not.toBeNull();
  });

  test("dragging the corner sizes the panel, the size outlives a reload and Maximize, and a double click clears it", async () => {
    setViewport(false);
    const qc = makeQC();
    const page: WebPage = {
      id: "wp_board",
      scope: "channel",
      target: "ch-stage",
      title: "任务面板",
      kind: "static",
      access: "all",
      allowed: true,
      serve_url: "/w/tok_static/",
      created_at: 1000,
      updated_at: 3000,
    };
    vi.spyOn(api, "webpages").mockResolvedValue({ pages: [page] });
    vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockReturnValue(500);
    vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockReturnValue(400);
    qc.setQueryData(["webpages", "ch-stage"], { pages: [page] });
    await act(async () => {
      root.render(
        <QueryClientProvider client={qc}>
          <StageOverlay id="ch-stage" />
        </QueryClientProvider>,
      );
    });
    const aside = () => box.querySelector("aside")!;
    const corner = () => box.querySelector<HTMLElement>('[data-stage-edge="corner"]')!;
    const at = (type: string, x: number, y: number) =>
      act(async () => void corner().dispatchEvent(new PointerEvent(type, { bubbles: true, button: 0, clientX: x, clientY: y })));

    // Pressed and let go without a move: nothing changes.
    await at("pointerdown", 300, 300);
    await at("pointerup", 300, 300);
    expect(aside().style.width).toBe("");

    await at("pointerdown", 300, 300);
    await at("pointermove", 200, 350);
    await at("pointerup", 200, 350);
    expect([aside().style.width, aside().style.height]).toEqual(["600px", "450px"]);

    await act(async () => reloadStageStateForTest());
    expect(aside().style.width).toBe("600px");

    const press = (label: string) => act(async () => box.querySelector<HTMLButtonElement>(label)!.click());
    await press('button[aria-label="放大"], button[aria-label="Maximize"]');
    expect(aside().style.width).toBe("");
    await press('button[aria-label="还原大小"], button[aria-label="Restore size"]');
    expect(aside().style.width).toBe("600px");

    await act(async () => void corner().dispatchEvent(new MouseEvent("dblclick", { bubbles: true })));
    expect(aside().style.width).toBe("");
  });
});
