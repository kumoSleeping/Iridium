// The quota read again as its bars are opened (quota.ts refreshQuota; kumo, 2026-12-04: entered,
// the bars were hours old): pointed at, pressed or opened, the bars ask POST quota/refresh for their
// agent; one out at a time an agent, none again within a minute; the answer goes into the
// ["quota"] query, so the popover, open at once with the last read, takes the new values in
// place. Iridium's quota (AccountsQuota): every account read, each with its read time.
import { QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { queryClient } from "../src/api/client";
import type { AgentInfo, Quota } from "../src/api/types.gen";
import { AccountsQuota, barRows, MiniBars, QuotaBars, SessionQuotaRow } from "../src/chat/meters";
import { sessionQuotaQ } from "../src/chats";
import { t } from "../src/i18n";
import { compactQuotaBars } from "../src/mobiledock";
import { forgetRefreshes, quotaAgents, quotaRead, refreshQuota, windowFor } from "../src/quota";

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
const flush = () => act(async () => void (await new Promise((r) => setTimeout(r, 0))));

const HOUR = 3_600_000;
const quota = (pct: number, at: number): Quota => ({
  agents: [
    { agent: "claude", account: "a@example.com", windows: [{ group: "session", percent: pct }, { group: "weekly", percent: 40 }], at, live: false },
    { agent: "dsh", windows: [], balance: [{ currency: "CNY", total: 9.5, granted: 0, toppedUp: 9.5 }], at, live: false },
  ],
});

/** The server: POST quota/refresh answered with next (once wait is let go), every ask kept. */
function serve(next: Quota, wait?: Promise<void>) {
  const asked: { url: string; body?: unknown }[] = [];
  vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
    asked.push({ url: String(url), body: init?.body ? JSON.parse(String(init.body)) : undefined });
    if (wait) await wait;
    const body = String(url).includes("/quota") ? next : {};
    return new Response(JSON.stringify(body), { headers: { "content-type": "application/json" } });
  });
  return asked;
}
const refreshes = <T extends { url: string }>(asked: T[]) => asked.filter((a) => a.url.includes("/quota/refresh"));

beforeEach(() => {
  forgetRefreshes();
  queryClient.clear();
  queryClient.setQueryData(["me"], LOCAL_ME);
});
afterEach(() => {
  for (const r of roots.splice(0)) act(() => r.unmount());
  vi.unstubAllGlobals();
  vi.useRealTimers();
  document.body.innerHTML = "";
});

test("a guest's bars ask nothing", async () => {
  queryClient.setQueryData(["me"], { ...LOCAL_ME, local: false, admin: false, bash: false, web: true });
  queryClient.setQueryData(sessionQuotaQ("s1").queryKey, quota(10, Date.now()).agents[0]);
  const asked = serve(quota(60, Date.now()));
  draw(<QuotaBars agent="claude" session="s1" usageAt={{}} live={false} using={[]} />);
  await flush();
  expect(refreshes(asked)).toHaveLength(0);
});

