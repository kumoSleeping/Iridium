import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, test, vi } from "vitest";
import { api } from "../src/api/client";
import type { ChannelMembers } from "../src/api/types.gen";
import { ReplyActions } from "../src/chat/channel/actions";
import { msgOf } from "../src/chat/channel/lib";
import { upsert } from "../src/chat/channel/rows";
import { setCarried } from "../src/store";
import { t } from "../src/i18n";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

function mount(ui: React.ReactElement) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const host = document.createElement("div");
  document.body.appendChild(host);
  const root = createRoot(host);
  act(() => root.render(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>));
  return {
    qc,
    host,
    unmount: () => {
      act(() => root.unmount());
      host.remove();
    },
  };
}

afterEach(() => {
  vi.restoreAllMocks();
  document.body.innerHTML = "";
});

describe("msgOf wait & buttons parsing", () => {
  test("parses _data.wait and _data.buttons and detects updates in upsert", () => {
    const base = msgOf({
      id: "7",
      content: "选一个方案",
      user: { id: "home/agent:s1", name: "Alpha", is_bot: true },
      _data: {
        kind: "reply",
        wait: { text: "确认方案", targets: [{ id: "home/kumo", name: "kumo", kind: "person" }] },
        buttons: [
          { type: "send", label: "方案 A", text: "按方案 A 执行" },
          { type: "secret", label: "填入 Token", name: "CF_TOKEN", note: "部署用" },
        ],
      },
    })!;
    expect(base.wait).toEqual({ text: "确认方案", targets: [{ id: "home/kumo", name: "kumo", kind: "person" }] });
    expect(base.buttons).toHaveLength(2);
    const same = upsert([base], [base]);
    expect(same).toEqual([base]);
    const changed = upsert([base], [{ ...base, wait: { text: "新状态", targets: [] } }]);
    expect(changed[0]!.wait?.text).toBe("新状态");
  });
});

