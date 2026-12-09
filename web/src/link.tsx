// The link to the daemon: a dot by its round trip (green under 500ms, yellow to 2s, red slower or
// cut off) and the milliseconds, small (kumo, 2026-11-26: the five bars gone again). With the sidebar shown, right of the name at its top (the user,
// 2026-11-08); on a phone, in the chat's top bar left of ⋯ (2026-11-06). The daemon serving a
// newer build than the page's (and the page not loading it by itself yet), in its place ↻ 刷新,
// which loads it (2026-11-08). In the desktop app, with its own update downloaded, in its place
// 更新, which restarts the app on it (selfupdate.go, 2026-11-26). Down while the daemon starts
// again after an update, 更新中 in place of 断开.
import { CircleAlert, CircleArrowUp, LoaderCircle, RotateCw } from "lucide-react";
import { t } from "./i18n";
import { ask, useApp } from "./irapp";
import { useLink } from "./store";
import { cn, Tip } from "./ui";
import { reloadServed, useStale } from "./upgrade";

export function LinkDot({ className, side = "bottom" }: { className?: string; side?: "top" | "bottom" }) {
  const link = useLink();
  const stale = useStale();
  const app = useApp();
  const update = app?.update;
  // Pressed: 更新中 (its download's percent where it is fetched again) till the app starts again;
  // one that failed says so, pressed looked for again (otae-c #1113: nothing seen to happen).
  if (app?.updating && !stale && link.live !== false)
    return (
      <span className={cn("flex items-center gap-1 px-1.5 text-xs font-medium text-ink-3 tabular-nums", className)}>
        <LoaderCircle size={11} aria-hidden className="animate-spin" />
        {typeof app.updatePct === "number" ? `${t("top.updating")} ${app.updatePct}%` : t("top.updating")}
      </span>
    );
  if (app?.updateError && !update && !stale && link.live !== false)
    return (
      <Tip label={app.updateError} side={side}>
        <button type="button" onClick={() => ask("update")} className={cn("g-pop g-press flex items-center gap-1 rounded-md px-1.5 text-xs font-medium text-err", className)}>
          <CircleAlert size={11} aria-hidden />
          {t("app.updateFailed")}
        </button>
      </Tip>
    );
  if (update && !stale && link.live !== false)
    return (
      <Tip label={t("app.restartTo", { v: update })} side={side}>
        <button type="button" onClick={() => ask("update", "restart")} className={cn("g-pop g-press flex items-center gap-1 rounded-md px-1.5 text-xs font-medium text-ink-2 hover:text-ink", className)}>
          <CircleArrowUp size={11} aria-hidden />
          {t("app.update")}
        </button>
      </Tip>
    );
  if (stale && link.live !== false)
    return (
      <Tip label={t("top.reloadHint")} side={side}>
        <button type="button" onClick={reloadServed} className={cn("g-pop g-press flex items-center gap-1 rounded-md px-1.5 text-xs font-medium text-ink-2 hover:text-ink", className)}>
          <RotateCw size={11} aria-hidden />
          {t("top.reload")}
        </button>
      </Tip>
    );
  // Down while the daemon starts again (an update): 更新中, a grey dot, not 断开.
  const updating = link.live === false && !!link.starting;
  const label = updating ? t("top.updating") : link.live === false ? t("top.offline") : link.rtt !== null ? t("top.online", { ms: link.rtt }) : t("top.connecting");
  const tone = updating ? "bg-ink-4" : link.live === false ? "bg-err" : link.rtt === null ? "bg-ink-4" : link.rtt < 500 ? "bg-run" : link.rtt <= 2000 ? "bg-need" : "bg-err";
  // Close after the name, little room (kumo, 2026-11-26): the number, its ms smaller in the same
  // colour on its baseline, then the dot (kumo, 2026-11-26: the dot behind), as big as ms's
  // letters (1ex of its size) and on the same baseline (otae, 2026-11-30).
  return (
    <Tip label={label} side={side} tap>
      <span className={cn("-ml-1 flex items-baseline gap-1 text-[length:calc(11px*var(--s))] leading-none text-ink-3 tabular-nums", className)} role="status" aria-label={label}>
        {link.live === false ? (
          updating ? t("top.updating") : t("top.offlineShort")
        ) : link.rtt !== null ? (
          <span className="flex items-baseline">
            {link.rtt}
            <span className="text-[length:calc(9px*var(--s))]">ms</span>
          </span>
        ) : null}
        <span className={cn("size-[1ex] shrink-0 rounded-full text-[length:calc(9px*var(--s))] transition-colors duration-(--dur-2)", tone)} />
      </span>
    </Tip>
  );
}
