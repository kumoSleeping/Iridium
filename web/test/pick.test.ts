// The invite menu's models at once (kumo, 2026-11-15): what was asked last kept in this browser,
// answered with before the server is; a fresh answer kept over it.
import { afterEach, describe, expect, test, vi } from "vitest";
import { api } from "../src/api/client";
import { QueryClient } from "@tanstack/react-query";
import type { AgentChoices } from "../src/api/types.gen";
import { draftEffort, draftName, notePicked, notePickedModel, pickedEffort, rememberedModel } from "../src/chat/choices";
import { choicesQ, defaultFirst, draftDefault } from "../src/chat/channel/pick";

afterEach(() => (localStorage.clear(), vi.restoreAllMocks()));

describe("an agent kind's choices", () => {
  test("none kept: nothing at first; asked, kept for the next time", async () => {
    const q = choicesQ("claude", { channel: "c1" });
    expect(q.initialData()).toBeUndefined();
    const got = { models: [{ value: "haiku", name: "Haiku" }], efforts: ["low"] };
    vi.spyOn(api, "agentChoices").mockResolvedValue(got as never);
    expect(await q.queryFn()).toEqual(got);
    expect(choicesQ("claude", { channel: "c1" }).initialData()).toEqual(got);
    // Another place, another kind: their own.
    expect(choicesQ("claude", { channel: "c2" }).initialData()).toBeUndefined();
    expect(choicesQ("pi", { channel: "c1" }).initialData()).toBeUndefined();
  });
  test("another Iridium's: asked of it by node, as the login it shares, kept apart", async () => {
    const got = { models: [{ value: "flash", name: "Flash" }], efforts: [] };
    const asked = vi.spyOn(api, "agentChoices").mockResolvedValue(got as never);
    const q = choicesQ("claude", { node: "ir1", login: "claude" });
    expect(q.queryKey).toEqual(["agent-choices", "claude", "", "ir1", "claude"]);
    await q.queryFn();
    expect(asked).toHaveBeenCalledWith("claude", { channel: undefined, node: "ir1" }, false);
    expect(choicesQ("claude", {}).initialData()).toBeUndefined();
    expect(choicesQ("codex", { node: "ir1", login: "claude" }).initialData()).toEqual(got);
  });
  test("only the latest 12 places are kept (kumo, 2026-12-18: they had filled the browser's store)", async () => {
    const got = { models: [{ value: "haiku", name: "Haiku" }], efforts: [] };
    vi.spyOn(api, "agentChoices").mockResolvedValue(got as never);
    for (let i = 0; i < 14; i++) await choicesQ("claude", { channel: `c${i}` }).queryFn();
    // c2 asked again: the latest; c0, c1 let go.
    await choicesQ("claude", { channel: "c2" }).queryFn();
    await choicesQ("claude", { channel: "c14" }).queryFn();
    const kept = (i: number) => choicesQ("claude", { channel: `c${i}` }).initialData() !== undefined;
    expect([0, 1, 2, 3, 4, 14].map(kept)).toEqual([false, false, true, false, true, true]);
    expect(Object.keys(localStorage).filter((k) => k.startsWith("ir:choices3:"))).toHaveLength(12);
  });
});

