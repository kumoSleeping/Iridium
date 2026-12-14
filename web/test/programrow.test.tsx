import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, test, vi } from "vitest";
import { ProgramRow, usePrograms } from "../src/programrow";
import { programsQ, type Program } from "../src/programs";

function Rows() {
  const rows = usePrograms(true);
  return rows?.map((row) => <ProgramRow row={row} key={row.agent} />);
}

test("an accepted job replaces only its own stale result before the next poll", async () => {
  const qc = new QueryClient();
  const row: Program = { agent: "pi", source: "npm", path: "/bin/pi", version: "1.2.0", latest: "1.2.0",
    busy: 0, idle: 1, actions: ["upgrade", "uninstall"], log: ["registry", "done"] };
  const other = { ...row, agent: "codex" };
  qc.setQueryData(programsQ.queryKey, [row, other]);
  function deferred() {
    let resolve!: (response: Response) => void;
    const promise = new Promise<Response>((done) => { resolve = done; });
    return { promise, resolve };
  }
  const post = deferred();
  const poll = deferred();
  const job = { ...row, running: "check", idle: 0, log: undefined };
  const fetch = vi.fn().mockReturnValueOnce(post.promise).mockReturnValueOnce(poll.promise);
  vi.stubGlobal("fetch", fetch);
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  const host = document.createElement("div");
  const root = createRoot(host);
  try {
    act(() => root.render(<QueryClientProvider client={qc}><Rows /></QueryClientProvider>));
    act(() => host.querySelector("button")!.click());
    expect(host.querySelector('[role="status"]')?.textContent).toBeTruthy();
    await act(async () => post.resolve(Response.json(job, { status: 202 })));
    expect(fetch).toHaveBeenCalledTimes(2);
    expect(qc.getQueryData(programsQ.queryKey)).toEqual([{ ...job, idle: 1 }, other]);
    await act(async () => poll.resolve(Response.json([row, other])));
    expect(qc.getQueryData(programsQ.queryKey)).toEqual([row, other]);
  } finally {
    act(() => root.unmount());
    qc.clear();
    vi.unstubAllGlobals();
  }
});
