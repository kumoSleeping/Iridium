// What waits on your yes or no, one at a time (kumo, 2026-12-01; api.Approval): the page the
// desktop app opens in a small window in the corner where the system's notifications are (top
// right on a Mac, bottom right on Windows; internal/desktop/approve.go), at #/approve. The outer
// window itself is the frame (no nested bordered card); its header shows the channel (clickable to
// jump to it in the main window), the asking agent, and a one-line summary.
import { X } from "lucide-react";
import { useEffect } from "react";
import { api, queryClient } from "./api/client";
import { useQuery } from "./api/query";
import { AskInline } from "./chat/asks";
import { Face } from "./chat/channel/face";
import { t, useLang } from "./i18n";
import { ask, inApp } from "./irapp";
import { openChat } from "./route";

export const approvalsQ = { queryKey: ["approvals"], queryFn: () => api.approvals(), staleTime: 2_000 } as const;

export function ApprovePage() {
  useLang();
  const q = useQuery({ ...approvalsQ, refetchInterval: 2_000 });
  const all = q.data?.pending ?? [];
  const a = all[0];
  // None left (answered here or elsewhere): the window goes.
  useEffect(() => {
    if (q.isSuccess && !a) ask("win", "close");
  }, [q.isSuccess, a]);
  useEffect(() => {
    const esc = (e: KeyboardEvent) => e.key === "Escape" && ask("win", "close");
    addEventListener("keydown", esc);
    return () => removeEventListener("keydown", esc);
  }, []);
  const target = a?.channel || a?.session || "";
  const openChannel = () => {
    if (!target) return;
    if (inApp()) void ask("side", JSON.stringify({ op: "open", id: target }));
    else openChat(target);
  };
  return (
    <div className="no-bar flex h-dvh flex-col gap-2 overflow-y-auto bg-paper px-3.5 py-3 text-ink">
      <div data-app-drag className="flex shrink-0 items-center gap-2 text-xs text-ink-3">
        {a ? (
          <div className="flex min-w-0 flex-1 items-center gap-2">
            <Face id={a.session!} agent={a.agent!} size={20} logo={12} />
            <div className="flex min-w-0 flex-1 items-baseline gap-1.5">
              {a.channelName && (
                <button
                  type="button"
                  onClick={openChannel}
                  className="max-w-[55%] shrink-0 cursor-pointer truncate rounded px-0.5 text-sm font-medium text-ink hover:underline"
                >
                  {a.channelName}
                </button>
              )}
              <span className="min-w-0 truncate text-xs text-ink-2">{a.name || a.session}</span>
            </div>
          </div>
        ) : (
          <span className="flex-1">{q.isSuccess ? t("approve.none") : ""}</span>
        )}
        {all.length > 1 && <span className="shrink-0 tabular-nums">{t("approve.more", { n: all.length - 1 })}</span>}
        <button
          type="button"
          data-win-keys=""
          aria-label={t("nav.close")}
          onClick={() => void ask("win", "close")}
          className="g-press grid size-6 shrink-0 place-items-center rounded-md text-ink-3 hover:g-picked hover:text-ink"
        >
          <X size={14} aria-hidden="true" />
        </button>
      </div>
      {a && !a.ask && a.summary && <p className="m-0 shrink-0 truncate text-xs text-ink-2">{a.summary}</p>}
      {a?.ask && <AskInline key={a.id} session={a.session!} ask={a.ask} cwd={a.cwd ?? ""} bare />}
    </div>
  );
}

/** Asks the list again: something of it was answered or came (the page's list moved). */
export const approvalsChanged = () => void queryClient.invalidateQueries({ queryKey: approvalsQ.queryKey });
