// A file's preview opens whole (docs/前端设计规范.md "弹窗、页面打开时就是完整的"): its window one
// size whatever comes, its text asked as its key is pointed at and drawn as it opens.
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, expect, test, vi } from "vitest";
import { Preview } from "../src/chat/files";
import type { PreviewKind } from "../src/chat/preview-lib";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let done: (() => Promise<void>) | undefined;
afterEach(async () => {
  await done?.();
  vi.unstubAllGlobals();
});

async function key(kind: PreviewKind, name: string) {
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  done = async () => {
    await act(async () => root.unmount());
    host.remove();
  };
  await act(async () => root.render(<Preview kind={kind} name={name} view={`/f/${name}`} href={`/f/${name}?download=1`}>{name}</Preview>));
  return host.querySelector("button")!;
}

test("the text asked as the key is pointed at is in the window as it opens, asked once", async () => {
  const fetched = vi.fn(async (_url: string) => new Response("hello preview"));
  vi.stubGlobal("fetch", fetched);
  const b = await key("text", "a.txt");
  await act(async () => void b.dispatchEvent(new PointerEvent("pointerover", { bubbles: true })));
  await vi.waitFor(() => expect(fetched).toHaveBeenCalled());
  // The window's code and the text come: what a moment on the key gives.
  await import("../src/chat/preview");
  const { cameText } = await import("../src/chat/preview-text");
  await vi.waitFor(() => expect(cameText("/f/a.txt")).toBeDefined());
  act(() => b.click());
  const win = document.querySelector<HTMLElement>("[data-win]")!;
  expect(win.textContent).toContain("hello preview");
  await act(async () => {});
  expect(fetched.mock.calls.filter(([u]) => u === "/f/a.txt")).toHaveLength(1);
});

test("the window keeps one size while its text comes", async () => {
  vi.stubGlobal("fetch", () => new Promise(() => {}));
  const b = await key("markdown", "b.md");
  await act(async () => b.click());
  expect(document.querySelector<HTMLElement>("[data-win]")!.dataset.win).toBe("m");
});
