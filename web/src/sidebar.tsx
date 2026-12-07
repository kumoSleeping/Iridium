// The one list (plan "网页", "风格"; web/sample's design): group → folder → session, a group the
// folder its sessions are in (no workspaces to make or delete: the user, 2026-11-08). No panel, no
// cards, no headings; groups split by space, chevrons in their own column, colour only in logos and
// lamps, the selected row only bolder. A session's row is one line (the user, 2026-11-08): its name
// (the title its agent gave it, plan "会话标题") and, where the tree does not say it, its folder; out
// of a turn, it ends with how long ago it was. 归档 folded at the bottom, its bin where a group's
// folder is. A group's row: its name a size up, a faint "+" at its end for a new session there. A
// row's menu (right click, long-press): pin, rename, stop, archive, and at its foot the colour tags
// (colors.ts); a group's: rename, its path. The mouse resting
// on a row fetches its chat ahead.
import { Menu } from "@base-ui/react/menu";
import { Archive, ArchiveRestore, Bookmark, BookmarkMinus, BookmarkX, Bot, Box, Check, CheckCheck, ChevronRight, CircleDashed, Copy, Ellipsis, Inbox, Layers, ListCollapse, MessageSquarePlus, Moon, Pencil, Pin, PinOff, Plus, Search, Square, Tag, Trash2, FolderPlus } from "lucide-react";
import { ConfirmIcon, confirmName, confirmTitle } from "./confirmname";
import { Fragment, lazy, memo, Suspense, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties, type ReactElement, type ReactNode, type RefObject } from "react";
import { api } from "./api/client";
import { openChat } from "./route";
import { recordAhead, showRecord } from "./chat/recordopen";
import type { Agent, Color, Guilds, Need, Session } from "./api/types.gen";
import { NO_GUILDS, placesOf, withGroupOrder, withMark, type Places } from "./guilds";
import { colorVar, COLORS, useFolderColors } from "./colors";
import { ahead, behind } from "./chats";
import { t, useLang } from "./i18n";
import { motion, useMoves } from "./motion";
import { allFolders, folderSessions, foldersHolding, foldMore, groupHolding, listedAt, machineOf, remotePath, type Folder as FolderNode, type Tree, type WsNode } from "./tree";
import { createAt, onOpenPlace, placeArg, type Place } from "./places";
import { FileBrowserTrigger } from "./filebrowser-trigger";
import { listKept } from "./chat/channel/adding";
import { Paged } from "./chat/channel/pages";
import { LinkDot } from "./link";
import { errText, toast } from "./toast";
import { manages, useApps, useMachines, useMe, useSaidLine, useManages, useUpdate } from "./data";
import { jeb } from "./fun";
import { agentName, ago, cn, fine, IconKey, IrMark, keep, kept, Lamp, lampOf, Logo, own, sessionStatusText, statusText, tilde, Tip, titleOf, useEver, untitled, useLongPress, useMenuAt, useMinute, usePointAnchor, MenuPortal, MENU_ITEM } from "./ui";
import { AppName } from "./appkey";
import { MAKING, patchSessions } from "./pending";
import { clearFavorites, favoriteAt, isFavorite, placeFavorite, setFavorite, setFavoritesColor, setFavoritesName, useFavorites, useFavoritesColor, useFavoritesName } from "./favorites";
import { crossAsk, crossOrder, favKey, keyId, keyServer, tellFavs, tellSide, useCross, type FavItem, type FavServer } from "./crossfav";
import { useApp } from "./irapp";
import { PLACE_DRAG, SESSION_DRAG } from "./chat/refs";
import { answersMe, atOf, badge, isQuiet, markAllRead, markRead, onUnread, setQuiet, unreadOf, useAt, useQuiet, useUnread } from "./unread";
import { Face, FaceStack } from "./chat/channel/face";
import { CloudBadge, MachineFace, shownPath, useLate, useMachine, type Machine } from "./machines";
import { getCarried, setCarried, useCarried, useLink, useList, useListed } from "./store";
import { channelLamp, isMulti, worksFor } from "./chat/channel/lib";
import { useVoiceItem, VoiceDock, VoiceMark } from "./voice/dock";
import { ANY, dropMark, dropTarget, endDrag, listDrop, placeFolder, placeGroup as placeGroupKey, placeSession, startDrag, touchDrag, useDragged, useOver, type Dragged, type Edge, type Over } from "./reorder";
import { usePx } from "./chat/size";
import { setInboxCount, setSideView, useInboxCount, useSideView, type View } from "./sideview";

const STEP = 18;
/** A group's row in from its workspace's, in steps (16px; docs/workspaces.md "画法"). */
const GROUP_IN = 16 / 18;
const BUSY = new Set(["running", "compacting", "starting"]);
/** While its agent works, an approval awaited too: then it may be stopped (the user, 2026-11-06). */
const WORKING = new Set([...BUSY, "waiting"]);

/** How many of 归档's sessions are drawn at a time. */
const ARCHIVE_STEP = 50;

type Props = {
  tree: Tree;
  expanded: (key: string) => boolean;
  toggle: (key: string) => void;
  /** How many of a folder's folded sessions were opened beyond the first few (app.tsx useExpanded). */
  more: (key: string) => number;
  showMore: (key: string) => void;
  foldBack: (keys: string[]) => void;
  selected: string;
  onSelect: (id: string) => void;
  phone: boolean;
  /** The jump box open: drawn here, under the head, in the tree's place (the user, 2026-11-06). */
  searching: boolean;
  search: ReactNode;
  onSearch: () => void;
  /** What agents' ir asked this panel for (invites, tokens): under 需要你 too. */
  confirms: Need[];
  onConfirm: (c: Need) => void;
  filesKey?: ReactNode;
  wsPlus: (ws: WsNode, trigger: ReactElement, open: boolean, setOpen: (o: boolean) => void) => ReactNode;
  me: ReactNode;
  /** The chat's code, fetched as a row is pressed. */
  chatCode: () => void;
  /** The settings' and the jump box's code and answers, fetched as a pointer comes on their keys. */
  panelsCode: () => void;
  /** Without its foot, me and the settings key: on a phone they are a sheet of their own. */
  noFoot?: boolean;
  /** On a phone: the sheet brought out, a place shown in it (openPlace). */
  reveal?: () => void;
  /** On a computer, folded away to the left (sideshut.ts); onShut: its [Ir] pressed. */
  shut?: boolean;
  onShut?: () => void;
};

/** How wide the sidebar may be dragged, and at first: freely, to 640px or 60% of the window (the
 *  user, 2026-11-06). The width is --sidebar-w on the page too: the settings dialog sizes by it. */
const WIDTH = { min: 220, max: 640, start: 292 };
const WIDTH_KEY = "ir.sidebarWidth";
// Beside another page in the desktop app (crossfav.ts, part side) the page is the list alone, as
// wide as it: no share of the page's width to keep for the chat.
const clampWidth = (w: number) => Math.round(Math.min(WIDTH.max, document.documentElement.dataset.irPart === "side" ? Infinity : innerWidth * 0.6, Math.max(WIDTH.min, w)));

/** The line to the main pane, fading out toward its top and its foot; dragged, it sets how wide
 *  the sidebar is, within WIDTH; a double click puts it back; ← → by a step on the keyboard. */
function Divider({ width, setWidth }: { width: number; setWidth: (w: number) => void }) {
  const [dragging, setDragging] = useState(false);
  const from = useRef({ x: 0, w: 0 });
  const set = (w: number, done: boolean) => {
    const v = clampWidth(w);
    setWidth(v);
    if (done) keep(WIDTH_KEY, String(v));
  };
  return (
    <div
      role="separator"
      aria-orientation="vertical"
      aria-label={t("nav.resize")}
      aria-valuemin={WIDTH.min}
      aria-valuemax={WIDTH.max}
      aria-valuenow={width}
      tabIndex={0}
      onPointerDown={(e) => {
        if (e.button !== 0) return;
        e.preventDefault();
        e.currentTarget.setPointerCapture(e.pointerId);
        from.current = { x: e.clientX, w: width };
        setDragging(true);
      }}
      onPointerMove={(e) => dragging && set(from.current.w + e.clientX - from.current.x, false)}
      onPointerUp={(e) => {
        if (!dragging) return;
        setDragging(false);
        set(from.current.w + e.clientX - from.current.x, true);
      }}
      onPointerCancel={() => setDragging(false)}
      onDoubleClick={() => set(WIDTH.start, true)}
      onKeyDown={(e) => {
        const by = { ArrowLeft: -16, ArrowRight: 16 }[e.key];
        if (by) (e.preventDefault(), set(width + by, true));
      }}
      className="group absolute inset-y-0 -right-1 z-30 w-2 cursor-col-resize touch-none outline-none"
    >
      <span
        aria-hidden
        className={cn(
          "pointer-events-none absolute inset-y-0 right-1 w-px bg-[linear-gradient(to_bottom,transparent,var(--edge)_18%,var(--edge)_82%,transparent)] transition-[background] duration-(--dur-1)",
          "group-hover:bg-[linear-gradient(to_bottom,transparent,var(--ink-4)_18%,var(--ink-4)_82%,transparent)] group-focus-visible:bg-[linear-gradient(to_bottom,transparent,var(--ink-4)_18%,var(--ink-4)_82%,transparent)]",
          dragging && "bg-[linear-gradient(to_bottom,transparent,var(--ink-3)_18%,var(--ink-3)_82%,transparent)]",
        )}
      />
    </div>
  );
}

/** The favorites' key in the open-or-folded record, and the lane of their row's drop (none of its kind). */
const FAV = "fav";
const FAV_HEAD = "fav-head";