describe("ReplyActions", () => {
  test("send button posts text and stored secret buttons use the native card", async () => {
    const sendSpy = vi.spyOn(api, "send").mockResolvedValue({ input: "in1", seq: 10 });
    vi.spyOn(api, "members").mockResolvedValue({ channel: "ch1", joined: true, apps: [], logins: [], me: "home/kumo", members: [{ member: "home/agent:s1", on: [{ message: { from: ["home/*"] } }] }] });
    vi.spyOn(api, "me").mockResolvedValue({ id: "home/kumo", name: "kumo", host: true } as never);
    setCarried("list", [
      { id: "ch1", channel: true, status: "idle", needs: "确认方案", needsFor: ["home/kumo"] },
    ]);

    const { host, unmount } = mount(
      <ReplyActions
        author="home/agent:s1"
        channel="ch1"
        active
        may
        agents={[]}
        wait={{ text: "确认方案", targets: [{ id: "home/kumo", name: "kumo", kind: "person" }] }}
        buttons={[
          { type: "send", label: "方案 A", text: "按方案 A 执行" },
          { type: "secret", label: "填入 Token", name: "CF_TOKEN", note: "Cloudflare" },
        ]}
      />,
    );

    expect(host.textContent).toContain("方案 A");
    expect(host.textContent).not.toContain("填入 Token");
    expect(host.querySelector('input[type="password"]')).toBeNull();
    expect(host.textContent).toContain("确认方案");
    const waitFooter = host.querySelector("[data-wait-footer]")!;
    expect(waitFooter).not.toBeNull();
    // Waiting on the one looking: its face and name, as everyone sees them, not 你 (kumo #473).
    expect(waitFooter.textContent).toContain("kumo");
    expect(waitFooter.textContent).not.toContain("你");
    expect(waitFooter.innerHTML).not.toContain("text-need");
    expect(waitFooter.innerHTML).not.toContain("bg-need");
    expect(waitFooter.innerHTML).not.toContain("border-need");
    expect(host.querySelector("[data-need-done]")).not.toBeNull();

    const sendBtn = Array.from(host.querySelectorAll<HTMLButtonElement>("button")).find((b) =>
      b.textContent?.includes("方案 A"),
    )!;
    await act(async () => {
      sendBtn.click();
    });
    expect(sendSpy).toHaveBeenCalledWith("ch1", "按方案 A 执行");
    expect(sendSpy).toHaveBeenCalledTimes(1);

    unmount();
  });

  test.each([
    { nick: "Alpha", from: "home/*", text: "Yes & go", mention: false },
    { nick: "Alpha", from: "home/other", text: "Yes & go", mention: true },
    { nick: "Alpha", from: "home/other", text: "@Alpha go", mention: false },
    { nick: undefined, from: "home/other", text: "Yes & go", mention: true },
  ])("send and edit address the linked author only when needed ($nick, $from, $text)", async ({ nick, from, text, mention }) => {
    const send = vi.spyOn(api, "send").mockResolvedValue({ input: "in1" });
    const onFill = vi.fn();
    const author = "peer/agent:s1";
    const { qc, host, unmount } = mount(
      <ReplyActions
        channel="ch3" author={author} active may agents={[]} onFill={onFill}
        buttons={[{ type: "send", label: "Go", text }]}
      />,
    );
    qc.setQueryData<ChannelMembers>(["members", "ch3"], {
      channel: "ch3", joined: true, apps: [], logins: [], me: "home/kumo",
      members: [
        { member: "home/agent:s1", name: "Codex", on: [{ message: { from: ["*"] } }] },
        { member: author, name: "Codex", nick, on: [{ message: { from: [from] } }] },
      ],
    });

    // Editing must reach the composer during the tap, with unescaped text.
    host.querySelector<HTMLButtonElement>("[data-reply-edit]")!.click();
    expect(onFill).toHaveBeenCalledExactlyOnceWith(mention ? '<at id="peer/agent:s1"/> Yes & go' : text);
    expect(send).not.toHaveBeenCalled();

    const button = Array.from(host.querySelectorAll("button")).find((b) => b.textContent === "Go")!;
    await act(async () => button.click());
    if (mention) expect(send.mock.calls[0]?.[5]).toBe('<at id="peer/agent:s1"/> Yes &amp; go');
    else expect(send).toHaveBeenCalledWith("ch3", text);
    unmount();
  });

  test("handed to agents: a line each, → face name, 未唤醒 where not woken; nothing for a person", () => {
    setCarried("list", [{ id: "ch2", channel: true, status: "idle" }]);
    const { host, unmount } = mount(
      <ReplyActions
        author="home/agent:s1"
        channel="ch2"
        active
        may
        agents={[]}
        wait={{
          text: "接手前端",
          targets: [
            { id: "home/agent:s2", name: "Beta", kind: "agent", color: "blue", woken: true },
            { id: "home/agent:s3", name: "Mai", kind: "agent", woken: false },
          ],
        }}
        buttons={[{ type: "send", label: "好", text: "好" }]}
      />,
    );
    const lines = [...host.querySelectorAll<HTMLElement>("[data-to-agent]")];
    expect(lines.map((x) => x.textContent)).toEqual(["BBeta", `MMai${t("reply.notWoken")}`]); // each face a letter
    expect(lines[0]!.dataset.asleep).toBeUndefined();
    expect(lines[1]!.dataset.asleep).toBeDefined();
    expect(lines[1]!.querySelector(".line-through")?.textContent).toBe("Mai");
    expect(host.textContent).not.toContain("接手前端");
    expect(host.querySelector("[data-wait-footer]")).toBeNull();
    expect(host.querySelector("[data-need-done]")).toBeNull();
    expect(host.querySelector("button")).toBeNull();
    unmount();
  });

  test("working: 后台进行中 while it is the latest word, nothing once it is not", () => {
    setCarried("list", [{ id: "ch3", channel: true, status: "idle" }]);
    const now = mount(<ReplyActions author="home/agent:s1" channel="ch3" active may agents={[]} wait={{ text: "", working: true }} />);
    expect(now.host.querySelector("[data-working-footer]")?.textContent).toBe(t("reply.working"));
    expect(now.host.querySelector("[data-wait-footer]")).toBeNull();
    expect(now.host.querySelector("[data-need-done]")).toBeNull();
    now.unmount();
    const old = mount(<ReplyActions author="home/agent:s1" channel="ch3" active={false} may agents={[]} wait={{ text: "", working: true }} />);
    expect(old.host.innerHTML).toBe("");
    old.unmount();
  });
});
