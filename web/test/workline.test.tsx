// An agent's work as one line under its message (src/chat/work.tsx; docs/next/ui.md §3 "在干活"):
// the same one line in every state, running, done, or as an older message says it; pressed, its
// steps open under it from the agent's record, and that is kept in this browser.
import { QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { queryClient, knowMe } from "../src/api/client";
import { t } from "../src/i18n";
import { isOpen, WorkLine } from "../src/chat/work";
import { recordChat, readStep } from "../src/chat/recordopen";
import { allStepsOf, readSteps, collectSpans, resetSpans, restoreSpans, seedSpans } from "../src/chat/spans";

/** This machine's own page, logged in as a person (docs/node.md "本机"). */
const LOCAL_ME = { id: "home/o1", name: "kumo", app: "home", node: "home", login: "o1", local: true, public: false, admin: true, bash: true, usedToday: 0 };

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const roots: ReturnType<typeof createRoot>[] = [];
function draw(node: ReactNode): HTMLDivElement {
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  roots.push(root);
  act(() => root.render(<QueryClientProvider client={queryClient}>{node}</QueryClientProvider>));
  return host;
}
// The host: non-guest, its agents' records read (a guest's line does not open).
beforeEach(() => void queryClient.setQueryData(["me"], LOCAL_ME));
afterEach(() => {
  for (const r of roots.splice(0)) act(() => r.unmount());
  vi.unstubAllGlobals();
  queryClient.removeQueries({ queryKey: ["record-block"] });
  act(() => resetSpans());
  document.body.innerHTML = "";
});

test("pressed: the recorded span determines the rows even if the live tool count is too high", async () => {
  knowMe({ id: "home/a", app: "home", login: "a" });
  const asked: unknown[] = [];
  vi.stubGlobal("fetch", async (_: string, init: RequestInit) => {
    asked.push(JSON.parse(String(init.body)));
    const data = [
      { id: "10.0", content: '<iridium:tool name="Bash" id="t1"><iridium:input>{"command":"go test"}</iridium:input><iridium:result at="11.0">ok</iridium:result></iridium:tool>' },
      { id: "12.0", content: '<iridium:tool name="Read" id="t2"><iridium:input>{"file_path":"/a.go"}</iridium:input><iridium:result at="13.0">x</iridium:result></iridium:tool>' },
      { id: "20.0", content: '<iridium:tool name="Edit" id="t3"><iridium:input>{}</iridium:input></iridium:tool>' },
    ];
    return new Response(JSON.stringify({ data, _data: { start: 10, end: 30, more: false } }), { headers: { "content-type": "application/json" } });
  });
  const el = draw(<WorkLine channel="c2" n={5} session="s" work={{ steps: 14, running: false, from: 10, to: 20, ms: 900 }} may />);
  const key = el.querySelector("button")!;
  expect(key.getAttribute("aria-expanded")).toBe("false");
  await act(async () => key.click());
  await act(async () => {});
  expect(key.getAttribute("aria-expanded")).toBe("true");
  expect(isOpen("c2", 5)).toBe(true);
  expect(asked[0]).toMatchObject({ channel_id: "s", next: "10", direction: "after" });
  const rows = [...el.querySelectorAll("[aria-haspopup=dialog]")].map((b) => b.textContent);
  expect(rows).toHaveLength(2); // the call at line 20 is past the work's end
  expect(rows[0]).toContain("go test");
  expect(rows[1]).toContain("Read");
  // No extra height based on the reported count before the collapse button.
  const list = el.querySelector("[data-step-row]")!.parentElement!;
  expect(list.style.getPropertyValue("--rows")).toBe("");
  expect(list.nextElementSibling!.textContent).toBe(t("nav.less"));
  await act(async () => key.click());
  expect(isOpen("c2", 5)).toBe(false);
});

test("step spans persist via collectSpans/restoreSpans and draw without refetching", async () => {
  knowMe({ id: "home/a", app: "home", login: "a" });
  let fetches = 0;
  vi.stubGlobal("fetch", async () => {
    fetches++;
    const data = [
      { id: "10.0", content: '<iridium:tool name="Bash" id="t1"><iridium:input>{"command":"go test"}</iridium:input><iridium:result at="11.0">ok</iridium:result></iridium:tool>' },
      { id: "12.0", content: '<iridium:tool name="Read" id="t2"><iridium:input>{"file_path":"/a.go"}</iridium:input><iridium:result at="13.0">x</iridium:result></iridium:tool>' },
    ];
    return new Response(JSON.stringify({ data, _data: { start: 10, end: 14, more: false } }), { headers: { "content-type": "application/json" } });
  });
  draw(<WorkLine channel="c4" n={1} session="s-cache" work={{ steps: 2, running: false, from: 10, to: 14, ms: 900 }} may />);
  await act(async () => {});
  expect(fetches).toBe(1);
  const kept = collectSpans([{ author: { kind: "agent", session: "s-cache" }, work: { from: 10 } }]);
  expect(kept).toHaveLength(1);
  expect(kept[0]!.brief).toBe(true);
  expect(kept[0]!.blocks).toHaveLength(2);
  // Cached blocks strip heavy tool result text.
  expect(kept[0]!.blocks[0]!.result?.text).toBe("");

  // Simulate reload: clear memory, restore from device cache, render WorkLine — no fetch needed on mount.
  act(() => {
    resetSpans();
    restoreSpans(kept);
  });
  const el = draw(<WorkLine channel="c4" n={1} session="s-cache" work={{ steps: 2, running: false, from: 10, to: 14, ms: 900 }} may />);
  await act(async () => {});
  expect(fetches).toBe(1);
  expect(el.textContent).toContain("Read");
});

test("folded work opens and filters synchronously without fetching details; a row prefetches only itself", async () => {
  knowMe({ id: "home/a", app: "home", login: "a" });
  const reads: string[] = [];
  let release!: () => void;
  const slow = new Promise<void>((resolve) => { release = resolve; });
  vi.stubGlobal("fetch", async (path: string, init: RequestInit) => {
    const req = JSON.parse(String(init.body));
    if (path.endsWith("block.list")) {
      reads.push(req._data?.brief ? "brief" : "full");
      return Response.json({ data: [], _data: { start: 10, end: 20, brief: true, blocks: [
        { at: "10.0", kind: "thinking", text: "…" },
        { at: "12.0", kind: "tool", id: "tool", name: "Bash", input: '{"command":"short"}', result: { at: "13.0", text: "" } },
      ] } });
    }
    reads.push(req.message_id);
    await slow;
    return Response.json({ id: req.message_id, content: "<iridium:thinking>whole thought</iridium:thinking>" });
  });
  const host = draw(<WorkLine channel="work" n={1} session="s-brief" work={{ steps: 1, running: false, from: 10, to: 20 }} may />);
  await act(async () => {});
  const key = host.querySelector("button")!;
  const press = (button: HTMLButtonElement) => {
    button.dispatchEvent(new PointerEvent("pointerover", { bubbles: true }));
    button.focus();
    button.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true }));
    button.click();
  };
  const rows = () => host.querySelectorAll<HTMLButtonElement>("[aria-haspopup=dialog]");
  act(() => press(key));
  expect(key.getAttribute("aria-expanded")).toBe("true");
  expect(rows()).toHaveLength(2);
  expect(rows()[1]!.textContent).toContain("short");
  const filter = host.querySelector<HTMLButtonElement>("button[aria-pressed]")!;
  act(() => press(filter));
  expect(rows()).toHaveLength(1);
  act(() => press(filter));
  expect(key.getAttribute("aria-expanded")).toBe("false");
  expect(rows()).toHaveLength(1); // Preserve the filtered rows throughout the closing animation.
  act(() => press(key));
  expect(rows()).toHaveLength(2);
  // Let any requests scheduled by the group controls start before touching a row.
  await act(async () => {});
  expect(reads).toEqual(["brief"]);
  const row = rows()[0]!;
  await act(async () => row.focus());
  expect(reads).toEqual(["brief", "10.0"]);
  act(() => press(row));
  expect(row.getAttribute("aria-expanded")).toBe("false");
  await act(async () => release());
  expect(row.getAttribute("aria-expanded")).toBe("true");
  expect(document.querySelector("[role=dialog]")?.textContent).toContain("whole thought");
  expect(reads).toEqual(["brief", "10.0"]);
  const kept = collectSpans([{ author: { kind: "agent", session: "s-brief" }, work: { from: 10 } }]);
  expect(kept[0]!.blocks[0]!.text).toBe("…");
  expect(kept[0]!.blocks[1]!.result!.text).toBe("");
});

