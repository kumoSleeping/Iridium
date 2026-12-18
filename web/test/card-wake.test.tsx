// AgentCard self-wake switch (`→ [avatar] Name` + Switch, mirroring the empty composer hint):
// toggles whether the agent wakes automatically on the current user's plain messages.
import { Tooltip } from "@base-ui/react/tooltip";
import { QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { api, queryClient, speakAs } from "../src/api/client";
import type { ChannelMembers, Profile, Trigger } from "../src/api/types.gen";
import type { AgentRow } from "../src/chat/channel/lib";
import { AgentCard } from "../src/chat/channel/members";
import { broadWakeFor } from "../src/chat/channel/scripts";
import { t } from "../src/i18n";
import { setOwnNode } from "../src/places";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const owner = { id: "home/me", node: "home", name: "Me", login: "me", app: "home", bash: true, avatar: "/me.png" };
const guest = { id: "home/guest", node: "home", name: "Guest", login: "guest", app: "home", bash: false };

const baseRow: AgentRow = {
  session: "s1",
  member: "home/agent:s1",
  agent: "claude",
  nick: "Risa",
  name: "Claude",
  status: "idle",
  on: [],
  avatar: "/face.png",
};

const cardData: Profile = { id: "home/agent:s1", kind: "agent", name: "Claude", agentName: "Risa", avatar: "/face.png", agent: "claude" };

function seedMembers(on: Trigger[], opts: { me?: string; joined?: boolean; apps?: ChannelMembers["apps"] } = {}): ChannelMembers {
  const ms: ChannelMembers = {
    channel: "ch1",
    joined: opts.joined ?? true,
    me: opts.me,
    members: [{ member: "home/agent:s1", session: "s1", agent: "claude", nick: "Risa", on }],
    apps: opts.apps ?? [],
    logins: [],
  };
  queryClient.setQueryData(["members", "ch1"], ms);
  return ms;
}

let host: HTMLDivElement;
let root: ReturnType<typeof createRoot>;

const settle = () => act(async () => new Promise((r) => setTimeout(r, 0)));

async function draw(content: ReactNode) {
  await act(async () =>
    root.render(
      <QueryClientProvider client={queryClient}>
        <Tooltip.Provider>{content}</Tooltip.Provider>
      </QueryClientProvider>,
    ),
  );
}

beforeEach(() => {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  queryClient.clear();
  speakAs("home", "me");
  setOwnNode("Home");
  queryClient.setQueryData(["me"], owner);
  vi.spyOn(api, "me").mockResolvedValue(owner as never);
  vi.spyOn(api, "apps").mockResolvedValue({ apps: [], logins: [], invites: [] } as never);
  vi.spyOn(api, "memberCard").mockResolvedValue(cardData as never);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.restoreAllMocks();
  queryClient.clear();
  speakAs("", "");
});

describe("broadWakeFor", () => {
  test("matches * and <node>/* wildcards covering me or its bound pair", () => {
    expect(broadWakeFor([], "home/me")).toBeUndefined();
    expect(broadWakeFor(["home/me"], "home/me")).toBeUndefined();
    expect(broadWakeFor(["*"], "home/me")).toBe("*");
    expect(broadWakeFor(["home/*", "other/u"], "home/me")).toBe("home/*");
    expect(broadWakeFor(["otae/*"], "home/me", "otae/me")).toBe("otae/*");
    expect(broadWakeFor(["other/*"], "home/me")).toBeUndefined();
  });
});

describe("AgentCard self-wake switch", () => {
  test("renders `→ Risa` switch and toggles current user in plain wake list while preserving other senders", async () => {
    const initial: Trigger[] = [{ message: { from: ["home/other"] } }];
    seedMembers(initial, { me: "home/me" });
    const patch = vi.spyOn(api, "patchMember").mockImplementation(async (_ch, _m, body) => ({
      channel: "ch1",
      joined: true,
      me: "home/me",
      members: [{ member: "home/agent:s1", session: "s1", agent: "claude", nick: "Risa", on: body.on ?? [] }],
      apps: [],
      logins: [],
    }));

    await draw(<AgentCard channel="ch1" a={{ ...baseRow, on: initial }} may call={vi.fn()} record={vi.fn()} done={vi.fn()} />);

    const row = host.querySelector<HTMLElement>("[data-card-wake]")!;
    expect(row).not.toBeNull();
    expect(row.textContent).toContain("→");
    expect(row.textContent).toContain("Risa");

    const sw = row.querySelector<HTMLButtonElement>('button[role="switch"]')!;
    expect(sw.getAttribute("aria-checked")).toBe("false");
    expect(sw.disabled).toBe(false);

    await act(async () => sw.click());
    await settle();
    expect(sw.getAttribute("aria-checked")).toBe("true");
    expect(patch).toHaveBeenLastCalledWith("ch1", "home/agent:s1", {
      on: [{ message: { from: ["home/other", "home/me"] } }],
    });

    await act(async () => sw.click());
    await settle();
    expect(sw.getAttribute("aria-checked")).toBe("false");
    expect(patch).toHaveBeenLastCalledWith("ch1", "home/agent:s1", {
      on: [{ message: { from: ["home/other"] } }],
    });
  });

  test("shows 全体成员 and disables checked switch when covered by `*`", async () => {
    const allOn: Trigger[] = [{ message: { from: ["*"] } }];
    seedMembers(allOn, { me: "home/me" });
    const patch = vi.spyOn(api, "patchMember");

    await draw(<AgentCard channel="ch1" a={{ ...baseRow, on: allOn }} may call={vi.fn()} record={vi.fn()} done={vi.fn()} />);

    const sw = host.querySelector<HTMLButtonElement>('[data-card-wake] button[role="switch"]')!;
    expect(sw.getAttribute("aria-checked")).toBe("true");
    expect(sw.disabled).toBe(true);
    expect(host.querySelector("[data-card-wake-broad]")?.textContent).toBe(t("channel.recvEveryone"));

    await act(async () => sw.click());
    expect(patch).not.toHaveBeenCalled();
  });

  test("shows for joined guests and hides when caller is not a channel member", async () => {
    queryClient.setQueryData(["me"], guest);
    vi.spyOn(api, "me").mockResolvedValue(guest as never);
    seedMembers([], { me: "home/guest" });

    await draw(<AgentCard channel="ch1" a={baseRow} may call={vi.fn()} record={vi.fn()} done={vi.fn()} />);
    expect(host.querySelector("[data-card-wake]")).not.toBeNull();

    await draw(<AgentCard channel="ch1" a={baseRow} may={false} call={vi.fn()} record={vi.fn()} done={vi.fn()} />);
    expect(host.querySelector("[data-card-wake]")).toBeNull();
  });

  test("rolls back optimistic toggle when patchMember fails", async () => {
    seedMembers([], { me: "home/me" });
    vi.spyOn(api, "patchMember").mockRejectedValue(new Error("denied"));

    await draw(<AgentCard channel="ch1" a={baseRow} may call={vi.fn()} record={vi.fn()} done={vi.fn()} />);
    const sw = host.querySelector<HTMLButtonElement>('[data-card-wake] button[role="switch"]')!;
    expect(sw.getAttribute("aria-checked")).toBe("false");

    await act(async () => sw.click());
    await settle();
    expect(sw.getAttribute("aria-checked")).toBe("false");
  });
});
