// The desktop app shows this page in place of another (otae-c #88): for a moment nothing moves
// (data-ir-switching; motion.ts reduced), then all moves again; outside the app, nothing of it.
import { afterEach, expect, test, vi } from "vitest";
import { reduced } from "../src/motion";
import "../src/irapp";

afterEach(() => (vi.useRealTimers(), delete (window as unknown as { _wails?: unknown })._wails));

test("shown again in the app: still for a moment", () => {
  vi.useFakeTimers();
  document.dispatchEvent(new Event("visibilitychange"));
  expect(document.documentElement.dataset.irSwitching).toBeUndefined();
  (window as unknown as { _wails: unknown })._wails = { invoke: () => {} };
  document.dispatchEvent(new Event("visibilitychange"));
  expect(document.documentElement.dataset.irSwitching).toBe("");
  expect(reduced()).toBe(true);
  vi.advanceTimersByTime(450);
  expect(document.documentElement.dataset.irSwitching).toBeUndefined();
  expect(reduced()).toBe(false);
});

// Told the app's look while hidden it took nothing (otae-c #156, #450: 设置 › 语言 changed, the
// Iridium pages kept theirs): shown again it asks the app, and takes what it is now.
test("shown again in the app: asks the app's look and takes it", () => {
  const invoke = vi.fn();
  (window as unknown as { _wails: unknown })._wails = { invoke };
  window.dispatchEvent(new Event("wails:runtime-config-ready"));
  document.dispatchEvent(new Event("visibilitychange"));
  expect(invoke).toHaveBeenCalledWith("ir:look");
  const width = vi.fn();
  addEventListener("ir-side-width", width);
  window.dispatchEvent(new CustomEvent("ir-app", { detail: { look: { theme: "dark", fun: false, lang: "zh", sidebarW: 280 } } }));
  expect(document.documentElement.lang).toBe("zh-CN");
  expect(width).toHaveBeenCalled();
  window.dispatchEvent(new CustomEvent("ir-app", { detail: { look: { lang: "en" } } }));
  expect(document.documentElement.lang).toBe("en");
});

// Sent to a row of its own from another's page (side.ts goto): it says it is drawn once that chat
// has come (read ahead as the row there was rested on), not before and then filled in (otae-c #558);
// 300 ms at most.
test("coming in: drawn once what it is to show has come", async () => {
  vi.useFakeTimers();
  const invoke = vi.fn();
  (window as unknown as { _wails: unknown })._wails = { invoke };
  window.dispatchEvent(new Event("wails:runtime-config-ready"));
  const { settleAfter } = await import("../src/irapp");
  let came!: () => void;
  settleAfter(new Promise<void>((r) => (came = r)));
  invoke.mockClear();
  window.dispatchEvent(new CustomEvent("ir-app", { detail: { settle: true } }));
  await vi.advanceTimersByTimeAsync(200);
  expect(invoke).not.toHaveBeenCalledWith("ir:settled");
  came();
  await vi.advanceTimersByTimeAsync(80);
  expect(invoke).toHaveBeenCalledWith("ir:settled");
  // Nothing to wait for: drawn at once; something never coming: 300 ms.
  invoke.mockClear();
  settleAfter(new Promise(() => {}));
  window.dispatchEvent(new CustomEvent("ir-app", { detail: { settle: true } }));
  await vi.advanceTimersByTimeAsync(250);
  expect(invoke).not.toHaveBeenCalledWith("ir:settled");
  await vi.advanceTimersByTimeAsync(150);
  expect(invoke).toHaveBeenCalledWith("ir:settled");
});