export function Sidebar(p: Props) {
  const machines = useMachines();
  // A guest's list is its groups and folders as a non-guest's, its channels given one by one flat
  // (app.tsx, tree.ts guestTree); nothing dragged into a new place (docs/api.md "身份"). Its
  // "+" makes a channel in a group given to it, of this computer (makes).
  const full = useManages();
  const makes = (w: WsNode) => full || (w.id > 0 && !w.machine);
  saidNow = useSaidLine();
  const list = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(() => clampWidth(Number(kept(WIDTH_KEY)) || WIDTH.start));
  useLayoutEffect(() => void document.documentElement.style.setProperty("--sidebar-w", `${p.phone || p.shut ? 0 : width}px`), [width, p.phone, p.shut]);
  const [plusOpen, setPlusOpen] = useState<string | null>(null);
  // A confirmation an agent's ir asked for lights its session's lamp; one of no session listed
  // here is a row of its own at the top (no 需要你 group: the user, 2026-11-08). The sessions a
  // session launched are not rows (kumo, 2026-11-15): theirs, and one of them waiting on you,
  // light the launcher's.
  // A session in a channel (tree.ts member) is not a row either: theirs light the channel's.
  const hungAt = new Map([...[...p.tree.hung].flatMap(([at, ss]) => ss.map((s) => [s.id, at] as const)), ...p.tree.member]);
  const listed = new Set([...p.tree.workspaces.flatMap((w) => w.rows.flatMap((r) => (r.kind === "session" ? [r.s.id] : folderSessions(r.f).map((s) => s.id)))), ...hungAt.keys()]);
  const asked = new Set(p.confirms.flatMap((c) => (c.session && listed.has(c.session) ? [hungAt.get(c.session) ?? c.session] : [])));
  for (const [at, ss] of p.tree.hung) if (ss.some((s) => lampOf(s) === "waiting")) asked.add(at);
  const loose = p.confirms.filter((c) => !c.session || !listed.has(c.session));
  const last = p.tree.top.at(-1);
  // Open, or a guest's rows given one by one (always shown).
  const shown = (w: WsNode) => (p.expanded(w.key) || (!full && w.id === 0)) && w.rows.length > 0;
  const lastOpen = last ? shown(last) : loose.length > 0;
  // A folder, or a group's root, with many sessions: the first few and a row for the rest (tree.ts
  // foldRest), opened by hand; one open, pinned, at work or waiting on you shown wherever it is.
  // A row's lamp as its row draws it (SessionRow): a channel's is its agents', at work for it, and
  // its subagents'; the channel's own status alone is idle while they work.
  const rows = useList();
  const byId = useMemo(() => new Map((rows ?? []).map((x) => [x.id, x])), [rows]);
  const lampAt = (s: Session) =>
    channelLamp(lampOf(s), [
      ...(s.agents ?? []).flatMap((a) => {
        const m = byId.get(a.session);
        return m && worksFor(m, s.id) ? [lampOf(m)] : [];
      }),
      ...(p.tree.kids.get(s.id)?.length || p.tree.runs.get(s.id)?.length ? (["running"] as const) : []),
    ]);
  const atWork = (s: Session) => asked.has(s.id) || WORKING.has(lampAt(s));
  const stays = (s: Session) => !!s.pinned || s.id === p.selected || atWork(s);
  // A workspace or a group folded still shows those at work, waiting on you, unread, or open, flat
  // under its row (docs/workspaces.md "画法").
  const [, unreadTick] = useState(0);
  useEffect(() => onUnread(() => unreadTick((n) => n + 1)), []);
  const peeks = (s: Session) => s.id === p.selected || atWork(s) || (unreadOf(s.id) > 0 && (!isQuiet(s.id) || !!atOf(s.id)));
  // Opened a few at a time (tree.ts foldMore; the user, 2026-11-22: not all at once).
  const fold = (ss: Session[], key: string) => {
    const f = foldMore(ss, stays, p.more(key));
    return { list: f.shown, rest: f.rest, less: f.less };
  };
  const roots = (w: WsNode) => w.rows.flatMap((r) => (r.kind === "session" ? [r.s] : []));
  const tops = (w: WsNode) => w.rows.flatMap((r) => (r.kind === "folder" ? [r.f] : []));
  // The keys of what a group's or a folder's row folds: its folders and the groups drawn under it.
  const folderKeys = (fs: FolderNode[]): string[] => allFolders(fs).map((f) => f.key);
  const groupKeysOf = (w: WsNode): string[] => [w.key, ...folderKeys(tops(w))];
  const foldShape = (ss: Session[], key: string) => {
    const f = fold(ss, key);
    return `${f.list.map((s) => s.id)}${f.rest ? `+${f.rest}` : f.less ? "-" : ""}`;
  };
  // 折叠会话 in a group's or a folder's menu: what was opened of the folded sessions in it, and
  // in the folders in it, folded again; none when nothing is.
  const foldBackOf = (keys: string[]) => (keys.some((k) => p.more(k) > 0) ? () => p.foldBack(keys) : undefined);
  // 归档 drawn ARCHIVE_STEP at a time, more as asked: all of it at once (some hundreds) held the
  // page for most of a second as it opened (kumo, 2026-11-23). Folded, it starts again from the first.
  const [archShown, setArchShown] = useState(ARCHIVE_STEP);
  const archOpen = p.expanded("archive");
  useEffect(() => void (!archOpen && setArchShown(ARCHIVE_STEP)), [archOpen]);
  // My favorites (favorites.ts): those listed, not archived, in my order; none, no block.
  const favIds = useFavorites();
  const everyone = useList();
  const favs = favIds.flatMap((id) => {
    const s = everyone?.find((x) => x.id === id);
    return s && !s.archived && !s.subagent ? [s] : [];
  });
  // In the desktop app, every Iridium's favorites in one order (crossfav.ts): this one's told to
  // the app, the others' drawn among them, each with its Iridium's face after its name.
  useTellFavs(favs);
  const cross = useCross();
  useEffect(() => void (cross && tellSide(width)), [width, !!cross]); // eslint-disable-line react-hooks/exhaustive-deps
  // Dragged by the app's own line while beside another page (its own line hidden then).
  useEffect(() => {
    const h = (e: Event) => {
      const v = clampWidth((e as CustomEvent<number>).detail);
      setWidth(v);
      keep(WIDTH_KEY, String(v));
    };
    window.addEventListener("ir-side-width", h);
    return () => window.removeEventListener("ir-side-width", h);
  }, []);
  type Fav = { key: string; s: Session; item?: never; srv?: never } | { key: string; s?: never; item: FavItem; srv: FavServer };
  const mixed: Fav[] | null = cross
    ? (() => {
        const own = new Map(favs.map((s) => [favKey(cross.self, s.id), s]));
        const others = new Map(Object.entries(cross.items).flatMap(([server, items]) => (server === cross.self || !cross.servers[server] ? [] : items.map((it) => [favKey(server, it.id), { item: it, srv: cross.servers[server]! }] as const))));
        const out: Fav[] = [];
        for (const k of cross.order) {
          const s = own.get(k);
          if (s) (out.push({ key: k, s }), own.delete(k));
          else if (others.has(k)) out.push({ key: k, ...others.get(k)! });
        }
        for (const [k, s] of own) out.push({ key: k, s });
        return out;
      })()
    : null;
  // A row dropped among them (one of them, or one of this Iridium's from anywhere): the order told
  // to the app, which has each Iridium put its own so; one not favoured yet is, here.
  const placeCross = useCallback(
    (dragged: string, target: string, edge: Edge) => {
      if (!cross || !mixed) return;
      const dk = dragged.includes("#") ? dragged : favKey(cross.self, dragged);
      if (!dragged.includes("#") && !isFavorite(dragged)) setFavorite(dragged, true);
      crossOrder(favoriteAt(mixed.map((f) => f.key), dk, target, edge));
    },
    [cross, mixed],
  );
  // The list's bottom switch (docs/workspaces.md "底部"): 工作区, 收件箱, 收藏, kept on this device.
  const keptView = useSideView();
  const setView = setSideView;
  // On a phone no 收藏 of its own: my favorites a block over the workspaces, as before (otae-c,
  // 2026-12-07).
  const view = p.phone && keptView === "fav" ? "ws" : keptView;
  const favOpen = p.expanded(FAV);
  const favBlock = !!p.phone && favs.length > 0;
  // 收件箱: what waits on me (the needs, and rows waiting with none of them), the rows whose
  // unread answers me (unread.ts answersMe) not at work again, and those at work; newest first.
  const rowsAll = p.tree.workspaces.flatMap((w) => w.rows.flatMap((r) => (r.kind === "session" ? [r.s] : folderSessions(r.f))));
  const needAt = new Set(p.confirms.flatMap((c) => (c.session ? [hungAt.get(c.session) ?? c.session] : [])));
  const recent = (a: Session, b: Session) => b.updatedAt - a.updatedAt;
  const waits = rowsAll.filter((s) => !needAt.has(s.id) && (asked.has(s.id) || lampAt(s) === "waiting")).sort(recent);
  // One opened from it stays while it is open, read or not (otae-c, 2026-12-07: gone at the press
  // was wrong); another opened, or the view left, it goes.
  const doneHeld = useRef(new Set<string>());
  const done = rowsAll.filter((s) => !atWork(s) && (answersMe(s.id) || (s.id === p.selected && doneHeld.current.has(s.id)))).sort(recent);
  doneHeld.current = new Set(view === "inbox" ? done.map((s) => s.id) : []);
  const unreadDone = done.filter((s) => answersMe(s.id));
  const going = rowsAll.filter((s) => !asked.has(s.id) && BUSY.has(lampAt(s))).sort(recent);
  const inboxN = p.confirms.length + waits.length + unreadDone.length;
  useEffect(() => setInboxCount(inboxN), [inboxN]);
  // 收藏's badge: what is unread in them, a quiet one's only where it names me.
  const loud = (id: string) => (!isQuiet(id) || atOf(id) ? unreadOf(id) : 0);
  const favN = favs.reduce((n, s) => n + loud(s.id), 0) + (mixed ?? []).reduce((n, f) => n + (f.item?.unread ?? 0), 0);
  const shape = [view, favBlock ? `${favOpen}:${favOpen ? favs.map((s) => s.id).join(",") : ""}` : "", view === "fav" ? (mixed?.map((f) => f.key) ?? favs.map((s) => s.id)).join(",") : "", view === "inbox" ? [p.confirms.map((c) => c.id), [...waits, ...done, ...going].map((s) => s.id)].join("/") : "", loose.map((c) => c.id).join(","), ...p.tree.workspaces.map((w) => `${w.key}:${p.expanded(w.key)}:${foldShape(roots(w), w.key)}:${allFolders(tops(w)).map((f) => `${f.key}${p.expanded(f.key)}${foldShape(f.sessions, f.key)}`).join(",")}`), archOpen, p.tree.archived.length, archShown].join("|");
  useMoves(list, true)(shape);
  // Dragged to a new place (reorder.ts): the sessions beside each other, by the key of their
  // group's root or folder, and the groups, as last drawn. The page shows the new order at once.
  const lanes = useRef(new Map<string, Session[]>());
  lanes.current = new Map(p.tree.workspaces.flatMap((w) => [[w.key, roots(w)] as const, ...allFolders(tops(w)).map((f) => [f.key, f.sessions] as const)]));
  // A folder's siblings: those of its group's root, or of the folder it is in, by that one's key.
  const folderLanes = useRef(new Map<string, FolderNode[]>());
  folderLanes.current = new Map(p.tree.workspaces.flatMap((w) => [[w.key, tops(w)] as const, ...allFolders(tops(w)).map((f) => [f.key, f.children] as const)]));
  // The groups' rows, all machines', as listed (未归类 not among them).
  const groupKeys = useRef<string[]>([]);
  groupKeys.current = p.tree.workspaces.flatMap((w) => (w.id !== 0 ? [w.key] : []));
  const place = useCallback((id: string, target: Session, edge: Edge, lane: string) => {
    const sibs = lanes.current.get(lane) ?? [];
    const s = sibs.find((x) => x.id === id);
    if (!s) return;
    const at = placeSession(sibs, s, target, edge);
    void patchSessions(id, { order: at.order }).catch((e: unknown) => toast(t("err.action"), { error: true, description: errText(e) }));
  }, []);
  // Among my favorites: one of them moved, or one from anywhere put there.
  const placeFav = useCallback((id: string, target: Session, edge: Edge) => placeFavorite(id, target.id, edge), []);
  // A folder put (dragged, pinned): shown so at once, then told the server.
  const putFolder = useCallback((path: string, at: (was: Places) => { order?: number; pinned?: boolean }) => {
    const was = getCarried<Guilds>("guilds") ?? NO_GUILDS;
    const put = at(placesOf(was));
    const shown = withMark(was, path, put);
    setCarried("guilds", shown);
    void api.markFolder(path, put).catch((e: unknown) => {
      if (getCarried("guilds") === shown) setCarried("guilds", was);
      toast(t("err.action"), { error: true, description: errText(e) });
    });
  }, []);
  const placeFolderAt = useCallback((path: string, target: FolderNode, edge: Edge, lane: string) => {
    const sibs = folderLanes.current.get(lane) ?? [];
    const f = sibs.find((x) => x.path === path);
    if (f) putFolder(path, () => placeFolder(sibs, f, target, edge));
  }, [putFolder]);
  // A group's row moved, by its key.
  const placeGroup = useCallback((key: string, target: string, edge: Edge) => {
    const was = getCarried<Guilds>("guilds") ?? NO_GUILDS;
    // Its place among the groups (未归类, w0, is always last).
    const keys = placeGroupKey(placesOf(was).groups, groupKeys.current, key, target, edge).filter((k) => k !== "w0");
    const shown = withGroupOrder(was, keys);
    setCarried("guilds", shown);
    void api.patchGuild(Number(key.slice(1)), { position: keys.indexOf(key) }).catch((e: unknown) => {
      if (getCarried("guilds") === shown) setCarried("guilds", was);
      toast(t("err.action"), { error: true, description: errText(e) });
    });
  }, []);
  const scrolled = useRef(0);
  useLayoutEffect(() => void (!p.searching && list.current && (list.current.scrollTop = scrolled.current)), [p.searching]);
  // A place pressed elsewhere (a card in a chat, places.ts): its group opened and scrolled to, its
  // folder too, nothing selected; one no group listed holds, the "+" opened there.
  const now = useRef({ tree: p.tree, expanded: p.expanded, toggle: p.toggle, reveal: p.reveal });
  now.current = { tree: p.tree, expanded: p.expanded, toggle: p.toggle, reveal: p.reveal };
  useEffect(
    () =>
      onOpenPlace((at: Place) => {
        const { tree, expanded, toggle, reveal } = now.current;
        const path = at.machine ? `${at.machine}:${at.path}` : at.path;
        const w = groupHolding(tree.workspaces, path);
        // On a phone the sheet comes out first: the "+" is on it.
        if (!w) return reveal?.(), createAt(at);
        // A folder in another one: those it is in opened too.
        const fs = foldersHolding(w, path);
        const f = fs.at(-1);
        if (!expanded(w.key)) toggle(w.key);
        for (const x of fs) if (!expanded(x.key)) toggle(x.key);
        reveal?.();
        requestAnimationFrame(() => list.current?.querySelector(`[data-flip="${CSS.escape(f ? `f:${f.key}` : `w:${w.key}`)}"]`)?.scrollIntoView({ block: "nearest", behavior: "smooth" }));
      }),
    [],
  );
  // The open session's row in sight as it is opened, or first listed (one just started, say): its
  // group and folders opened, the list scrolled to it. A session in a group far down was opened
  // and nowhere to be seen (kumo, 2026-11-23). A row already in sight stays where it is.
  const selListed = listed.has(p.selected) && !hungAt.has(p.selected);
  // Opened from my favorites (in sight there): its row there in sight, its group left as it is.
  const selFav = (view === "fav" || (favBlock && favOpen)) && favs.some((s) => s.id === p.selected);
  // Any of its rows in sight (a favorite has two: in my favorites and in its group), none moves:
  // its group's row pressed, the list went up to the favorite's (kumo, 2026-12-02).
  const toRow = (key: string) =>
    requestAnimationFrame(() => {
      const el = list.current;
      if (!el) return;
      const box = el.getBoundingClientRect();
      const rows = [`s:${p.selected}`, `fav:${p.selected}`, `in:${p.selected}`].map((k) => el.querySelector<HTMLElement>(`[data-flip="${CSS.escape(k)}"]`));
      if (rows.some((r) => r && r.offsetParent !== null && (({ top, bottom }) => top >= box.top && bottom <= box.bottom)(r.getBoundingClientRect()))) return;
      el.querySelector(`[data-flip="${CSS.escape(key)}"]`)?.scrollIntoView({ block: "nearest", behavior: "smooth" });
    });
  useEffect(() => {
    if (!selListed || p.searching) return;
    if (selFav) return void toRow(`fav:${p.selected}`);
    // In 收件箱 or 收藏, the workspaces stay as they are.
    if (view !== "ws") return;
    const { tree, expanded, toggle } = now.current;
    const w = tree.workspaces.find((x) => x.rows.some((r) => (r.kind === "session" ? r.s.id === p.selected : folderSessions(r.f).some((s) => s.id === p.selected))));
    if (!w) return;
    if (!expanded(w.key)) toggle(w.key);
    const fs = allFolders(w.rows.flatMap((r) => (r.kind === "folder" ? [r.f] : []))).filter((f) => folderSessions(f).some((s) => s.id === p.selected));
    for (const f of fs) if (!expanded(f.key)) toggle(f.key);
    // One just made from a row here: the list stays (chat/channel/adding.ts).
    if (listKept(p.selected)) return;
    toRow(`s:${p.selected}`);
  }, [p.selected, selListed, p.searching, view]);
  // A session's row (its subagents have none: kumo, 2026-11-15). The sessions it started (ir new)
  // are not rows (kumo, 2026-11-15), nor the agents of its channel: those in its members key.
  // shown: its machine is said by the group above it (no cloud on its logo, no face after its name).
  // lane: the rows it may be dragged among (reorder.ts), none out of its place.
  // deep: what its second line starts with, if not its folder under where it is listed (a folded
  // workspace's: its group's name first).
  const row = (s: Session, depth: number, shown = false, flip = `s:${s.id}`, lane?: string, deep = p.tree.deep.get(s.id)) => (
    <Fragment key={flip}>
      <SessionRow
        s={s}
        where={p.tree.where.get(s.id)}
        deep={deep}
        depth={depth}
        flip={flip}
        selected={p.selected === s.id}
        onSelect={p.onSelect}
        chatCode={p.chatCode}
        kidsAt={!!p.tree.kids.get(s.id)?.length || !!p.tree.runs.get(s.id)?.length}
        asked={asked.has(s.id)}
        machineShown={shown}
        lane={lane}
        place={place}
      />
    </Fragment>
  );
  // My favorites' rows: in 收藏, or on a phone in their block over the workspaces.
  const favRows = (
    <>
      {mixed &&
              mixed.map((f) =>
                f.s ? (
                  <SessionRow
                    key={`fav:${f.s.id}`}
                    s={f.s}
                    depth={0}
                    flip={`fav:${f.s.id}`}
                    selected={p.selected === f.s.id}
                    onSelect={p.onSelect}
                    chatCode={p.chatCode}
                    kidsAt={!!p.tree.kids.get(f.s.id)?.length || !!p.tree.runs.get(f.s.id)?.length}
                    asked={asked.has(f.s.id)}
                    lane={FAV}
                    anyLane
                    place={(id, target, edge) => placeCross(id, favKey(cross!.self, target.id), edge)}
                  />
                ) : (
                  <CrossRow key={`fav:${f.key}`} k={f.key} item={f.item} srv={f.srv} place={placeCross} />
                ),
              )}
            {!mixed &&
              favs.map((s) => (
                <SessionRow
                  key={`fav:${s.id}`}
                  s={s}
                  depth={0}
                  flip={`fav:${s.id}`}
                  selected={p.selected === s.id}
                  onSelect={p.onSelect}
                  chatCode={p.chatCode}
                  kidsAt={!!p.tree.kids.get(s.id)?.length || !!p.tree.runs.get(s.id)?.length}
                  asked={asked.has(s.id)}
                  lane={FAV}
                  anyLane
                  place={placeFav}
                />
              ))}
    </>
  );
  // A row of 收件箱: where it is listed first on its second line (tree.ts listedAt).
  const inboxRow = (s: Session) => row(s, 0, false, `in:${s.id}`, undefined, listedAt(p.tree, s));
  // Those hung under sessions, all of them: what archiving those archives too (the server's
  // cascade, SessionPatch.archived).
  const hungOf = (ss: Session[]) => ss.flatMap((s) => p.tree.hung.get(s.id) ?? []);
  // The sessions of a folder or a group's root, those folded under one row: "还有 N 个" opens
  // FOLD_STEP more a press, "收起" at its right once some are open; all open, "收起" in its place.
  const folded = (ss: Session[], key: string, depth: number, draw: (s: Session) => ReactNode) => {
    const f = fold(ss, key);
    return (
      <>
        {f.list.map(draw)}
        {(f.rest > 0 || f.less) && (
          <Row
            key={`more:${key}`}
            depth={depth}
            flip={`more:${key}`}
            expanded={!f.rest}
            onClick={() => (f.rest ? p.showMore(key) : p.foldBack([key]))}
            icon={<Ellipsis size={15} className="text-ink-3" />}
            label={<span className="text-ink-3">{f.rest ? t("nav.more", { n: f.rest }) : t("nav.less")}</span>}
            // Opened some, more still under it: 收起 at its right too (kumo, 2026-12-03).
            end={
              f.rest > 0 && p.more(key) > 0 ? (
                <button type="button" onClick={(e) => (e.stopPropagation(), p.foldBack([key]))} onKeyDown={(e) => e.stopPropagation()} className="g-press -mr-1 cursor-pointer rounded-md px-1.5 py-0.5 text-xs text-ink-3 hover:text-ink">
                  {t("nav.less")}
                </button>
              ) : undefined
            }
          />
        )}
      </>
    );
  };

  // At a machine no longer paired: no "+" (nowhere to open it).
  const gone = (path: string) => !!machineOf(path) && !machines.some((m) => m.id === machineOf(path));
  // A group's row and what is in it: every group at the top (kumo, 2026-12-01: none in another).
  const groupBody = (w: WsNode) => {
    const open = p.expanded(w.key);
    // A guest's rows stay where they are (no lane to be dragged in).
    const laneOf = (key: string) => (full ? key : undefined);
    // Its rows under its folder at the far left.
    const base = 0;
    // A group (分组) of the workspace and its channels, 16px in, its channels further in
    // (docs/workspaces.md "画法"), above the channels right in the workspace.
    const folderEl = (f: FolderNode, lane: string): ReactNode => {
      const fOpen = p.expanded(f.key);
      return (
        <div key={f.key} role="group">
          <FolderRow
            f={f}
            depth={GROUP_IN}
            label={<span className={jeb(f.name)}>{f.name}</span>}
            hung={hungOf(folderSessions(f))}
            open={fOpen}
            // Folding a group folds any expanded sessions inside it too (otae-c, 2026-11-27).
            onToggle={() => (fOpen && p.foldBack([f.key]), p.toggle(f.key))}
            foldBack={foldBackOf([f.key])}
            lane={lane}
            place={placeFolderAt}
            // As a workspace's: the "+" that opens a channel in the group (the user, 2026-11-06).
            plus={makes(w) && !f.gone && !gone(f.path) && p.wsPlus(
              { ...w, key: f.key, root: f.path },
              <button type="button" onClick={(e) => e.stopPropagation()} aria-label={t("nav.newHere", { ws: f.name })} className={plusKey(fOpen)}>
                <Plus size={15} />
              </button>,
              plusOpen === f.key,
              (o) => setPlusOpen(o ? f.key : null),
            )}
          />
          {fOpen ? folded(f.sessions, f.key, 2 * GROUP_IN, (s) => row(s, 2 * GROUP_IN, !!w.machine, undefined, laneOf(f.key))) : f.sessions.filter(peeks).map((s) => row(s, 2 * GROUP_IN, !!w.machine))}
        </div>
      );
    };
    const wKeys = groupKeysOf(w);
    return (
      <>
        <WsRow
          flip={`w:${w.key}`}
          machine={machines.find((m) => m.id === w.machine)}
          remote={!!w.machine}
          only={!!w.only}
          id={w.id}
          name={w.name}
          sessions={w.rows.flatMap((r) => (r.kind === "session" ? [r.s] : folderSessions(r.f)))}
          hung={hungOf(w.rows.flatMap((r) => (r.kind === "session" ? [r.s] : folderSessions(r.f))))}
          root={w.root}
          open={open}
          onToggle={() => (open && p.foldBack(wKeys), p.toggle(w.key))}
          foldBack={foldBackOf(wKeys)}
          gone={w.gone}
          addGroup={full && w.id !== 0 && !w.only && !w.gone && !gone(w.root) ? () => setPlusOpen(w.key) : undefined}
          wkey={w.key}
          place={placeGroup}
          // Not its count: the "+" that opens a session here, at the row's end (the user,
          // 2026-11-06), seen while the group is open or the row hovered (plusKey).
          end={
            w.id !== 0 &&
            !w.gone &&
            !gone(w.root) && (
              <>
                {/* Who is in the group's voice; the way in is its menu. */}
                <VoiceMark guild={w.id} />
                {makes(w) && p.wsPlus(
                  w,
                  <button type="button" onClick={(e) => e.stopPropagation()} aria-label={t("nav.newHere", { ws: w.name })} className={plusKey(open)}>
                    <Plus size={15} />
                  </button>,
                  plusOpen === w.key,
                  (o) => setPlusOpen(o ? w.key : null),
                )}
              </>
            )
          }
        />
        {!open &&
          w.rows.flatMap((r) => {
            if (r.kind === "session") return peeks(r.s) ? [row(r.s, base, !!w.machine)] : [];
            const d = (s: Session) => [r.f.name, p.tree.deep.get(s.id)].filter(Boolean).join("/");
            return r.f.sessions.filter(peeks).map((s) => row(s, base, !!w.machine, undefined, undefined, d(s)));
          })}
        {/* Its groups, then the channels right in it (otae-c, 2026-12-07). */}
        {open && w.rows.flatMap((r) => (r.kind === "folder" ? [folderEl(r.f, w.key)] : []))}
        {open && folded(roots(w), w.key, base, (s) => row(s, base, !!w.machine, undefined, laneOf(w.key)))}
      </>
    );
  };
  const group = (w: WsNode, i: number, ws: WsNode[]) => {
    // A gap after what is open above; folded groups one under another stay close (the user,
    // 2026-11-08).
    const prev = ws[i - 1];
    const apart = prev ? shown(prev) : favBlock ? favOpen : loose.length > 0;
    return (
      <div key={w.key} className={apart ? "mt-4" : "mt-1"} role="group">
        {/* A guest's channels given one by one: rows alone, no group's (tree.ts guestTree). */}
        {!full && w.id === 0 ? roots(w).map((s) => row(s, 0)) : groupBody(w)}
      </div>
    );
  };


  // On a phone no head of its own: its keys stand by the sheet's tabs (app.tsx, pager.tsx).
  const head = !p.phone && (
    <div data-app-drag className="flex h-12 shrink-0 items-center gap-0.5 px-2">
      {/* The name at the left, the keys at the right (the user, 2026-11-06); no switch of machines
          (the user, 2026-11-10: a group at another is listed as a session is opened there). */}
      <div className="flex min-w-0 flex-1 items-center gap-2 pl-2">
        {p.onShut ? <SideKey label={t("nav.shut")} onClick={p.onShut} /> : <IrMark size={18} className="text-ink" />}
        {/* In the app, the name this Iridium goes by there, pressed to change (appkey.tsx). */}
        <AppName />
        {/* The link's dot and latency, by the name (the user, 2026-11-08). */}
        <LinkDot className="shrink-0" />
      </div>
      <HeadKeys {...p} />
    </div>
  );

  const searchShown = useGoing(p.searching) || p.searching;
  const aside = (
    <aside className={cn("relative flex h-full flex-col select-none [-webkit-touch-callout:none]", p.phone ? "w-full" : "shrink-0 bg-rail [--row-bg:var(--rail)]")} style={p.phone ? undefined : { width }}>
      {!p.phone && <Divider width={width} setWidth={setWidth} />}
      {head}
      {/* While searching, the jump box in the tree's place; the tree stays mounted, hidden, and
          comes back scrolled as it was. Put away, the box fades out over the tree come back, where
          it stood (its words and hits as they were), and comes back from where its fading is if
          opened again meanwhile (SearchBox). */}
      {searchShown && <SearchBox open={p.searching}>{p.search}</SearchBox>}
      <div ref={list} {...listDrop()} hidden={p.searching} onScroll={(e) => void (scrolled.current = e.currentTarget.scrollTop)} className="relative min-h-0 flex-1 no-bar overflow-y-auto px-2 pb-3" role="tree" aria-label={t("nav.sessions")}>
        <DropLine list={list} />
        {view === "ws" && (
          <>
        {/* 需要你's confirmations, first of all (kumo, 2026-12-05: over the favourites, not under
            them): lined up with the groups' folders, apart from the list as a group is. */}
        {loose.length > 0 && (
          <div className="mt-1" role="group">
            {loose.map((c) => (
              <Row
                key={`c:${c.id}`}
                depth={0}
                head
                flip={`c:${c.id}`}
                onClick={() => p.onConfirm(c)}
                icon={<ConfirmIcon c={c} size={15} className="text-need" />}
                label={
                  <>
                    {confirmTitle(c)}
                    {confirmName(c) && <span className="ml-1.5 text-ink-3">{confirmName(c)}</span>}
                  </>
                }
                end={<Lamp status="waiting" />}
                aria={`${confirmTitle(c)} ${confirmName(c) ?? ""}, ${t("status.needs")}`}
              />
            ))}
          </div>
        )}
        {favBlock && (
          <div className={loose.length > 0 ? "mt-4" : "mt-1"} role="group">
            <FavHead first={favs[0]!.id} open={favOpen} onToggle={() => p.toggle(FAV)} />
            {favOpen && favRows}
          </div>
        )}
        {p.tree.top.map(group)}
        {p.tree.archived.length > 0 && (
          <div className={lastOpen ? "mt-4" : "mt-1"} role="group">
            <Row depth={0} flip="archive" head expanded={p.expanded("archive")} onClick={() => p.toggle("archive")} icon={<TrashLid open={p.expanded("archive")} />} label={<span className="text-ink-2">{t("nav.archive")}</span>} end={<Count n={p.tree.archived.length} faint />} />
            {archOpen && p.tree.archived.slice(0, archShown).map((s) => row(s, 0))}
            {archOpen && p.tree.archived.length > archShown && (
              <Row
                key="more:archive"
                depth={0}
                flip="more:archive"
                onClick={() => setArchShown((n) => n + ARCHIVE_STEP)}
                icon={<Ellipsis size={15} className="text-ink-3" />}
                label={<span className="text-ink-3">{t("nav.more", { n: p.tree.archived.length - archShown })}</span>}
              />
            )}
          </div>
        )}
            {!p.tree.top.length && !loose.length && <Empty />}
          </>
        )}
        {/* 收件箱 (docs/workspaces.md "底部"): 需要你, 已完成, 运行中; each row's second line starts
            with where it is listed. */}
        {view === "inbox" && (
          <div className="mt-1" role="group">
            <Row
              depth={0}
              flip="inbox"
              head
              icon={<Inbox size={15} className="text-ink-2" />}
              label={t("nav.inbox")}
              end={
                <>
                  {inboxN > 0 && <Count n={inboxN} />}
                  {unreadDone.length > 0 && (
                    <Tip label={t("inbox.read")}>
                      <button type="button" aria-label={t("inbox.read")} onClick={() => void Promise.all(unreadDone.map((s) => markRead(s.id))).catch((e: unknown) => toast(t("err.action"), { error: true, description: errText(e) }))} className="g-press -mr-1 ml-1.5 grid size-6 place-items-center rounded-md text-ink-3 hover:text-ink">
                        <CheckCheck size={15} />
                      </button>
                    </Tip>
                  )}
                </>
              }
            />
            {p.confirms.length + waits.length > 0 && <InboxPart tone="bg-need" label={t("inbox.needs")} />}
            {p.confirms.map((c) => {
              // Opened where it is listed: the channel its agent works in (tree.ts member), the
              // launcher it hangs under; one listed nowhere, as the workspace view's (onConfirm).
              const row = c.session && listed.has(c.session) ? (hungAt.get(c.session) ?? c.session) : undefined;
              const at = c.session ? byId.get(row ?? c.session) : undefined;
              const sub = [at && titleOf(at), confirmName(c)].filter(Boolean).join("  ");
              return (
                <Row
                  key={`in:c:${c.id}`}
                  depth={0}
                  face
                  flip={`in:c:${c.id}`}
                  selected={!!row && p.selected === row}
                  onClick={() => (row ? p.onSelect(row) : p.onConfirm(c))}
                  icon={
                    <span className="grid size-9 place-items-center rounded-full bg-[color-mix(in_oklch,var(--need)_14%,transparent)] text-need">
                      <ConfirmIcon c={c} size={17} />
                    </span>
                  }
                  label={<span className="truncate">{confirmTitle(c)}</span>}
                  sub={sub || undefined}
                  end={<Lamp status="waiting" />}
                  aria={`${confirmTitle(c)} ${sub}, ${t("status.needs")}`}
                />
              );
            })}
            {waits.map((s) => inboxRow(s))}
            {done.length > 0 && <InboxPart tone="bg-ink-4" label={t("inbox.done")} note={t("inbox.doneNote")} />}
            {done.map((s) => inboxRow(s))}
            {going.length > 0 && <InboxPart tone="bg-run" label={t("inbox.running")} />}
            {going.map((s) => inboxRow(s))}
            {!inboxN && !going.length && <p className="px-2 py-6 text-center text-sm text-ink-4">{t("inbox.empty")}</p>}
          </div>
        )}
        {/* 收藏 (favorites.ts): mine, in my order; a row dragged onto its head goes first. In the
            desktop app every Iridium's, in one order (crossfav.ts). */}
        {view === "fav" && (
          <div className="mt-1" role="group">
            <FavHead first={favs[0]?.id ?? ""} />
            {favRows}
            {!(mixed ?? favs).length && <p className="px-2 py-6 text-center text-sm text-ink-4">{t("fav.empty")}</p>}
          </div>
        )}
      </div>
      {/* A phone's: 收件箱 by a key on its sheet's head and a chat's bar (InboxKey), no switch
          (otae-c, 2026-12-07). */}
      {!p.phone && <ViewSwitch view={view} set={setView} inbox={inboxN} fav={favN} />}
      {!p.noFoot && <Foot me={p.me} />}
    </aside>
  );
  if (p.phone) return aside;
  // Shut or opened at once, no slide (kumo, 2026-11-26: two [Ir] Iridium side by side as it slid,
  // the rows cut in half); the box kept, the list in it keeping its own width.
  return (
    <div
      data-ir-side=""
      inert={p.shut || undefined}
      className={cn("relative h-full shrink-0", p.shut && "overflow-hidden")}
      style={{ width: p.shut ? 0 : width }}
    >
      {aside}
    </div>
  );
}

