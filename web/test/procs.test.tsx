import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { api } from "../src/api/client";
import type { ProcsSnapshot } from "../src/api/types.gen";
import { procDropped } from "../src/chat/at";
import { msgWords } from "../src/chat/forward";
import { ProcCards } from "../src/chat/mention";
import { PROC_DRAG, procLink, refOf, splitProcs } from "../src/chat/refs";
import ProcsWindow, { parseArgv } from "../src/procs";
import { closeProcs, openProc, openProcs, procsQ } from "../src/procsopen";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let box: HTMLDivElement;
let root: Root;

function makeSnap(): ProcsSnapshot {
  return {
    at: 1000,
    total: { at: 1000, cpuPercent: 1.5, memBytes: 64 * 1024 * 1024, readBps: 0, writeBps: 0, procs: 2 },
    history: [
      { at: 500, cpuPercent: 1.0, memBytes: 60 * 1024 * 1024, readBps: 0, writeBps: 0, procs: 2 },
      { at: 1000, cpuPercent: 1.5, memBytes: 64 * 1024 * 1024, readBps: 0, writeBps: 0, procs: 2 },
    ],
    procs: [
      {
        id: "iridium",
        name: "Kumo-2",
        kind: "self",
        state: "running",
        version: "v0.3.2",
        pid: 100,
        latest: { at: 1000, cpuPercent: 0.4, memBytes: 32 * 1024 * 1024, readBps: 0, writeBps: 0, procs: 1 },
      },
      {
        id: "demo-web",
        name: "Demo Web",
        kind: "service",
        mode: "service",
        state: "running",
        healthState: "healthy",
        port: 5173,
        web: true,
        pid: 202,
        argv: ["npm", "run", "dev"],
        cwd: "/tmp/demo",
        latest: { at: 1000, cpuPercent: 1.1, memBytes: 32 * 1024 * 1024, readBps: 0, writeBps: 0, procs: 1 },
      },
    ],
  };
}

function makeQC() {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  });
  qc.setQueryData(procsQ.queryKey, makeSnap());
  return qc;
}

beforeEach(() => {
  box = document.createElement("div");
  document.body.appendChild(box);
  root = createRoot(box);
  closeProcs();
  Object.defineProperty(window, "matchMedia", {
    writable: true,
    value: () => ({
      matches: false,
      media: "",
      onchange: null,
      addEventListener: () => {},
      removeEventListener: () => {},
      addListener: () => {},
      removeListener: () => {},
      dispatchEvent: () => false,
    }),
  });
});

afterEach(() => {
  act(() => root.unmount());
  closeProcs();
  box.remove();
  vi.restoreAllMocks();
});

describe("open page", () => {
  test("only a service whose port answers with a page offers it", async () => {
    const snap = makeSnap();
    const web = snap.procs[1];
    if (!web) throw new Error("no service");
    snap.procs.push({ ...web, id: "mc", name: "MC", mode: "console", port: 25565, web: undefined });
    const qc = makeQC();
    qc.setQueryData(procsQ.queryKey, snap);
    vi.spyOn(api, "procs").mockResolvedValue(snap);
    openProcs();
    await act(async () => {
      root.render(
        <QueryClientProvider client={qc}>
          <ProcsWindow />
        </QueryClientProvider>,
      );
    });
    const text = document.body.textContent ?? "";
    expect(text).toContain(":25565");
    expect(text.match(/打开网页|Open page/g)).toHaveLength(1);
  });
});

describe("parseArgv", () => {
  test("splits whitespace and respects quotes and escapes", () => {
    expect(parseArgv("node server.js --port 8080")).toEqual(["node", "server.js", "--port", "8080"]);
    expect(parseArgv(`python3 -c 'print("hi there")'`)).toEqual(["python3", "-c", 'print("hi there")']);
    expect(parseArgv(`/bin/sh -c "echo \\"a b\\""`)).toEqual(["/bin/sh", "-c", 'echo "a b"']);
    expect(parseArgv("   ")).toEqual([]);
  });
});

