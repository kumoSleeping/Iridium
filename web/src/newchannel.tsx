// Picking a group to create a new channel directly (kumo, 2026-12-17, #172): single unified
// vertical scrollable list (no scrollbar) with search and stable frame height inside PopSurface
// across desktop sidebar "+" and mobile bottom dock "+".
import { Search, X } from "lucide-react";
import { memo, useCallback, useDeferredValue, useMemo, useState, type CSSProperties } from "react";
import type { App, Me, NodeRows } from "./api/types.gen";
import { useFolderColors } from "./colors";
import { createChannelInGroup } from "./create";
import { canUseAll, canUseHost, useApps, useMachines, useMe } from "./data";
import { hiddenKey, useHiddenGroups } from "./favorites";
import { jeb } from "./fun";
import { FolderMark } from "./groupcard";
import { t, useLang } from "./i18n";
import { isRootFolder, MachineFace, useAway, type Machine } from "./machines";
import { nodeIn } from "./node";
import { NodeGroupMark, NodeGroupState } from "./nodebadge";
import { placeFromKey } from "./places";
import { openChat } from "./route";
import { useCarried } from "./store";
import { folderSessions, machineOf, parentKey, type Tree, type WsNode } from "./tree";
import { Avatar, cn, MENU_ITEM, Tip } from "./ui";

export type PickableGroups = {
  top: WsNode[];
  subsOf: Map<string, WsNode[]>;
  /** Flat ordered list (top-level groups with any subgroups placed right after their parent). */
  all: WsNode[];
  count: number;
};

/** Groups in which the current user can create a new channel, preserving sidebar order while
 *  skipping 未归类, hidden groups, and unpaired machines. */
export function pickableGroups(
  tree: Tree | undefined,
  apps: readonly App[] | undefined,
  me: Me | undefined,
  hiddenKeys: readonly string[],
  machines: readonly Machine[],
): PickableGroups {
  if (!tree) return { top: [], subsOf: new Map(), all: [], count: 0 };
  const full = canUseHost(me);
  const makes = (w: WsNode) => {
    if (!w.node) return full || (w.id > 0 && !w.machine);
    if (w.id <= 0) return false;
    const grant = apps?.find((a) => a.id === w.node)?.linkGrant;
    if (grant === undefined) return full;
    return canUseAll(grant) || !!grant.guilds?.includes(w.id);
  };
  const gone = (path: string) => !!machineOf(path) && !machines.some((m) => m.id === machineOf(path));
  const isHidden = (w: WsNode) => w.id !== 0 && hiddenKeys.includes(hiddenKey(w.id, w.node));
  const eligible = tree.top.filter((w) => w.id !== 0 && !isHidden(w) && makes(w) && !gone(w.root));
  const keys = new Set(eligible.map((w) => w.key));
  const subsOf = new Map<string, WsNode[]>();
  const top: WsNode[] = [];
  for (const w of eligible) {
    const pk = parentKey(w);
    if (pk && keys.has(pk)) subsOf.set(pk, [...(subsOf.get(pk) ?? []), w]);
    else top.push(w);
  }
  const all = top.flatMap((w) => [w, ...(subsOf.get(w.key) ?? [])]);
  return { top, subsOf, all, count: eligible.length };
}

/** Reactive wrapper around pickableGroups for PlusKey and App. */
export function usePickableGroups(tree: Tree | undefined): PickableGroups {
  const apps = useApps().data?.apps;
  const me = useMe().data;
  const hiddenKeys = useHiddenGroups();
  const machines = useMachines();
  return useMemo(() => pickableGroups(tree, apps, me, hiddenKeys, machines), [tree, apps, me, hiddenKeys, machines]);
}

type RowProps = {
  w: WsNode;
  machine?: Machine;
  allMachines: Machine[];
  apps: readonly App[] | undefined;
  folderColor?: string;
  onPick: (w: WsNode) => void;
};

const GroupPickRow = memo(function GroupPickRow({ w, machine, allMachines, apps, folderColor, onPick }: RowProps) {
  const away = useAway(w.machine, !!w.offline && !w.node);
  const nodeRows = useCarried<NodeRows>("noderows");
  const known = w.node ? nodeIn(w.node, apps, nodeRows) : undefined;
  const node = known && w.offline ? { ...known, online: false } : known;
  const syncing = useMemo(() => {
    if (!known?.online) return false;
    if (w.offline) return true;
    return w.rows.some((r) => (r.kind === "session" ? !!r.s.offline : folderSessions(r.f).some((s) => !!s.offline)));
  }, [known?.online, w.offline, w.rows]);
  const off = (!!node && !node.online) || away;
  const folderGone = !!w.root && !!w.gone;
  const atRoot = useMemo(() => {
    if (w.node) return false;
    const { machine: placeMachine, path } = placeFromKey(w.root);
    return !!path && isRootFolder(path, allMachines.find((m) => m.id === (placeMachine ?? "")));
  }, [w.node, w.root, allMachines]);
  const disabled = off || folderGone || atRoot;
  const color = w.color || folderColor;
  const mark = (
    <FolderMark
      server={!!w.node}
      avatar={w.node ? undefined : w.avatar}
      name={w.name}
      open={false}
      remote={!!w.machine}
      m={machine}
      color={color}
      off={away}
      className="text-ink-2"
    />
  );
  const groupAvatar = w.node && w.avatar ? <Avatar src={w.avatar} name={w.name} size={18} className="face-c" /> : undefined;

  return (
    <button
      type="button"
      disabled={disabled}
      onClick={() => !disabled && onPick(w)}
      className={cn(
        MENU_ITEM,
        "h-9 w-full min-w-0 px-2.5 text-left text-sm hover:g-picked-in focus-visible:g-picked-in disabled:opacity-45 pointer-coarse:h-11 pointer-coarse:text-base",
        !disabled && "cursor-pointer",
      )}
    >
      <span className="grid shrink-0 place-items-center">
        <NodeGroupMark node={node} after={groupAvatar}>
          {mark}
        </NodeGroupMark>
      </span>
      <span className={cn("min-w-0 flex-1 truncate", jeb(w.name))}>{w.name}</span>
      <NodeGroupState node={known} off={away} syncing={syncing} />
      {folderGone && <span className="shrink-0 text-xs font-normal text-ink-4">{t("row.gone")}</span>}
      {machine && (
        <Tip label={machine.name} side="bottom">
          <span className="inline-flex shrink-0">
            <MachineFace m={machine} size={14} className={cn("transition-[opacity,filter] duration-(--dur-2)", away && "opacity-50 grayscale")} />
          </span>
        </Tip>
      )}
    </button>
  );
});