describe("a new agent's model", () => {
  const models = [
    { value: "a/x", name: "X", group: "A" },
    { value: "b/y", name: "Y", group: "B" },
    { value: "b/z", name: "Z", group: "B", default: true },
  ];
  test("the agent's own default: sent as shown; first in the menu, its group with it", () => {
    const d = draftDefault({ models, efforts: [] });
    expect([d.def?.name, d.send]).toEqual(["Z", "b/z"]);
    expect(defaultFirst(models, d.def).map((m) => m.value)).toEqual(["b/z", "b/y", "a/x"]);
  });
  test("no default named: the model its kind last ran, sent by its value; none known: nothing", () => {
    const plain = models.map(({ default: _, ...m }) => m);
    const d = draftDefault({ models: plain, efforts: [], ran: "b/y" });
    expect([d.def?.name, d.send]).toEqual(["Y", "b/y"]);
    expect(draftDefault({ models: plain, efforts: [] })).toEqual({ def: undefined, send: "" });
    expect(draftDefault(undefined)).toEqual({ def: undefined, send: "" });
    expect(defaultFirst(plain, undefined)).toBe(plain);
    // The kind's row: its name and that model; not known, the name alone.
    expect(draftName("pi", { models: plain, efforts: [], ran: "b/y" })).toBe("pi · Y");
    expect(draftName("pi", undefined)).toBe("pi");
  });
  test("a deliberately picked model overrides catalog default and stays scoped per agent/node", () => {
    const agy = {
      models: [
        { value: "gemini-4-neon", name: "Gemini 4 Neon" },
        { value: "gemini-4-hydrogen", name: "Gemini 4 Hydrogen", default: true },
      ],
      efforts: ["low", "medium", "high"],
    };
    expect(draftName("agy", agy)).toBe("Antigravity · Gemini 4 Hydrogen");
    notePickedModel("agy", {}, "gemini-4-neon", agy);
    expect(rememberedModel("agy")).toBe("gemini-4-neon");
    expect(draftDefault(agy, rememberedModel("agy"))).toEqual({ def: agy.models[0], send: "gemini-4-neon" });
    expect(draftName("agy", agy)).toBe("Antigravity · Gemini 4 Neon");
    // Remote node pick is kept apart from local.
    expect(rememberedModel("agy", { node: "ir1", login: "agy" })).toBe("");
    // Removed model falls back cleanly to catalog default.
    const trimmed = { models: [agy.models[1]!], efforts: ["low", "medium", "high"] };
    expect(draftName("agy", trimmed)).toBe("Antigravity · Gemini 4 Hydrogen");
    // Picking default again switches remembered choice back.
    notePickedModel("agy", {}, "gemini-4-hydrogen", agy);
    expect(draftName("agy", agy)).toBe("Antigravity · Gemini 4 Hydrogen");
  });
});

describe("remembered starting effort", () => {
  const asked = {
    models: [
      { value: "opus", name: "Opus", resolved: "claude-opus-5-5", default: true, efforts: ["low", "medium", "high", "xhigh", "max"] },
      { value: "sonnet", name: "Sonnet", efforts: ["low", "medium", "high", "max"] },
      { value: "haiku", name: "Haiku", noEffort: true },
    ],
    efforts: ["low", "medium", "high"],
  };
  test("each model its own: one picked for Fable leaves Opus's", () => {
    const fable = { ...asked, models: [...asked.models, { value: "fable", name: "Fable", resolved: "claude-fable-5", efforts: ["low", "medium", "high"] }] };
    expect(pickedEffort(fable, "")).toBe("");
    const qc = new QueryClient();
    const key = ["agent-choices", "claude", "c1"];
    qc.setQueryData<AgentChoices>(key, fable);
    notePicked(qc, "claude", "claude-fable-5", "medium");
    const got = qc.getQueryData<AgentChoices>(key);
    expect([pickedEffort(got, "fable"), pickedEffort(got, "opus"), pickedEffort(got, "")]).toEqual(["medium", "", ""]);
    // The default (none named) is the model it runs; by its value or the id it resolves to.
    notePicked(qc, "claude", "", "high");
    const now = qc.getQueryData<AgentChoices>(key);
    expect([pickedEffort(now, ""), pickedEffort(now, "claude-opus-5-5"), pickedEffort(now, "fable")]).toEqual(["high", "high", "medium"]);
    // Another kind's untouched; nothing picked, nothing noted.
    notePicked(qc, "codex", "", "low");
    notePicked(qc, "claude", "sonnet", "");
    expect(qc.getQueryData<AgentChoices>(key)?.picked).toEqual({ fable: "medium", opus: "high" });
  });
  test("one picked is every asker's: the choices are one computer's (kumo, 2026-12-04)", () => {
    const qc = new QueryClient();
    const any = ["agent-choices", "claude", ""];
    const ch = ["agent-choices", "claude", "c1"];
    const other = ["agent-choices", "codex", ""];
    for (const k of [any, ch, other]) qc.setQueryData<AgentChoices>(k, asked);
    notePicked(qc, "claude", "opus", "low");
    expect([pickedEffort(qc.getQueryData(any), "opus"), pickedEffort(qc.getQueryData(ch), "opus"), pickedEffort(qc.getQueryData(other), "opus")]).toEqual(["low", "low", ""]);
  });
  test("a draft pick survives fresh catalogs, including a peer's different alias and default", () => {
    notePicked(new QueryClient(), "claude", "", "high", asked);
    const peer = { ...asked, models: [{ value: "alias", name: "Opus", resolved: "claude-opus-5-5" }, { value: "sonnet", name: "Sonnet", default: true }], picked: { alias: "low" } };
    expect(pickedEffort(peer, "alias")).toBe("high");
    expect(pickedEffort(peer, "")).toBe("");
    expect(pickedEffort({ ...peer, efforts: ["low", "medium"] }, "alias")).toBe("");
  });
  test("sent only when the target model takes that level", () => {
    expect(draftEffort(asked, "", "high")).toBe("high");
    expect(draftEffort(asked, "claude-opus-5-5", "xhigh")).toBe("xhigh");
    expect(draftEffort(asked, "sonnet", "xhigh")).toBe("");
    expect(draftEffort(asked, "haiku", "high")).toBe("");
    expect(draftEffort(undefined, "", "high")).toBe("high");
    expect(draftEffort(asked, "", "")).toBe("");
  });
});