/** [Ir], pressed to shut the sidebar (its head) or open it again (the main pane's top bar). */
export function SideKey({ label, onClick, className }: { label: string; onClick?: () => void; className?: string }) {
  return (
    <Tip label={label} side="bottom">
      <button type="button" aria-label={label} onClick={onClick} className={cn("g-press -m-2 grid shrink-0 place-items-center rounded-md p-2 hover:g-picked", className)}>
        <IrMark size={18} className="text-ink" />
      </button>
    </Tip>
  );
}

/** on, and for a fade after it is off: what goes stays as long as it fades. */
function useGoing(on: boolean): boolean {
  const [was, setWas] = useState(on);
  const [going, setGoing] = useState(false);
  // Told in the draw it changes in (not an effect after): what goes is never taken out a frame.
  if (was !== on) (setWas(on), setGoing(!on));
  useEffect(() => {
    if (!going) return;
    const t = setTimeout(() => setGoing(false), motion.fade());
    return () => clearTimeout(t);
  }, [going]);
  return going && !on;
}

/** The jump box where the tree is; put away (open false), over the tree, at the place it stood,
 *  on the list's ground, fading out (opacity alone, of a box the list's size), not to be pressed
 *  nor typed in. */
function SearchBox({ open, children }: { open: boolean; children: ReactNode }) {
  const box = useRef<HTMLDivElement>(null);
  const top = useRef(0);
  useLayoutEffect(() => void (open && box.current && (top.current = box.current.offsetTop)));
  return (
    <div
      ref={box}
      inert={!open || undefined}
      className={cn("flex min-h-0 flex-col transition-opacity duration-(--fade) ease-(--ease-out)", open ? "flex-1" : "pointer-events-none absolute inset-x-0 bottom-0 z-10 opacity-0")}
      style={open ? undefined : { top: top.current, background: "var(--row-bg, var(--paper))" }}
    >
      {children}
    </div>
  );
}

