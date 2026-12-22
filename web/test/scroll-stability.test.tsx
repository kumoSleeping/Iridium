// @vitest-environment happy-dom
import { QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { knowMe, queryClient } from "../src/api/client";
import { NickLink, Nicks, type Named } from "../src/chat/channel/nick";
import { boxes } from "../src/chat/channel/lazyrows";
import { loadRowHeights, persistedRowHeights, rememberRowHeight, rememberedWorkRows, resetRowHeights, setRowHeightsShelves } from "../src/chat/channel/rowheights";
import { knownPicDims, rememberPicDims, resetPicDims } from "../src/chat/picdims";
import { WorkLine } from "../src/chat/work";
import { resetSpans, seedSpans } from "../src/chat/spans";
import type { AgentRow } from "../src/chat/channel/lib";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
const LOCAL_ME = { id: "home/o1", name: "kumo", app: "home", node: "home", login: "o1", local: true, public: false, admin: true, bash: true, usedToday: 0 };

const roots: ReturnType<typeof createRoot>[] = [];
function draw(node: ReactNode): HTMLDivElement {
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  roots.push(root);
  act(() => root.render(<QueryClientProvider client={queryClient}>{node}</QueryClientProvider>));
  return host;
}

const memShelf = () => {
  let raw: string | undefined;
  return {
    get: async () => raw,
    put: async (v: string) => { raw = v; },
    drop: async () => { raw = undefined; },
  };
};

beforeEach(() => {
  localStorage.clear();
  resetPicDims();
  setRowHeightsShelves(memShelf(), memShelf());
  queryClient.setQueryData(["me"], LOCAL_ME);
  knowMe({ id: "home/o1", app: "home", login: "o1" });
});

afterEach(() => {
  for (const r of roots.splice(0)) act(() => r.unmount());
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  localStorage.clear();
  resetPicDims();
  resetRowHeights();
  act(() => resetSpans());
  document.body.innerHTML = "";
});

test("cached image dimensions survive a reload and ignore the retry parameter", () => {
  const url = "/v1/internal/sessions/s2/files/r2?v=999";
  rememberPicDims(`${url}&try=1.0`, 1000, 500);
  window.dispatchEvent(new Event("pagehide"));
  resetPicDims();
  expect(knownPicDims(url)).toEqual({ w: 1000, h: 500 });
});

describe("per-channel row heights and WorkLine scaling", () => {
  test("persists per-channel row heights and matches them in boxes() after reload", async () => {
    const lkey = "1.0000:1.0000";
    const rows = Array.from({ length: 12 }, (_, i) => ({ key: `m${i + 1}`, sig: `sig-${i + 1}` }));
    for (const r of rows) rememberRowHeight("ch-a", lkey, 680, r.key, 320, r.sig);
    window.dispatchEvent(new Event("pagehide"));
    resetRowHeights();
    await loadRowHeights();
    const loaded = persistedRowHeights("ch-a", lkey);
    expect(loaded?.w).toBe(680);
    const seen = new Map(Object.entries(loaded!.rows).map(([k, [h, sig]]) => [k, { sig, h, w: loaded!.w }]));
    const out = boxes(rows, seen, () => false, null, 700, 680, 64, 20, (r) => r.sig);
    expect(out).not.toBeNull();
    expect(out!.get("m1")).toBe(320);
    // Changed content signature invalidates that row's cached height.
    const mutated = rows.map((r) => (r.key === "m1" ? { ...r, sig: "changed" } : r));
    const out2 = boxes(mutated, seen, () => false, null, 700, 680, 64, 20, (r) => r.sig);
    expect(out2?.has("m1")).toBe(false);
  });

  test("remembered-open WorkLine reserves exact tool+thinking row count before span reloads", async () => {
    // 2 tool calls + 2 thinking blocks = 4 rendered rows (more than work.steps === 2).
    seedSpans([
      {
        session: "s-think",
        from: 10,
        to: 20,
        brief: true,
        blocks: [
          { at: "10.0", kind: "thinking", text: "first thought" },
          { at: "11.0", kind: "tool", name: "Read", id: "t1" },
          { at: "12.0", kind: "thinking", text: "second thought" },
          { at: "13.0", kind: "tool", name: "Bash", id: "t2" },
        ],
      },
    ]);
    const first = draw(<WorkLine channel="c-think" n={5} session="s-think" work={{ steps: 2, running: false, from: 10, to: 20, ms: 500 }} may />);
    await act(async () => first.querySelector("button")!.click());
    expect(rememberedWorkRows("c-think", 5)).toBe(4);
    for (const r of roots.splice(0)) act(() => r.unmount());
    document.body.innerHTML = "";
    act(() => resetSpans());

    vi.stubGlobal("fetch", () => new Promise(() => {}));
    const reopened = draw(<WorkLine channel="c-think" n={5} session="s-think" work={{ steps: 2, running: false, from: 10, to: 20, ms: 500 }} may />);
    // Reserves all 4 rows (2 tools + 2 thinking), not just work.steps (2).
    expect(reopened.querySelectorAll("[data-step-placeholder]")).toHaveLength(4);
  });
});

describe("NickLink clickable member lookup", () => {
  test("resolves renamed agent by member ID so join event stays clickable", () => {
    const agent: AgentRow = {
      session: "ad7536ae",
      member: "mtpequv7ss2tfzzv/agent:ad7536ae",
      agent: "agy" as AgentRow["agent"],
      nick: "Shion",
      name: "Gemini 4 Neon High",
      status: "idle",
      on: [],
    };
    const named: Named = {
      agents: [agent],
      people: [],
      names: ["Shion"],
      card: () => <div>Shion Card</div>,
    };
    const host = draw(
      <Nicks.Provider value={named}>
        <NickLink nick="gemini-4-neon" member="mtpequv7ss2tfzzv/agent:ad7536ae" />
      </Nicks.Provider>,
    );
    const btn = host.querySelector("button");
    expect(btn).toBeTruthy();
    expect(btn!.textContent).toContain("Shion");
  });
});