const ROW_PX = 36;
const MAX_LIST_PX = 440;

/** Group picker body for creating a new channel: vertical scrollable list (no scrollbar) with
 *  search and a stable height locked to total group count so filtering never resizes the popover. */
export function NewChannelPick({
  groups,
  done,
  opened = (id) => openChat(id),
}: {
  groups: PickableGroups;
  done: () => void;
  opened?: (id: string) => void;
}) {
  useLang();
  const apps = useApps().data?.apps;
  const machines = useMachines();
  const allMachines = useMachines(true);
  const folderColors = useFolderColors();
  const [query, setQuery] = useState("");
  const deferred = useDeferredValue(query);

  const machineMap = useMemo(() => new Map(machines.map((m) => [m.id, m])), [machines]);
  const indexed = useMemo(
    () =>
      groups.all.map((w) => {
        const nodeName = w.node ? (nodeIn(w.node, apps)?.name ?? "") : "";
        return { w, hay: `${w.name}\0${nodeName}`.toLowerCase() };
      }),
    [groups.all, apps],
  );
  const needle = deferred.trim().toLowerCase();
  const shown = useMemo(() => (needle ? indexed.filter((x) => x.hay.includes(needle)).map((x) => x.w) : groups.all), [indexed, groups.all, needle]);

  const pick = useCallback(
    (w: WsNode) => {
      done();
      void createChannelInGroup({ id: w.id, path: w.root, node: w.node }, allMachines, opened);
    },
    [done, allMachines, opened],
  );

  const searchBar = (
    <label className="g-field mx-2 mb-1.5 flex h-8 min-w-0 shrink-0 items-center gap-2 rounded-md px-2.5 text-ink-3 pointer-coarse:h-10">
      <Search size={14} aria-hidden className="shrink-0" />
      <input
        type="text"
        value={query}
        onChange={(e) => setQuery(e.target.value)}
        placeholder={t("group.search")}
        aria-label={t("group.search")}
        autoCapitalize="none"
        autoCorrect="off"
        spellCheck={false}
        className="no-ring min-w-0 flex-1 bg-transparent text-sm text-ink outline-none placeholder:text-ink-3"
      />
      {query && (
        <button
          type="button"
          onClick={() => setQuery("")}
          aria-label={t("nav.close")}
          className="grid size-5 shrink-0 place-items-center rounded-sm text-ink-3 hover:text-ink"
        >
          <X size={13} aria-hidden />
        </button>
      )}
    </label>
  );

  const rows = shown.length ? (
    shown.map((w) => (
      <GroupPickRow
        key={w.key}
        w={w}
        machine={w.machine ? machineMap.get(w.machine) : undefined}
        allMachines={allMachines}
        apps={apps}
        folderColor={w.root ? folderColors[w.root] : undefined}
        onPick={pick}
      />
    ))
  ) : (
    <div className="flex h-20 items-center justify-center text-sm text-ink-3">{t("managed.noMatch")}</div>
  );

  // Lock list height to total group count (capped by MAX_LIST_PX and viewport space) so filtering
  // never resizes or shifts the PopSurface frame.
  const fixedPx = Math.min(Math.max(groups.all.length * ROW_PX + 8, 80), MAX_LIST_PX);

  return (
    <div className="face-c flex flex-col" role="dialog" aria-label={t("channel.new")}>
      <header className="flex h-9 shrink-0 items-center px-3 pt-0.5 pointer-coarse:h-11">
        <h2 className="m-0 min-w-0 flex-1 truncate text-sm font-semibold text-ink">{t("channel.new")}</h2>
      </header>
      {searchBar}
      <div
        data-new-channel-pop=""
        role="group"
        aria-label={t("channel.new")}
        style={{ "--list-h": `${fixedPx}px` } as CSSProperties}
        className="no-bar flex h-[min(calc(var(--list-h)*var(--s)),calc(var(--available-height,560px)-88px))] min-h-0 flex-col gap-0.5 overflow-y-auto overscroll-contain px-1.5 pb-1.5"
      >
        {rows}
      </div>
    </div>
  );
}