/** The search (jump.tsx; ⌘K / Ctrl+K) and the file browser, at the right of the list's head; on
 *  a phone, of the sheet's (app.tsx), the settings and the usage at its left. */
export function HeadKeys(p: Pick<Props, "filesKey" | "searching" | "onSearch" | "panelsCode">) {
  return (
    <span className="flex shrink-0 items-center gap-0.5">
      {/* data-search-key: a press on it is not one outside the search, which would close it first. */}
      <IconKey label={`${t("nav.search")} ${t("nav.searchKey")}`} aria-label={t("nav.search")} aria-pressed={p.searching} data-search-key="" onPointerEnter={p.panelsCode} onClick={p.onSearch} className={cn("text-ink-3", p.searching && "g-picked text-ink")}>
        <Search size={17} />
      </IconKey>
      {p.filesKey}
    </span>
  );
}

/** Me, the key to the 终端 panel (me.tsx MeKey), right on the sidebar's ground at its foot: no card
 *  around it (the user, 2026-11-06); 更新 beside it once a newer release is out. Not on a phone with a
 *  chat open: there the panel comes by a swipe up from the left quarter or the chat bar's ⋯ (app.tsx). */
function Foot(p: Pick<Props, "me">) {
  return (
    <div className="flex h-14 shrink-0 items-center justify-between gap-2 px-2 pointer-coarse:h-16">
      <div className="flex min-w-0 flex-1">{p.me}</div>
      {/* The voice this page is in, beside me; nothing while in none (the user, 2026-11-12). */}
      <VoiceDock />
      <UpdateKey />
    </div>
  );
}

/** 更新 by the me key (updatekey.tsx), loaded only once a newer release is found. */
const UpdateKeyPart = lazy(() => import("./updatekey").then((m) => ({ default: m.UpdateKey })));
function UpdateKey() {
  const u = useUpdate().data;
  const me = useMe().data;
  if (!u?.available || !manages(me)) return null;
  return (
    <Suspense>
      <UpdateKeyPart />
    </Suspense>
  );
}

/** The switch at the list's foot (docs/workspaces.md "底部"): 工作区 | 收件箱 | 收藏, the inbox's
 *  count amber (what waits on me and what answers me), the favorites' red (what is unread there). */
function ViewSwitch({ view, set, inbox, fav }: { view: View; set: (v: View) => void; inbox: number; fav: number }) {
  const keys = [
    { v: "ws", Icon: Layers, label: t("nav.workspaces"), n: 0, tone: "" },
    { v: "inbox", Icon: Inbox, label: t("nav.inbox"), n: inbox, tone: "bg-need" },
    { v: "fav", Icon: Bookmark, label: t("nav.favorites"), n: fav, tone: "bg-err" },
  ] as const;
  return (
    <div role="tablist" aria-label={t("nav.views")} className="mx-2 mt-1 flex shrink-0 gap-0.5 rounded-lg p-0.5 shadow-[inset_0_0_0_1px_var(--edge)]">
      {keys.map(({ v, Icon, label, n, tone }) => (
        <button
          key={v}
          type="button"
          role="tab"
          aria-selected={view === v}
          aria-label={n ? `${label}, ${badge(n)}` : label}
          onClick={() => set(v)}
          className={cn("g-press flex h-7 min-w-0 flex-1 cursor-pointer items-center justify-center gap-1 rounded-md px-1 text-xs transition-colors duration-(--dur-1) pointer-coarse:h-10 pointer-coarse:text-sm", view === v ? "g-picked text-ink" : "text-ink-3 hover:text-ink")}
        >
          <Icon size={14} className="shrink-0" />
          <span className="truncate">{label}</span>
          {n > 0 && (
            <span className={cn("grid h-4 min-w-4 shrink-0 place-items-center rounded-full px-1 text-[length:calc(10px*var(--s))] leading-none font-semibold tabular-nums", tone)} style={{ color: "rgb(255 255 255 / 0.92)" }}>
              {badge(n)}
            </span>
          )}
        </button>
      ))}
    </div>
  );
}

/** 收件箱's key, a phone's (its sheet's head, a chat's bar): its count amber at its top right;
 *  pressed, 收件箱 shown, again the workspaces (open: given, it opens the sheet at 收件箱 too). */
export function InboxKey({ open, className }: { open?: () => void; className?: string }) {
  const view = useSideView();
  const n = useInboxCount();
  const on = view === "inbox" && !open;
  return (
    <IconKey label={n ? `${t("nav.inbox")}, ${badge(n)}` : t("nav.inbox")} aria-pressed={open ? undefined : on} onClick={() => (open ? (setSideView("inbox"), open()) : setSideView(on ? "ws" : "inbox"))} className={cn("relative text-ink-3", on && "g-picked text-ink", className)}>
      <Inbox size={17} />
      {n > 0 && (
        <span className="g-pop absolute top-0.5 right-0 grid h-4 min-w-4 place-items-center rounded-full bg-need px-1 text-[length:calc(10px*var(--s))] leading-none font-semibold tabular-nums" style={{ color: "rgb(255 255 255 / 0.92)", boxShadow: "0 0 0 1.5px var(--row-bg, var(--paper))" }}>
          {badge(n)}
        </span>
      )}
    </IconKey>
  );
}

/** A part of 收件箱: its dot, its name, a note at its right. */
function InboxPart({ tone, label, note }: { tone: string; label: string; note?: string }) {
  return (
    <div className="flex items-center gap-1.5 px-2 pt-3 pb-1 text-xs text-ink-3">
      <span aria-hidden className={cn("size-1.5 shrink-0 rounded-full", tone)} />
      {label}
      {note && <span className="ml-auto truncate text-ink-4">{note}</span>}
    </div>
  );
}

function Count({ n, faint }: { n: number; faint?: boolean }) {
  return <span className={cn("text-xs tabular-nums", faint ? "text-ink-4" : "text-ink-3")}>{n}</span>;
}

/** The archive's mark: lucide's trash-2 with its lid a group of its own, lifting as the archive
 *  opens (the user, 2026-11-06). motion.css "lid". */
function TrashLid({ open }: { open: boolean }) {
  return (
    <svg width={15} height={15} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round" data-open={open || undefined} className="shrink-0 overflow-visible text-ink-3" aria-hidden>
      <g className="g-lid">
        <path d="M3 6h18" />
        <path d="M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2" />
      </g>
      <path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6" />
      <path d="M10 11v6" />
      <path d="M14 11v6" />
    </svg>
  );
}

/** Its column is every row's, a chevron in it or not, so the names line up. onClick: a key of its
 *  own (a launcher's, folding those hung under it), the row's press still the row's. */
function Chevron({ state, onClick }: { state?: "open" | "closed"; onClick?: () => void }) {
  const mark = state && <ChevronRight size={13} strokeWidth={2.25} className="transition-transform duration-(--dur-2) ease-(--ease-out)" style={{ transform: state === "open" ? "rotate(90deg)" : undefined }} />;
  if (onClick)
    return (
      <button type="button" tabIndex={-1} aria-label={state === "open" ? t("menu.fold") : t("menu.unfold")} onClick={(e) => (e.stopPropagation(), onClick())} className="grid w-4.5 shrink-0 place-items-center self-stretch rounded-sm text-ink-4 hover:text-ink-2">
        {mark}
      </button>
    );
  return (
    <span className="grid w-4.5 shrink-0 place-items-center text-ink-4" aria-hidden>
      {mark}
    </span>
  );
}

type RowProps = {
  depth: number;
  flip: string;
  chevron?: "open" | "closed";
  /** Open or not, for a row whose icon says it (a folder, the archive) and has no chevron. */
  expanded?: boolean;
  icon?: ReactNode;
  label: ReactNode;
  end?: ReactNode;
  selected?: boolean;
  onClick?: () => void;
  aria?: string;
  extra?: Record<string, unknown>;
  faded?: boolean;
  /** A second line, under the label: the row is two lines high, its icon by the first. */
  sub?: ReactNode;
  /** A workspace's own row (the user, 2026-11-06): a larger name; no chevron nor its column (the user, 2026-11-08): its folder
   *  at the far left, the rows in it one step in under it, as a tree. */
  reveal?: boolean;
  /** A group's place without its larger name: the bin of 归档, under the groups' folders. */
  head?: boolean;
  /** The row dragged now (reorder.ts): faded while it is. */
  dim?: boolean;
  /** The chevron a key of its own (→ ← on the keyboard too). */
  onChevron?: () => void;
  /** A session's row (the user, 2026-11-13): its icon a face as tall as its two lines. */
  face?: boolean;
  /** Its id as one of a list to pick from (the search's, jump.tsx), not a row of the tree. */
  option?: string;
  /** No chevron's column: a list with no folders (管理's), its face as far in from the row's
   *  edge as its keys are from the other (kumo, 2026-12-02: the row stood out left of its title). */
  bare?: boolean;
};

export function Row({ depth, flip, chevron, expanded, icon, label, end, selected, onClick, aria, extra, faded, sub, reveal, head, dim, onChevron, face, option, bare }: RowProps) {
  const two = sub !== undefined;
  const top = reveal || head;
  return (
    <div
      data-flip={flip}
      id={option}
      role={option ? "option" : "treeitem"}
      aria-selected={selected}
      aria-expanded={option ? undefined : chevron ? chevron === "open" : expanded}
      aria-label={aria}
      tabIndex={option ? -1 : 0}
      onClick={onClick}
      onKeyDown={(e) => {
        if (e.target !== e.currentTarget) return;
        if (e.key === "Enter" || e.key === " ") (e.preventDefault(), onClick?.());
        else if (onChevron && ((e.key === "ArrowRight" && chevron === "closed") || (e.key === "ArrowLeft" && chevron === "open"))) (e.preventDefault(), onChevron());
      }}
      className={cn(
        "group relative flex cursor-default rounded-md pr-2 transition-opacity duration-(--dur-2) select-none",
        // The row open: white paper lifted off the rail; under the pointer a faint wash of ink (kumo,
        // 2026-11-27, 设计's 方案一; styles.css --picked); its words as any row's (2026-11-26: no bold).
        selected ? "g-picked-row [--row-bg:var(--picked)]" : "hover:g-picked-row",
        face ? "items-center py-1.5 pointer-coarse:py-2" : two ? "items-start py-1.25 pointer-coarse:py-2" : "h-7.5 items-center pointer-coarse:h-10",
        faded && "opacity-60",
        dim && "opacity-40",
      )}
      // A group's folder under the Ir mark at the top, its name under "Iridium" (the user, 2026-11-08).
      style={{ paddingLeft: top || bare ? 8 : depth * STEP } as CSSProperties}
      {...extra}
    >
      {!top && !bare && <Chevron state={chevron} onClick={onChevron} />}
      {icon && <span className={cn("grid shrink-0 place-items-center", face ? "mr-2.5 size-9" : top ? "mr-2 w-4.5" : "mr-2 w-4", !face && two && "h-5 pointer-coarse:h-5.75")}>{icon}</span>}
      <span className="min-w-0 flex-1">
        <span className="flex min-w-0 items-center">
          <span
            className={cn(
              "min-w-0 flex-1",
              reveal ? "text-md" : "text-base pointer-coarse:text-md",
              two ? "flex items-baseline leading-5 pointer-coarse:leading-5.75" : "truncate",
              "text-ink",
            )}
          >
            {label}
          </span>
          {end && !bare && <span className="ml-2 flex shrink-0 items-center">{end}</span>}
        </span>
        {two && <span className="block truncate text-sm text-ink-3">{sub}</span>}
      </span>
      {/* 管理's rows: the keys in the middle of the row's height, at its right, not on its first
          line (kumo, 2026-12-02: pressed where they looked to be, the row was hit). */}
      {end && bare && <span className="-my-1 ml-2 flex shrink-0 items-center self-center">{end}</span>}
    </div>
  );
}

