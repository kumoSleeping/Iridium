import { Tooltip } from "@base-ui/react/tooltip";
import { QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { api, queryClient } from "../src/api/client";
import type { Approvals } from "../src/api/types.gen";
import { ApprovePage, approvalsQ } from "../src/approve";
import { t } from "../src/i18n";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const invoke = vi.fn();

beforeEach(() => {
  queryClient.clear();
  (window as unknown as { _wails?: unknown })._wails = { invoke };
});

afterEach(() => {
  vi.restoreAllMocks();
  invoke.mockReset();
  delete (window as unknown as { _wails?: unknown })._wails;
});

test("ApprovePage shows channel link, agent name, summary, bare AskInline, and explicit close", async () => {
  const payload: Approvals = {
    pending: [
      {
        id: "step:s1:r1",
        kind: "step",
        session: "s1",
        name: "Sora",
        agent: "claude",
        cwd: "/work",
        channel: "ch1",
        channelName: "Release Room",
        summary: "Bash: git status",
        ask: {
          requestId: "r1",
          kind: "permission",
          tool: "Bash",
          input: { command: "git status" },
          card: { id: "card-1", kind: "permission", title: "Bash", summary: [], options: [] },
        },
      },
    ],
  };
  queryClient.setQueryData(approvalsQ.queryKey, payload);
  queryClient.setQueryData(["me"], { id: "home/o1", name: "kumo", app: "home", node: "home", login: "o1", local: true, public: false, usedToday: 0 });
  vi.spyOn(api, "approvals").mockResolvedValue(payload);

  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  await act(async () =>
    root.render(
      <QueryClientProvider client={queryClient}>
        <Tooltip.Provider>
          <ApprovePage />
        </Tooltip.Provider>
      </QueryClientProvider>,
    ),
  );

  // Bare AskInline has no nested border-edge card wrapper.
  const dialog = host.querySelector<HTMLElement>(`[role="alertdialog"]`)!;
  expect(dialog).not.toBeNull();
  expect(dialog.className).not.toContain("border-edge");

  // Header shows channel name button and agent nickname; AskInline owns the command/reason without duplicating a separate summary line.
  const chBtn = [...host.querySelectorAll("button")].find((b) => b.textContent?.trim() === "Release Room")!;
  expect(chBtn).toBeDefined();
  expect(host.textContent).toContain("Sora");
  expect(host.querySelector("p")?.textContent).not.toBe("Bash: git status");

  // Clicking channel name jumps to the channel via ir:side open.
  await act(async () => chBtn.click());
  expect(invoke).toHaveBeenCalledWith(`ir:side:${JSON.stringify({ op: "open", id: "ch1" })}`);

  // Clicking explicit close button (marked data-win-keys) closes the popup window.
  const closeBtn = host.querySelector<HTMLButtonElement>(`button[aria-label="${t("nav.close")}"]`)!;
  expect(closeBtn).not.toBeNull();
  expect(closeBtn.hasAttribute("data-win-keys")).toBe(true);
  await act(async () => closeBtn.click());
  expect(invoke).toHaveBeenCalledWith("ir:win:close");

  await act(async () => root.unmount());
  host.remove();
});

test("ApprovePage renders fallback summary line only when ask card is absent", async () => {
  const payload: Approvals = {
    pending: [
      {
        id: "step:s2:r2",
        kind: "step",
        session: "s2",
        name: "Sora",
        agent: "claude",
        channel: "ch1",
        channelName: "Release Room",
        summary: "Waiting for host approval",
      },
    ],
  };
  queryClient.setQueryData(approvalsQ.queryKey, payload);
  vi.spyOn(api, "approvals").mockResolvedValue(payload);

  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  await act(async () =>
    root.render(
      <QueryClientProvider client={queryClient}>
        <Tooltip.Provider>
          <ApprovePage />
        </Tooltip.Provider>
      </QueryClientProvider>,
    ),
  );

  expect(host.querySelector("p")?.textContent).toBe("Waiting for host approval");
  await act(async () => root.unmount());
  host.remove();
});