test("a restored linked read shows the result image inline and in its card", async () => {
  knowMe({ id: "home/a", app: "home", login: "a" });
  const session = "east/agent";
  const images = [{ mime: "image/png", w: 2, h: 1, unsent: true }];
  seedSpans([{ session, from: 10, to: 14, brief: true, blocks: [
    { at: "10.0", kind: "thinking", text: "…" },
    { at: "11.0", kind: "tool", name: "Read", id: "r", input: '{"file_path":"tiny.png"}' },
    { at: "12.0", kind: "result", id: "r", images },
  ] }]);
  const kept = collectSpans([{ author: { kind: "agent", node: "east", session: "agent" }, work: { from: 10 } }]);
  resetSpans();
  restoreSpans(kept);
  const reads: string[] = [];
  vi.stubGlobal("fetch", async (_: string, init: RequestInit) => {
    const { channel_id, message_id } = JSON.parse(String(init.body));
    reads.push(channel_id + "/" + message_id);
    return Response.json({ id: message_id, content: '<iridium:tool name="Read" id="r"><iridium:input>{"file_path":"tiny.png"}</iridium:input><iridium:result at="12.0"><iridium:image mime="image/png" width="2" height="1" unsent/></iridium:result></iridium:tool>' });
  });
  const host = draw(<WorkLine channel="pics" n={2} session={session} work={{ steps: 1, running: false, from: 10, to: 14 }} may />);
  act(() => host.querySelector("button")!.click());
  expect(host.querySelector("img")).toBeNull();
  const show = host.querySelector<HTMLButtonElement>('button[aria-label="' + t("msg.showPictures") + '"]');
  expect(show).not.toBeNull();
  act(() => show!.click());
  const url = "/v1/internal/sessions/east%2Fagent/image?at=12.0&n=0";
  expect(host.querySelector("img")?.getAttribute("src")).toBe(url);
  expect(host.textContent).toContain(t("msg.unsent"));
  expect(reads).toEqual([]);
  await act(async () => host.querySelectorAll<HTMLButtonElement>("[aria-haspopup=dialog]")[1]!.click());
  expect(document.querySelector("[role=dialog] img")?.getAttribute("src")).toBe(url);
  expect(reads).toEqual(["east/agent/11.0"]);
});