/** The line where a dragged row goes (reorder.ts): one for the list, gliding from row to row as
 *  the mouse moves, fading in where it first shows and out where it was dropped, while the rows
 *  glide to their new places (useMoves). */
function DropLine({ list }: { list: RefObject<HTMLDivElement | null> }) {
  const over = useOver();
  const [at, setAt] = useState({ x: 0, y: 0, w: 0, glide: false });
  const was = useRef<Over | null>(null);
  useLayoutEffect(() => {
    const el = over && list.current?.querySelector<HTMLElement>(`[data-place="${CSS.escape(over.line)}"]`);
    if (el) {
      const pad = parseFloat(getComputedStyle(el).paddingLeft) || 0;
      setAt({ x: el.offsetLeft + pad, y: el.offsetTop + (over.edge === "bottom" ? el.offsetHeight : 0) - 1, w: el.offsetWidth - pad, glide: was.current !== null });
    }
    was.current = over;
  }, [over, list]);
  return (
    <div
      aria-hidden
      className={cn("pointer-events-none absolute top-0 left-0 z-10 h-0.5 rounded-full bg-ink-2 duration-(--dur-2) ease-(--ease-out) motion-reduce:transition-none", at.glide ? "transition-[transform,width,opacity]" : "transition-opacity")}
      style={{ transform: `translate(${at.x}px, ${at.y}px)`, width: at.w, opacity: over ? 1 : 0 }}
    />
  );
}

/** A workspace's row, at the top; its menu (right click, long-press): its voice, its channels
 *  archived, 添加分组… (the file browser kept in its folder), rename, its path copied, its colour,
 *  移除工作区 (docs/workspaces.md "操作"). 其他 itself (id 0): its channels archived. */
function WsRow({ flip, id, name, root, sessions, hung, machine, remote, only, gone, open, onToggle, foldBack, addGroup, end, wkey, place }: { flip: string; id: number; name: string; root: string; sessions: Session[]; hung: Session[]; machine?: Machine; remote?: boolean; only?: boolean; gone?: boolean; open: boolean; onToggle: () => void; foldBack?: () => void; addGroup?: () => void; end: ReactNode; wkey: string; place: (key: string, target: string, edge: Edge) => void }) {
  // Dragged among all the workspaces' rows.
  const lane = "";
  const machines = useMachines();
  const me = useMe().data;
  // A guest: no change to the workspace or its channels (docs/api.md "身份").
  const full = manages(me);
  const real = id !== 0 && full;
  const [at, setAt] = useMenuAt();
  const [renaming, setRenaming] = useState(false);
  // Held and moved: dragged among all workspaces' rows, as with a mouse (reorder.ts touchDrag).
  const movable = real && !renaming;
  const lp = useLongPress((p) => setAt({ x: p.x, y: p.y }), { onHeldMove: movable ? (row, from, pid) => (setAt(null), touchDrag({ kind: "ws", id: wkey, lane }, row, from, pid)) : undefined });
  const anchor = usePointAnchor(at);
  const failed = (e: unknown) => toast(t("err.action"), { error: true, description: errText(e) });
  // The workspace's voice, its way in (kumo, 2026-11-16).
  const voice = useVoiceItem(id);
  // Its colour tag, its folder's mark: here only, a colour going on a folder of this machine
  // (kumo, 2026-11-26).
  const color = useFolderColors()[root];
  const tags: Tags | undefined = id > 0 && full && !remote && !gone ? { value: color, set: (c) => void api.markFolder(root, { color: c as Color }).catch(failed) } : undefined;
  // The guests given it lose it with it: said in the same line (docs/workspaces.md "移除").
  const apps = useApps().data;
  const guests = (apps?.logins ?? []).filter((l) => l.guest && l.guilds?.includes(id)).map((l) => l.name);
  const remove = { icon: <Trash2 size={15} />, label: t("ws.remove"), sure: [t("ws.removeSure", { n: sessions.length }), ...(guests.length ? [t("ws.removeGuests", { names: guests.join("、") })] : [])].join(" · "), run: () => void api.deleteGuild(id).then(() => toast(t("ws.removed")), failed) };
  // Its folder not on disk: 移除 alone (docs/workspaces.md).
  const items = gone ? (real ? [remove] : []) : [
    ...(id > 0 ? [voice] : []),
    // Those hung under its sessions go with them (the server's cascade): counted, not sent.
    ...(full && sessions.length
      ? [{ icon: <Archive size={15} />, label: t("menu.archiveHere", { n: sessions.length + hung.length }), sure: t("menu.archiveSure"), run: () => void patchSessions(sessions.map((s) => s.id), { archived: true }).then(() => toast(t("toast.archived")), failed) }]
      : []),
    // What was opened of its folded sessions, folded again (the user, 2026-11-22).
    ...(foldBack ? [{ icon: <ListCollapse size={15} />, label: t("menu.foldSessions"), run: foldBack }] : []),
    ...(addGroup && !only ? [{ icon: <Tag size={15} />, label: t("ws.addGroup"), run: addGroup }] : []),
    ...(real
      ? [
          { icon: <Pencil size={15} />, label: t("menu.rename"), run: () => setRenaming(true) },
          { icon: <Copy size={15} />, label: t("menu.copyPath"), run: () => void navigator.clipboard.writeText(shownPath(root, machines).real).then(() => toast(t("toast.copied")), failed) },
          // One item, said once more in red before it is done; no undo (docs/workspaces.md).
          remove,
        ]
      : []),
  ];
  // Dragged among the groups' rows, by its key (tree.ts WsNode.key).
  const dim = useDragged("ws", wkey);
  const dragging = movable
    ? {
        draggable: fine(),
        onDragStart: (e: React.DragEvent) => {
          e.dataTransfer.setData("text/plain", name);
          // Dropped on a chat: the group named there (chat.tsx), so a copy too.
          if (id) e.dataTransfer.setData(PLACE_DRAG, JSON.stringify({ path: root, name }));
          e.dataTransfer.effectAllowed = "copyMove";
          startDrag({ kind: "ws", id: wkey, lane }, e.currentTarget as HTMLElement);
        },
        onDragEnd: endDrag,
        ...dropTarget("ws", wkey, lane, (d, edge) => place(d.id, wkey, edge)),
      }
    : {};
  // Its "+" popover is a portal, but React events bubble through it: a press in it must not fold
  // the workspace (the user's, 2026-11-05: only you fold or unfold).
  return (
    <>
      <Row
        depth={0}
        flip={flip}
        // No chevron, on a phone either (the user, 2026-11-08): its sessions shown under it, or not.
        expanded={open}
        // Its folder at the far left, its name a size up.
        reveal
        icon={<WsMark other={id === 0} remote={!!remote} color={color} />}
        onClick={() => !renaming && onToggle()}
        label={
          renaming ? (
            <WsRename id={id} name={name} done={() => setRenaming(false)} />
          ) : (
            <span className="flex min-w-0 items-center">
              <span className={cn("truncate font-medium", jeb(name))}>{name}</span>
              {gone && <span className="ml-2 shrink-0 text-sm text-ink-4">{t("ws.gone")}</span>}
              {/* At another machine: its Bot's face after the name, its link said at the head. */}
              {machine && (
                <Tip label={machine.name} side="bottom">
                  <span className="ml-2 inline-flex shrink-0">
                    <MachineFace m={machine} size={16} className={cn(!machine.online && "opacity-50 grayscale")} />
                  </span>
                </Tip>
              )}
            </span>
          )
        }
        end={end && !renaming && <span className="flex items-center" onClick={(e) => e.stopPropagation()} onKeyDown={(e) => e.stopPropagation()}>{end}</span>}
        dim={dim}
        extra={{ ...lp, onContextMenu: (e: React.MouseEvent) => !lp.onContextMenu(e) && own(e) && (e.preventDefault(), setAt({ x: e.clientX, y: e.clientY })), onClickCapture: lp.onClickCapture, ...dragging }}
      />
      <Menu.Root open={at !== null} onOpenChange={(o) => !o && setAt(null)}>
        <MenuPortal>
          <Menu.Positioner anchor={anchor} side="bottom" align="start" sideOffset={4} collisionPadding={8} className="z-50">
            <MenuItems items={items} tags={tags} />
          </Menu.Positioner>
        </MenuPortal>
      </Menu.Root>
    </>
  );
}

/** A workspace's mark: a box (其他: a dashed circle); tagged, in its colour and faintly filled
 *  with it (docs/workspaces.md "叫法": the folder's icon is the file browser's alone). */
function WsMark({ other, remote, color }: { other?: boolean; remote: boolean; color?: Color }) {
  return <TagMark icon={other ? CircleDashed : Box} remote={remote} color={color} className="text-ink-2" />;
}

/** A mark of the list's: its icon in a colour (faintly filled) or ink; at another machine a cloud
 *  over its corner. */
function TagMark({ icon: Icon, remote, color, className }: { icon: typeof Box; remote?: boolean; color?: Color; className?: string }) {
  const mark = (
    <span className={cn("grid transition-colors duration-(--dur-2)", color ? "[&_svg]:[fill:color-mix(in_oklch,currentColor_24%,transparent)]" : (className ?? "text-ink-3"))} style={color ? { color: colorVar(color) } : undefined} aria-hidden>
      <Icon size={15} />
    </span>
  );
  if (!remote) return mark;
  return (
    <span className="relative grid">
      {mark}
      <CloudBadge label={t("nav.remoteFolder")} />
    </span>
  );
}

/** My favorites' row (favorites.ts): open or folded; a session dropped on it goes first among
 *  them; its menu (right click, long-press) its colour tag, mine alone (kumo, 2026-11-26), the
 *  bookmark tinted as a folder is. */
/** open, onToggle: folded and opened, as a block over the workspaces (a phone's); else the head of 收藏. */
function FavHead({ first, open, onToggle }: { first: string; open?: boolean; onToggle?: () => void }) {
  const color = useFavoritesColor();
  // Its name, mine alone (kumo, 2026-11-26): 改名 in its menu, in place; none given: 收藏.
  const name = useFavoritesName() ?? t("nav.favorites");
  const [renaming, setRenaming] = useState(false);
  const [at, setAt] = useMenuAt();
  const lp = useLongPress((p) => setAt({ x: p.x, y: p.y }));
  const anchor = usePointAnchor(at);
  return (
    <>
      <Row
        depth={0}
        flip="fav"
        head
        expanded={open}
        onClick={onToggle && (() => !renaming && onToggle())}
        icon={
          <span
            aria-hidden
            className={cn("grid transition-colors duration-(--dur-2)", color ? "[&_svg]:[fill:color-mix(in_oklch,currentColor_24%,transparent)]" : "text-ink-2")}
            style={color ? { color: colorVar(color) } : undefined}
          >
            <Bookmark size={15} />
          </span>
        }
        label={renaming ? <FavRename name={name} done={() => setRenaming(false)} /> : name}
        extra={{
          ...lp,
          onContextMenu: (e: React.MouseEvent) => !lp.onContextMenu(e) && own(e) && (e.preventDefault(), setAt({ x: e.clientX, y: e.clientY })),
          onClickCapture: lp.onClickCapture,
          ...dropTarget("ws", FAV, FAV_HEAD, () => {}, { kind: "s", lane: ANY, line: dropMark({ kind: "ws", id: FAV, lane: FAV_HEAD }), edge: "bottom", drop: (d) => placeFavorite(d.id, first, "top") }),
        }}
      />
      <Menu.Root open={at !== null} onOpenChange={(o) => !o && setAt(null)}>
        <MenuPortal>
          <Menu.Positioner anchor={anchor} side="bottom" align="start" sideOffset={4} collisionPadding={8} className="z-50">
            <MenuItems
              items={[
                { icon: <Pencil size={15} />, label: t("menu.rename"), run: () => setRenaming(true) },
                // Asked again in place (docs/前端设计规范.md "确认在原处").
                { icon: <BookmarkX size={15} />, label: t("menu.unfavoriteAll"), sure: t("menu.unfavoriteAllSure"), run: clearFavorites },
              ]}
              tags={{ value: color, set: setFavoritesColor }}
            />
          </Menu.Positioner>
        </MenuPortal>
      </Menu.Root>
    </>
  );
}

/** My favorites' new name, in place of its row's: Enter or leaving it names them ("" gives back
 *  收藏), Esc leaves it. */
function FavRename({ name, done }: { name: string; done: () => void }) {
  const over = useRef(false);
  const end = (value?: string) => {
    if (over.current) return;
    over.current = true;
    done();
    if (value !== undefined && value.trim() !== name) setFavoritesName(value.trim());
  };
  return (
    <input
      autoFocus
      aria-label={t("menu.rename")}
      defaultValue={name}
      maxLength={40}
      onFocus={(e) => e.currentTarget.select()}
      onClick={(e) => e.stopPropagation()}
      onPointerDown={(e) => e.stopPropagation()}
      onKeyDown={(e) => {
        e.stopPropagation();
        if (e.nativeEvent.isComposing || e.keyCode === 229) return;
        if (e.key === "Enter") end(e.currentTarget.value);
        else if (e.key === "Escape") end();
      }}
      onBlur={(e) => end(e.currentTarget.value)}
      className="no-ring h-6 w-full min-w-0 rounded-sm bg-fill px-1.5 text-md font-medium"
    />
  );
}

/** A workspace's new name, in place of its row's: Enter or leaving it renames, Esc leaves it. */
/** A group's new name in place of its row's (WsRename's way). */
function GroupRename({ path, name, done }: { path: string; name: string; done: () => void }) {
  const over = useRef(false);
  const end = async (value?: string) => {
    if (over.current) return;
    over.current = true;
    const to = value?.trim();
    done();
    if (to && to !== name) await api.renameGroup(path, to).catch((e: unknown) => toast(t("err.rename"), { error: true, description: errText(e) }));
  };
  return (
    <input
      autoFocus
      aria-label={t("menu.rename")}
      defaultValue={name}
      maxLength={80}
      onFocus={(e) => e.currentTarget.select()}
      onClick={(e) => e.stopPropagation()}
      onKeyDown={(e) => {
        e.stopPropagation();
        if (e.nativeEvent.isComposing || e.keyCode === 229) return;
        if (e.key === "Enter") void end(e.currentTarget.value);
        else if (e.key === "Escape") void end();
      }}
      onBlur={(e) => void end(e.currentTarget.value)}
      className="no-ring h-6 w-full min-w-0 rounded-sm bg-fill px-1.5 text-base"
    />
  );
}

