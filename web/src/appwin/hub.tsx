// Standalone mixed Inbox & Favorites window (/#hub; internal/desktop/hub.go).
// Shows all servers' Inbox (needs, done, running, pending requests) and Favorites in one
// dedicated desktop window, completely decoupled from main-app query/store/i18n bundles.
import { Menu } from "@base-ui/react/menu";
import {
  Bookmark,
  BookmarkMinus,
  Check,
  CheckCheck,
  ChevronRight,
  CornerDownRight,
  Inbox,
  Pin,
  ShieldAlert,
} from "lucide-react";
import { useEffect, useState } from "react";
import type { SideRow } from "../api/types.gen";
import { Marked } from "../marked";
import { ServerCorner, SideFace } from "./sideface";
import { PagedRow } from "../pagedrow";
import { cn, IconKey, MENU_ITEM, MenuPortal, SureKey, Tip, usePointAnchor } from "../ui";
import { WinKeyPair } from "../winkey";
import { ask, followTheme, onAnswer, whenReady } from "./bridge";
import { useWords, w } from "./words";

type SideData = {
  needs?: SideRow[];
  done?: SideRow[];
  running?: SideRow[];
  favs?: SideRow[];
  asks?: number;
};
export type HubServer = {
  url: string;
  title: string;
  face?: string;
  local?: boolean;
  up: boolean;
  out?: boolean;
  side?: SideData;
};
type HubState = {
  os?: string;
  theme?: string;
  lang?: string;
  tab?: "inbox" | "favorites";
  servers: HubServer[];
};

type HubTab = "inbox" | "favorites";
type RowEntry = { row: SideRow; srv: HubServer };

const BUSY = new Set(["running", "waiting", "starting"]);

function hubAsk(payload: Record<string, unknown>) {
  ask("ir:hub:" + JSON.stringify(payload));
}