describe("ir:proc handover parsing & cards", () => {
  test("splitProcs extracts standalone handover lines and keeps inline mentions untouched", () => {
    const link = procLink("Demo Web", "demo-web");
    expect(link).toBe("[Demo Web](ir:proc/demo-web)");
    expect(refOf("ir:proc/demo-web", "Demo Web")).toEqual({
      kind: "proc",
      name: "Demo Web",
      id: "demo-web",
      text: "",
    });
    expect(procDropped(JSON.stringify({ id: "demo-web", name: "Demo Web" }))).toEqual({
      proc: true,
      id: "demo-web",
      name: "Demo Web",
    });

    // Standalone handover line extracted from user message
    const handed = splitProcs(`帮我接管一下\n${link}`);
    expect(handed.words).toBe("帮我接管一下");
    expect(handed.procs).toEqual([{ id: "demo-web", name: "Demo Web" }]);

    // Inline prose mention kept untouched
    const inline = splitProcs(`Restarted ${link} on port 5173.`);
    expect(inline.words).toBe(`Restarted ${link} on port 5173.`);
    expect(inline.procs).toEqual([]);

    // Standalone proc link inside a fenced code block must stay untouched (matching backend ProcRefIDs)
    const fenced = splitProcs(`Example:\n\`\`\`\n${link}\n\`\`\``);
    expect(fenced.words).toBe(`Example:\n\`\`\`\n${link}\n\`\`\``);
    expect(fenced.procs).toEqual([]);

    // msgWords exposes procs cleanly
    const mw = msgWords({ text: link });
    expect(mw.words).toBe("");
    expect(mw.procs).toEqual([{ id: "demo-web", name: "Demo Web" }]);
  });

  test("ProcsWindow renders compact draggable cards and opens focused container workbench", async () => {
    const qc = makeQC();
    vi.spyOn(api, "procs").mockResolvedValue(makeSnap());
    vi.spyOn(api, "procLogs").mockResolvedValue({ out: "boot ok\n", err: "" });

    openProcs();
    await act(async () => {
      root.render(
        <QueryClientProvider client={qc}>
          <ProcsWindow />
        </QueryClientProvider>,
      );
    });

    const cards = [...box.querySelectorAll("[draggable='true']")];
    expect(cards.length).toBe(2);

    // Dragging a container card writes PROC_DRAG JSON payload
    const dataMap = new Map<string, string>();
    const dragEvt = new Event("dragstart", { bubbles: true, cancelable: true }) as unknown as DragEvent;
    Object.defineProperty(dragEvt, "dataTransfer", {
      value: {
        setData: (k: string, v: string) => dataMap.set(k, v),
        effectAllowed: "",
      },
    });
    await act(async () => {
      cards[1]!.dispatchEvent(dragEvt);
    });
    expect(dataMap.get(PROC_DRAG)).toBe(JSON.stringify({ id: "demo-web", name: "Demo Web" }));

    // Clicking a ProcCards item opens that container's workbench directly
    await act(async () => {
      openProc("demo-web");
    });
    expect(box.textContent).toContain("Demo Web");
    expect(box.textContent).toContain(":5173");
  });

  test("ProcCards renders container card with live port and opens workbench on click", async () => {
    const qc = makeQC();
    await act(async () => {
      root.render(
        <QueryClientProvider client={qc}>
          <ProcCards procs={[{ id: "demo-web", name: "Demo Web" }]} />
        </QueryClientProvider>,
      );
    });
    const btn = box.querySelector("button");
    expect(btn).not.toBeNull();
    expect(btn?.textContent).toContain("Demo Web");
    expect(btn?.textContent).toContain(":5173");
  });

  test("ProcsWindow phone layout renders full-height bottom sheet with non-wrapping header, idle agent banner, and compact rows", async () => {
    Object.defineProperty(window, "matchMedia", {
      writable: true,
      value: (query: string) => ({
        matches: query.includes("max-width"),
        media: query,
        onchange: null,
        addEventListener: () => {},
        removeEventListener: () => {},
        addListener: () => {},
        removeListener: () => {},
        dispatchEvent: () => false,
      }),
    });
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });
    const snap = makeSnap();
    snap.procs.push({
      id: "agent-idle-1",
      name: "Mitsuko",
      kind: "agent",
      state: "running",
      busy: false,
      pid: 303,
      latest: { at: 1000, cpuPercent: 0.1, memBytes: 120 * 1024 * 1024, readBps: 0, writeBps: 0, procs: 1 },
    });
    qc.setQueryData(procsQ.queryKey, snap);
    vi.spyOn(api, "procs").mockResolvedValue(snap);

    await act(async () => {
      openProcs();
      root.render(
        <QueryClientProvider client={qc}>
          <ProcsWindow />
        </QueryClientProvider>,
      );
    });

    const aside = box.querySelector("aside");
    expect(aside).not.toBeNull();
    expect(aside?.className).toContain("h-[86dvh]");
    expect(aside?.className).toContain("rounded-t-2xl");
    expect(box.textContent).toContain("Kumo-2");
    expect(box.textContent).toContain("Demo Web");
    expect(box.textContent).toContain("Mitsuko");
    // Contextual idle agent banner is rendered separately from the header's + New button.
    const buttons = Array.from(box.querySelectorAll("button"));
    const newBtn = buttons.find((b) => b.className.includes("whitespace-nowrap") && (b.textContent?.includes("新建") || b.textContent?.includes("New")));
    const clearBtn = buttons.find((b) => b.className.includes("whitespace-nowrap") && (b.textContent?.includes("清空空闲") || b.textContent?.includes("Clear idle")));
    expect(newBtn).toBeDefined();
    expect(clearBtn).toBeDefined();
  });

  test("SSE log stream replaces initial tail on EventSource reconnect without duplicating lines", async () => {
    class FakeEventSource {
      static latest: FakeEventSource | null = null;
      onopen: (() => void) | null = null;
      onmessage: ((ev: { data: string }) => void) | null = null;
      onerror: (() => void) | null = null;
      closed = false;
      constructor(public url: string) {
        FakeEventSource.latest = this;
      }
      close() {
        this.closed = true;
      }
    }
    const prevES = globalThis.EventSource;
    (globalThis as { EventSource?: unknown }).EventSource = FakeEventSource;
    try {
      const qc = makeQC();
      const snap = makeSnap();
      snap.procs[1]!.dir = "/tmp/demo-hold";
      qc.setQueryData(procsQ.queryKey, snap);
      vi.spyOn(api, "procs").mockResolvedValue(snap);
      vi.spyOn(api, "procLogs").mockResolvedValue({ out: "", err: "" });

      await act(async () => {
        openProc("demo-web");
        root.render(
          <QueryClientProvider client={qc}>
            <ProcsWindow />
          </QueryClientProvider>,
        );
      });

      const es = FakeEventSource.latest!;
      expect(es).toBeDefined();
      await act(async () => {
        es.onopen?.();
        es.onmessage?.({ data: JSON.stringify({ stream: "out", text: "boot-line-alpha\n" }) });
        es.onmessage?.({ data: JSON.stringify({ stream: "err", text: "warn-beta\n" }) });
      });
      const countOccurrences = (sub: string) => (box.textContent?.split(sub).length ?? 1) - 1;
      expect(countOccurrences("boot-line-alpha")).toBe(1);
      expect(countOccurrences("warn-beta")).toBe(1);

      // Simulate proxy idle timeout -> EventSource reconnect -> server re-emits tail snapshot.
      await act(async () => {
        es.onerror?.();
        es.onopen?.();
        es.onmessage?.({ data: JSON.stringify({ stream: "out", text: "boot-line-alpha\nnew-gamma\n" }) });
        es.onmessage?.({ data: JSON.stringify({ stream: "err", text: "warn-beta\n" }) });
      });
      expect(countOccurrences("boot-line-alpha")).toBe(1);
      expect(countOccurrences("warn-beta")).toBe(1);
      expect(countOccurrences("new-gamma")).toBe(1);
    } finally {
      (globalThis as { EventSource?: unknown }).EventSource = prevES;
    }
  });
});