function WsRename({ id, name, done }: { id: number; name: string; done: () => void }) {
  const over = useRef(false);
  const end = async (value?: string) => {
    if (over.current) return;
    over.current = true;
    const to = value?.trim();
    done();
    if (to && to !== name) await api.patchGuild(id, { name: to }).catch((e: unknown) => toast(t("err.rename"), { error: true, description: errText(e) }));
  };
  return (
    <input
      autoFocus
      aria-label={t("menu.rename")}
      defaultValue={name}
      maxLength={80}
      onFocus={(e) => e.currentTarget.select()}
      onClick={(e) => e.stopPropagation()}
      onKeyDown={(e) => {
        e.stopPropagation();
        if (e.nativeEvent.isComposing || e.keyCode === 229) return;
        if (e.key === "Enter") void end(e.currentTarget.value);
        else if (e.key === "Escape") void end();
      }}
      onBlur={(e) => void end(e.currentTarget.value)}
      className="no-ring h-6 w-full min-w-0 rounded-sm bg-fill px-1.5 text-md font-medium"
    />
  );
}

/** A session's row: its logo and lamp, its name, unread or pinned at the end. The mouse resting on
 *  it 0.1 s, counted from its last move, or a press, fetches its chat ahead. */
/** The last thing said in a session as a row writes it (data.ts useSaidLine), as the list last
 *  drew it: read by the rows as they draw, so that a name changing elsewhere draws none of them. */
let saidNow: ReturnType<typeof useSaidLine> = () => undefined;

/** A session's face in the list (the user, 2026-11-13): its channel's picture, round, else (one of
 *  several agents) their own faces (FaceStack; the user, 2026-11-16: not their logos), else its
 *  agent's; what is unread of it a badge on its top right corner, red, or grey
 *  while it is quiet (unread.ts) and nothing unread names me, or archived (StarFreedomX,
 *  2026-11-27), 99+ past 99; wine: its agent compacting, the face dancing (g-wine). */
function RowFace({ s, group, one, unread, quiet, wine }: { s: Session; group?: { id: string; agent: Agent }[]; one?: { id: string; agent: Agent }; unread: number; quiet: boolean; wine?: boolean }) {
  const px = usePx("ui");
  const logo = group ? <FaceStack members={group} size={px(36)} /> : one ? <Face id={one.id} agent={one.agent} size={px(36)} logo={px(20)} low /> : <Logo agent={s.agent} size={px(20)} />;
  return (
    <span className={cn("relative grid size-9 place-items-center rounded-full", !group && "g-disc", wine && "g-wine")}>
      <Face id={s.id} agent={one?.agent ?? s.agent} size={px(36)} none={logo} className="place-items-center" low channel={!!s.channel} />
      {unread > 0 && (
        <span
          className={cn("g-pop absolute -top-1 -right-1.5 grid h-4 min-w-4 place-items-center rounded-full px-1 text-[length:calc(10px*var(--s))] leading-none font-semibold tabular-nums", quiet ? "bg-ink-4" : "bg-err")}
          style={{ color: "rgb(255 255 255 / 0.92)", boxShadow: "0 0 0 1.5px var(--row-bg, var(--paper))" }}
        >
          {badge(unread)}
        </span>
      )}
    </span>
  );
}

// Small data: URLs of this Iridium's favorited sessions' faces (by their versioned URL), so
// another Iridium's sidebar shows the channel's or agent's real face without cross-origin cookies.
const favFaceCache = new Map<string, string>();
const favFaceLoading = new Set<string>();
function readFavFace(src: string, done: () => void): string {
  const hit = favFaceCache.get(src);
  if (hit !== undefined) return hit;
  if (favFaceLoading.has(src) || typeof fetch !== "function" || typeof createImageBitmap !== "function") return "";
  favFaceLoading.add(src);
  void fetch(src)
    .then((r) => (r.ok ? r.blob() : null))
    .then(async (blob) => {
      if (!blob) return "";
      const bmp = await createImageBitmap(blob);
      try {
        const s = Math.min(bmp.width, bmp.height);
        const cv = document.createElement("canvas");
        cv.width = 72;
        cv.height = 72;
        cv.getContext("2d")?.drawImage(bmp, (bmp.width - s) / 2, (bmp.height - s) / 2, s, s, 0, 0, 72, 72);
        const out = cv.toDataURL("image/webp", 0.82);
        return out.startsWith("data:image/") ? out : cv.toDataURL("image/jpeg", 0.82);
      } finally {
        bmp.close();
      }
    })
    .then((data) => {
      favFaceCache.set(src, data);
      if (data) done();
    })
    .catch(() => favFaceCache.set(src, ""))
    .finally(() => favFaceLoading.delete(src));
  return "";
}

/** The versioned face URL of row s (a channel's own, else its one agent's; a session's agent's), or
 *  "" when the server says it has none. */
function favFaceUrl(s: Session, faces: Record<string, string> | undefined, count: number): string {
  const ch = faces?.[`c:${s.id}`];
  if (ch) return `/v1/internal/channels/${encodeURIComponent(s.id)}/avatar?of=channel&v=${ch}`;
  const agentId = s.channel && s.agents?.length === 1 ? s.agents[0]!.session : s.id;
  const own = faces?.[agentId];
  if (own) return `/v1/internal/channels/${encodeURIComponent(agentId)}/avatar?v=${own}`;
  if (ch === "" && own === "") return "";
  if (ch !== "") return `/v1/internal/channels/${encodeURIComponent(s.id)}/avatar?of=channel&v=n${count}`;
  return "";
}

/** This Iridium's favorites told to the desktop app (crossfav.ts), as their rows show them: again
 *  as they change, or what is unread does. Nothing in a browser. */
function useTellFavs(favs: Session[]) {
  const inApp = !!useApp();
  const faces = useCarried<Record<string, string>>("faces");
  const avatars = useCarried<number>("avatars") ?? 0;
  const [tick, setTick] = useState(0);
  useEffect(() => onUnread(() => setTick((n) => n + 1)), []);
  useEffect(() => {
    if (!inApp) return;
    const bump = () => setTick((n) => n + 1);
    tellFavs(
      favs.map((s) => {
        const speaker = s.last?.nick || agentName(s.agent);
        const at = atOf(s.id);
        const src = favFaceUrl(s, faces, avatars);
        const face = src ? readFavFace(src, bump) : "";
        return {
          id: s.id,
          title: titleOf(s),
          untitled: untitled(s) || undefined,
          agent: s.agent,
          status: lampOf(s),
          unread: unreadOf(s.id),
          quiet: isQuiet(s.id) || undefined,
          at: at ? (at.everyone ? "all" : "me") : undefined,
          line: s.last ? (s.last.role === "user" ? (saidNow(s.last, s) ?? "") : `${speaker}: ${s.last.text}`) : s.channel ? "" : agentName(s.agent),
          updatedAt: s.updatedAt,
          color: s.color || undefined,
          face: face || undefined,
        } satisfies FavItem;
      }),
    );
  });
  void tick;
}

/** Another Iridium's face, as a machine's is after a row's name (MachineFace): its own, else its
 *  name's first letter. */
function ServerFace({ srv, size = 14, className }: { srv: FavServer; size?: number; className?: string }) {
  return srv.face ? (
    <img src={srv.face} alt="" width={size} height={size} className={cn("shrink-0 rounded-full object-cover", className)} />
  ) : (
    <span className={cn("grid shrink-0 place-items-center rounded-full bg-fill-2 text-[length:calc(9px*var(--s))] leading-none font-semibold text-ink-2", className)} style={{ width: size, height: size }}>
      {srv.local ? "Ir" : [...srv.title][0]?.toUpperCase()}
    </span>
  );
}

/** A favorite of another Iridium (crossfav.ts), as a session's row is drawn (SessionRow): its
 *  agent's mark, its unread count on it, its name with its Iridium's face after it, who said what
 *  last, its time or its lamp. Pressed, it is shown beside this list (the app's assemble.go);
 *  its menu: 打开, 在新窗口打开, 取消收藏 (taken off that Iridium's favorites). Dragged among the
 *  favorites, it moves there. */
function CrossRow({ k, item, srv, place }: { k: string; item: FavItem; srv: FavServer; place: (dragged: string, target: string, edge: Edge) => void }) {
  useLang();
  const now = useMinute();
  const [menuAt, setMenuAt] = useMenuAt();
  const anchor = usePointAnchor(menuAt);
  const server = keyServer(k);
  const id = keyId(k);
  const busy = BUSY.has(item.status);
  const fresh = item.unread > 0 && (!item.quiet || !!item.at) && item.status === "idle";
  const when = item.updatedAt > 0 && <span className={cn("text-xs whitespace-nowrap tabular-nums", fresh ? "font-medium text-ink" : "text-ink-4")}>{ago(item.updatedAt, now, true)}</span>;
  const dim = useDragged("s", k);
  const items: MenuItem[] = [
    { icon: <ChevronRight size={15} />, label: t("menu.openHere"), run: () => crossAsk("open", server, id) },
    { icon: <Copy size={15} />, label: t("menu.openWindow"), run: () => crossAsk("away", server, id) },
    { icon: <BookmarkMinus size={15} />, label: t("menu.unfavorite"), run: () => crossAsk("drop", server, id) },
  ];
  return (
    <>
      <Row
        depth={0}
        flip={`fav:${k}`}
        selected={false}
        onClick={() => crossAsk("open", server, id)}
        aria={`${item.title}, ${srv.title}${item.unread ? `, ${t("status.unreadCount", { n: badge(item.unread) })}` : ""}`}
        icon={
          <span className="relative grid size-9 place-items-center rounded-full g-disc">
            {item.face ? <img src={item.face} alt="" draggable={false} className="size-9 rounded-full object-cover" /> : <Logo agent={item.agent as Agent} size={20} />}
            {item.unread > 0 && (
              <span
                className={cn("g-pop absolute -top-1 -right-1.5 grid h-4 min-w-4 place-items-center rounded-full px-1 text-[length:calc(10px*var(--s))] leading-none font-semibold tabular-nums", item.quiet && !item.at ? "bg-ink-4" : "bg-err")}
                style={{ color: "rgb(255 255 255 / 0.92)", boxShadow: "0 0 0 1.5px var(--row-bg, var(--paper))" }}
              >
                {badge(item.unread)}
              </span>
            )}
          </span>
        }
        label={
          <span className="flex min-w-0 items-baseline">
            <Marked color={item.color}>{item.untitled ? <span className="text-ink-3">{item.title}</span> : <span className={jeb(item.title)}>{item.title}</span>}</Marked>
            <Tip label={srv.title} side="bottom">
              <ServerFace srv={srv} className="ml-1.5 -translate-y-[1.5px] self-center" />
            </Tip>
          </span>
        }
        end={busy || item.status !== "idle" ? <Lamp status={item.status} /> : when || undefined}
        sub={item.at ? <><span className="text-err">{t(item.at === "all" ? "row.atAll" : "row.atMe")}</span>{item.line ? ` ${item.line}` : ""}</> : item.line}
        face
        dim={dim}
        extra={{
          onContextMenu: (e: React.MouseEvent) => {
            if (!own(e)) return;
            e.preventDefault();
            setMenuAt({ x: e.clientX, y: e.clientY });
          },
          draggable: fine(),
          onDragStart: (e: React.DragEvent) => {
            e.dataTransfer.setData("text/plain", item.title);
            e.dataTransfer.effectAllowed = "move";
            startDrag({ kind: "s", id: k, lane: FAV }, e.currentTarget as HTMLElement);
          },
          onDragEnd: endDrag,
          ...dropTarget("s", k, FAV, (d: Dragged, edge) => place(d.id, k, edge), undefined, true),
        }}
      />
      <Menu.Root open={menuAt !== null} onOpenChange={(o) => !o && setMenuAt(null)}>
        <MenuPortal>
          <Menu.Positioner anchor={anchor} side="bottom" align="start" sideOffset={4} collisionPadding={8} className="z-50">
            <MenuItems items={items} />
          </Menu.Positioner>
        </MenuPortal>
      </Menu.Root>
    </>
  );
}

/** Drawn again only as its props change, not with every draw of the list: a page of the phone's
 *  sheet turned drew every row, its menu and its tip, again (the user, 2026-11-08). */
/** said: a message of it the search found (jump.tsx), under its name and at its time in place
 *  of the last said. */
