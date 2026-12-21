import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, test, vi } from "vitest";
import { knowMe } from "../src/api/client";
import { msgOf, type AgentRow } from "../src/chat/channel/lib";
import { GroupView } from "../src/chat/channel/page";
import { grouped, ordered } from "../src/chat/channel/rows";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

knowMe({ id: "home/oc", app: "home", login: "oc" });

const roots: ReturnType<typeof createRoot>[] = [];
const hosts: HTMLElement[] = [];

afterEach(async () => {
  vi.unstubAllGlobals();
  for (const r of roots.splice(0)) await act(async () => r.unmount());
  for (const h of hosts.splice(0)) h.remove();
});

describe("channel agent file URLs", () => {
  test("GroupView previews and downloads agent .txt and file links through the channel ID, not the agent session ID", async () => {
    const channel = "02a0935b-fb74-449b-bb65-8f7ab679b39d";
    const agentSession = "37b2cefc-b2f4-49d8-ab71-93a7cdfddc02";
    const txtBytes = new Uint8Array([0xef, 0xbb, 0xbf, ...new TextEncoder().encode("print('idw ok')\n")]);
    const requested: string[] = [];

    vi.stubGlobal("fetch", async (input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.href : input.url;
      requested.push(url);
      return new Response(txtBytes, {
        status: 206,
        headers: {
          "Content-Type": "text/plain; charset=utf-8",
          "Content-Range": `bytes 0-${txtBytes.length - 1}/${txtBytes.length}`,
        },
      });
    });

    const msg = msgOf({
      id: "407",
      content:
        "这是代码：\n\n- [完整代码 TXT](ir:evkvzmxq66)\n- [Word 实验报告](ir:g7bu67pktw)" +
        `<file src="internal:home/oc/files/${channel}/evkvzmxq66" title="实验四_代码.txt" path="ir:evkvzmxq66" size="${txtBytes.length}" mime="text/plain; charset=utf-8" mtime="1797304154017"/>` +
        `<file src="internal:home/oc/files/${channel}/g7bu67pktw" title="实验四.docx" path="ir:g7bu67pktw" size="294944" mime="application/vnd.openxmlformats-officedocument.wordprocessingml.document" mtime="1797304153105"/>`,
      user: { id: `home/agent:${agentSession}`, name: "Minato", is_bot: true, _data: { agent: "codex", runs: "Codex" } },
      member: { nick: "Minato" },
      created_at: 1797304154017,
      _data: { kind: "reply", session: agentSession },
    });

    expect(msg).toBeDefined();
    const groups = grouped(ordered([msg!], new Map(), []), () => false);
    const agents: AgentRow[] = [{ session: agentSession, member: `home/agent:${agentSession}`, agent: "codex", nick: "Minato", name: "Codex", status: "idle", on: [] }];
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const host = document.createElement("div");
    document.body.append(host);
    hosts.push(host);
    const root = createRoot(host);
    roots.push(root);

    await act(async () => {
      root.render(
        <QueryClientProvider client={qc}>
          <GroupView
            g={groups[0]!}
            channel={channel}
            agents={agents}
            who={() => ({ mine: false, who: { kind: "you", name: "OC", device: "none" } }) as never}
            record={() => {}}
            call={() => {}}
            may
            quoted={() => undefined}
            bars={() => null}
          />
        </QueryClientProvider>,
      );
    });

    // Non-previewable download link (.docx) must target the channel ID, not agentSession.
    const docxLink = [...host.querySelectorAll("a")].find((a) => a.textContent?.includes("Word 实验报告"));
    expect(docxLink?.getAttribute("href")).toBe(`/v1/internal/sessions/${channel}/files/g7bu67pktw?download&v=1797304153105`);

    // Clicking the .txt link opens the preview dialog and fetches via the channel ID.
    const txtBtn = [...host.querySelectorAll("button")].find((b) => b.textContent?.includes("完整代码 TXT"));
    expect(txtBtn).toBeDefined();
    await act(async () => txtBtn!.click());
    await vi.waitFor(() => {
      expect(requested).toContain(`/v1/internal/sessions/${channel}/files/evkvzmxq66?v=1797304154017`);
      expect(document.body.textContent).toContain("print('idw ok')");
    });
    expect(requested.filter((u) => u.includes("/files/"))).toEqual([`/v1/internal/sessions/${channel}/files/evkvzmxq66?v=1797304154017`]);

    // Download button inside the preview dialog must also use the channel ID.
    const dl = [...document.querySelectorAll("a")].find((a) => a.getAttribute("download") === "实验四_代码.txt");
    expect(dl?.getAttribute("href")).toBe(`/v1/internal/sessions/${channel}/files/evkvzmxq66?download&v=1797304154017`);
  });
});