// kumo, 2026-12-01: a probe starts an agent; only one about to be added asks for it, a page
// reading ahead never does.
describe("choices asked on intent", () => {
  test("a reading never probes; intent reads first, then probes only what is not known", async () => {
    const { intendChoices, prefetchChoices } = await import("../src/chat/choices");
    const known = { models: [{ value: "haiku", name: "Haiku" }], efforts: [] };
    const asked = vi.spyOn(api, "agentChoices").mockImplementation(async (agent, _at, probe) => (agent === "claude" || probe ? known : { models: [], efforts: [] }) as never);
    const qc = new QueryClient();
    prefetchChoices(qc, ["claude", "codex"], {});
    await new Promise((r) => setTimeout(r, 0));
    expect(asked.mock.calls.every((c) => !c[2])).toBe(true);
    asked.mockClear();
    intendChoices(qc, ["claude", "codex"], {});
    await new Promise((r) => setTimeout(r, 0));
    await new Promise((r) => setTimeout(r, 0));
    // Claude known (fresh): nothing asked; Codex read again (none known), then probed.
    expect(asked.mock.calls.map((c) => `${c[0]}:${!!c[2]}`)).toEqual(["codex:false", "codex:true"]);
    expect(qc.getQueryData<AgentChoices>(["agent-choices", "codex", ""])?.models.length).toBe(1);
  });

  test("forgetAgentChoices clears localStorage and resets cooldown so post-upgrade autoIntendChoices probes immediately", async () => {
    const { autoIntendChoices, forgetAgentChoices } = await import("../src/chat/choices");
    const v1 = { models: [{ value: "old-model", name: "Old Model", default: true }], efforts: [] };
    const v2 = { models: [{ value: "gemini-4-hydrogen", name: "Gemini Hydrogen", default: true }], efforts: ["low", "high"] };
    const other = { models: [{ value: "haiku", name: "Haiku" }], efforts: [] };

    let upgraded = false;
    const asked = vi.spyOn(api, "agentChoices").mockImplementation(async (agent, _at, probe) => {
      if (agent === "claude") return other as never;
      if (!upgraded) return (probe ? v1 : { models: [], efforts: [] }) as never;
      return (probe ? v2 : { models: [], efforts: [] }) as never;
    });

    const qc = new QueryClient();
    await choicesQ("claude", {}).queryFn();
    autoIntendChoices(qc, "agy", {});
    await new Promise((r) => setTimeout(r, 10));
    expect(qc.getQueryData<AgentChoices>(["agent-choices", "agy", ""])?.models[0]?.value).toBe("old-model");
    expect(choicesQ("agy", {}).initialData()?.models[0]?.value).toBe("old-model");

    // Upgrading agy in Settings clears agy's localStorage and cooldown while keeping claude's.
    upgraded = true;
    asked.mockClear();
    await forgetAgentChoices(qc, "agy");
    expect(choicesQ("agy", {}).initialData()).toBeUndefined();
    expect(choicesQ("claude", {}).initialData()?.models[0]?.value).toBe("haiku");

    autoIntendChoices(qc, "agy", {});
    await new Promise((r) => setTimeout(r, 10));
    expect(asked.mock.calls.some((c) => c[0] === "agy" && c[2] === true)).toBe(true);
    expect(qc.getQueryData<AgentChoices>(["agent-choices", "agy", ""])?.models[0]?.value).toBe("gemini-4-hydrogen");
  });
});