function initialTab(): HubTab {
  const h = location.hash.replace(/^#/, "");
  return h === "hub:favorites" ? "favorites" : "inbox";
}

function badgeText(n: number) {
  return n > 99 ? "99+" : String(n);
}

function relativeTime(ms: number, now: number): string {
  if (!ms) return "";
  const sec = Math.max(0, Math.floor((now - ms) / 1000));
  if (sec < 60) return w("刚刚");
  const min = Math.floor(sec / 60);
  if (min < 60) return w("{n} 分钟前", { n: min });
  const hr = Math.floor(min / 60);
  if (hr < 24) return w("{n} 小时前", { n: hr });
  return w("{n} 天前", { n: Math.floor(hr / 24) });
}

function Lamp({ status }: { status: string }) {
  if (status === "waiting") {
    return <span data-s="needs" className="inline-block size-2 shrink-0 rounded-full bg-need" />;
  }
  if (status === "running" || status === "starting") {
    return <span data-s="running" className="inline-block size-2 shrink-0 rounded-full bg-run" />;
  }
  return null;
}

function SectionHead({
  tone,
  label,
  end,
}: {
  tone: string;
  label: string;
  end?: React.ReactNode;
}) {
  return (
    <div className="flex items-center gap-2 px-2.5 pt-3 pb-1 text-xs font-medium text-ink-3">
      <span className={cn("inline-block size-1.5 rounded-full", tone)} />
      <span className="flex-1 truncate">{label}</span>
      {end}
    </div>
  );
}

function HubRow({
  row,
  srv,
  kind,
  now,
  asked,
  onOpen,
  onDone,
  onContextMenu,
}: {
  row: SideRow;
  srv: HubServer;
  kind: "inbox" | "favorites";
  now: number;
  asked?: boolean;
  onOpen: () => void;
  onDone?: () => void;
  onContextMenu: (e: React.MouseEvent) => void;
}) {
  const unread = row.unread ?? 0;
  const busy = BUSY.has(row.lamp);
  const done = row.needs && onDone;
  const favorite = kind === "favorites";
  const myNeed = row.needsMe ?? (favorite && row.lamp === "waiting");
  const fresh = unread > 0 && (!row.quiet || !!row.at) && row.lamp === "idle";
  const lastText = row.last?.text.trim() ?? "";
  const last = !lastText ? undefined : row.last?.role === "assistant" && row.last.nick ? (
    <>
      <Marked inline color={row.last.color} className="text-ink-2">{row.last.nick}</Marked>
      {`: ${lastText}`}
    </>
  ) : lastText;

  return (
    <div
      data-hub-row={`${kind}:${srv.url}#${row.id}`}
      onContextMenu={onContextMenu}
      className="group relative flex min-h-13 items-center rounded-lg pr-1.5 hover:g-picked"
    >
      <button
        type="button"
        onClick={onOpen}
        className="g-press flex min-w-0 flex-1 items-center gap-3 py-1.5 pl-2 text-left"
      >
        <SideFace row={row} srv={srv}>
          {unread > 0 && (
            <span
              className={cn(
                "absolute -top-1 -right-1.5 grid h-4 min-w-4 place-items-center rounded-full px-1 text-[10px] leading-none font-semibold tabular-nums",
                row.quiet && !row.at ? "bg-ink-4" : "bg-err",
              )}
              style={{ color: "rgb(255 255 255 / 0.92)", boxShadow: "0 0 0 1.5px var(--paper)" }}
            >
              {badgeText(unread)}
            </span>
          )}
        </SideFace>
        <span className="flex min-w-0 flex-1 flex-col gap-0.5">
          <span className="flex min-w-0 items-center gap-1.5">
            <span className={cn("min-w-0 flex-1 truncate text-sm", fresh ? "font-semibold text-ink" : "font-medium text-ink")}>
              <Marked inline color={row.color}>{row.title || w("未命名")}</Marked>
            </span>
            {asked ? (
              <Lamp status="waiting" />
            ) : busy ? (
              <Lamp status={row.lamp} />
            ) : row.updatedAt > 0 ? (
              <span className={cn("shrink-0 text-xs whitespace-nowrap tabular-nums", fresh ? "font-medium text-ink" : "text-ink-4")}>
                {relativeTime(row.updatedAt, now)}
              </span>
            ) : null}
          </span>
          <span
            className={cn(
              "truncate text-xs text-ink-3",
              favorite && "group-hover:mr-7 group-focus-within:mr-7 pointer-coarse:mr-7",
              done && "group-hover:pr-14 group-focus-within:pr-14 pointer-coarse:pr-14",
            )}
          >
            {row.needs ? (
              <span className={cn("inline-flex min-w-0 max-w-full items-center gap-1", myNeed && "text-ink-2")}>
                <CornerDownRight size={11} className="shrink-0 text-ink-4" aria-hidden />
                <span className="truncate">{!myNeed && row.needsNames?.length ? w("{who} {text}", { who: row.needsNames.join("、"), text: row.needs }) : row.needs}</span>
              </span>
            ) : (
              last || srv.title
            )}
          </span>
        </span>
      </button>
      {(done || favorite) && (
        <span className="pointer-events-none absolute right-1.5 bottom-0.5 flex h-6 items-center gap-1 opacity-0 transition-opacity duration-(--dur-1) group-hover:pointer-events-auto group-hover:opacity-100 group-focus-within:pointer-events-auto group-focus-within:opacity-100 pointer-coarse:pointer-events-auto pointer-coarse:opacity-100">
          {done && (
            <Tip label={w("标为已完成")}>
              <button
                type="button"
                data-need-done=""
                aria-label={w("标为已完成")}
                onClick={done}
                className="g-press inline-flex h-6 items-center gap-0.5 rounded px-1.5 text-[11px] text-ink-3 outline-none hover:g-picked hover:text-ink focus-visible:ring-2 focus-visible:ring-ink/25"
              >
                <Check size={10} strokeWidth={2.5} aria-hidden />
                <span>{w("完成")}</span>
              </button>
            </Tip>
          )}
          {favorite && (
            <SureKey
              label={w("取消收藏")}
              sure={w("确认移除")}
              run={() => hubAsk({ op: "drop", server: srv.url, id: row.id })}
              className="size-6!"
            >
              <BookmarkMinus size={14} />
            </SureKey>
          )}
        </span>
      )}
    </div>
  );
}

export function Hub() {
  const lang = useWords();
  const tabText = lang === "zh" ? "@max-[188px]:sr-only" : "@max-[232px]:sr-only";
  const [st, setSt] = useState<HubState>({ servers: [] });
  const [tab, setTab] = useState<HubTab>(initialTab);
  const [picked, setFilter] = useState(""); // "" = all servers
  const [pinned, setPinned] = useState(false);
  const [full, setFull] = useState(false);
  const [now, setNow] = useState(() => Date.now());
  const [menuAt, setMenuAt] = useState<{ entry: RowEntry; kind: HubTab; x: number; y: number } | null>(null);
  const anchor = usePointAnchor(menuAt ? { x: menuAt.x, y: menuAt.y } : null);

  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), 30_000);
    return () => clearInterval(t);
  }, []);

  useEffect(() => {
    const stop = onAnswer((d) => {
      followTheme(d);
      if (typeof d.max === "boolean") setFull(d.max);
      if (typeof d.pinned === "boolean") setPinned(d.pinned);
      if (d.tab === "inbox" || d.tab === "favorites") setTab(d.tab);
      if (Array.isArray(d.servers)) {
        setSt((prev) => ({
          ...prev,
          os: typeof d.os === "string" ? d.os : prev.os,
          theme: typeof d.theme === "string" ? d.theme : prev.theme,
          lang: typeof d.lang === "string" ? d.lang : prev.lang,
          servers: d.servers as HubServer[],
        }));
      }
    });
    whenReady(() => hubAsk({ op: "hello" }));
    return stop;
  }, []);

  const servers = st.servers.filter((s) => !s.out);
  const selected = servers.find((s) => s.url === picked);
  const filter = selected?.url ?? "";
  const activeServers = selected ? [selected] : servers;

  const collect = (part: "needs" | "done" | "running"): RowEntry[] =>
    activeServers
      .flatMap((srv) => (srv.side?.[part] ?? []).map((row) => ({ row, srv })))
      .sort((a, b) => b.row.updatedAt - a.row.updatedAt);

  // Older servers also send notes addressed to other people in side.needs.
  const isMyNeed = (r: SideRow) => !!(r.asked || r.mine || r.at === "me");
  const needs = collect("needs").filter((e) => isMyNeed(e.row));
  const asks = activeServers.filter((srv) => (srv.side?.asks ?? 0) > 0);
  const done = collect("done");
  const running = collect("running");
  const favEntries: RowEntry[] = activeServers.flatMap((srv) =>
    (srv.side?.favs ?? []).map((row) => ({ row, srv })),
  );

  // Totals across all servers for the tab badges.
  const allTodo = servers.reduce((n, s) => n + (s.side?.asks ?? 0) + (s.side?.needs?.filter(isMyNeed).length ?? 0), 0);
  const allDoneUnread = servers.reduce((n, s) => n + (s.side?.done?.filter((r) => (r.unread ?? 0) > 0).length ?? 0), 0);
  const allFavs = servers.reduce((n, s) => n + (s.side?.favs?.length ?? 0), 0);
  const unreadDone = done.filter((e) => (e.row.unread ?? 0) > 0);

  const openMenu = (entry: RowEntry, kind: HubTab) => (e: React.MouseEvent) => {
    e.preventDefault();
    setMenuAt({ entry, kind, x: e.clientX, y: e.clientY });
  };

  const clearUnread = (srv: HubServer, ids: Set<string>) => {
    setSt((prev) => ({
      ...prev,
      servers: prev.servers.map((s) => {
        if (s.url !== srv.url || !s.side) return s;
        const drop = (list?: SideRow[]) => list?.map((r) => (ids.has(r.id) ? { ...r, unread: 0, at: undefined } : r));
        return {
          ...s,
          side: {
            ...s.side,
            needs: s.side.needs
              ?.filter((r) => !ids.has(r.id) || r.asked || r.mine || r.needs)
              .map((r) => (ids.has(r.id) ? { ...r, unread: 0, at: undefined } : r)),
            favs: drop(s.side.favs),
            done: drop(s.side.done),
            running: drop(s.side.running),
          },
        };
      }),
    }));
  };

  const openRow = (srv: HubServer, row: SideRow) => {
    if ((row.unread ?? 0) > 0 || row.at) clearUnread(srv, new Set([row.id]));
    hubAsk({ op: "open", server: srv.url, id: row.id });
  };

  const markDone = (srv: HubServer, row: SideRow) => {
    setSt((prev) => ({
      ...prev,
      servers: prev.servers.map((s) => {
        if (s.url !== srv.url || !s.side) return s;
        const drop = (list?: SideRow[]) => list?.map((r) => (r.id === row.id ? { ...r, needs: undefined, needsNames: undefined } : r));
        return {
          ...s,
          side: {
            ...s.side,
            needs: s.side.needs?.filter((r) => r.id !== row.id || r.at === "me").map((r) => (r.id === row.id ? { ...r, needs: undefined, needsNames: undefined, asked: undefined } : r)),
            favs: drop(s.side.favs),
            done: drop(s.side.done),
            running: drop(s.side.running),
          },
        };
      }),
    }));
    hubAsk({ op: "done", server: srv.url, id: row.id });
  };

  return (
    <div className="flex h-full flex-col bg-paper text-ink select-none [&_*:focus-visible]:outline-none">
      <header
        data-app-drag
        className="flex h-12 shrink-0 items-center gap-0.5 border-b border-edge bg-paper pr-2 pl-3"
      >
        <div role="tablist" aria-label={w("收件箱与收藏")} className="@container flex min-w-0 flex-1 items-center gap-1 whitespace-nowrap">
          <button
            type="button"
            role="tab"
            aria-selected={tab === "inbox"}
            onClick={() => setTab("inbox")}
            className={cn(
              "g-press flex h-8 items-center gap-1.5 rounded-md px-2.5 text-sm font-medium transition-colors @max-[260px]:gap-1 @max-[260px]:px-1.5",
              tab === "inbox" ? "g-picked text-ink" : "text-ink-3 hover:text-ink",
            )}
          >
            <Inbox size={15} />
            <span className={tabText}>{w("待办")}</span>
            {(allTodo > 0 || allDoneUnread > 0) && (
              <span
                className={cn(
                  "grid h-4 min-w-4 place-items-center rounded-full px-1 text-[10px] leading-none font-semibold tabular-nums",
                  allTodo > 0 ? "bg-need text-white" : "bg-ink-2 text-on-ink",
                )}
              >
                {badgeText(allTodo || allDoneUnread)}
              </span>
            )}
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={tab === "favorites"}
            onClick={() => setTab("favorites")}
            className={cn(
              "g-press flex h-8 items-center gap-1.5 rounded-md px-2.5 text-sm font-medium transition-colors @max-[260px]:gap-1 @max-[260px]:px-1.5",
              tab === "favorites" ? "g-picked text-ink" : "text-ink-3 hover:text-ink",
            )}
          >
            <Bookmark size={15} />
            <span className={tabText}>{w("收藏")}</span>
            {allFavs > 0 && <span className="text-xs text-ink-3 tabular-nums">{badgeText(allFavs)}</span>}
          </button>
        </div>
        <IconKey
          label={pinned ? w("取消置顶") : w("窗口置顶")}
          tipSide="bottom"
          aria-pressed={pinned}
          className={pinned ? "g-picked text-ink" : undefined}
          onClick={() => hubAsk({ op: "pin", pinned: !pinned })}
        >
          <Pin size={15} fill={pinned ? "currentColor" : "none"} />
        </IconKey>
        <WinKeyPair
          mac={st.os === "darwin"}
          full={full}
          ask={(v) => ask("ir:win:" + v)}
          labels={{
            min: w("最小化"),
            max: w("最大化"),
            restore: w("还原"),
            full: w("全屏"),
            unfull: w("退出全屏"),
            close: w("关闭"),
          }}
        />
      </header>

      {servers.length > 1 && (
        <PagedRow
          whole
          className="shrink-0 border-b border-edge py-1 [&>button]:top-2 [&>button]:rounded-full [&>button]:g-picked"
          row="items-center gap-1 px-3 py-1 [&>button]:max-w-[calc(100%-72px)]"
          picked={filter}
          labels={{ back: w("上一页"), on: w("下一页") }}
        >
          <button
            type="button"
            aria-pressed={filter === ""}
            onClick={() => setFilter("")}
            className={cn(
              "g-press flex h-7 shrink-0 items-center rounded-full px-2.5 text-xs font-medium transition-colors",
              filter === "" ? "g-picked text-ink" : "text-ink-3 hover:text-ink",
            )}
          >
            {w("全部")}
          </button>
          {servers.map((srv) => {
            const srvTodo = (srv.side?.asks ?? 0) + (srv.side?.needs?.filter(isMyNeed).length ?? 0);
            const active = filter === srv.url;
            return (
              <button
                key={srv.url}
                type="button"
                aria-pressed={active}
                onClick={() => setFilter(active ? "" : srv.url)}
                className={cn(
                  "g-press flex h-7 shrink-0 items-center gap-1.5 rounded-full px-2 text-xs font-medium transition-colors",
                  active ? "g-picked text-ink" : "text-ink-3 hover:text-ink",
                )}
              >
                <ServerCorner srv={srv} size={15} />
                <span className="max-w-28 truncate">{srv.title}</span>
                {srvTodo > 0 && <span className="size-1.5 rounded-full bg-need" />}
              </button>
            );
          })}
        </PagedRow>
      )}

      <main className="no-bar min-h-0 flex-1 overflow-y-auto px-2 pb-4">
        {tab === "inbox" ? (
          needs.length === 0 && asks.length === 0 && done.length === 0 && running.length === 0 ? (
            <p className="m-0 py-14 text-center text-sm text-ink-4">{w("暂无待办")}</p>
          ) : (
            <div role="tree" aria-label={w("待办")} className="flex flex-col">
              {(needs.length > 0 || asks.length > 0) && <SectionHead tone="bg-need" label={w("等你")} />}
              {needs.map((e) => (
                <HubRow
                  key={`need:${e.srv.url}#${e.row.id}`}
                  row={e.row}
                  srv={e.srv}
                  kind="inbox"
                  now={now}
                  asked={!!e.row.asked}
                  onOpen={() => openRow(e.srv, e.row)}
                  onDone={e.row.needs ? () => markDone(e.srv, e.row) : undefined}
                  onContextMenu={openMenu(e, "inbox")}
                />
              ))}
              {asks.map((srv) => (
                <button
                  key={`asks:${srv.url}`}
                  type="button"
                  onClick={() => hubAsk({ op: "requests", server: srv.url })}
                  className="g-press flex min-h-12 items-center gap-3 rounded-lg px-2 py-1.5 text-left hover:g-picked"
                >
                  <span className="relative grid size-9 shrink-0 place-items-center rounded-full bg-[color-mix(in_oklch,var(--need)_14%,transparent)] text-need">
                    <ShieldAlert size={17} />
                    <span className="absolute -right-1 -bottom-1 grid rounded-full" style={{ boxShadow: "0 0 0 1.5px var(--paper)" }}>
                      <ServerCorner srv={srv} size={14} />
                    </span>
                  </span>
                  <span className="flex min-w-0 flex-1 flex-col">
                    <span className="truncate text-sm font-medium">{srv.title}</span>
                    <span className="truncate text-xs text-ink-3">{w("{n} 条请求", { n: srv.side?.asks ?? 0 })}</span>
                  </span>
                  <Lamp status="waiting" />
                </button>
              ))}

              {done.length > 0 && (
                <SectionHead
                  tone="bg-ink-4"
                  label={w("已完成")}
                  end={
                    unreadDone.length > 0 ? (
                      <Tip label={w("全部标为已读")}>
                        <button
                          type="button"
                          aria-label={w("全部标为已读")}
                          onClick={() =>
                            hubAsk({
                              op: "read-all",
                              items: unreadDone.map((e) => ({ server: e.srv.url, id: e.row.id })),
                            })
                          }
                          className="g-press -my-1 grid size-6 place-items-center rounded-md text-ink-3 hover:text-ink"
                        >
                          <CheckCheck size={15} />
                        </button>
                      </Tip>
                    ) : undefined
                  }
                />
              )}
              {done.map((e) => (
                <HubRow
                  key={`done:${e.srv.url}#${e.row.id}`}
                  row={e.row}
                  srv={e.srv}
                  kind="inbox"
                  now={now}
                  onOpen={() => openRow(e.srv, e.row)}
                  onContextMenu={openMenu(e, "inbox")}
                />
              ))}

              {running.length > 0 && <SectionHead tone="bg-run" label={w("运行中")} />}
              {running.map((e) => (
                <HubRow
                  key={`run:${e.srv.url}#${e.row.id}`}
                  row={e.row}
                  srv={e.srv}
                  kind="inbox"
                  now={now}
                  onOpen={() => openRow(e.srv, e.row)}
                  onContextMenu={openMenu(e, "inbox")}
                />
              ))}
            </div>
          )
        ) : favEntries.length === 0 ? (
          <p className="m-0 py-14 text-center text-sm text-ink-4">{w("暂无收藏")}</p>
        ) : (
          <div role="tree" aria-label={w("收藏")} className="flex flex-col pt-1.5">
            {favEntries.map((e) => (
              <HubRow
                key={`fav:${e.srv.url}#${e.row.id}`}
                row={e.row}
                srv={e.srv}
                kind="favorites"
                now={now}
                asked={!!e.row.asked}
                onOpen={() => openRow(e.srv, e.row)}
                onDone={e.row.needs ? () => markDone(e.srv, e.row) : undefined}
                onContextMenu={openMenu(e, "favorites")}
              />
            ))}
          </div>
        )}
      </main>

      <Menu.Root open={!!menuAt} onOpenChange={(o) => !o && setMenuAt(null)}>
        <MenuPortal>
          <Menu.Positioner anchor={anchor} side="bottom" align="start" sideOffset={2} className="z-50">
            <Menu.Popup className="g-unfold glass thick float min-w-40 rounded-lg p-1.5 text-ink outline-none">
              {menuAt && (
                <>
                  <Menu.Item
                    className={MENU_ITEM}
                    onClick={() => {
                      const { srv, row } = menuAt.entry;
                      setMenuAt(null);
                      hubAsk({ op: "open", server: srv.url, id: row.id });
                    }}
                  >
                    <ChevronRight size={15} className="text-ink-3" />
                    <span>{w("打开")}</span>
                  </Menu.Item>
                  {menuAt.entry.row.needs && (
                    <Menu.Item
                      className={MENU_ITEM}
                      onClick={() => {
                        const { srv, row } = menuAt.entry;
                        setMenuAt(null);
                        markDone(srv, row);
                      }}
                    >
                      <Check size={15} className="text-ink-3" />
                      <span>{w("标为已完成")}</span>
                    </Menu.Item>
                  )}
                  {(menuAt.entry.row.unread ?? 0) > 0 && (
                    <Menu.Item
                      className={MENU_ITEM}
                      onClick={() => {
                        const { srv, row } = menuAt.entry;
                        setMenuAt(null);
                        hubAsk({ op: "read", server: srv.url, id: row.id });
                      }}
                    >
                      <CheckCheck size={15} className="text-ink-3" />
                      <span>{w("标为已读")}</span>
                    </Menu.Item>
                  )}
                  {menuAt.kind === "favorites" && (
                    <Menu.Item
                      className={cn(MENU_ITEM, "text-err")}
                      onClick={() => {
                        const { srv, row } = menuAt.entry;
                        setMenuAt(null);
                        hubAsk({ op: "drop", server: srv.url, id: row.id });
                      }}
                    >
                      <BookmarkMinus size={15} className="text-err" />
                      <span>{w("取消收藏")}</span>
                    </Menu.Item>
                  )}
                </>
              )}
            </Menu.Popup>
          </Menu.Positioner>
        </MenuPortal>
      </Menu.Root>
    </div>
  );
}