export const SessionRow = memo(function SessionRow({ s, where, deep, depth, flip, selected, onSelect, chatCode, kidsAt, asked, machineShown, lane, anyLane, place, option, said }: { s: Session; where?: string; deep?: string; depth: number; flip: string; selected: boolean; onSelect: (id: string) => void; chatCode: () => void; kidsAt?: boolean; asked?: boolean; machineShown?: boolean; lane?: string; anyLane?: boolean; place?: (id: string, target: Session, edge: Edge, lane: string) => void; option?: string; said?: { line: ReactNode; at: number } }) {
  useLang();
  const machines = useMachines();
  const unread = useUnread(s.id);
  const quiet = useQuiet(s.id);
  // A message I have not read names me (docs/channels.md "有人 @ 我").
  const at = useAt(s.id);
  const now = useMinute();
  const title = titleOf(s);
  // A confirmation its agent asked for waits on you too, while it is not at work.
  // A channel's agents (one or several): its lamp is theirs, lit while any of them works.
  const ags = s.agents;
  const multi = isMulti(s) ? ags! : undefined;
  // Those of the list alone: the row is drawn again as one of them changes, not as any row does.
  const agIds = useMemo(() => ags?.map((a) => a.session), [ags]);
  const allMembers = useListed(agIds);
  const members = multi ? allMembers : undefined;
  const oneRow = s.channel && ags?.length === 1 ? ags[0] : undefined;
  const oneAgent = oneRow ? (allMembers?.[0]?.agent ?? oneRow.agent ?? s.agent) : undefined;
  const one = oneRow && oneAgent ? { id: oneRow.session, agent: oneAgent } : undefined;
  // A channel's agents at work, or a session's subagents (no rows of their own, kumo 2026-11-15):
  // its lamp says so: each agent only where its turn is for (worksFor).
  const base = channelLamp(lampOf(s), [...(allMembers ?? []).flatMap((m) => (m && worksFor(m, s.id) ? [lampOf(m)] : [])), ...(kidsAt ? (["running"] as const) : [])]);
  const status = asked && !BUSY.has(base) ? "waiting" : base;
  const told = status !== base ? statusText("waiting") : base !== lampOf(s) ? statusText(base) : sessionStatusText(s);
  // How long ago it was last active (its turn ended, it was last written to), but in a turn. Unread,
  // it is in ink: no grey dot for it (the user, 2026-11-06).
  const fresh = unread > 0 && (!quiet || !!at) && status === "idle";
  // At work, its lamp stands in the time's place: the two cross-fade there (g-swap), the time still
  // drawn under it so the row keeps its width (the user, 2026-11-08).
  const busy = BUSY.has(status);
  const lastBusy = useRef<typeof status | null>(null);
  if (busy) lastBusy.current = status;
  const whenAt = said?.at ?? s.updatedAt;
  const when = whenAt > 0 && !s.archived && (
    <span aria-hidden={busy || undefined} className={cn("text-xs whitespace-nowrap tabular-nums transition-colors duration-(--dur-2)", fresh && !said ? "font-medium text-ink" : "text-ink-4")}>
      {ago(whenAt, now, true)}
    </span>
  );
  // Under its name, who last spoke and what (the user, 2026-11-13): you, a person by name, its
  // agent by its nick, else its kind; nothing said yet, its agents.
  const nicks = multi?.map((a) => a.nick).filter(Boolean).join(" · ");
  // A channel's: the agent that spoke there, by its nick (s.last.nick).
  const speaker = s.last?.nick || agentName(one?.agent ?? s.agent);
  const line = s.last ? (s.last.role === "user" ? saidNow(s.last, s) : `${speaker}: ${s.last.text}`) : nicks || (one ? agentName(one.agent) : s.channel ? "" : agentName(s.agent));
  const [menuAt, setMenuAt] = useMenuAt();
  // Its menu made as it is first opened (ui.tsx useEver), not shut with every row of the list.
  const menuEver = useEver(menuAt !== null);
  const [renaming, setRenaming] = useState(false);
  const rest = useRef<number | undefined>(undefined);
  // Held and moved: dragged among those beside it, as with a mouse (reorder.ts touchDrag).
  const lp = useLongPress((p) => setMenuAt({ x: p.x, y: p.y }), { onHeldMove: lane && place && !renaming ? (row, from, pid) => (setMenuAt(null), touchDrag({ kind: "s", id: s.id, lane }, row, from, pid)) : undefined });
  // A session is no chat (kumo, 2026-12-06): pressed, its record in the window over the page
  // (上下文, recordopen.ts), fetched ahead as a channel's chat is.
  const record = !s.channel && !s.subagent;
  const hover = {
    onPointerMove: (e: React.PointerEvent) => {
      lp.onPointerMove(e);
      if (e.pointerType !== "mouse") return;
      clearTimeout(rest.current);
      rest.current = window.setTimeout(() => (record ? void recordAhead(s.id) : (chatCode(), ahead(s.id))), 100);
    },
    onPointerLeave: () => (clearTimeout(rest.current), behind()),
    onPointerDown: (e: React.PointerEvent) => {
      lp.onPointerDown(e);
      if (record) return void recordAhead(s.id);
      chatCode();
      // A finger may be scrolling the list: only the chat's code, not this row's messages.
      if (e.pointerType === "mouse") ahead(s.id, true);
    },
    onContextMenu: (e: React.MouseEvent) => {
      if (lp.onContextMenu(e) || !own(e)) return;
      e.preventDefault();
      setMenuAt({ x: e.clientX, y: e.clientY });
    },
  };
  // Dragged to a chat, it is named in that chat's composer (chat.tsx): with a mouse, as a finger's
  // long press is the menu. Nothing changes as it is dragged (the user, 2026-11-06), but the line
  // where it goes among those beside it (reorder.ts).
  const dim = useDragged("s", s.id);
  const drag = !renaming
    ? {
        draggable: fine(),
        onDragStart: (e: React.DragEvent) => {
          e.dataTransfer.setData(SESSION_DRAG, s.id);
          e.dataTransfer.setData("text/plain", s.id);
          e.dataTransfer.effectAllowed = "all";
          if (lane) startDrag({ kind: "s", id: s.id, lane }, e.currentTarget as HTMLElement);
        },
        onDragEnd: endDrag,
        ...(lane && place
          ? dropTarget("s", s.id, lane, (d: Dragged, edge) => place(d.id, s, edge, lane), undefined, anyLane)
          : {}),
      }
    : {};
  // An archived one (no shown marker): one press brings it back.
  const restore = (e: React.MouseEvent) => {
    e.stopPropagation();
    void patchSessions(s.id, { archived: false }).then(
      () => toast(t("toast.restored")),
      (err) => toast(t("err.action"), { error: true, description: errText(err) }),
    );
  };
  const full = useManages();
  const mark = s.archived && full ? (
    <IconKey label={t("menu.unarchive")} onClick={restore} className="-mr-1 size-6 text-ink-3 pointer-coarse:size-8">
      <ArchiveRestore size={14} />
    </IconKey>
  ) : s.pinned ? (
    <Pin size={12} className="text-ink-4" aria-label={t("menu.pinned")} />
  ) : undefined;
  const lamp = status !== "idle";
  const slot = (when || lastBusy.current) && (
    <span className="g-swap items-center" data-on={busy ? "" : undefined}>
      {when || <span />}
      <span className="grid justify-self-end">{lastBusy.current && <Lamp status={lastBusy.current} />}</span>
    </span>
  );
  // At another machine, out of its group (in 归档, in 未归类): a cloud on
  // its logo, as a folder there has, its machine's face after its name (the user, 2026-11-10); in
  // its group, the group's row says both. Not connected now, a grey ring for its lamp.
  const machine = useMachine(s.computer);
  const remote = !!s.computer && !s.subagent && !machineShown;
  // Gone a moment (a proxy's cut, a Mac waking) is not shown as gone (machines.tsx useLate).
  const away = useLate(!!s.offline) && !busy;
  const end = slot || mark || lamp || away ? (
    <span className="flex items-center gap-1.5">
      {mark}
      {slot}
      {!busy && (away ? <span className="row-lamp g-pop" data-s="offline" role="img" aria-label={t("status.offline")} /> : <Lamp status={status} />)}
    </span>
  ) : undefined;
  return (
    <>
      <Row
        depth={depth}
        flip={flip}
        selected={selected}
        // One being made (pending.ts making): nothing to open yet.
        onClick={() => !renaming && !s.id.startsWith(MAKING) && (record ? showRecord(s.id, title) : onSelect(s.id))}
        faded={s.archived}
        aria={`${title}, ${told}${s.color ? `, ${t("color.tagged", { color: t(`color.${s.color}`) })}` : ""}${unread ? `, ${t("status.unreadCount", { n: badge(unread) })}` : ""}${at ? `, ${t(at.everyone ? "row.atAll" : "row.atMe")}` : ""}${quiet ? `, ${t("menu.quiet")}` : ""}`}
        icon={
          <Tip label={[multi ? multi.map((a, i) => `${agentName(members?.[i]?.agent ?? a.agent ?? s.agent)} ${a.nick ?? ""}`.trim()).join(", ") : agentName(one?.agent ?? s.agent), machine?.name, s.subagent && t("row.subagent"), away ? t("status.offline") : status !== "idle" && told].filter(Boolean).join(" · ")} side="bottom">
            <span className="relative grid">
              <RowFace s={s} group={multi?.map((a, i) => ({ id: a.session, agent: members?.[i]?.agent ?? a.agent ?? s.agent }))} one={one} unread={unread} quiet={(quiet && !at) || !!s.archived} wine={status === "compacting"} />
              {remote && <CloudBadge label={machine?.name ?? t("nav.remoteFolder")} />}
              {/* A subagent: no word for it, a small agent badge on the logo's corner (the user, 2026-11-06). */}
              {s.subagent && (
                <span role="img" aria-label={t("row.subagent")} className="absolute -right-0.5 -bottom-0.5 grid size-3.25 place-items-center rounded-full text-ink-2" style={{ background: "var(--row-bg, var(--paper))" }}>
                  <Bot size={9} strokeWidth={2.5} />
                </span>
              )}
            </span>
          </Tip>
        }
        label={
          renaming ? (
            <Rename s={s} done={() => setRenaming(false)} />
          ) : (
            <span className="flex min-w-0 items-baseline">
              <Marked color={s.color}>{untitled(s) ? <span className="text-ink-3">{title}</span> : <span className={jeb(title)}>{title}</span>}</Marked>
              {/* Lifted to the middle of the name's glyphs (the user, 2026-11-10). */}
              {remote && machine && <MachineFace m={machine} size={14} className={cn("ml-1.5 -translate-y-[1.5px] self-center", !machine.online && "opacity-50 grayscale")} />}
              {where && (
                <Tip label={tilde(s.cwd)} side="bottom">
                  <span className="ml-1.5 max-w-[35%] shrink-0 truncate text-xs font-normal text-ink-3">{where.startsWith("/") ? tilde(where) : shownPath(where, machines).label}</span>
                </Tip>
              )}
            </span>
          )
        }
        end={end}
        sub={
          <>
            {/* Deeper than where it is listed: the folders between, grey, at the head (docs/workspaces.md "画法"). */}
            {deep && <span className="text-ink-4">{deepLabel(deep, machines)} </span>}
            {said ? said.line : at ? <><span className="text-err">{t(at.everyone ? "row.atAll" : "row.atMe")}</span>{line ? ` ${line}` : ""}</> : line}
          </>
        }
        face
        dim={dim}
        option={option}
        extra={{ ...lp, ...hover, ...drag, onClickCapture: lp.onClickCapture }}
      />
      {menuEver && <SessionMenu s={s} at={menuAt} close={() => setMenuAt(null)} rename={() => setRenaming(true)} />}
    </>
  );
});

/** A channel's folder at the head of its second line (tree.ts Tree.deep): under where it is
 *  listed, "a/b/" (a long one its last name, "…/b/"); in 其他 its whole place (~ for home, the
 *  computer's name at another, 临时 for the scratch folder). */
function deepLabel(deep: string, machines: Machine[]): string {
  // "<machine>:…" (another machine's, in 其他); a relative one has no colon before its first "/".
  if (/^[^/]+:/.test(deep) && remotePath(deep)) return shownPath(deep, machines).label;
  if (deep.startsWith("/") || /^[A-Za-z]:/.test(deep)) {
    const p = tilde(deep);
    return p === "~/Iridium" ? t("nav.scratch") : p;
  }
  return deep.length > 24 ? `…/${deep.split("/").pop()}/` : `${deep}/`;
}

/** The new name, in place of the row's: Enter or leaving it renames, Esc leaves it as it was. */
export function Rename({ s, done, className }: { s: Session; done: () => void; className?: string }) {
  const over = useRef(false);
  const end = async (value?: string) => {
    if (over.current) return;
    over.current = true;
    const to = value?.trim();
    done();
    if (to !== undefined && to !== (s.name ?? "") && to !== titleOf(s)) await patchSessions(s.id, { name: to }).catch((e) => toast(t("err.rename"), { error: true, description: errText(e) }));
  };
  return (
    <input
      autoFocus
      aria-label={t("menu.rename")}
      defaultValue={untitled(s) ? "" : titleOf(s)}
      maxLength={80}
      onFocus={(e) => e.currentTarget.select()}
      onClick={(e) => e.stopPropagation()}
      onKeyDown={(e) => {
        e.stopPropagation();
        if (e.nativeEvent.isComposing || e.keyCode === 229) return;
        if (e.key === "Enter") void end(e.currentTarget.value);
        else if (e.key === "Escape") void end();
      }}
      onBlur={(e) => void end(e.currentTarget.value)}
      className={cn("no-ring h-6 w-full min-w-0 rounded-sm bg-fill px-1.5 text-base", className)}
    />
  );
}

/** A session's actions: pin, rename, stop its agent while it works, archive; restore an archived
 *  one. */
export function sessionActions(s: Session, rename: () => void, full = true): { icon: ReactNode; label: string; run: () => void }[] {
  const run = (f: () => Promise<unknown>, done?: string) => () =>
    void f().then(
      () => done && toast(done),
      (e) => toast(t("err.action"), { error: true, description: errText(e) }),
    );
  // A guest, of a channel it is in (docs/api.md "身份"): its own 收藏, 标为已读 and 免打扰, the
  // channel's pin and name, the ID; not its archiving (one not a guest may be in it).
  if (!full)
    return [
      ...(!s.archived || isFavorite(s.id) ? [isFavorite(s.id) ? { icon: <BookmarkMinus size={15} />, label: t("menu.unfavorite"), run: () => setFavorite(s.id, false) } : { icon: <Bookmark size={15} />, label: t("menu.favorite"), run: () => setFavorite(s.id, true) }] : []),
      ...(s.archived ? [] : [s.pinned ? { icon: <PinOff size={15} />, label: t("menu.unpin"), run: run(() => patchSessions(s.id, { pinned: false })) } : { icon: <Pin size={15} />, label: t("menu.pin"), run: run(() => patchSessions(s.id, { pinned: true })) }]),
      ...(unreadOf(s.id) > 0 || atOf(s.id) ? [{ icon: <CheckCheck size={15} />, label: t("menu.markRead"), run: run(() => markRead(s.id)) }] : []),
      { icon: <Moon size={15} />, label: t(isQuiet(s.id) ? "menu.unquiet" : "menu.quiet"), run: () => setQuiet(s.id, !isQuiet(s.id)) },
      ...(s.archived ? [] : [{ icon: <Pencil size={15} />, label: t("menu.rename"), run: rename }]),
      { icon: <Copy size={15} />, label: t("menu.copyId"), run: run(() => navigator.clipboard.writeText(s.id), t("toast.copied")) },
    ];
  // Archive first, the one most used (the user, 2026-11-06).
  return [
    s.archived
      ? { icon: <ArchiveRestore size={15} />, label: t("menu.unarchive"), run: run(() => patchSessions(s.id, { archived: false })) }
      : { icon: <Archive size={15} />, label: t("menu.archive"), run: run(() => patchSessions(s.id, { archived: true }), t("toast.archived")) },
    // 收藏 (favorites.ts): one not archived, or one favoured to take it off.
    ...(!s.archived || isFavorite(s.id) ? [isFavorite(s.id) ? { icon: <BookmarkMinus size={15} />, label: t("menu.unfavorite"), run: () => setFavorite(s.id, false) } : { icon: <Bookmark size={15} />, label: t("menu.favorite"), run: () => setFavorite(s.id, true) }] : []),
    s.pinned ? { icon: <PinOff size={15} />, label: t("menu.unpin"), run: run(() => patchSessions(s.id, { pinned: false })) } : { icon: <Pin size={15} />, label: t("menu.pin"), run: run(() => patchSessions(s.id, { pinned: true })) },
    // 标为已读 (otae, 2026-11-30): what is unread in it, or names me there, read on every device.
    ...(unreadOf(s.id) > 0 || atOf(s.id) ? [{ icon: <CheckCheck size={15} />, label: t("menu.markRead"), run: run(() => markRead(s.id)) }] : []),
    { icon: <Moon size={15} />, label: t(isQuiet(s.id) ? "menu.unquiet" : "menu.quiet"), run: () => setQuiet(s.id, !isQuiet(s.id)) },
    { icon: <Pencil size={15} />, label: t("menu.rename"), run: rename },
    // A session is no chat (kumo, 2026-12-06): to talk to it, a channel made with it in it.
    ...(!s.channel && !s.subagent && !s.archived ? [{ icon: <MessageSquarePlus size={15} />, label: t("menu.continueInChannel"), run: run(() => continueInChannel(s)) }] : []),
    { icon: <Copy size={15} />, label: t("menu.copyId"), run: run(() => navigator.clipboard.writeText(s.id), t("toast.copied")) },
    ...(s.live && WORKING.has(s.status) ? [{ icon: <Square size={14} />, label: t("menu.stop"), run: run(() => api.stop(s.id), t("toast.stopped")) }] : []),
  ];
}

