(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";
import { api } from "../src/api/client";
import type { Need } from "../src/api/types.gen";
import { ConfirmCard } from "../src/confirms";
import { confirmName, confirmTitle } from "../src/confirmname";
import { t } from "../src/i18n";

let root: Root | null = null;
let host: HTMLDivElement | null = null;

afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
  vi.restoreAllMocks();
});

const need: Need = {
  id: "computer_node:owner:nodeb",
  kind: "computer_node",
  asker: "nodec/alice",
  name: "Mac",
  computer: "comp",
  createdAt: Date.now(),
  computerNode: { node: "nodeb", nodeName: "west", who: "nodec/alice", whoName: "Alice" },
} as Need;

describe("computer_node card", () => {
  it("names the computer, the relaying node and the user", () => {
    expect(confirmTitle(need)).toBe(t("need.computerNode", { name: "Mac" }));
    expect(confirmName(need)).toBe("west");
  });

  for (const allow of [true, false]) {
    it(`answers ${allow ? "allow" : "deny"}`, async () => {
      const answer = vi.spyOn(api, "answerConfirm").mockResolvedValue({ id: need.id, kind: need.kind, state: allow ? "allowed" : "denied" });
      host = document.body.appendChild(document.createElement("div"));
      root = createRoot(host);
      act(() =>
        root!.render(
          <QueryClientProvider client={new QueryClient()}>
            <ConfirmCard c={need} at="s" />
          </QueryClientProvider>,
        ),
      );
      expect(host.textContent).toContain("Alice");
      expect(host.textContent).not.toContain("{");
      expect(host.textContent).toContain(t("computerNode.hint", { node: "west" }));
      const label = allow ? t("confirm.allow") : t("ask.deny");
      const key = [...host.querySelectorAll("button")].find((b) => b.textContent?.trim() === label)!;
      await act(async () => key.click());
      expect(answer).toHaveBeenCalledWith(need.id, allow);
    });
  }
});
