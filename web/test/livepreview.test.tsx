import { Tooltip } from "@base-ui/react/tooltip";
import { QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, test } from "vitest";
import { queryClient } from "../src/api/client";
import type { Session } from "../src/api/types.gen";
import { Hub } from "../src/appwin/hub";
import { useLastSaid } from "../src/livepreview";
import { SessionRow } from "../src/sidebar";
import { setCarried } from "../src/store";
import { events, type SatoriEvent } from "../src/stream";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

function emit(e: SatoriEvent) {
  events.forEach((fn) => fn(e));
}

describe("channel preview with empty status messages", () => {
  const roots: ReturnType<typeof createRoot>[] = [];
  const mount = () => {
    const host = document.createElement("div");
    document.body.append(host);
    const root = createRoot(host);
    roots.push(root);
    return { host, root };
  };

  beforeEach(() => {
    localStorage.clear();
    queryClient.clear();
    setCarried("list", []);
    setCarried("preview:ch1", null);
  });

  afterEach(async () => {
    for (const r of roots.splice(0)) await act(async () => r.unmount());
    delete (window as unknown as { _wails?: unknown })._wails;
    window.location.hash = "";
    document.body.innerHTML = "";
  });

  test("SessionRow does not render a dangling 'Nick:' when last.text is empty", async () => {
    const s: Session = {
      id: "ch1",
      title: "权限与 Link 配置体验",
      cwd: "/w",
      updatedAt: 1000,
      agent: "agy",
      status: "idle",
      background: true,
      hosted: true,
      live: true,
      channel: true,
      agents: [
        { session: "a1", nick: "Yutaka", agent: "claude", status: "idle" },
        { session: "a2", nick: "Satoshi", agent: "agy", status: "idle" },
      ],
      last: { role: "assistant", nick: "Satoshi", session: "a2", text: "", at: 1000 },
    };

    const { host, root } = mount();
    await act(async () =>
      root.render(
        <QueryClientProvider client={queryClient}>
          <Tooltip.Provider>
            <SessionRow s={s} depth={0} flip="ch1" selected={false} onSelect={() => {}} chatCode={() => {}} />
          </Tooltip.Provider>
        </QueryClientProvider>,
      ),
    );

    expect(host.textContent).not.toContain("Satoshi:");
    expect(host.textContent).toContain("Yutaka · Satoshi");
  });

  test("SessionRow keeps channel color highlight but does not highlight agent names in preview", async () => {
    const s: Session = {
      id: "ch1",
      title: "清理 GitHub noreply 贡献",
      color: "blue",
      cwd: "/w",
      updatedAt: 1000,
      agent: "agy",
      status: "idle",
      hosted: true,
      live: true,
      channel: true,
      agents: [
        { session: "a1", nick: "Yutaka", agent: "claude", status: "idle", color: "orange" },
        { session: "a2", nick: "Satoshi", agent: "agy", status: "idle", color: "purple" },
      ],
      last: { role: "assistant", nick: "Satoshi", session: "a2", color: "purple", text: "收到，已处理", at: 1000 },
    };

    const { host, root } = mount();
    await act(async () =>
      root.render(
        <QueryClientProvider client={queryClient}>
          <Tooltip.Provider>
            <SessionRow s={s} depth={0} flip="ch1" selected={false} onSelect={() => {}} chatCode={() => {}} />
          </Tooltip.Provider>
        </QueryClientProvider>,
      ),
    );

    const marked = [...host.querySelectorAll<HTMLElement>(".tag-mark[data-on]")].map((el) => el.textContent);
    expect(marked).toEqual(["清理 GitHub noreply 贡献"]);
    expect(host.textContent).toContain("Satoshi: 收到，已处理");
  });

  test("livepreview keeps spoken preview when a trailing status-only reply arrives", async () => {
    let seen: ReturnType<typeof useLastSaid>;
    const Probe = ({ s }: { s: Session }) => {
      seen = useLastSaid(s);
      return <span>{seen?.text ?? ""}</span>;
    };

    const base: Session = {
      id: "ch1",
      title: "权限与 Link 配置体验",
      cwd: "/w",
      updatedAt: 1000,
      agent: "agy",
      status: "idle",
      hosted: true,
      live: true,
      channel: true,
      last: { role: "assistant", nick: "Satoshi", session: "a2", text: "旧消息", at: 1000 },
    };

    const { root } = mount();
    await act(async () => root.render(<Probe s={base} />));

    await act(async () => {
      emit({
        type: "message-created",
        channel: { id: "ch1" },
        message: {
          id: "10",
          content: "拉下 b98ea2f8 复现这组 Link 超时测试并定位根因。",
          created_at: 2000,
          user: { id: "node/agent:a2", name: "Satoshi" },
          _data: { kind: "progress", session: "a2", writing: true },
        },
      });
    });
    expect(seen?.text).toBe("拉下 b98ea2f8 复现这组 Link 超时测试并定位根因。");

    // Trailing <iridium:working/> creates a status-only reply with empty content.
    await act(async () => {
      emit({
        type: "message-created",
        channel: { id: "ch1" },
        message: {
          id: "11",
          content: "",
          created_at: 3000,
          user: { id: "node/agent:a2", name: "Satoshi" },
          _data: { kind: "reply", session: "a2", wait: { text: "", working: true } },
        },
      });
    });
    expect(seen?.text).toBe("拉下 b98ea2f8 复现这组 Link 超时测试并定位根因。");

    // Even if an older remote node sends an empty last with a newer timestamp, keep the spoken preview.
    await act(async () =>
      root.render(
        <Probe
          s={{
            ...base,
            last: { role: "assistant", nick: "Satoshi", session: "a2", text: "", at: 3000 },
          }}
        />,
      ),
    );
    expect(seen?.text).toBe("拉下 b98ea2f8 复现这组 Link 超时测试并定位根因。");
  });

  test("Hub does not render a dangling 'Nick:' when row.last.text is empty", async () => {
    (window as unknown as { _wails: { invoke: (m: string) => void } })._wails = { invoke: () => {} };
    window.location.hash = "#hub:inbox";

    const { host, root } = mount();
    await act(async () => root.render(<Hub />));

    await act(async () => {
      window.dispatchEvent(
        new CustomEvent("ir-app", {
          detail: {
            os: "linux",
            lang: "zh",
            theme: "light",
            servers: [
              {
                url: "http://127.0.0.1:7810",
                title: "此电脑",
                local: true,
                up: true,
                side: {
                  needs: [],
                  done: [],
                  running: [
                    {
                      id: "c3",
                      title: "权限与 Link 配置体验",
                      color: "blue",
                      lamp: "running",
                      updatedAt: 180,
                      last: { role: "assistant", nick: "Satoshi", color: "purple", text: "" },
                    },
                    {
                      id: "c4",
                      title: "清理 GitHub noreply 贡献",
                      color: "orange",
                      lamp: "running",
                      updatedAt: 170,
                      last: { role: "assistant", nick: "Katsuhiro", color: "blue", text: "好的，我先把 Zen 移到" },
                    },
                  ],
                  favs: [],
                  asks: 0,
                },
              },
            ],
          },
        }),
      );
    });

    expect(host.textContent).toContain("权限与 Link 配置体验");
    expect(host.textContent).not.toContain("Satoshi:");
    expect(host.textContent).toContain("Katsuhiro: 好的，我先把 Zen 移到");
    const marked = [...host.querySelectorAll<HTMLElement>(".tag-mark[data-on]")].map((el) => el.textContent);
    expect(marked).toEqual(["权限与 Link 配置体验", "清理 GitHub noreply 贡献"]);
  });
});
