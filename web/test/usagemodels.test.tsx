// The 模型 table: a row that names no model says 未知模型 beside its agent's logo, never the agent's
// name in the model's place; one that names it, the model as people say it.
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, expect, test } from "vitest";
import type { UsageRow } from "../src/api/types.gen";
import { setLang } from "../src/i18n";
import { ModelTable, prettyModel, summarize } from "../src/usage";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const row = (agent: UsageRow["agent"], model: string, cost: number): UsageRow => ({ day: "2026-12-09", terminal: "kumo", agent, model, turns: 1, input: 10, output: 1, cacheRead: 400, cacheWrite: 0, costUsd: cost });

const roots: ReturnType<typeof createRoot>[] = [];
afterEach(() => {
  act(() => roots.splice(0).forEach((r) => r.unmount()));
  document.body.innerHTML = "";
});

test("a model unknown is said so, its agent by its logo", () => {
  setLang("zh");
  expect(prettyModel("")).toBe("未知模型");
  expect(prettyModel("claude-opus-5-5")).toBe("Opus 5.5");
  const s = summarize([row("codex", "", 0), row("claude", "claude-opus-5-5", 1.61)], null, (x) => x.cost);
  const el = document.createElement("div");
  document.body.append(el);
  const root = createRoot(el);
  roots.push(root);
  act(() => root.render(<ModelTable logins={s.byLogin} />));
  const lines = [...el.querySelectorAll("span.truncate")].map((x) => x.textContent);
  expect(lines).toEqual(["Opus 5.5", "未知模型"]);
  expect(el.textContent).not.toContain("Codex");
  expect(el.querySelector('[aria-label="Codex"]')).not.toBeNull();
});

test("OpenCode usage preserves nested model names and variants", () => {
  for (const id of ["local/family/provider:high", "local/family/provider:low"]) expect(prettyModel(id, "opencode")).toBe(id);
});