/** A channel made with session s in it, in its folder, under its name, opened (在新频道里继续). */
async function continueInChannel(s: Session) {
  const { id } = await api.create({ agent: "" as Agent, cwd: placeArg(s.computer, s.cwd), name: titleOf(s), members: { agents: [{ session: s.id }] } });
  openChat(id);
}

/** 全部已读 (otae, 2026-11-30): every channel I see read to its end, on every device; pressed twice
 *  (docs/前端设计规范.md "确认在原处"). In the top bar's ⋯, the chat's and the empty pane's. */
export function allReadItem(): MenuItem {
  return { icon: <CheckCheck size={15} />, label: t("menu.allRead"), sure: t("menu.allReadSure"), run: () => void markAllRead().catch((e) => toast(t("err.action"), { error: true, description: errText(e) })) };
}

/** A session's colour tag, set from its menu; a guest's of a channel it is in (an archived one's
 *  none). */
export function sessionTags(s: Session, full = true): Tags | undefined {
  if (!full && s.archived) return undefined;
  return { value: s.color, set: (c) => void patchSessions(s.id, { color: c as Color }).catch((e) => toast(t("err.action"), { error: true, description: errText(e) })) };
}

/** A group's row (分组) in a workspace: its name, the "+" for a channel in it; its menu (right
 *  click, long-press): its channels archived, rename, its path copied, pinned, its colour tag,
 *  移除分组 (docs/workspaces.md "操作"). */
function FolderRow({ f, depth, label, hung, open, onToggle, foldBack, plus, lane, place }: { f: FolderNode; depth: number; label: ReactNode; hung: Session[]; open: boolean; onToggle: () => void; foldBack?: () => void; plus: ReactNode; lane: string; place: (path: string, target: FolderNode, edge: Edge, lane: string) => void }) {
  const machines = useMachines();
  const me = useMe().data;
  // Dragged among the groups of its workspace (reorder.ts).
  const dim = useDragged("f", f.path);
  const real = manages(me);
  const [renaming, setRenaming] = useState(false);
  const dragging = real && !renaming
    ? {
        draggable: fine(),
        onDragStart: (e: React.DragEvent) => {
          e.dataTransfer.setData("text/plain", f.path);
          e.dataTransfer.setData(PLACE_DRAG, JSON.stringify({ path: f.path, name: f.name }));
          e.dataTransfer.effectAllowed = "copyMove";
          startDrag({ kind: "f", id: f.path, lane }, e.currentTarget as HTMLElement);
        },
        onDragEnd: endDrag,
        ...dropTarget("f", f.path, lane, (d, edge) => place(d.id, f, edge, lane)),
      }
    : {};
  const [at, setAt] = useMenuAt();
  // Held and moved: dragged among the groups of its workspace, as with a mouse (reorder.ts touchDrag).
  const lp = useLongPress((p) => setAt({ x: p.x, y: p.y }), { onHeldMove: real ? (row, from, pid) => (setAt(null), touchDrag({ kind: "f", id: f.path, lane }, row, from, pid)) : undefined });
  const done = (what: string) => () => toast(what);
  const failed = (e: unknown) => toast(t("err.action"), { error: true, description: errText(e) });
  const color = useFolderColors()[f.path];
  const tags: Tags | undefined = real && !f.gone ? { value: color, set: (c) => void api.markFolder(f.path, { color: c as Color }).catch(failed) } : undefined;
  // Archive first, as in a session's menu (the user, 2026-11-06).
  const all = folderSessions(f);
  const remove = { icon: <Trash2 size={15} />, label: t("group.remove"), sure: t("group.removeSure", { n: all.length }), run: () => void api.removeGroup(f.path).then(done(t("ws.removed")), failed) };
  // Its folder not on disk: 移除 alone (docs/workspaces.md).
  const items = f.gone ? (real ? [remove] : []) : [
    ...(real && all.length
      ? [{ icon: <Archive size={15} />, label: t("menu.archiveHere", { n: all.length + hung.length }), sure: t("menu.archiveSure"), run: () => void patchSessions(all.map((s) => s.id), { archived: true }).then(done(t("toast.archived")), failed) }]
      : []),
    ...(foldBack ? [{ icon: <ListCollapse size={15} />, label: t("menu.foldSessions"), run: foldBack }] : []),
    ...(real ? [{ icon: <Pencil size={15} />, label: t("menu.rename"), run: () => setRenaming(true) }] : []),
    ...(real ? [{ icon: <Copy size={15} />, label: t("menu.copyPath"), run: () => void navigator.clipboard.writeText(shownPath(f.path, machines).real).then(done(t("toast.copied")), failed) }] : []),
    ...(real ? [remove] : []),
  ];
  const anchor = usePointAnchor(at);
  return (
    <>
      <Row
        depth={depth}
        flip={`f:${f.key}`}
        expanded={open}
        onClick={() => !renaming && onToggle()}
        // No chevron: the group itself is open or shut (the user, 2026-11-06).
        icon={<TagMark icon={Tag} color={color} remote={remotePath(f.path)} className="text-ink-2" />}
        label={
          renaming ? (
            <GroupRename path={f.path} name={f.name} done={() => setRenaming(false)} />
          ) : f.gone ? (
            <span className="flex min-w-0 items-center">
              <span className="truncate">{label}</span>
              <span className="ml-2 shrink-0 text-sm text-ink-4">{t("ws.gone")}</span>
            </span>
          ) : (
            label
          )
        }
        end={plus && <span className="flex items-center" onClick={(e) => e.stopPropagation()} onKeyDown={(e) => e.stopPropagation()}>{plus}</span>}
        dim={dim}
        extra={{ ...lp, onContextMenu: (e: React.MouseEvent) => !lp.onContextMenu(e) && own(e) && (e.preventDefault(), setAt({ x: e.clientX, y: e.clientY })), onClickCapture: lp.onClickCapture, ...dragging }}
      />
      <Menu.Root open={at !== null} onOpenChange={(o) => !o && setAt(null)}>
        <MenuPortal>
          <Menu.Positioner anchor={anchor} side="bottom" align="start" sideOffset={4} collisionPadding={8} className="z-50">
            <MenuItems items={items} tags={tags} />
          </Menu.Positioner>
        </MenuPortal>
      </Menu.Root>
    </>
  );
}

function SessionMenu({ s, at, close, rename }: { s: Session; at: { x: number; y: number } | null; close: () => void; rename: () => void }) {
  const full = useManages();
  const items = sessionActions(s, rename, full);
  const anchor = usePointAnchor(at);
  return (
    <Menu.Root open={at !== null} onOpenChange={(o) => !o && close()}>
      <MenuPortal>
        <Menu.Positioner anchor={anchor} side="bottom" align="start" sideOffset={4} collisionPadding={8} className="z-50">
          <MenuItems items={items} tags={sessionTags(s, full)} />
        </Menu.Positioner>
      </MenuPortal>
    </Menu.Root>
  );
}

/** A colour tag and how to set it ("" takes it off). */
export type Tags = { value?: Color; set: (c: Color | "") => void };

/** One item of a menu: run, or a link (href, optional download). sure: what its words become once
 *  pressed, in red, the menu staying open: only a second press runs it (docs/前端设计规范.md
 *  "确认在原处"). No card is opened for it elsewhere: one under its row was out of sight below the
 *  fold for the last row of a list (kumo, 2026-11-19). */
export type MenuItem = { icon: ReactNode; label: string } & (
  | { run: () => void; sure?: string; href?: never; download?: never }
  | { href: string; download?: string; run?: never; sure?: never }
);

/** A menu's items; lead: before the children, at its top; foot: after the items, over the tags;
 *  label, finalFocus: on the popup itself (finalFocus defaults off). */
export function MenuItems({ lead = [], items, tags, children, foot, label, finalFocus = false, className, paged }: {
  lead?: MenuItem[];
  items: MenuItem[];
  tags?: Tags;
  children?: ReactNode;
  foot?: ReactNode;
  label?: string;
  finalFocus?: Menu.Popup.Props["finalFocus"];
  /** More of its surface's classes (the chat bar's ⋯: wider). */
  className?: string;
  /** A row of it opens a next level (pages.tsx Deeper): in the phone's layout its page here. */
  paged?: boolean;
}) {
  // The item pressed once that asks to be pressed again; the popup gone, so is this.
  const [armed, setArmed] = useState<string>();
  const item = (it: MenuItem, i: number) => {
    const asks = !!it.sure && armed !== it.label;
    const red = !!it.sure && armed === it.label;
    const props = {
      style: { "--i": i } as CSSProperties,
      className: cn(MENU_ITEM, red && "text-err"),
    };
    const label = (
      <>
        {it.icon != null && <span className={red ? "text-err" : "text-ink-2"}>{it.icon}</span>}
        <span className="min-w-0 truncate">{red ? it.sure : it.label}</span>
      </>
    );
    if (it.href !== undefined) {
      return <Menu.LinkItem key={it.label} closeOnClick href={it.href} download={it.download} {...props}>{label}</Menu.LinkItem>;
    }
    return (
      <Menu.Item key={it.label} closeOnClick={!asks} onClick={asks ? () => setArmed(it.label) : it.run} {...props}>
        {label}
      </Menu.Item>
    );
  };
  const list = (
    <div className="g-stagger flex flex-col">
      {lead.map(item)}
      {children}
      {items.map((it, i) => item(it, lead.length + i))}
      {foot}
      {tags && <TagDots tags={tags} i={lead.length + items.length + (foot ? 1 : 0)} />}
    </div>
  );
  return (
    <Menu.Popup aria-label={label} finalFocus={finalFocus} className={cn("g-unfold glass thick float no-bar max-h-(--available-height) max-w-[calc(100vw-16px)] min-w-48 overflow-y-auto rounded-lg p-1.5 text-ink outline-none", className)}>
      {paged ? <Paged>{list}</Paged> : list}
    </Menu.Popup>
  );
}

/** The menu's foot: a hairline, then the seven colour dots in a row. One press tags it and shuts
 *  the menu; the dot of its own colour is ringed and checked, and a press on it takes the tag off. */
function TagDots({ tags, i }: { tags: Tags; i: number }) {
  return (
    <div role="group" aria-label={t("color.tags")} style={{ "--i": i } as CSSProperties} className={cn("flex items-center justify-between gap-0.5 px-1", i > 0 ? "mt-1.5 border-t border-edge pt-1.5" : "py-0.5")}>
      {COLORS.map((c) => {
        const on = tags.value === c;
        const name = t(`color.${c}`);
        return (
          <Menu.Item
            key={c}
            onClick={() => tags.set(on ? "" : c)}
            aria-label={on ? t("color.off", { color: name }) : t("color.tagged", { color: name })}
            className="group/tag grid size-7 cursor-default place-items-center rounded-full outline-none select-none data-highlighted:g-picked-in pointer-coarse:size-9"
          >
            <span
              className={cn(
                "grid size-3.5 place-items-center rounded-full transition-[scale,box-shadow] duration-(--dur-2) ease-(--ease-spring) group-active/tag:scale-90 motion-safe:group-data-highlighted/tag:scale-115 pointer-coarse:size-4.5",
                on && "shadow-[0_0_0_1.5px_var(--paper),0_0_0_3px_currentColor]",
              )}
              style={{ background: colorVar(c), color: colorVar(c) }}
            >
              {on && <Check size={10} strokeWidth={3.5} className="g-pop text-on-ink" />}
            </span>
          </Menu.Item>
        );
      })}
    </div>
  );
}

/** A session's name, its colour tag a highlighter's stroke over it, the whole height of the
 *  letters, light (the user, 2026-11-06): drawn left to right as it is given, wiped back off in its
 *  colour as it is taken off (styles.css .tag-mark). */
export function Marked({ color, children }: { color?: Color; children: ReactNode }) {
  const last = useRef(color);
  if (color) last.current = color;
  const shown = color ?? last.current;
  return (
    <span data-on={color ? "" : undefined} className="tag-mark -mx-1 min-w-0 truncate px-1" style={shown ? ({ "--mark": `color-mix(in oklch,${colorVar(shown)} 32%,#0000)` } as CSSProperties) : undefined}>
      {children}
    </span>
  );
}

/** The list empty: no sessions, or none come yet because the stream is down (not that there are none). */
function Empty() {
  const listed = useList() !== undefined;
  const down = useLink().live === false;
  // The file browser to make one in: a non-guest's (docs/api.md "身份").
  const full = useManages();
  if (!listed && !down) return null;
  return (
    <div className="g-fade flex flex-col items-center gap-3 px-2 pt-10 text-center text-sm text-ink-3">
      {t(listed ? "nav.empty" : "nav.offline")}
      {/* No row to press a "+" on: the file browser, 在此新建 in it (kumo, 2026-11-25). */}
      {listed && full && (
        <FileBrowserTrigger place={{ path: "" }} className="g-press flex h-8 items-center gap-1.5 rounded-md bg-fill px-3 text-sm text-ink-2 hover:g-picked hover:text-ink pointer-coarse:h-10">
          <FolderPlus size={15} />
          {t("browse.title")}
        </FileBrowserTrigger>
      )}
    </div>
  );
}

/** A group's or a folder's "+": seen while it is open, or while its row is hovered (a mouse only;
 *  kumo, 2026-11-16); kept while its popover is. Unseen, it takes no press, its place kept. */
const plusKey = (open: boolean) =>
  cn("g-press -mr-1 grid size-6 place-items-center rounded-sm text-ink-3 group-hover:text-ink-2 hover:g-picked data-popup-open:g-picked data-popup-open:text-ink-2 pointer-coarse:size-8", !open && "invisible group-hover:visible data-popup-open:visible");
