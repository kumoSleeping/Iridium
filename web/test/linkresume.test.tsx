// Link peer reconnect auto-resume (docs/next/link-updating.md §3.3):
// unified opened(node?) dispatcher, remote channel failed-send auto-retry via existing retry(x),
// filebrowser refresh, and upload.ts 503 node_updating handling without fail-count exhaustion.
import { Tooltip } from "@base-ui/react/tooltip";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { ApiError, knowMe, queryClient } from "../src/api/client";
import type { App, Login, Session } from "../src/api/types.gen";
import { channelLog } from "../src/chat/channel/log";
import { ChannelPage } from "../src/chat/channel/page";
import { upload } from "../src/chat/upload";
import { useApps } from "../src/data";
import FileBrowser from "../src/filebrowser";
import { setCarried } from "../src/store";
import { notifyNodeOpened, opened } from "../src/stream";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const app = (id: string, more: Partial<App>): App => ({ id, name: id, online: false, usedToday: 0, ...more });
const ME = { id: "home/o1", name: "kumo", app: "home", node: "home", login: "o1", local: true, public: false, admin: true, bash: true, usedToday: 0 };
knowMe(ME);

let client: QueryClient;
let fetched: typeof fetch;
const roots: ReturnType<typeof createRoot>[] = [];

beforeEach(() => {
  fetched = globalThis.fetch;
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(["me"], ME);
  queryClient.setQueryData(["me"], ME);
});

afterEach(async () => {
  for (const r of roots.splice(0)) await act(async () => r.unmount());
  client.clear();
  queryClient.clear();
  globalThis.fetch = fetched;
  vi.useRealTimers();
  document.body.innerHTML = "";
});

async function draw(node: ReactNode, qc: QueryClient = client): Promise<HTMLDivElement> {
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  roots.push(root);
  await act(async () =>
    root.render(
      <QueryClientProvider client={qc}>
        <Tooltip.Provider>{node}</Tooltip.Provider>
      </QueryClientProvider>,
    ),
  );
  return host;
}

