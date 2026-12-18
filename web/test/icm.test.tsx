// Code Mode native projection: ir_code stays hidden from user-facing UI while
// expanded native blocks (read, edit, write, bash with remote place, icu) use
// standard grouping, preview, and StepCard rendering.
import { QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { knowMe, queryClient } from "../src/api/client";
import type { Block } from "../src/api/types.gen";
import { cmdOf, remotePreview } from "../src/chat/cmd";
import { argOf, foldLine, kindOf, pictureName, runCmds, toolLabel, type Step } from "../src/chat/fold";
import { ToolDraft } from "../src/chat/live";
import { StepCard } from "../src/chat/said";
import { allStepsOf, briefBlocks, resetSpans, seedSpans } from "../src/chat/spans";
import { WorkLine } from "../src/chat/work";
import { t } from "../src/i18n";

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

beforeEach(() => {
  queryClient.setQueryData(["me"], LOCAL_ME);
  knowMe({ id: "home/o1", app: "home", login: "o1" });
});

afterEach(() => {
  for (const r of roots.splice(0)) act(() => r.unmount());
  vi.unstubAllGlobals();
  queryClient.removeQueries({ queryKey: ["record-block"] });
  act(() => resetSpans());
  document.body.innerHTML = "";
});

describe("Code Mode hidden from user UI; ICU and native projections preserved", () => {
  test("hides ir_code label while preserving icu and see labels", () => {
    expect(toolLabel("ir_code")).toBe("");
    expect(toolLabel("mcp__ir__ir_code")).toBe("");
    expect(toolLabel("icu")).toBe("icu");
    expect(toolLabel("mcp__ir__icu")).toBe("icu");
    expect(toolLabel("see")).toBe("see");
    expect(toolLabel("mcp__ir__see")).toBe("see");
    expect(kindOf("mcp__ir__see")).toBe("image");
    expect(argOf({ name: "mcp__ir__see", input: JSON.stringify({ paths: ["/@ir/host@otae/tmp/a.png"], crop: "0,0,800,600" }) })).toEqual({
      arg: "/tmp/a.png · crop 0,0,800,600",
      code: true,
    });
    expect(pictureName({ name: "mcp__ir__see", input: JSON.stringify({ paths: ["/tmp/a.png", "/tmp/b.png"] }) }, "image/webp", 1)).toBe("b.webp");
    expect(cmdOf("true", "搜索结果")).toBeUndefined();
    expect(cmdOf(":", "search files")).toBeUndefined();
  });

  test("remotePreview reads explicit place on expanded ir.sh bash blocks (including pipelines)", () => {
    const simple = remotePreview({ name: "bash", input: JSON.stringify({ place: "/@ir/host@Kumo-2/home/iridium/ir-wt/takae", command: "git status -sb" }) });
    expect(simple).toEqual({
      command: "git status -sb",
      label: "host@Kumo-2 · takae",
      target: "/@ir/host@Kumo-2/home/iridium/ir-wt/takae",
    });

    const pipe = remotePreview({ name: "bash", input: JSON.stringify({ place: "/@ir/mac@Kumo-2/Users/kumo/repo", command: "git grep foo | head -20 && date" }) });
    expect(pipe).toEqual({
      command: "git grep foo | head -20 && date",
      label: "mac@Kumo-2 · repo",
      target: "/@ir/mac@Kumo-2/Users/kumo/repo",
    });
  });

  test("briefBlocks preserves place on bash and the script and input mode on icu", () => {
    const brief = briefBlocks([
      {
        at: "10.0.0",
        kind: "tool",
        id: "c1:0",
        name: "bash",
        input: JSON.stringify({ place: "/@ir/host@Kumo-2/repo", command: "go test ./...", extra: "drop" }),
        result: { at: "10.0.0.r", text: "huge output" },
      },
      {
        at: "10.0.1",
        kind: "tool",
        id: "c1:1",
        name: "icu",
        input: JSON.stringify({ computer: "mac@n", script: "click E1", input: "system" }),
        result: { at: "11.0", text: "ok" },
      },
    ]);
    expect(JSON.parse(brief[0]!.input!)).toEqual({ place: "/@ir/host@Kumo-2/repo", command: "go test ./..." });
    expect(JSON.parse(brief[1]!.input!)).toEqual({ computer: "mac@n", script: "click E1" });
  });

  test("allStepsOf counts expanded siblings of one ir_code call as a single parent step under live limit", () => {
    const blocks: Block[] = [
      { at: "10.0.0", kind: "tool", id: "c1:0", name: "edit", input: JSON.stringify({ file_path: "a.go", old_string: "a", new_string: "b" }), result: { at: "10.0.0.r", text: "ok" } },
      { at: "10.0.1", kind: "tool", id: "c1:1", name: "edit", input: JSON.stringify({ file_path: "b.go", old_string: "c", new_string: "d" }), result: { at: "10.0.1.r", text: "ok" } },
      { at: "10.0.2", kind: "tool", id: "c1:2", name: "bash", input: JSON.stringify({ command: "go test ./..." }), result: { at: "10.0.2.r", text: "PASS" } },
      { at: "20.0", kind: "tool", id: "c2", name: "read", input: JSON.stringify({ file_path: "c.go" }), result: { at: "21.0", text: "ok" } },
    ];
    const limited = allStepsOf(blocks, true, 1);
    expect(limited.map((s) => s.at)).toEqual(["10.0.0", "10.0.1", "10.0.2"]);
  });

  test("ToolDraft renders quiet thinking state for ir_code (never streams JS or ir cm)", () => {
    const host = draw(<ToolDraft name="mcp__ir__ir_code" input='{"code":"const dir = load(\"dev\"); ir.read(dir)"}' />);
    expect(host.textContent).toContain(t("work.thinking"));
    expect(host.textContent).not.toContain("ir cm");
    expect(host.textContent).not.toContain("ir_code");
    expect(host.textContent).not.toContain("load(");

    const icuHost = draw(<ToolDraft name="mcp__ir__icu" input='{"computer":"mac@Kumo-2","script":"shot --window 42"}' />);
    expect(icuHost.textContent).toContain("icu");
  });

  test("WorkLine hides ir_code while running before expanded steps arrive", () => {
    vi.stubGlobal("fetch", vi.fn(() => new Promise(() => {})));
    const host = draw(
      <WorkLine
        channel="c-live"
        n={1}
        session="s-live-code"
        work={{ steps: 1, tool: "mcp__ir__ir_code", running: true, from: 10, at: Date.now() - 2000 }}
        may
      />,
    );
    expect(host.textContent).toContain(t("work.thinking"));
    expect(host.textContent).not.toContain("ir cm");
    expect(host.textContent).not.toContain("ir_code");
  });

  test("WorkLine groups expanded native steps (edit + bash with place + icu) and opens native StepCard", () => {
    const session = "s-native-proj";
    const steps: Block[] = [
      {
        at: "10.0.0",
        kind: "tool",
        id: "c1:0",
        name: "edit",
        input: JSON.stringify({ file_path: "/@ir/host@Kumo-2/repo/internal/cu/engine.go", old_string: "old()", new_string: "new1()\nnew2()" }),
        result: { at: "10.0.0.r", text: "ok" },
      },
      {
        at: "10.0.1",
        kind: "tool",
        id: "c1:1",
        name: "bash",
        input: JSON.stringify({ place: "/@ir/host@Kumo-2/repo", command: "cat internal/cu/engine.go" }),
        result: { at: "10.0.1.r", text: "package cu\n" },
      },
      {
        at: "10.0.2",
        kind: "tool",
        id: "c1:2",
        name: "bash",
        input: JSON.stringify({ place: "/@ir/host@Kumo-2/repo", command: "sed -n 1,5p internal/cu/types.go" }),
        result: { at: "10.0.2.r", text: "type Window struct{}\n" },
      },
      {
        at: "10.0.3",
        kind: "tool",
        id: "c1:3",
        name: "icu",
        input: JSON.stringify({ computer: "mac@Kumo-2", script: "shot --window 42" }),
        result: { at: "11.0", text: "status=accepted", images: [{ mime: "image/png", w: 200, h: 100 }] },
      },
    ];
    seedSpans([{ session, from: 10, to: 30, brief: false, blocks: steps }]);

    expect(foldLine(steps as Step[]).map((r) => r.name)).toEqual(["edit", "bash", "icu"]);
    expect(runCmds(steps as Step[], "bash")).toEqual([{ cmd: "read", image: undefined, n: 2, failed: false }]);

    const host = draw(<WorkLine channel="c-proj" n={2} session={session} work={{ steps: 1, running: false, from: 10, to: 30, ms: 900 }} may />);
    // Shows native edit diff, native bash read ×2, and native icu — zero "ir cm".
    expect(host.textContent).toContain("+2");
    expect(host.textContent).toContain("−1");
    expect(host.textContent).toContain("×2");
    expect(host.textContent).toContain("icu");
    expect(host.textContent).not.toContain("ir cm");
    expect(host.textContent).not.toContain("ir_code");

    // Clicking the count-2 bash read icon expands and filters to the two remote shell rows.
    const filterBtns = [...host.querySelectorAll<HTMLButtonElement>("button[aria-pressed]")];
    const readFilter = filterBtns.find((b) => b.textContent?.includes("×2"))!;
    act(() => readFilter.click());
    const rows = [...host.querySelectorAll("[data-step-row]")].map((el) => el.textContent);
    expect(rows).toHaveLength(2);
    expect(rows[0]).toContain("cat internal/cu/engine.go");
    expect(rows[0]).toContain("host@Kumo-2 · repo");
    expect(rows[1]).toContain("sed -n 1,5p internal/cu/types.go");

    // Native StepCard renders unified diff for expanded edit without any script disclosure.
    const cardHost = draw(<StepCard s={steps[0] as Step} session={session} cwd="/repo" />);
    expect(cardHost.textContent).toContain("engine.go");
    expect(cardHost.textContent).toContain("new1()");
    expect(cardHost.textContent).toContain("new2()");
    expect(cardHost.textContent).not.toContain("ir cm");
  });
});