test("Iridium's quota: each account read, its agent, account and read time; none, nothing", () => {
  const q = quota(10, Date.now() - 2 * HOUR);
  expect(quotaRead(q).map((a) => a.agent)).toEqual(["claude", "dsh"]);
  // A balance alone comes with windows null (dsh, as the server said it): none, not a crash.
  const bare = { agents: [{ agent: "dsh", windows: null, balance: [{ currency: "CNY", total: 1 }], at: 1, live: false }] } as unknown as typeof q;
  expect(quotaRead(bare).map((a) => a.windows)).toEqual([[]]);
  // Read again: those Iridium's computer has that report a quota, and any read before.
  const infos = [{ agent: "claude", quota: true }, { agent: "pi", quota: false }, { agent: "codex", quota: true }] as AgentInfo[];
  expect(quotaAgents([{ agent: "claude" }, { agent: "pi" }], infos, q)).toEqual(["claude", "dsh"]);
  expect(quotaAgents([], infos, q)).toEqual(["claude", "dsh"]);
  queryClient.setQueryData(["quota"], q);
  const here = draw(<AccountsQuota />);
  expect(here.querySelectorAll("section")).toHaveLength(2);
  expect(here.textContent).toContain("a@example.com");
  expect(here.querySelectorAll('[role="meter"]')).toHaveLength(2);
  expect(here.textContent).toContain(t("quota.read", { ago: t("ago.hour", { n: 2 }) }));
  expect(here.textContent).toContain(t("quota.balance"));
  queryClient.setQueryData(["quota"], { agents: [] });
  expect(draw(<AccountsQuota />).textContent).toBe("");
  // One that ran at another computer (before 2026-12-04): no account's bars are its own.
  queryClient.setQueryData(sessionQuotaQ("s1").queryKey, q.agents[0]);
  expect(draw(<QuotaBars agent="claude" session="s1" usageAt={{}} machine="pc" live={false} using={[]} compact />).textContent).toBe("");
});

test("single-window Codex compact quota renders one bar without an empty placeholder track", () => {
  queryClient.setQueryData(sessionQuotaQ("s1").queryKey, {
    agent: "codex", windows: [{ group: "weekly", percent: 35 }], at: Date.now(), live: true,
  });
  const el = draw(<QuotaBars agent="codex" session="s1" usageAt={{}} live using={[]} compact />);
  expect(el.querySelectorAll(".bg-fill-2")).toHaveLength(1);
});

test("OpenCode Go merges three windows into two compact duration bars while keeping all three in label", () => {
  expect(quotaRead({ agents: [{
    agent: "opencode", provider: "opencode-go", windows: [{ group: "session", percent: 78, resetsAt: 1 }], at: 1, live: false,
  }] })[0]?.windows[0]?.percent).toBe(0);
  const model = "opencode-go/deepseek-v4.1-flash";
  queryClient.setQueryData(sessionQuotaQ("go", model).queryKey, {
    agent: "opencode", provider: "opencode-go", windows: [
      { group: "session", percent: 0 },
      { group: "weekly", percent: 38 },
      { group: "monthly", percent: 30 },
    ], at: Date.now(), live: true,
  });
  const el = draw(<QuotaBars agent="opencode" session="go" usageAt={{}} live using={[model]} compact />);
  expect(el.querySelectorAll(".bg-fill-2")).toHaveLength(2);
  expect(el.querySelector("button")?.getAttribute("aria-label")).toMatch(/OpenCode Go.*0%.*38%.*30%/);
});

test("Antigravity 4-window MiniBars merges into 2 stacked duration bars (short/long peak, never 2x2 grid) and multi-node Home takes peak", () => {
  const agyWindows = [
    { group: "session", model: "Gemini", percent: 45 },
    { group: "weekly", model: "Gemini", percent: 22 },
    { group: "session", model: "Claude · GPT", percent: 0 },
    { group: "weekly", model: "Claude · GPT", percent: 0 },
  ];
  const [shortRow, longRow] = barRows(agyWindows);
  expect(shortRow).toEqual([{ group: "session", model: "Gemini", percent: 45 }]);
  expect(longRow).toEqual([{ group: "weekly", model: "Gemini", percent: 22 }]);
  const el = draw(<MiniBars q={{ agent: "agy" }} windows={agyWindows} stale={false} />);
  // Strictly 2 stacked full-width bars, never 4 split bars.
  expect(el.querySelectorAll(".bg-fill-2")).toHaveLength(2);

  // Multi-node HomeWindow entries merge per (group, model) by peak percent across nodes.
  expect(
    compactQuotaBars([
      { agent: "codex", node: "codex-a", group: "weekly", percent: 15 },
      { agent: "codex", node: "codex-b", group: "weekly", percent: 100 },
      { agent: "codex", node: "codex-c", group: "weekly", percent: 85 },
    ]),
  ).toEqual([null, 100]);
});