test("a live call gets its late result by position without fetching its input again", async () => {
  knowMe({ id: "home/a", app: "home", login: "a" });
  const reads: string[] = [];
  vi.stubGlobal("fetch", async (path: string, init: RequestInit) => {
    const req = JSON.parse(String(init.body));
    const start = Number(req.next);
    if (path.endsWith("block.list")) {
      reads.push(req._data?.brief ? `after ${start}` : "full");
      const block = start === 10 ? { at: "10.0", kind: "tool", name: "Read", id: "r" } : { at: "20.0", kind: "result", id: "r", error: true };
      return Response.json({ data: [], _data: { start, end: start + 10, brief: true, blocks: [block] } });
    }
    reads.push(req.message_id);
    const content = req.message_id === "10.0" ? '<iridium:tool name="Read" id="r"><iridium:input>{"file_path":"file"}</iridium:input></iridium:tool>'
      : '<iridium:result id="r" error>not found</iridium:result>';
    return Response.json({ id: req.message_id, content });
  });
  const session = "live";
  const live = await readSteps(session, 10, undefined, 1);
  const first = await readStep(session, allStepsOf(live.blocks, true)[0]!, live.brief);
  expect(first.result).toBeUndefined();
  const done = await readSteps(session, 10, 30);
  const step = await readStep(session, allStepsOf(done.blocks, false)[0]!, done.brief);
  expect(step.result).toMatchObject({ at: "20.0", error: true, text: "not found" });
  expect(reads).toEqual(["after 10", "10.0", "after 20", "20.0"]);
});

test("a clipped result and a cached record share positions only within their own node", async () => {
  knowMe({ id: "home/a", app: "home", login: "a" });
  const session = "east/steps";
  const row = { kind: "tool" as const, at: "4.0", name: "Read", input: "{}", result: { at: "6.0", length: 30, text: "clipped" } };
  recordChat(session).log.take({ start: 4, end: 8, more: false, blocks: [row] });
  const reads: string[] = [];
  vi.stubGlobal("fetch", async (_: string, init: RequestInit) => {
    const { channel_id, message_id } = JSON.parse(String(init.body));
    reads.push(channel_id + "/" + message_id);
    const content = message_id === "6.0" ? "<iridium:result>complete result</iridium:result>"
      : '<iridium:tool name="Read"><iridium:input>{}</iridium:input><iridium:result at="6.0">another node</iridium:result></iridium:tool>';
    return Response.json({ id: message_id, content });
  });
  const east = await readStep(session, row, true);
  const west = await readStep("west/steps", row, true);
  expect(east.result?.text).toBe("complete result");
  expect(west.result?.text).toBe("another node");
  expect(reads).toEqual(["east/steps/6.0", "west/steps/4.0"]);
});
