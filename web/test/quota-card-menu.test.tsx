// Compact single-line agent quota (scheme A) on AgentCard and MemberItems (kumo, 2026-12-19/20),
// and removal of hover tooltips on the top bar keys (#9).
import { Menu } from "@base-ui/react/menu";
import { Tooltip } from "@base-ui/react/tooltip";
import { QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { queryClient } from "../src/api/client";
import { InPopup } from "../src/api/query";
import type { AgentQuota, QuotaWindow, Session, SessionState } from "../src/api/types.gen";
import { AgentCard, MemberItems } from "../src/chat/channel/members";
import { CU_HOME, CUScreenKey } from "../src/chat/channel/cuscreen";
import { CardQuotaBars } from "../src/chat/meters";
import { sessionQuotaQ } from "../src/chats";
import { t } from "../src/i18n";
import { setOwnNode } from "../src/places";
import { quotaFor, quotaQ, shortWindowTag } from "../src/quota";
import { setCarried } from "../src/store";
import { MenuPortal } from "../src/ui";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const OWNER = { id: "home/me", node: "home", name: "Me", login: "me", app: "home", bash: true, shell: true, admin: true };
const GUEST = { id: "home/guest", node: "home", name: "Guest", login: "guest", app: "home", bash: false, shell: false, admin: false };
const SESSION: Session = { id: "s1", agent: "claude", cwd: "/w", status: "idle", hosted: true, live: true, updatedAt: 1 };
const LIVE: SessionState = { ...SESSION, model: "claude-sonnet-4", asks: [], tasks: [], queue: [], end: 0, proc: 1 };
const AGENT = { session: "s1", member: "home/agent:s1", agent: "claude" as const, nick: "builder", name: "Claude", status: "idle" as const, on: [] };

const CLAUDE_QUOTA: AgentQuota = {
  agent: "claude",
  at: Date.now() - 60_000,
  live: true,
  windows: [
    { group: "session", percent: 42, resetsAt: Date.now() + 3_600_000 },
    { group: "weekly", percent: 85, resetsAt: Date.now() + 86_400_000 },
    { group: "weekly", model: "Fable", percent: 20 },
  ],
};

const DSH_QUOTA: AgentQuota = {
  agent: "dsh",
  provider: "deepseek-official",
  at: Date.now() - 60_000,
  live: true,
  windows: [],
  balance: [{ currency: "CNY", total: 12.34, granted: 2.34, toppedUp: 10 }],
};

const DSH_MISTRAL_QUOTA: AgentQuota = {
  agent: "dsh",
  provider: "mistral",
  at: Date.now() - 30_000,
  live: true,
  windows: [{ group: "vibe", percent: 31 }],
};

const PI_CODEX_QUOTA: AgentQuota = {
  agent: "pi",
  provider: "openai-codex",
  at: Date.now() - 30_000,
  live: true,
  windows: [{ group: "weekly", percent: 24 }],
};

const PI_DEEPSEEK_QUOTA: AgentQuota = {
  agent: "pi",
  provider: "deepseek",
  at: Date.now() - 20_000,
  live: true,
  windows: [],
  balance: [{ currency: "CNY", total: 85, granted: 10, toppedUp: 75 }],
};

const roots: ReturnType<typeof createRoot>[] = [];
async function draw(node: ReactNode, inPopup = false): Promise<HTMLDivElement> {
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

const inMenu = (node: ReactNode) => (
  <Menu.Root open>
    <MenuPortal>
      <Menu.Positioner>
        <Menu.Popup>{node}</Menu.Popup>
      </Menu.Positioner>
    </MenuPortal>
  </Menu.Root>
);

beforeEach(() => {
  setOwnNode("home");
  queryClient.clear();
  vi.stubGlobal("fetch", async () => new Response("{}", { status: 404, headers: { "content-type": "application/json" } }));
  queryClient.setQueryData(["me"], OWNER);
  queryClient.setQueryData(["members", "c1"], { channel: "c1", multi: true, members: [], joined: true });
  queryClient.setQueryData(sessionQuotaQ("s1", LIVE.model).queryKey, CLAUDE_QUOTA);
  setCarried("list", [SESSION]);
  setCarried("session:s1", LIVE);
  location.hash = "#/s/c1";
});

afterEach(() => {
  for (const r of roots.splice(0)) act(() => r.unmount());
  vi.unstubAllGlobals();
  document.body.innerHTML = "";
});

describe("shortWindowTag", () => {
  test("shortens spans and disambiguates shared model families", () => {
    const claude: QuotaWindow[] = [
      { group: "session", percent: 42 },
      { group: "weekly", percent: 85 },
      { group: "weekly", model: "Fable", percent: 20 },
    ];
    expect(claude.map((w) => shortWindowTag(w, claude))).toEqual(["5h", "7d", "Fable"]);

    const agy: QuotaWindow[] = [
      { group: "session", model: "Gemini", percent: 10 },
      { group: "weekly", model: "Gemini", percent: 50 },
      { group: "session", model: "Claude · GPT-OSS", percent: 30 },
    ];
    expect(agy.map((w) => shortWindowTag(w, agy))).toEqual(["Gemini 5h", "Gemini 7d", "Claude"]);
  });
});

describe("compact quota row (scheme A) on AgentCard and MemberItems", () => {
  test("AgentCard renders one compact row and opens QuotaDetail on click", async () => {
    const done = vi.fn();
    const el = await draw(<AgentCard channel="c1" a={AGENT} may done={done} />, true);
    expect(el.textContent).toContain("5h");
    expect(el.textContent).toContain("42%");
    expect(el.textContent).toContain("7d");
    expect(el.textContent).toContain("85%");
    expect(el.textContent).toContain("Fable");
    expect(el.textContent).toContain("20%");
    // Compact at rest: no inline meters until clicked.
    expect(el.querySelector('[role="meter"]')).toBeNull();
    const trigger = [...el.querySelectorAll("button")].find((b) => b.getAttribute("aria-label")?.includes("42%"));
    expect(trigger).toBeTruthy();
    await act(async () => trigger!.click());
    expect(document.body.querySelectorAll('[role="meter"]').length).toBe(3);
    const stats = [...document.body.querySelectorAll("button")].find((b) => b.textContent?.includes(t("quota.stats")));
    expect(stats).toBeTruthy();
    await act(async () => stats!.click());
    expect(done).toHaveBeenCalledOnce();
    expect(location.hash).toBe("#/settings/usage");
  });

  test("AgentCard shows balance for dsh only on deepseek-official models and hides it otherwise", async () => {
    setCarried("list", [{ ...SESSION, id: "d1", agent: "dsh" }]);
    setCarried("session:d1", { ...LIVE, id: "d1", agent: "dsh", model: "deepseek-official/deepseek-flash" });
    queryClient.setQueryData(sessionQuotaQ("d1", "deepseek-official/deepseek-flash").queryKey, DSH_QUOTA);
    const official = await draw(<AgentCard channel="c1" a={{ ...AGENT, session: "d1", member: "home/agent:d1", agent: "dsh" }} may done={() => {}} />, true);
    expect(official.textContent).toContain(t("quota.balance"));
    expect(official.textContent).toContain("12.34");

    // Non-official provider must never show the cached deepseek-official balance.
    setCarried("session:d1", { ...LIVE, id: "d1", agent: "dsh", model: "deepseek/deepseek-flash" });
    queryClient.setQueryData(sessionQuotaQ("d1", "deepseek/deepseek-flash").queryKey, DSH_QUOTA);
    const thirdParty = await draw(<AgentCard channel="c1" a={{ ...AGENT, session: "d1", member: "home/agent:d1", agent: "dsh" }} may done={() => {}} />, true);
    expect(thirdParty.textContent).not.toContain("12.34");

    // Plugin quota for dsh (e.g. mistral) shows its own windows instead of DeepSeek balance.
    setCarried("session:d1", { ...LIVE, id: "d1", agent: "dsh", model: "mistral/deepseek-flash" });
    queryClient.setQueryData(sessionQuotaQ("d1", "mistral/deepseek-flash").queryKey, DSH_MISTRAL_QUOTA);
    const mistral = await draw(<AgentCard channel="c1" a={{ ...AGENT, session: "d1", member: "home/agent:d1", agent: "dsh" }} may done={() => {}} />, true);
    expect(mistral.textContent).toContain("vibe");
    expect(mistral.textContent).toContain("31%");
    expect(mistral.textContent).not.toContain("12.34");
  });

  test("AgentCard and MemberItems show pi plugin quota matching the session provider", async () => {
    setCarried("list", [{ ...SESSION, id: "p1", agent: "pi" }]);
    setCarried("session:p1", { ...LIVE, id: "p1", agent: "pi", model: "openai-codex/gpt-5.4" });
    queryClient.setQueryData(sessionQuotaQ("p1", "openai-codex/gpt-5.4").queryKey, PI_CODEX_QUOTA);
    const pi = { ...AGENT, session: "p1", member: "home/agent:p1", agent: "pi" as const };
    const card = await draw(<AgentCard channel="c1" a={pi} may done={() => {}} />, true);
    expect(card.textContent).toContain("7d");
    expect(card.textContent).toContain("24%");
    await draw(inMenu(<MemberItems channel="c1" a={pi} may call={() => {}} ask={() => {}} />), true);
    expect(document.body.textContent).toContain("24%");
  });

  test("MemberItems shows compact row above separator and menu items", async () => {
    await draw(inMenu(<MemberItems channel="c1" a={AGENT} may call={() => {}} ask={() => {}} />), true);
    const el = document.body;
    expect(el.textContent).toContain("5h");
    expect(el.textContent).toContain("42%");
    const quotaItem = [...el.querySelectorAll('[role="menuitem"]')].find((x) => x.textContent?.includes("42%"));
    const sep = el.querySelector('[role="separator"]');
    const callItem = [...el.querySelectorAll('[role="menuitem"]')].find((x) => x.textContent?.includes(t("channel.call")));
    expect(quotaItem && sep && callItem).toBeTruthy();
    expect(quotaItem!.compareDocumentPosition(sep!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(sep!.compareDocumentPosition(callItem!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  test("no quota row and no stray separator when agent has no quota", async () => {
    setCarried("list", [{ ...SESSION, id: "p1", agent: "pi" }]);
    setCarried("session:p1", { ...LIVE, id: "p1", agent: "pi", model: "deepseek-flash" });
    queryClient.setQueryData(sessionQuotaQ("p1", "deepseek-flash").queryKey, null);
    const pi = { ...AGENT, session: "p1", member: "home/agent:p1", agent: "pi" as const };
    const card = await draw(<AgentCard channel="c1" a={pi} may done={() => {}} />, true);
    expect(card.textContent).not.toContain("5h");
    await draw(inMenu(<MemberItems channel="c1" a={pi} may call={() => {}} ask={() => {}} />), true);
    expect(document.body.querySelector('[role="separator"]')).toBeNull();
  });

  test("guest user sees no quota row on AgentCard or MemberItems", async () => {
    queryClient.setQueryData(["me"], GUEST);
    const guestCard = await draw(<AgentCard channel="c1" a={AGENT} may done={() => {}} />, true);
    expect(guestCard.textContent).not.toContain("42%");
    await draw(inMenu(<MemberItems channel="c1" a={AGENT} may call={() => {}} ask={() => {}} />), true);
    expect(document.body.textContent).not.toContain("42%");
  });

  test("CUScreenKey stays visible on local, far, and Home views for host-access users, hides for guests, and has no hover tooltip", async () => {
    for (const id of ["c1", "other/c1", CU_HOME]) {
      const el = await draw(<CUScreenKey id={id} />);
      const btn = el.querySelector(`button[aria-label="${t("cu.screen")}"]`);
      expect(btn).toBeTruthy();
      expect(btn!.hasAttribute("data-base-ui-tooltip-trigger")).toBe(false);
    }
    queryClient.setQueryData(["me"], GUEST);
    const guest = await draw(<CUScreenKey id="c1" />);
    expect(guest.querySelector(`button[aria-label="${t("cu.screen")}"]`)).toBeNull();
  });
});

describe("quotaFor provider matching", () => {
  test("matches provider-scoped pi and dsh quotas strictly by provider/ prefix", () => {
    const all = [CLAUDE_QUOTA, DSH_QUOTA, DSH_MISTRAL_QUOTA, PI_CODEX_QUOTA, PI_DEEPSEEK_QUOTA];
    expect(quotaFor(all, "claude", ["claude-sonnet-4"])).toBe(CLAUDE_QUOTA);
    expect(quotaFor(all, "dsh", ["deepseek-official/deepseek-flash"])).toBe(DSH_QUOTA);
    expect(quotaFor(all, "dsh", ["deepseek/deepseek-flash"])).toBeUndefined();
    expect(quotaFor(all, "dsh", ["deepseek-flash"])).toBeUndefined();
    expect(quotaFor(all, "dsh", ["mistral/deepseek-flash"])).toBe(DSH_MISTRAL_QUOTA);
    expect(quotaFor(all, "pi", ["openai-codex/gpt-5.4"])).toBe(PI_CODEX_QUOTA);
    expect(quotaFor(all, "pi", ["deepseek/deepseek-chat"])).toBe(PI_DEEPSEEK_QUOTA);
    expect(quotaFor(all, "pi", ["anthropic/claude-sonnet-4"])).toBeUndefined();
    expect(quotaFor(all, "pi", [])).toBeUndefined();
  });
});

describe("CardQuotaBars beside hand card avatar", () => {
  test("renders matching provider quotas for dsh and pi, nothing for unmatched/remote/guest", async () => {
    queryClient.setQueryData(quotaQ.queryKey, {
      agents: [
        CLAUDE_QUOTA,
        DSH_QUOTA,
        DSH_MISTRAL_QUOTA,
        PI_CODEX_QUOTA,
        PI_DEEPSEEK_QUOTA,
        {
          agent: "codex",
          at: Date.now(),
          live: true,
          windows: [
            { group: "session", percent: 25 },
            { group: "weekly", model: "GPT-5.3-Codex-Spark", percent: 70 },
          ],
        },
      ],
    });

    // Claude: 3 windows -> 3 bars, bottom-aligned in header order (42%, 85%, 20%).
    const claude = await draw(<CardQuotaBars agent="claude" using={["claude-sonnet-4"]} local picked={false} phone={false} />);
    const stack = claude.querySelector("[data-card-quota]");
    expect(stack).toBeTruthy();
    expect(stack!.className).toContain("justify-end");
    expect(stack!.children.length).toBe(3);
    expect(stack!.getAttribute("aria-label")).toContain("42%");
    expect(stack!.getAttribute("aria-label")).toContain("85%");
    expect(stack!.getAttribute("aria-label")).toContain("20%");

    // Codex with base model: only 1 matching window -> 1 bar (no blank placeholder).
    const codex = await draw(<CardQuotaBars agent="codex" using={["gpt-5.3-codex"]} local picked phone />);
    expect(codex.querySelector("[data-card-quota]")!.children.length).toBe(1);

    // dsh official model: shows DeepSeek official balance.
    const dshOfficial = await draw(<CardQuotaBars agent="dsh" using={["deepseek-official/deepseek-flash"]} local picked={false} phone={false} />);
    expect(dshOfficial.textContent).toContain("12.34");

    // dsh non-official or bare model: never leaks DeepSeek official balance.
    const dshThirdParty = await draw(<CardQuotaBars agent="dsh" using={["deepseek/deepseek-flash"]} local picked={false} phone={false} />);
    expect(dshThirdParty.querySelector("[data-card-quota]")).toBeNull();
    const dshBare = await draw(<CardQuotaBars agent="dsh" using={["deepseek-flash"]} local picked={false} phone={false} />);
    expect(dshBare.querySelector("[data-card-quota]")).toBeNull();

    // dsh plugin quota (mistral): shows mistral window bar instead of DeepSeek balance.
    const dshMistral = await draw(<CardQuotaBars agent="dsh" using={["mistral/deepseek-flash"]} local picked={false} phone={false} />);
    expect(dshMistral.querySelector("[data-card-quota]")!.children.length).toBe(1);
    expect(dshMistral.querySelector("[data-card-quota]")!.getAttribute("aria-label")).toContain("31%");

    // pi plugin quotas: match each card's provider (windows for openai-codex, balance for deepseek, nothing when unmatched).
    const piCodex = await draw(<CardQuotaBars agent="pi" using={["openai-codex/gpt-5.4"]} local picked={false} phone={false} />);
    expect(piCodex.querySelector("[data-card-quota]")!.children.length).toBe(1);
    expect(piCodex.querySelector("[data-card-quota]")!.getAttribute("aria-label")).toContain("24%");
    const piDeepseek = await draw(<CardQuotaBars agent="pi" using={["deepseek/deepseek-chat"]} local picked={false} phone={false} />);
    expect(piDeepseek.textContent).toContain("85.00");
    const piUnknown = await draw(<CardQuotaBars agent="pi" using={["anthropic/claude-sonnet-4"]} local picked={false} phone={false} />);
    expect(piUnknown.querySelector("[data-card-quota]")).toBeNull();

    // Remote card and guest: render nothing.
    const remote = await draw(<CardQuotaBars agent="claude" using={[]} local={false} picked={false} phone={false} />);
    expect(remote.querySelector("[data-card-quota]")).toBeNull();
    queryClient.setQueryData(["me"], GUEST);
    const guest = await draw(<CardQuotaBars agent="claude" using={[]} local picked={false} phone={false} />);
    expect(guest.querySelector("[data-card-quota]")).toBeNull();
  });
});