test("windowFor matches Orchestrator models to Gemini and prevents GPT-5.3-Codex prefix collision with Spark", () => {
  const gemini = { group: "session", model: "Gemini", percent: 35 };
  const thirdParty = { group: "session", model: "Claude · GPT", percent: 0 };
  for (const m of ["gemini-pro-orchestrator", "gemini-pro-orchestrator-neon", "Orchestrator (Carbon)", "Orchestrator (Neon)"]) {
    expect(windowFor(gemini, [m], [gemini, thirdParty])).toBe(true);
    expect(windowFor(thirdParty, [m], [gemini, thirdParty])).toBe(false);
  }
  const codexBase = { group: "weekly", model: "GPT-5.3-Codex", percent: 20 };
  const codexSpark = { group: "weekly", model: "GPT-5.3-Codex-Spark", percent: 65 };
  const both = [codexBase, codexSpark];
  expect(windowFor(codexBase, ["gpt-5.3-codex"], both)).toBe(true);
  expect(windowFor(codexSpark, ["gpt-5.3-codex"], both)).toBe(false);
  expect(windowFor(codexBase, ["gpt-5.3-codex-spark"], both)).toBe(false);
  expect(windowFor(codexBase, ["gpt-5.3-codex-spark"])).toBe(false);
  expect(windowFor(codexSpark, ["gpt-5.3-codex-spark"], both)).toBe(true);
});

test("canonical sessionQuotaQ key hits prefetched node sessions and refreshQuota deduplicates across sibling sessions", async () => {
  expect(sessionQuotaQ("nodeA:s1").queryKey).toEqual(["quota", "session", "nodeA:s1"]);
  expect(sessionQuotaQ("nodeA:s1", "Orchestrator (Neon)").queryKey).toEqual(["quota", "session", "nodeA:s1"]);

  const initial = {
    agent: "agy" as const,
    account: "team@example.com",
    windows: [
      { group: "session", model: "Gemini", percent: 28 },
      { group: "session", model: "Claude · GPT", percent: 0 },
    ],
    at: Date.now(),
    live: true,
  };
  // Prefetched without model (as nodeAgentsAhead does).
  queryClient.setQueryData(sessionQuotaQ("nodeA:s1").queryKey, initial);
  const cardRow = draw(<SessionQuotaRow agent="agy" session="nodeA:s1" usageAt={{}} live using={["Orchestrator (Neon)"]} />);
  await flush();
  expect(cardRow.textContent).toContain("28%");
  expect(cardRow.textContent).not.toContain("Claude");

  // Hovering 5 sessions sharing the same account fires only 1 sessionQuota refresh and updates all 5.
  for (const id of ["s1", "s2", "s3", "s4", "s5"]) {
    queryClient.setQueryData(sessionQuotaQ(id).queryKey, {
      agent: "claude",
      account: "shared@example.com",
      windows: [{ group: "session", percent: 12 }],
      at: Date.now() - 10_000,
      live: true,
    });
  }
  const refreshed = {
    agent: "claude" as const,
    account: "shared@example.com",
    windows: [{ group: "session", percent: 44 }],
    at: Date.now(),
    live: true,
  };
  let sessionRefreshCalls = 0;
  vi.stubGlobal("fetch", async (url: string) => {
    if (String(url).includes("refresh=1")) sessionRefreshCalls++;
    return new Response(JSON.stringify(refreshed), { headers: { "content-type": "application/json" } });
  });
  for (const id of ["s1", "s2", "s3", "s4", "s5"]) refreshQuota("claude", id, queryClient, "claude-opus-4-6");
  await flush();
  expect(sessionRefreshCalls).toBe(1);
  for (const id of ["s1", "s2", "s3", "s4", "s5"]) {
    expect(queryClient.getQueryData<typeof refreshed>(sessionQuotaQ(id).queryKey)?.windows[0]?.percent).toBe(44);
  }
});
