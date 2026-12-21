// AgentCard compact thinking-effort slider, Workflow toggle, and real context ring key (kumo, 2026-12-21).
import { Tooltip } from "@base-ui/react/tooltip";
import { QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { api, queryClient, speakAs } from "../src/api/client";
import { InPopup } from "../src/api/query";
import type { Attached, Session, SessionState } from "../src/api/types.gen";
import { AgentCard } from "../src/chat/channel/members";
import { t } from "../src/i18n";
import { setOwnNode } from "../src/places";
import { setCarried } from "../src/store";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const owner = { id: "home/me", node: "home", name: "Me", login: "me", app: "home", bash: true, avatar: "/me.png" };
const guest = { id: "home/guest", node: "home", name: "Guest", login: "guest", app: "home", bash: false };

const BASE_SESSION: Session = { id: "s1", agent: "claude", cwd: "/w", status: "idle", hosted: true, live: true, updatedAt: 1 };
const WF_HTML = '<button id="wf" title="Workflow">Workflow</button><button id="wf-plan">Plan</button>';
const WF_ATTACHED: Attached[] = [
  {
    from: "ir",
    place: "effort",
    content: { zh: WF_HTML, en: WF_HTML },
  },
];
const LIVE: SessionState = {
  ...BASE_SESSION,
  model: "claude-opus-4",
  models: [{ value: "claude-opus-4", name: "Claude Opus", efforts: ["low", "medium", "high", "max"] }],
  efforts: ["low", "medium", "high", "max"],
  effort: "medium",
  attached: WF_ATTACHED,
  asks: [],
  tasks: [],
  queue: [],
  end: 0,
  proc: 1,
};
const AGENT = { session: "s1", member: "home/agent:s1", agent: "claude" as const, nick: "Nonoka", name: "Claude Opus", status: "idle" as const, on: [] };

const roots: ReturnType<typeof createRoot>[] = [];

async function draw(node: ReactNode, inPopup = true): Promise<HTMLDivElement> {
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  roots.push(root);
  const tree = inPopup ? <InPopup value={true}>{node}</InPopup> : node;
  await act(async () =>
    root.render(
      <QueryClientProvider client={queryClient}>
        <Tooltip.Provider>{tree}</Tooltip.Provider>
      </QueryClientProvider>,
    ),
  );
  return host;
}

beforeEach(() => {
  queryClient.clear();
  speakAs("home", "me");
  setOwnNode("Home");
  queryClient.setQueryData(["me"], owner);
  queryClient.setQueryData(["members", "c1"], { channel: "c1", joined: true, me: "home/me", members: [] });
  vi.spyOn(api, "memberCard").mockResolvedValue({ id: "home/agent:s1", kind: "agent", name: "Claude Opus", agentName: "Nonoka", agent: "claude" } as never);
  vi.spyOn(api, "agentChoices").mockResolvedValue({ models: [], efforts: [] } as never);
  setCarried("list", [BASE_SESSION]);
  setCarried("session:s1", LIVE);
  setCarried("context:s1", undefined);
});

afterEach(() => {
  for (const r of roots.splice(0)) act(() => r.unmount());
  vi.restoreAllMocks();
  setCarried("list", undefined);
  setCarried("session:s1", undefined);
  setCarried("context:s1", undefined);
  queryClient.clear();
  speakAs("", "");
  document.body.innerHTML = "";
});

describe("AgentCard compact effort slider, Workflow toggle, and real context ring", () => {
  test("renders compact EffortSlider and Workflow key inside a popup, updates effort & Workflow without closing", async () => {
    const setEffort = vi.spyOn(api, "effort").mockResolvedValue({ ok: true } as never);
    const pressBtn = vi.spyOn(api, "button").mockResolvedValue({ ok: true } as never);
    const done = vi.fn();

    const host = await draw(<AgentCard channel="c1" a={AGENT} may call={vi.fn()} record={vi.fn()} done={done} />);
    const box = host.querySelector("[data-card-effort]");
    expect(box).toBeTruthy();
    expect(box!.querySelector("[data-compact]")).toBeTruthy();

    // Slider starts at medium (index 1) and responds to keyboard ArrowRight -> high.
    const thumb = box!.querySelector<HTMLInputElement>('input[type="range"]');
    expect(thumb).toBeTruthy();
    expect(thumb!.value).toBe("1");

    await act(async () => {
      thumb!.focus();
      thumb!.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true }));
    });
    expect(setEffort).toHaveBeenCalledWith("s1", "high");
    expect(done).not.toHaveBeenCalled();

    // Workflow toggle cycles in place without closing the card and displays the active tag.
    const wfBtn = box!.querySelector<HTMLButtonElement>('button[aria-pressed="false"]');
    expect(wfBtn).toBeTruthy();
    await act(async () => wfBtn!.click());
    expect(pressBtn).toHaveBeenCalledWith("att:s1:ir:wf-plan", undefined);
    expect(wfBtn!.getAttribute("aria-pressed")).toBe("true");
    expect(box!.textContent).toContain("Workflow · Plan");
    expect(done).not.toHaveBeenCalled();
  });

  test("degrades to a single Workflow row when the model has no multi-level effort", async () => {
    setCarried("session:s1", {
      ...LIVE,
      models: [{ value: "claude-opus-4", name: "Claude Opus", noEffort: true }],
      efforts: [],
    });
    const host = await draw(<AgentCard channel="c1" a={AGENT} may done={vi.fn()} />);
    const box = host.querySelector("[data-card-effort]");
    expect(box).toBeTruthy();
    expect(box!.querySelector('input[type="range"]')).toBeNull();
    expect(box!.querySelector('button[aria-pressed]')).toBeTruthy();
  });

  test("hides effort block when unavailable, for non-members, and for guests", async () => {
    // No effort levels and no Workflow key.
    setCarried("session:s1", {
      ...LIVE,
      models: [{ value: "claude-opus-4", name: "Claude Opus", noEffort: true }],
      efforts: [],
      attached: [],
    });
    const empty = await draw(<AgentCard channel="c1" a={AGENT} may done={vi.fn()} />);
    expect(empty.querySelector("[data-card-effort]")).toBeNull();

    // Restore effort + Workflow, but check may=false and guest.
    setCarried("session:s1", LIVE);
    const nonMember = await draw(<AgentCard channel="c1" a={AGENT} may={false} done={vi.fn()} />);
    expect(nonMember.querySelector("[data-card-effort]")).toBeNull();

    queryClient.setQueryData(["me"], guest);
    const guestHost = await draw(<AgentCard channel="c1" a={AGENT} may done={vi.fn()} />);
    expect(guestHost.querySelector("[data-card-effort]")).toBeNull();
  });

  test("bottom record key uses real context Ring + xxxk/xxxk (no 上下文 text once usage exists) and amber tone at >=90%", async () => {
    const record = vi.fn();
    const done = vi.fn();

    // Before usage arrives: empty Ring + fallback label 上下文.
    const empty = await draw(<AgentCard channel="c1" a={AGENT} may call={vi.fn()} record={record} done={done} />);
    const fallbackBtn = empty.querySelector<HTMLButtonElement>(`button[aria-label="${t("channel.session")}"]`);
    expect(fallbackBtn).toBeTruthy();
    expect(fallbackBtn!.querySelector("svg circle")).toBeTruthy();
    expect(fallbackBtn!.textContent).toBe(t("channel.session"));

    // With normal usage (34%): Ring + 68.4k/200k, no 上下文 word in visible text.
    setCarried("context:s1", { used: 68_400, max: 200_000, categories: [] });
    const normal = await draw(<AgentCard channel="c1" a={AGENT} may call={vi.fn()} record={record} done={done} />);
    const ctxBtn = normal.querySelector<HTMLButtonElement>(`button[aria-label="${t("channel.session")} · 68.4k/200k"]`);
    expect(ctxBtn).toBeTruthy();
    expect(ctxBtn!.textContent).toBe("68.4k/200k");
    expect(ctxBtn!.textContent).not.toContain(t("channel.session"));
    const normalArc = ctxBtn!.querySelectorAll("svg circle")[1];
    expect(normalArc?.getAttribute("stroke")).toBe("var(--ink-2)");

    await act(async () => ctxBtn!.click());
    expect(record).toHaveBeenCalledWith("s1", "Nonoka");
    expect(done).toHaveBeenCalledOnce();

    // High usage (>=90%): amber --need ring stroke and text-need class.
    setCarried("context:s1", { used: 186_000, max: 200_000, categories: [] });
    const high = await draw(<AgentCard channel="c1" a={AGENT} may call={vi.fn()} record={record} done={vi.fn()} />);
    const highBtn = high.querySelector<HTMLButtonElement>(`button[aria-label="${t("channel.session")} · 186k/200k"]`);
    expect(highBtn).toBeTruthy();
    expect(highBtn!.textContent).toBe("186k/200k");
    expect(highBtn!.querySelector("[data-card-ctx-usage]")?.className).toContain("text-need");
    const highArc = highBtn!.querySelectorAll("svg circle")[1];
    expect(highArc?.getAttribute("stroke")).toBe("var(--need)");
  });
});
