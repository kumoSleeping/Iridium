// The empty channel's hand (src/chat/channel/hand.tsx handOf; docs/前端设计规范.md "空频道"): the
// roles, the one this person used last first, then a card for each kind detected; at most eight; fewer
// than three, a kind again with another of its models.
import { expect, test } from "vitest";
import type { Agent, AgentChoices, Role, Session } from "../src/api/types.gen";
import { handOf, kindsUsed, } from "../src/chat/channel/hand";

const role = (id: string, agent: Agent, used?: number, model?: string): Role => ({ id, name: id, agent, used, model });
const name = (k: Agent) => k;
const keys = (cards: { key: string }[]) => cards.map((c) => c.key);

test("fewer than three: a kind again with another model, the ones used first", () => {
  const claude: AgentChoices = {
    efforts: [],
    models: [{ value: "opus", name: "Opus", default: true }, { value: "sonnet", name: "Sonnet" }, { value: "haiku", name: "Haiku" }],
    ran: "opus",
    picked: { haiku: "low" },
  };
  const codex: AgentChoices = { efforts: [], models: [{ value: "gpt", name: "GPT", default: true }, { value: "mini", name: "Mini" }] };
  const asked = (k: Agent) => (k === "claude" ? claude : k === "codex" ? codex : undefined);
  const one = handOf([], ["claude"], asked, name);
  expect(keys(one)).toEqual(["kind:claude", "kind:claude:haiku", "kind:claude:sonnet"]);
  expect(one[1]!.body).toEqual({ agent: "claude", model: "haiku" });
  expect(one[1]!.model).toBe("Haiku");
  expect(keys(handOf([], ["claude", "codex"], asked, name))).toEqual(["kind:claude", "kind:codex", "kind:claude:haiku"]);
  // A role of it runs haiku: not shown again as a kind's.
  expect(keys(handOf([role("r", "claude", 0, "haiku")], ["claude"], asked, name))).toEqual(["role:r", "kind:claude", "kind:claude:sonnet"]);
  // No model known besides: as many as there are, never two alike.
  expect(keys(handOf([], ["pi"], asked, name))).toEqual(["kind:pi"]);
});

test("the kinds this person started, the last first; none of a channel, a subagent or another's", () => {
  const row = (id: string, agent: Agent, at: number, more: Partial<Session> = {}): Session => ({ id, agent, cwd: "/", status: "idle", hosted: true, live: false, updatedAt: at, opener: "me", ...more });
  const used = kindsUsed([row("a", "claude", 5), row("b", "codex", 9), row("c", "claude", 7, { createdAt: 3 }), row("d", "pi", 99, { opener: "you" }), row("e", "dsh", 99, { subagent: true }), row("f", "claude", 99, { channel: true })], "me");
  expect([...used]).toEqual([["claude", 5], ["codex", 9]]);
  expect(kindsUsed([row("a", "claude", 5)], undefined).size).toBe(0);
});

test("mixes local and linked node roles and kinds by recent use, then roles before kinds and local before linked", () => {
  const cards = handOf(
    [role("loc-old", "claude", 10), role("loc-new", "claude", 0)],
    ["claude", "codex"],
    () => undefined,
    name,
    8,
    {
      used: new Map([["codex", 30]]),
      far: [
        {
          id: "n1",
          name: "otae",
          roles: [role("far-hot", "claude", 50), role("far-unshared", "pi", 99), role("far-idle", "claude", 0)],
          kinds: ["claude", "dsh"],
        },
      ],
      farKindsUsed: { "n1/dsh": 20 },
    },
  );
  // Used descending: far-hot(50) -> local codex(30) -> far dsh(20) -> loc-old(10);
  // Unused: local role(loc-new) -> far role(far-idle) -> local kind(claude) -> far kind(claude).
  // far-unshared(pi) is excluded because n1 does not share pi.
  expect(keys(cards)).toEqual([
    "far:n1:role:far-hot",
    "kind:codex",
    "far:n1:kind:dsh",
    "role:loc-old",
    "role:loc-new",
    "far:n1:role:far-idle",
    "kind:claude",
    "far:n1:kind:claude",
  ]);
  expect(cards[0]!.body).toEqual({ node: "n1", agent: "claude", role: "far-hot" });
  expect(cards[0]!.node).toEqual({ id: "n1", name: "otae" });
  expect(cards[2]!.body).toEqual({ node: "n1", agent: "dsh" });
  expect(cards[2]!.node).toEqual({ id: "n1", name: "otae" });
});
