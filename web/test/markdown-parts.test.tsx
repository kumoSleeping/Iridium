// One Markdown (mdbase.tsx): the chat's keeps its heavy parts (a Mermaid diagram, math, an @
// name), the desktop app's plain one draws the same look without them (appwin/detail.tsx).
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, describe, expect, test, vi } from "vitest";
import { Markdown } from "../src/chat/markdown";
import { loadMath } from "../src/chat/mathload";
import { Nicks, type Named } from "../src/chat/channel/nick";
import { MarkdownWith, plainMarkdown } from "../src/mdbase";

// The diagram renderer stands in by its source: happy-dom draws no Mermaid inside a message
// (diagram.test.tsx draws it apart); what is checked here is that the chat hands it the fence.
vi.mock("../src/chat/diagram", () => ({ Diagram: ({ source }: { source: string }) => <div data-diagram={source} />, wantDiagrams: () => {} }));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const roots: Root[] = [];
afterEach(() => {
  for (const r of roots.splice(0)) act(() => r.unmount());
  document.body.innerHTML = "";
});

async function draw(node: ReactNode): Promise<HTMLElement> {
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  roots.push(root);
  await act(async () => root.render(node));
  return host;
}

describe("the chat's Markdown", () => {
  test("still draws a Mermaid diagram, math and an @ name", async () => {
    await loadMath();
    const named: Named = { agents: [], people: [], names: [], card: () => null };
    const text = ["Ask [@全体成员](ir:member/%E5%85%A8%E4%BD%93%E6%88%90%E5%91%98), so $G_{64}$.", "", "```mermaid", "sequenceDiagram", "  Alice->>Bob: ping", "```"].join("\n");
    const host = await draw(
      <Nicks.Provider value={named}>
        <Markdown text={text} />
      </Nicks.Provider>,
    );
    expect(host.querySelector("[data-diagram]")?.getAttribute("data-diagram"), "the diagram").toBe("sequenceDiagram\n  Alice->>Bob: ping");
    expect(host.querySelector(".ir-math math"), "the math").not.toBeNull();
    expect(host.querySelector('a[href^="ir:member"]'), "no bare ir: link").toBeNull();
    expect(host.textContent).toContain("@全体成员");
    expect(host.querySelector(".lucide-users"), "the @ name drawn as a name").not.toBeNull();
  });
});

describe("the plain Markdown", () => {
  const words = { copy: "复制", copied: "已复制" };
  test("draws what a plan uses in the page's look, and nothing heavy", async () => {
    const copied: string[] = [];
    const options = plainMarkdown(words, (t, done) => (copied.push(t), done()));
    const plan = [
      "# 计划",
      "",
      "1. **先** 改 `a.go`",
      "   - [x] 读 ~~旧~~ *代码*",
      "   - [ ] 写测试",
      "2. 发布",
      "",
      "> 注意",
      "",
      "| 步 | 文件 |",
      "|---|---|",
      "| 1 | a.go |",
      "",
      "---",
      "",
      "```go",
      "func main() {}",
      "```",
      "",
      "[文档](https://example.com) [坏](javascript:alert(1)) $x$",
      "",
      "```mermaid",
      "graph TD; A-->B",
      "```",
    ].join("\n");
    const host = await draw(<MarkdownWith text={plan} options={options} />);
    const root = host.firstElementChild!;
    expect(root.className).toContain("prose-ir");
    expect(host.querySelector("h1")?.textContent).toBe("计划");
    expect(host.querySelector('ol > li [data-streamdown="strong"]')?.textContent).toBe("先");
    expect(host.querySelector('ol li [data-streamdown="inline-code"]')?.textContent).toBe("a.go");
    expect(host.querySelectorAll("ol ul input[type=checkbox]")).toHaveLength(2);
    expect(host.querySelector('[data-streamdown="strikethrough"], del')?.textContent).toBe("旧");
    expect(host.querySelector('[data-streamdown="emphasis"], em')?.textContent).toBe("代码");
    expect(host.querySelector("blockquote")?.textContent).toContain("注意");
    expect(host.querySelector("table td")?.textContent).toBe("1");
    expect(host.querySelector("hr")).not.toBeNull();
    expect(host.querySelector('a[href="https://example.com"]')?.textContent).toBe("文档");
    expect(host.querySelector('a[href^="javascript"]')).toBeNull();
    // Math and diagrams stay words; code blocks are words in the page's frame with its copy key.
    expect(host.querySelector("math, img, [data-diagram]")).toBeNull();
    expect(host.textContent).toContain("$x$");
    const blocks = [...host.querySelectorAll("pre")].map((p) => p.textContent);
    expect(blocks).toEqual(["func main() {}", "graph TD; A-->B"]);
    const key = host.querySelector<HTMLButtonElement>('button[aria-label="复制"]')!;
    await act(async () => key.click());
    expect(copied).toEqual(["func main() {}"]);
    expect(key.getAttribute("aria-label")).toBe("已复制");
  });
});