describe("Link peer reconnect auto-resume", () => {
  test("useApps dispatches opened(node) only on offline -> online transitions", async () => {
    globalThis.fetch = (async () => new Response("{}", { status: 404 })) as typeof fetch;
    const seen: (string | undefined)[] = [];
    const listener = (n?: string) => seen.push(n);
    opened.add(listener);
    try {
      function Probe() {
        useApps();
        return null;
      }
      client.setQueryData(["apps"], {
        apps: [
          app("otae-trans", { type: "iridium", online: false, updating: true }),
          app("live-trans", { type: "iridium", online: true }),
          app("home", { web: true, online: true }),
        ],
        logins: [] as Login[],
        invites: [],
      });
      await draw(<Probe />);
      expect(seen).toEqual([]);

      // otae-trans transitions offline -> online; live-trans stays online.
      await act(async () => {
        client.setQueryData(["apps"], {
          apps: [
            app("otae-trans", { type: "iridium", online: true }),
            app("live-trans", { type: "iridium", online: true }),
            app("home", { web: true, online: true }),
          ],
          logins: [] as Login[],
          invites: [],
        });
        await new Promise((r) => setTimeout(r, 10));
      });
      expect(seen).toEqual(["otae-trans"]);
    } finally {
      opened.delete(listener);
    }
  });

  test("ChannelPage retries failed sends with same input ID when its far node reconnects", async () => {
    const chId = "otae/ch-resume";
    const farRow: Session = {
      id: chId,
      agent: "claude",
      cwd: "",
      hosted: false,
      live: true,
      channel: true,
      name: "dev",
      status: "idle",
      node: "otae",
      createdAt: 1,
      updatedAt: 1,
    };
    setCarried("noderows", { channels: [farRow], guilds: [] });
    client.setQueryData(["apps"], {
      apps: [app("otae", { type: "iridium", online: true }), app("home", { web: true, online: true })],
      logins: [] as Login[],
      invites: [],
    });
    client.setQueryData(["members", chId], { members: [], readOnly: false });

    const sentPayloads: { url: string; body: Record<string, unknown> }[] = [];
    globalThis.fetch = (async (u: RequestInfo | URL, init?: RequestInit) => {
      const url = String(u);
      if (url.endsWith("/v1/message.create")) {
        sentPayloads.push({ url, body: JSON.parse(String(init?.body ?? "{}")) });
        return new Response(JSON.stringify([{ id: "42", _data: { seq: 42 } }]), {
          status: 200,
          headers: { "content-type": "application/json" },
        });
      }
      if (url.endsWith("/v1/message.list")) {
        return new Response(JSON.stringify({ data: [], _data: { more: false } }), {
          status: 200,
          headers: { "content-type": "application/json" },
        });
      }
      if (url.includes("/members")) {
        return new Response(JSON.stringify({ members: [], readOnly: false }), {
          status: 200,
          headers: { "content-type": "application/json" },
        });
      }
      return new Response("{}", { status: 404 });
    }) as typeof fetch;

    const entry = channelLog(chId);
    entry.log.send({
      key: "k1",
      from: 0,
      input: "uuid-retry-1",
      text: "hello after update",
      files: [],
      failed: "更新中",
      at: Date.now(),
    });

    await draw(<ChannelPage id={chId} record={() => {}} />);

    // Another node reconnecting must NOT retry this channel's failed send.
    await act(async () => {
      notifyNodeOpened("other");
    });
    expect(sentPayloads).toHaveLength(0);

    // Its own node reconnecting retries via existing retry(x) with the exact same _data.id.
    await act(async () => {
      notifyNodeOpened("otae");
      await Promise.resolve();
    });
    expect(sentPayloads).toHaveLength(1);
    expect((sentPayloads[0]!.body._data as { id?: string }).id).toBe("uuid-retry-1");
    expect(entry.log.sent[0]?.failed).toBeUndefined();
    expect(entry.log.sent[0]?.seq).toBe(42);
  });

  test("FileBrowser refreshes its listing when its linked node reconnects via opened(node)", async () => {
    const appsData = {
      ownName: "home",
      apps: [app("otae", { type: "iridium", name: "otae", online: true }), app("home", { web: true, online: true })],
      logins: [] as Login[],
      invites: [],
    };
    queryClient.setQueryData(["apps"], appsData);
    let browseCalls = 0;
    globalThis.fetch = (async (u: RequestInfo | URL) => {
      if (String(u).includes("/v1/internal/apps")) {
        return new Response(JSON.stringify(appsData), {
          status: 200,
          headers: { "content-type": "application/json" },
        });
      }
      if (String(u).includes("/v1/internal/web/files?")) {
        browseCalls++;
        return new Response(JSON.stringify({ path: "/@ir/host@otae/repo", open: true, readOnly: true, entries: [] }), {
          status: 200,
          headers: { "content-type": "application/json" },
        });
      }
      return new Response("{}", { status: 404 });
    }) as typeof fetch;

    await draw(<FileBrowser machine="otae" path="/repo" embedded />, queryClient);
    await act(async () => {
      await new Promise((r) => setTimeout(r, 10));
    });
    expect(browseCalls).toBe(1);

    await act(async () => {
      notifyNodeOpened("other");
      await new Promise((r) => setTimeout(r, 10));
    });
    expect(browseCalls).toBe(1);

    // Local stream reconnect (node === undefined) must NOT refetch FileBrowser.
    await act(async () => {
      opened.forEach((f) => f());
      await new Promise((r) => setTimeout(r, 10));
    });
    expect(browseCalls).toBe(1);

    await act(async () => {
      notifyNodeOpened("otae");
      await new Promise((r) => setTimeout(r, 10));
    });
    expect(browseCalls).toBe(2);
  });

  test("upload pauses on 503 node_updating without exhausting fails, and stops on 409 offline", async () => {
    vi.useFakeTimers();
    const file = new File(["hello world"], "note.txt", { type: "text/plain", lastModified: 1 });
    let chunkCalls = 0;
    let atCalls = 0;
    globalThis.fetch = (async (u: RequestInfo | URL, init?: RequestInit) => {
      const url = String(u);
      const method = init?.method ?? "GET";
      if (url.endsWith("/uploads") && method === "POST") {
        return new Response(JSON.stringify({ id: "u1", received: 0 }), { status: 200, headers: { "content-type": "application/json" } });
      }
      if (url.includes("/uploads/u1?") && method === "PUT") {
        chunkCalls++;
        // Fail 4 times (> normal 3-fail limit) with 503 node_updating, then succeed.
        if (chunkCalls <= 4) {
          return new Response(JSON.stringify({ code: "node_updating", message: "otae is updating" }), {
            status: 503,
            headers: { "content-type": "application/json", "Retry-After": "1" },
          });
        }
        return new Response(JSON.stringify({ id: "u1", received: file.size }), { status: 200, headers: { "content-type": "application/json" } });
      }
      if (url.endsWith("/uploads/u1") && method === "GET") {
        atCalls++;
        return new Response(JSON.stringify({ id: "u1", received: 0 }), { status: 200, headers: { "content-type": "application/json" } });
      }
      if (url.endsWith("/uploads/u1/complete") && method === "POST") {
        return new Response(JSON.stringify({ id: "u1", done: true, file: { ref: "f1", name: "note.txt", size: file.size } }), {
          status: 200,
          headers: { "content-type": "application/json" },
        });
      }
      return new Response("{}", { status: 404 });
    }) as typeof fetch;

    const doneP = upload("otae/ch1", file, () => {});
    for (let i = 0; i < 5; i++) {
      await vi.advanceTimersByTimeAsync(1000);
    }
    const ref = await doneP;
    expect(ref.ref).toBe("f1");
    expect(chunkCalls).toBe(5);
    expect(atCalls).toBe(4);

    // Plain 409 offline fails immediately without retrying.
    let offlineCalls = 0;
    const file2 = new File(["bye"], "bye.txt", { type: "text/plain", lastModified: 2 });
    globalThis.fetch = (async () => {
      offlineCalls++;
      return new Response(JSON.stringify({ code: "offline", message: "not connected" }), {
        status: 409,
        headers: { "content-type": "application/json" },
      });
    }) as typeof fetch;
    await expect(upload("dead/ch1", file2, () => {})).rejects.toBeInstanceOf(ApiError);
    expect(offlineCalls).toBe(1);
  });
});
