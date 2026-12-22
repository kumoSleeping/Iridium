import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, test, vi } from "vitest";
import type { CUHostInfo, CUInput } from "../src/api/types.gen";
import { CU_STREAM_HIDDEN_WARM_MS, CU_STREAM_KEEP_WARM_MS, CUScreenKey, CUScreenOverlay } from "../src/chat/channel/cuscreen";
import { paintCUPacket, resetCUScreenMemoryForTest } from "../src/chat/channel/custream";
import { t } from "../src/i18n";
import { setCarried } from "../src/store";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

function makeClient() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  qc.setQueryData(["me"], { id: "node/kumo", admin: true, bash: true, shell: true });
  qc.setQueryData(["apps"], {
    apps: [
      { id: "otae", name: "otae", type: "iridium", online: true, avatar: "/v1/internal/apps/otae/avatar" },
      { id: "mac-1", name: "kumodeMac", type: "computer", online: true, os: "darwin", caps: ["cu"] },
    ],
    logins: [],
  });
  return qc;
}

describe("CUScreenOverlay v3 preview, cross-Link, and phone control", () => {
  afterEach(() => {
    vi.restoreAllMocks();
    setCarried("cu:ch-1", null);
    setCarried("cu:ch-2", null);
    setCarried("cu:ch-3", null);
    setCarried("cu:otae/ch-far", null);
    resetCUScreenMemoryForTest();
  });

  test("uses compact Choose trigger hugging content with trailing status dot, no clipboard key, and auto Ctrl/Cmd passthrough", async () => {
    const host = document.createElement("div");
    document.body.append(host);
    const root = createRoot(host);
    const qc = makeClient();
    const hosts: CUHostInfo[] = [
      { host: "host@otae", name: "otae", os: "linux", supported: true },
      { host: "kumodeMac@Kumo-2", name: "kumodeMac", os: "darwin", supported: true },
    ];
    qc.setQueryData(["cuHosts"], hosts);

    const streamURLs: string[] = [];
    const inputs: CUInput[] = [];
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText, readText: vi.fn().mockResolvedValue("phone-paste-text") },
    });

    vi.stubGlobal("fetch", async (input: string | URL | Request, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      if (url.includes("/v1/internal/cu/hosts")) return Response.json(hosts);
      if (url.includes("/v1/internal/cu/stream")) {
        streamURLs.push(url);
        return new Response(new ReadableStream({ start() {} }), { status: 200 });
      }
      if (url.includes("/v1/internal/cu/input")) {
        const body = JSON.parse(String(init?.body ?? "{}")) as CUInput;
        inputs.push(body);
        if (body.kind === "key" && body.key?.endsWith("+c")) {
          return Response.json({ ok: true, text: "remote-copied-via-key" });
        }
        return Response.json({ ok: true });
      }
      return Response.json({});
    });

    try {
      setCarried("cu:ch-1", { active: true, host: "host@otae", target: "Browser", liveCap: true, seq: 1 });
      await act(async () => {
        root.render(
          <QueryClientProvider client={qc}>
            <div className="relative h-[800px] w-[1000px]">
              <CUScreenKey id="ch-1" />
              <CUScreenOverlay id="ch-1" />
            </div>
          </QueryClientProvider>,
        );
      });

      const aside = host.querySelector("aside");
      expect(aside).not.toBeNull();
      expect(streamURLs.some((u) => u.includes("tier=mini"))).toBe(true);
      expect(aside!.className).toContain("w-56");
      // No native <select>, no × close button, no middot, no title, no dead Tailwind palette classes.
      expect(aside!.querySelector("select")).toBeNull();
      expect(aside!.querySelector(`button[aria-label="${t("cu.close")}"]`)).toBeNull();
      expect(aside!.querySelector(`button[aria-label="${t("cu.clipboard")}"]`)).toBeNull();
      expect(aside!.textContent).not.toContain("·");
      expect(aside!.innerHTML).not.toMatch(/\b(emerald|rose|amber)-/);
      expect(aside!.querySelector("[title]")).toBeNull();

      // Host selector hugs content (no flex-1), avatar precedes name, and status dot follows name.
      const picker = aside!.querySelector<HTMLButtonElement>(`button[aria-label="${t("cu.host")}"]`)!;
      expect(picker.className).not.toContain("flex-1");
      expect(picker.parentElement!.className).not.toContain("flex-1");
      const dot = picker.querySelector("[data-cu-dot]")!;
      expect(dot).not.toBeNull();
      const nameNode = [...picker.querySelectorAll("span")].find((s) => s.textContent === "otae")!;
      expect(nameNode.compareDocumentPosition(dot) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

      // Double-click expands in-place (no FileWindow).
      const stage = aside!.querySelector<HTMLDivElement>("[data-cu-stage]")!;
      await act(async () => {
        stage.dispatchEvent(new MouseEvent("dblclick", { bubbles: true }));
      });
      expect(document.querySelector("[data-win]")).toBeNull();
      expect(streamURLs.some((u) => u.includes("tier=large"))).toBe(true);

      // Double-click again collapses to mini.
      await act(async () => {
        stage.dispatchEvent(new MouseEvent("dblclick", { bubbles: true }));
      });
      expect(aside!.className).toContain("right-3");

      // Re-expand and enter Control mode -> tier=high; top bar still has no clipboard button.
      await act(async () => {
        stage.dispatchEvent(new MouseEvent("dblclick", { bubbles: true }));
      });
      const ctrlBtn = [...aside!.querySelectorAll("button")].find((b) => b.textContent?.includes(t("cu.control")))!;
      await act(async () => ctrlBtn.click());
      expect(streamURLs.some((u) => u.includes("tier=high"))).toBe(true);
      expect(aside!.querySelector(`button[aria-label="${t("cu.clipboard")}"]`)).toBeNull();

      // Desktop auto-passthrough: Ctrl+C writes returned remote text to local clipboard.
      await act(async () => {
        stage.dispatchEvent(new KeyboardEvent("keydown", { key: "c", ctrlKey: true, bubbles: true, cancelable: true }));
      });
      expect(inputs.some((x) => x.kind === "key" && x.key === "ctrl+c")).toBe(true);
      expect(writeText).toHaveBeenCalledWith("remote-copied-via-key");

      // Desktop auto-passthrough: paste event sends kind="paste".
      await act(async () => {
        const pe = new Event("paste", { bubbles: true, cancelable: true });
        Object.defineProperty(pe, "clipboardData", { value: { getData: (fmt: string) => (fmt === "text" ? "hello-remote" : "") } });
        stage.dispatchEvent(pe);
      });
      expect(inputs.some((x) => x.kind === "paste" && x.text === "hello-remote")).toBe(true);
    } finally {
      await act(async () => root.unmount());
      host.remove();
    }
  });

  test("shows cross-Link channel key and overlay, preferring matching far node host", async () => {
    const host = document.createElement("div");
    document.body.append(host);
    const root = createRoot(host);
    const qc = makeClient();
    const hosts: CUHostInfo[] = [
      { host: "host@Kumo-2", name: "Kumo-2", os: "linux", supported: true, local: true },
      { host: "host@otae", name: "otae", os: "linux", supported: true },
    ];
    qc.setQueryData(["cuHosts"], hosts);

    const streamURLs: string[] = [];
    vi.stubGlobal("fetch", async (input: string | URL | Request) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      if (url.includes("/v1/internal/cu/hosts")) return Response.json(hosts);
      if (url.includes("/v1/internal/cu/stream")) {
        streamURLs.push(url);
        return new Response(new ReadableStream({ start() {} }), { status: 200 });
      }
      return Response.json({});
    });

    try {
      await act(async () => {
        root.render(
          <QueryClientProvider client={qc}>
            <div className="relative h-[800px] w-[1000px]">
              <CUScreenKey id="otae/ch-far" />
              <CUScreenOverlay id="otae/ch-far" />
            </div>
          </QueryClientProvider>,
        );
      });

      const key = host.querySelector<HTMLButtonElement>(`button[aria-label="${t("cu.screen")}"]`)!;
      await act(async () => key.click());
      expect(streamURLs.some((u) => u.includes("computer=host%40otae"))).toBe(true);
    } finally {
      await act(async () => root.unmount());
      host.remove();
    }
  });

  test("phone mini spans full width; control mode sits above composer dock with direct paste/copy, midpoint scroll, and IME", async () => {
    const prevMatchMedia = window.matchMedia;
    window.matchMedia = vi.fn().mockImplementation((q: string) => ({
      matches: q.includes("519px") || q.includes("767px"),
      media: q,
      addEventListener: () => {},
      removeEventListener: () => {},
      addListener: () => {},
      removeListener: () => {},
      onchange: null,
      dispatchEvent: () => false,
    }));

    const writeText = vi.fn().mockResolvedValue(undefined);
    const readText = vi.fn().mockResolvedValue("from-phone-clip");
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText, readText } });

    const host = document.createElement("div");
    document.body.append(host);
    const root = createRoot(host);
    const qc = makeClient();
    const hosts: CUHostInfo[] = [{ host: "host@otae", name: "otae", os: "linux", supported: true }];
    qc.setQueryData(["cuHosts"], hosts);

    const inputs: CUInput[] = [];
    vi.stubGlobal("fetch", async (input: string | URL | Request, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      if (url.includes("/v1/internal/cu/hosts")) return Response.json(hosts);
      if (url.includes("/v1/internal/cu/stream")) return new Response(new ReadableStream({ start() {} }), { status: 200 });
      if (url.includes("/v1/internal/cu/input")) {
        const body = JSON.parse(String(init?.body ?? "{}")) as CUInput;
        inputs.push(body);
        if (body.kind === "copy") return Response.json({ ok: true, text: "from-remote-clip" });
        return Response.json({ ok: true });
      }
      return Response.json({});
    });

    const firePtr = (el: Element, type: string, init: Record<string, unknown>) => {
      const Ev = typeof PointerEvent === "function" ? PointerEvent : MouseEvent;
      const ev = new Ev(type, { bubbles: true, cancelable: true, ...init });
      Object.defineProperty(ev, "pointerId", { value: init.pointerId ?? 1 });
      Object.defineProperty(ev, "pointerType", { value: init.pointerType ?? "touch" });
      el.dispatchEvent(ev);
    };

    try {
      setCarried("cu:ch-1", { active: true, host: "host@otae", liveCap: true, seq: 1 });
      await act(async () => {
        root.render(
          <QueryClientProvider client={qc}>
            <div className="relative h-[844px] w-[390px]">
              <CUScreenOverlay id="ch-1" />
            </div>
          </QueryClientProvider>,
        );
      });

      const aside = host.querySelector("aside")!;
      // Phone mini spans full width with narrow margins (not right-aligned w-46).
      expect(aside.className).toContain("inset-x-2");
      expect(aside.className).not.toContain("w-46");

      const ctrlBtn = aside.querySelector<HTMLButtonElement>(`button[aria-label="${t("cu.control")}"]`)!;
      await act(async () => ctrlBtn.click());

      // Expanded phone panel sits above composer dock (z-41) and shows single-row touch toolbar.
      expect(aside.className).toContain("z-45");
      const touchbar = aside.querySelector("[data-cu-touchbar]")!;
      expect(touchbar.className).toContain("flex-nowrap");

      // Direct Paste and Copy buttons on phone touchbar work without opening a popover.
      const pasteBtn = [...touchbar.querySelectorAll("button")].find((b) => b.textContent === t("cu.sendPaste"))!;
      const copyBtn = [...touchbar.querySelectorAll("button")].find((b) => b.textContent === t("cu.copy"))!;
      await act(async () => pasteBtn.click());
      expect(readText).toHaveBeenCalledTimes(1);
      expect(inputs.some((x) => x.kind === "paste" && x.text === "from-phone-clip")).toBe(true);
      await act(async () => copyBtn.click());
      expect(inputs.some((x) => x.kind === "copy")).toBe(true);
      expect(writeText).toHaveBeenCalledWith("from-remote-clip");

      const stage = aside.querySelector<HTMLDivElement>("[data-cu-stage]")!;
      vi.spyOn(stage, "getBoundingClientRect").mockReturnValue({
        left: 0, top: 0, width: 300, height: 200, right: 300, bottom: 200, x: 0, y: 0, toJSON: () => ({}),
      });

      // Trackpad drag updates cursorRef synchronously before tap.
      inputs.length = 0;
      await act(async () => {
        firePtr(stage, "pointerdown", { pointerId: 1, pointerType: "touch", clientX: 50, clientY: 50 });
        firePtr(stage, "pointermove", { pointerId: 1, pointerType: "touch", clientX: 110, clientY: 90 });
        firePtr(stage, "pointerup", { pointerId: 1, pointerType: "touch", clientX: 110, clientY: 90 });
      });
      await act(async () => {
        firePtr(stage, "pointerdown", { pointerId: 2, pointerType: "touch", clientX: 80, clientY: 80 });
        firePtr(stage, "pointerup", { pointerId: 2, pointerType: "touch", clientX: 80, clientY: 80 });
      });
      const tap = inputs.find((x) => x.kind === "click");
      expect(tap).toBeDefined();
      expect(tap!.x!).toBeGreaterThan(0.6);
      expect(tap!.y!).toBeGreaterThan(0.6);

      // Two-finger pan scrolls by midpoint delta (not doubled).
      inputs.length = 0;
      await act(async () => {
        firePtr(stage, "pointerdown", { pointerId: 3, pointerType: "touch", clientX: 50, clientY: 50 });
        firePtr(stage, "pointerdown", { pointerId: 4, pointerType: "touch", clientX: 150, clientY: 50 });
        firePtr(stage, "pointermove", { pointerId: 3, pointerType: "touch", clientX: 50, clientY: 90 });
        firePtr(stage, "pointermove", { pointerId: 4, pointerType: "touch", clientX: 150, clientY: 90 });
        firePtr(stage, "pointerup", { pointerId: 3, pointerType: "touch", clientX: 50, clientY: 90 });
        firePtr(stage, "pointerup", { pointerId: 4, pointerType: "touch", clientX: 150, clientY: 90 });
      });
      const totalDy = inputs.filter((x) => x.kind === "scroll").reduce((s, x) => s + (x.dy ?? 0), 0);
      expect(totalDy).toBe(2);

      // IME composition emits final text only on compositionend.
      inputs.length = 0;
      const kb = aside.querySelector<HTMLInputElement>(`input[aria-label="${t("cu.keyboard")}"]`)!;
      await act(async () => {
        kb.dispatchEvent(new CompositionEvent("compositionstart", { bubbles: true }));
        kb.value = "nihao";
        kb.dispatchEvent(new Event("input", { bubbles: true }));
      });
      expect(inputs.length).toBe(0);
      await act(async () => {
        kb.value = "你好";
        kb.dispatchEvent(new CompositionEvent("compositionend", { bubbles: true, data: "你好" }));
      });
      expect(inputs).toHaveLength(1);
      expect(inputs[0]!.kind).toBe("type");
      expect(inputs[0]!.text).toBe("你好");
    } finally {
      window.matchMedia = prevMatchMedia;
      await act(async () => root.unmount());
      host.remove();
    }
  });

  test("renders no annotation overlays in preview mode and ignores cancelled paintCUPacket", async () => {
    const host = document.createElement("div");
    document.body.append(host);
    const root = createRoot(host);
    const qc = makeClient();
    const hosts: CUHostInfo[] = [{ host: "host@otae", name: "otae", os: "linux", supported: true }];
    qc.setQueryData(["cuHosts"], hosts);

    vi.stubGlobal("fetch", async (input: string | URL | Request) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      if (url.includes("/v1/internal/cu/hosts")) return Response.json(hosts);
      if (url.includes("/v1/internal/cu/stream")) return new Response(new ReadableStream({ start() {} }), { status: 200 });
      return Response.json({});
    });

    try {
      setCarried("cu:ch-1", {
        active: true,
        host: "host@otae",
        liveCap: true,
        seq: 2,
        actions: [{ seq: 2, at: Date.now(), op: "click", summary: "click A7", ok: true, hasPt: true, x: 0.4, y: 0.3 }],
      });
      await act(async () => {
        root.render(
          <QueryClientProvider client={qc}>
            <div className="relative h-[800px] w-[1000px]">
              <CUScreenOverlay id="ch-1" />
            </div>
          </QueryClientProvider>,
        );
      });

      const frame = host.querySelector<HTMLDivElement>("[data-cu-frame]")!;
      expect(frame).not.toBeNull();
      // Only the bare <canvas> sits inside the preview frame: no click dot or annotation badges.
      expect(frame.children).toHaveLength(1);
      expect(frame.children[0]!.tagName).toBe("CANVAS");

      // paintCUPacket must not resize or draw onto the canvas if cancelled during decode.
      const canvas = frame.querySelector("canvas")!;
      canvas.width = 480;
      canvas.height = 300;
      const drawImage = vi.fn();
      vi.spyOn(canvas, "getContext").mockReturnValue({ drawImage } as unknown as CanvasRenderingContext2D);
      const close = vi.fn();
      let cancelled = false;
      vi.stubGlobal("createImageBitmap", vi.fn(async () => {
        cancelled = true;
        return { close } as unknown as ImageBitmap;
      }));

      const painted = await paintCUPacket(
        canvas,
        {
          header: { seq: 1, kind: "full", w: 1280, h: 800, patches: [{ x: 0, y: 0, w: 1280, h: 800, len: 3 }] },
          slices: [new Uint8Array([1, 2, 3])],
          wireBytes: 20,
        },
        () => cancelled,
      );
      expect(painted).toBe(false);
      expect(canvas.width).toBe(480);
      expect(canvas.height).toBe(300);
      expect(drawImage).not.toHaveBeenCalled();
      expect(close).toHaveBeenCalledTimes(1);
    } finally {
      await act(async () => root.unmount());
      host.remove();
    }
  });

  test("passes displayId to stream/input and keeps canvas frame when window/display changes on same host", async () => {
    const host = document.createElement("div");
    document.body.append(host);
    const root = createRoot(host);
    const qc = makeClient();
    const hosts: CUHostInfo[] = [
      { host: "host@otae", name: "otae", os: "linux", supported: true },
      { host: "kumodeMac@Kumo-2", name: "kumodeMac", os: "darwin", supported: true },
    ];
    qc.setQueryData(["cuHosts"], hosts);

    const streamURLs: string[] = [];
    const clearRect = vi.fn();
    const drawImage = vi.fn();
    vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockReturnValue({
      clearRect,
      drawImage,
    } as unknown as CanvasRenderingContext2D);

    vi.stubGlobal("fetch", async (input: string | URL | Request) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      if (url.includes("/v1/internal/cu/hosts")) return Response.json(hosts);
      if (url.includes("/v1/internal/cu/stream")) {
        streamURLs.push(url);
        return new Response(new ReadableStream({ start() {} }), { status: 200 });
      }
      return Response.json({});
    });

    try {
      setCarried("cu:ch-1", {
        active: true,
        host: "host@otae",
        windowId: 100,
        displayId: 42,
        liveCap: true,
        seq: 1,
      });
      await act(async () => {
        root.render(
          <QueryClientProvider client={qc}>
            <div className="relative h-[800px] w-[1000px]">
              <CUScreenOverlay id="ch-1" />
            </div>
          </QueryClientProvider>,
        );
      });
      expect(streamURLs.some((u) => u.includes("window=100") && u.includes("display=42"))).toBe(true);
      clearRect.mockClear();

      // Changing windowId/displayId on the same host must reconnect to the new target without wiping the canvas.
      await act(async () => {
        setCarried("cu:ch-1", {
          active: true,
          host: "host@otae",
          windowId: 0,
          displayId: 99,
          liveCap: true,
          seq: 2,
        });
      });
      expect(streamURLs.some((u) => !u.includes("window=") && u.includes("display=99"))).toBe(true);
      expect(clearRect).not.toHaveBeenCalled();

      // Switching to a different host clears the previous host's canvas.
      await act(async () => {
        setCarried("cu:ch-1", {
          active: true,
          host: "kumodeMac@Kumo-2",
          windowId: 0,
          displayId: 0,
          liveCap: true,
          seq: 3,
        });
      });
      expect(clearRect).toHaveBeenCalledTimes(1);
    } finally {
      await act(async () => root.unmount());
      host.remove();
    }
  });

  test("keeps session stream warm across channel switches, paints cached frame on frame 0 without flashing 连接中, and disconnects only after idle timeout", async () => {
    vi.useFakeTimers();
    const host = document.createElement("div");
    document.body.append(host);
    const root = createRoot(host);
    const qc = makeClient();
    const hosts: CUHostInfo[] = [
      { host: "host@otae", name: "otae", os: "linux", supported: true },
      { host: "kumodeMac@Kumo-2", name: "kumodeMac", os: "darwin", supported: true },
    ];
    qc.setQueryData(["cuHosts"], hosts);

    const drawImage = vi.fn();
    const clearRect = vi.fn();
    vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockReturnValue({
      clearRect,
      drawImage,
    } as unknown as CanvasRenderingContext2D);
    vi.stubGlobal("createImageBitmap", vi.fn(async () => ({ close: vi.fn() } as unknown as ImageBitmap)));

    function encodeFullPacket(w: number, h: number): Uint8Array {
      const payload = new Uint8Array([0xff, 0xd8, 0xff, 0xd9]);
      const hdr = new TextEncoder().encode(
        JSON.stringify({
          seq: 1,
          kind: "full",
          w,
          h,
          fps: 6,
          host: "host@otae",
          os: "linux",
          target: "Desktop",
          patches: [{ x: 0, y: 0, w, h, len: payload.byteLength }],
        }),
      );
      const out = new Uint8Array(4 + hdr.byteLength + payload.byteLength);
      new DataView(out.buffer).setUint32(0, hdr.byteLength, false);
      out.set(hdr, 4);
      out.set(payload, 4 + hdr.byteLength);
      return out;
    }

    const streams: Array<{ url: string; signal?: AbortSignal; ctrl?: ReadableStreamDefaultController<Uint8Array> }> = [];
    vi.stubGlobal("fetch", async (input: string | URL | Request, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      if (url.includes("/v1/internal/cu/hosts")) return Response.json(hosts);
      if (url.includes("/v1/internal/cu/stream")) {
        const rec: { url: string; signal?: AbortSignal; ctrl?: ReadableStreamDefaultController<Uint8Array> } = {
          url,
          signal: init?.signal ?? undefined,
        };
        streams.push(rec);
        return new Response(
          new ReadableStream<Uint8Array>({
            start(c) {
              rec.ctrl = c;
            },
          }),
          { status: 200 },
        );
      }
      return Response.json({});
    });

    try {
      setCarried("cu:ch-1", { active: true, host: "host@otae", liveCap: true, seq: 1 });
      setCarried("cu:ch-2", { active: true, host: "kumodeMac@Kumo-2", liveCap: true, seq: 1 });
      setCarried("cu:ch-3", { active: true, host: "host@otae", liveCap: true, seq: 1 });

      // 1. Mount ch-1: initially shows 连接中 until first frame decodes.
      await act(async () => {
        root.render(
          <QueryClientProvider client={qc}>
            <div className="relative h-[800px] w-[1000px]">
              <CUScreenOverlay id="ch-1" />
            </div>
          </QueryClientProvider>,
        );
      });
      expect(streams).toHaveLength(1);
      expect(host.textContent).toContain(t("cu.connecting"));

      // Deliver first full frame on ch-1 -> 连接中 disappears.
      await act(async () => {
        streams[0]!.ctrl!.enqueue(encodeFullPacket(1280, 800));
        await Promise.resolve();
        await Promise.resolve();
      });
      expect(host.textContent).not.toContain(t("cu.connecting"));

      // 2. Switch to ch-2: ch-2 connects right away, while ch-1's stream stays connected (not aborted immediately).
      await act(async () => {
        root.render(
          <QueryClientProvider client={qc}>
            <div className="relative h-[800px] w-[1000px]">
              <CUScreenOverlay id="ch-2" />
            </div>
          </QueryClientProvider>,
        );
      });
      expect(streams).toHaveLength(2);
      expect(streams[1]!.url).toContain("channel=ch-2");
      expect(streams[0]!.signal?.aborted).toBe(false);

      // 3. Switch back to ch-1 within the keep-warm window: cached frame paints on frame 0 (zero 连接中) & reuses live stream.
      await act(async () => {
        vi.advanceTimersByTime(10_000);
      });
      expect(streams[0]!.signal?.aborted).toBe(false);
      drawImage.mockClear();

      await act(async () => {
        root.render(
          <QueryClientProvider client={qc}>
            <div className="relative h-[800px] w-[1000px]">
              <CUScreenOverlay id="ch-1" />
            </div>
          </QueryClientProvider>,
        );
      });
      expect(host.textContent).not.toContain(t("cu.connecting"));
      expect(drawImage).toHaveBeenCalled();
      expect(streams.filter((x) => x.url.includes("channel=ch-1"))).toHaveLength(1);

      // 4. Switch to a never-visited ch-3 on the same host@otae: seeds cached host image on frame 0 without flashing 连接中.
      await act(async () => {
        root.render(
          <QueryClientProvider client={qc}>
            <div className="relative h-[800px] w-[1000px]">
              <CUScreenOverlay id="ch-3" />
            </div>
          </QueryClientProvider>,
        );
      });
      expect(host.textContent).not.toContain(t("cu.connecting"));

      // 5. Stay away from ch-1 past CU_STREAM_KEEP_WARM_MS -> ch-1 finally disconnects; returning still shows cached image without 连接中 while reconnecting.
      await act(async () => {
        vi.advanceTimersByTime(CU_STREAM_KEEP_WARM_MS + 500);
      });
      expect(streams[0]!.signal?.aborted).toBe(true);

      await act(async () => {
        root.render(
          <QueryClientProvider client={qc}>
            <div className="relative h-[800px] w-[1000px]">
              <CUScreenOverlay id="ch-1" />
            </div>
          </QueryClientProvider>,
        );
      });
      expect(host.textContent).not.toContain(t("cu.connecting"));
      expect(streams.filter((x) => x.url.includes("channel=ch-1"))).toHaveLength(2);
    } finally {
      vi.useRealTimers();
      await act(async () => root.unmount());
      host.remove();
    }
  });

  test("shortens hidden-tab warm retention to 3s and zeroes evicted offscreen canvas dimensions", async () => {
    vi.useFakeTimers();
    const host = document.createElement("div");
    document.body.append(host);
    const root = createRoot(host);
    const qc = makeClient();
    const hosts: CUHostInfo[] = [{ host: "host@otae", name: "otae", os: "linux", supported: true }];
    qc.setQueryData(["cuHosts"], hosts);

    const createdCanvases: HTMLCanvasElement[] = [];
    const origCreateElement = document.createElement.bind(document);
    vi.spyOn(document, "createElement").mockImplementation(((tag: string, options?: ElementCreationOptions) => {
      const el = origCreateElement(tag, options);
      if (tag.toLowerCase() === "canvas") createdCanvases.push(el as HTMLCanvasElement);
      return el;
    }) as typeof document.createElement);

    vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockReturnValue({
      clearRect: vi.fn(),
      drawImage: vi.fn(),
    } as unknown as CanvasRenderingContext2D);
    vi.stubGlobal("createImageBitmap", vi.fn(async () => ({ close: vi.fn() } as unknown as ImageBitmap)));

    function encodeFullPacket(w: number, h: number): Uint8Array {
      const payload = new Uint8Array([0xff, 0xd8, 0xff, 0xd9]);
      const hdr = new TextEncoder().encode(
        JSON.stringify({
          seq: 1,
          kind: "full",
          w,
          h,
          fps: 6,
          host: "host@otae",
          os: "linux",
          target: "Desktop",
          patches: [{ x: 0, y: 0, w, h, len: payload.byteLength }],
        }),
      );
      const out = new Uint8Array(4 + hdr.byteLength + payload.byteLength);
      new DataView(out.buffer).setUint32(0, hdr.byteLength, false);
      out.set(hdr, 4);
      out.set(payload, 4 + hdr.byteLength);
      return out;
    }

    const streams: Array<{ url: string; signal?: AbortSignal; ctrl?: ReadableStreamDefaultController<Uint8Array> }> = [];
    vi.stubGlobal("fetch", async (input: string | URL | Request, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      if (url.includes("/v1/internal/cu/hosts")) return Response.json(hosts);
      if (url.includes("/v1/internal/cu/stream")) {
        const rec: { url: string; signal?: AbortSignal; ctrl?: ReadableStreamDefaultController<Uint8Array> } = {
          url,
          signal: init?.signal ?? undefined,
        };
        streams.push(rec);
        return new Response(
          new ReadableStream<Uint8Array>({
            start(c) {
              rec.ctrl = c;
            },
          }),
          { status: 200 },
        );
      }
      return Response.json({});
    });

    const prevVis = Object.getOwnPropertyDescriptor(document, "visibilityState");
    try {
      for (let i = 0; i < 14; i++) {
        const ch = `ch-ev-${i}`;
        setCarried(`cu:${ch}`, { active: true, host: "host@otae", liveCap: true, seq: 1 });
        await act(async () => {
          root.render(
            <QueryClientProvider client={qc}>
              <div className="relative h-[800px] w-[1000px]">
                <CUScreenOverlay id={ch} />
              </div>
            </QueryClientProvider>,
          );
        });
        await act(async () => {
          streams[streams.length - 1]!.ctrl!.enqueue(encodeFullPacket(640, 400));
          await Promise.resolve();
          await Promise.resolve();
        });
      }

      // First offscreen slot canvas (created before ch-ev-0's DOM canvas) was evicted past MAX_CACHED_SLOTS (12) and zeroed.
      const nonZeroOffscreen = createdCanvases.filter((c) => !c.isConnected && c.width > 0 && c.height > 0);
      expect(nonZeroOffscreen.length).toBeLessThanOrEqual(12);
      expect(createdCanvases[0]!.isConnected).toBe(false);
      expect(createdCanvases[0]!.width).toBe(0);
      expect(createdCanvases[0]!.height).toBe(0);

      // Hide browser tab: warm streams disconnect after CU_STREAM_HIDDEN_WARM_MS (3s), not 60s.
      const latestStream = streams[streams.length - 1]!;
      expect(latestStream.signal?.aborted).toBe(false);
      Object.defineProperty(document, "visibilityState", { configurable: true, value: "hidden" });
      await act(async () => {
        document.dispatchEvent(new Event("visibilitychange"));
      });
      await act(async () => {
        vi.advanceTimersByTime(CU_STREAM_HIDDEN_WARM_MS - 100);
      });
      expect(latestStream.signal?.aborted).toBe(false);
      await act(async () => {
        vi.advanceTimersByTime(200);
      });
      expect(latestStream.signal?.aborted).toBe(true);
    } finally {
      if (prevVis) Object.defineProperty(document, "visibilityState", prevVis);
      else Object.defineProperty(document, "visibilityState", { configurable: true, value: "visible" });
      for (let i = 0; i < 14; i++) setCarried(`cu:ch-ev-${i}`, null);
      vi.useRealTimers();
      await act(async () => root.unmount());
      host.remove();
    }
  });
});
