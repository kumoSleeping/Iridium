// The sidebar's shape (docs/workspaces.md, otae-c, 2026-12-07): workspace → group (分组) →
// channel, 其他 (the channels no workspace holds) at the foot, 归档 below it. Where a channel is
// listed is its folder's, worked out by the server (Session.workspace, Session.group), never
// moved: the deepest group holding it, else its workspace, else 其他. Every workspace and group is
// set by hand and listed, empty too; no subfolder is a row of its own: a channel deeper than where
// it is listed says the folders between at the head of its second line (Tree.deep). Only a channel
// is a row (kumo, 2026-12-06: a session is no channel): a session in a channel is no row, its lamp
// that channel's; one in none (found in a terminal) is no row at all: found by the jump box.
// Below, "session" is a row of the list, a channel as well.
// Sessions keep the list's order (pinned first, then the latest); groups follow the channels right
// in the workspace, by their latest channel or where they were dragged to; those pinned come
// before them (reorder.ts). Archived ones (no shown marker) only under 归档, which says where
// each was.
// A subagent is no row of its own: it sits under the session that started it, and only while it
// works (the user, 2026-11-06), in the order it came (2026-11-08).
import type { FolderGroup, Session, Workspace } from "./api/types.gen";
import type { Places } from "./guilds";
import { isDrive } from "./places";

/** A group (分组) of a workspace: its path, name; its channels. pinned: above the channels right in
 *  its workspace (reorder.ts). children: none (no group in a group), kept for the rows' code. */
export type Folder = { key: string; name: string; path: string; sessions: Session[]; children: Folder[]; pinned?: boolean };
export type Row = { kind: "session"; s: Session } | { kind: "folder"; f: Folder };
/** A workspace's node (id 0: 其他, last). roots: its folders, its own first. machine: the machine
 *  its folder is at, by ID; none for this machine's. only: it holds only the channels right in its
 *  folder (Workspace.only: the home folder, /, a drive's root), so it has no groups. */
export type WsNode = { key: string; id: number; name: string; root: string; roots: string[]; rows: Row[]; count: number; machine?: string; only?: boolean };

/** The key of 其他's node: folded until opened by hand. */
export const OTHER = "w0";
/** A workflow run at work under the session that started it, as Claude Code's /workflows shows it:
 *  its name, the phase its latest agent at work is in, how many of the agents seen so far are done,
 *  and those at work. */
export type Run = { id: string; name: string; phase: string; done: number; total: number; working: Session[] };

/** kids: the subagents at work, by the session that started them, but a workflow's: those are in
 *  runs, one row a run (the user, 2026-11-06). hung: the sessions others started, under the topmost
 *  listed one (standing). unlisted: those not listed, in 归档 or found by the jump box (a group at
 *  another machine no one opened a session in, their subagents too). */
/** workspaces: every group listed, in the order dragged to, each drawn at the top; top: those
 *  drawn (a guest's: guestTree). */
/** member: a session in a channel, by the channel whose row its lamp lights. */
/** deep: a channel's folder where it is deeper than where it is listed, under that (its group's or
 *  workspace's folder, "a/b"); in 其他 its whole path ("<machine>:…" at another machine). */
export type Tree = { workspaces: WsNode[]; top: WsNode[]; archived: Session[]; where: Map<string, string>; deep: Map<string, string>; kids: Map<string, Session[]>; runs: Map<string, Run[]>; hung: Map<string, Session[]>; unlisted: Set<string>; member: Map<string, string> };

/** The channel a session is in whose row its lamp lights: the one it was started for, if it is in
 *  it still, else the first (Session.spawned, Session.in); none: in no channel. */
export const channelOf = (s: Pick<Session, "spawned" | "in">) => (!s.in?.length ? undefined : s.spawned?.channel && s.in.includes(s.spawned.channel) ? s.spawned.channel : s.in[0]);

/** How long a subagent may write nothing and still count as at work: one its parent dropped (a
 *  stop, a crash) never writes its final answer. */
export const SUB_QUIET = 5 * 60_000;

/** A subagent at work: not done, written lately, the session that started it with its process
 *  alive. Not that session's turn: background agents and workflows work on after it ends. */
export const working = (s: Session, parent: Session | undefined, now: number) => !s.done && !!parent?.live && parent.status !== "error" && now - s.updatedAt < SUB_QUIET;

/** The path a session is grouped by, as the server's (remote.GroupPath): its cwd, or at another
 *  machine "<machine>:<cwd, '/'-separated>", as that machine's groups' roots are written. */
export const groupPath = (s: Pick<Session, "cwd" | "computer">) => (s.computer ? `${s.computer}:${s.cwd.replaceAll("\\", "/")}` : s.cwd);

/** A folder at another computer: its path is "<computer ID>:…", never absolute here (a Windows
 *  drive, C:/x, is a path here; internal/place FromKey). */
export const remotePath = (path: string) => path !== "" && !path.startsWith("/") && !path.startsWith("~") && !isDrive(path);

/** The machine a path is at ("<machine>:…"), by ID; undefined for this machine's. */
export const machineOf = (path: string) => (remotePath(path) ? path.slice(0, path.indexOf(":")) : undefined);

const under = (path: string, root: string) => root !== "" && (path === root || path.startsWith(root.endsWith("/") ? root : root + "/"));

const rel = (path: string, root: string) => (path === root ? "" : path.slice(root.length).replace(/^\/+/, ""));

/** Where the sessions not archived stand in the list (docs/exec.md "远端工作区"). rows: listed on
 *  their own, in their group (or 未归类). hung: the dispatched ones (a launcher, not own) under the
 *  topmost listed session they came from, a chain all under it, in the list's order. own: opened by
 *  a person as the page takes it: Session.own, or one whose launcher is not listed (archived, gone,
 *  a subagent, in a cycle, in a group not listed), so none is lost. groups: the groups listed (this
 *  machine's, and those at another holding an own one, or one of this machine's sessions, or a
 *  launcher not listed with one it started beside it). Not in any: not listed. The server's
 *  session.standOf is the same, for what it pushes (internal/session/testdata/standing.json). */
export type Standing = { rows: Set<string>; hung: Map<string, Session[]>; own: Set<string>; groups: Set<number> };

/** Where each session stands (Standing). workspaces: the groups, by whose paths a group is at
 *  another machine (without them, by its sessions' machine); a session in none known is in 未归类. */
export function standing(all: Session[], workspaces?: Workspace[]): Standing {
  const live = all.filter((s) => !s.subagent && !s.archived);
  const byId = new Map(live.map((s) => [s.id, s]));
  const paths = workspaces && new Map(workspaces.map((w) => [w.id, w.path]));
  const wsOf = (s: Session) => {
    const id = s.workspace ?? 0;
    return !paths || paths.has(id) ? id : 0;
  };
  const remote = (s: Session) => {
    const id = wsOf(s);
    return id && paths ? remotePath(paths.get(id)!) : !!s.computer;
  };
  const own = new Set<string>();
  // Started by another (its ir new), not taken out from under it by hand, nor taken as own here.
  const dispatched = (s: Session) => !!s.launcher && !s.own && !own.has(s.id);
  // The topmost one a chain of launchers goes up to: the first not dispatched, or whose launcher
  // is not listed (archived, gone, a subagent); in a cycle, its least ID.
  const top = new Map<string, string>();
  const tops = () => {
    top.clear();
    for (const s of live) {
      const path: Session[] = [];
      const seen = new Set<string>();
      let cur = s;
      let t: string;
      for (;;) {
        const known = top.get(cur.id);
        if (known !== undefined) {
          t = known;
          break;
        }
        if (seen.has(cur.id)) {
          t = path.slice(path.indexOf(cur)).map((x) => x.id).sort()[0]!;
          break;
        }
        seen.add(cur.id);
        path.push(cur);
        const up = dispatched(cur) ? byId.get(cur.launcher!) : undefined;
        if (!up) {
          t = cur.id;
          break;
        }
        cur = up;
      }
      for (const x of path) top.set(x.id, t);
    }
  };
  tops();
  const isTop = (s: Session) => top.get(s.id) === s.id;
  for (const s of live) if (isTop(s) && (s.own || dispatched(s))) own.add(s.id);
  // A group at another machine listed while it holds an own one, or one of this machine's.
  const groups = new Set<number>();
  const count = (s: Session) => {
    const id = wsOf(s);
    if (id && (!remote(s) || !s.computer || own.has(s.id))) groups.add(id);
  };
  for (const s of live) if (isTop(s)) count(s);
  const shown = (s: Session) => !remote(s) || (wsOf(s) ? groups.has(wsOf(s)) : own.has(s.id));
  // Those whose launcher is not listed (in a group at another machine no one opened). One in its
  // launcher's group lists that group, and so hangs under it after all; the others, their
  // launcher still not listed then, are as a person opened them: on their own, their groups listed
  // for them, the top of those they started. Decided all at once, so a group is listed only for
  // one that stays own.
  const up = (s: Session) => byId.get(s.launcher!)!;
  const orphans = live.filter((s) => !isTop(s) && isTop(up(s)) && !shown(up(s)));
  for (const s of orphans) if (wsOf(s) && wsOf(s) === wsOf(up(s))) groups.add(wsOf(s));
  const taken = orphans.filter((s) => !shown(up(s)));
  for (const s of taken) own.add(s.id);
  for (const s of taken) count(s);
  if (taken.length) tops();
  const rows = new Set<string>();
  const hung = new Map<string, Session[]>();
  const hang = (at: string, s: Session) => hung.set(at, [...(hung.get(at) ?? []), s]);
  for (const s of live) {
    const t = byId.get(top.get(s.id)!)!;
    if (s === t) {
      if (shown(s)) rows.add(s.id);
    } else if (shown(t)) hang(t.id, s);
    else if (shown(s)) rows.add(s.id);
  }
  return { rows, hung, own, groups };
}

/** Whether a person opened s, as the page takes it (standing): never a subagent. list: the list. */
export const isOwn = (s: Session, list: Session[]) => !s.subagent && (s.archived ? !!s.own : standing(list).own.has(s.id));

/** The sessions others started, under the topmost listed one they came from (standing).
 *  workspaces: the groups, as the list is built with them. */
export const hungUnder = (list: Session[], workspaces?: Workspace[]) => standing(list, workspaces).hung;

/** The groups at other machines listed (a person opened a session there), by their paths
 *  ("<machine>:<path>"). */
export function listedRemote(list: Session[], workspaces: Workspace[]): Set<string> {
  const st = standing(list, workspaces);
  return new Set(workspaces.filter((w) => remotePath(w.path) && st.groups.has(w.id) && list.some((s) => st.rows.has(s.id) && s.workspace === w.id)).map((w) => w.path));
}

/** The order subagents and runs were first seen in, by id ("run:" before a run's): the list says
 *  nothing of when one began. Those first seen together (the page opened) go by when they last
 *  wrote, the earliest first. */
const SEEN = new Map<string, number>();
function bySeen<T>(xs: T[], key: (x: T) => string, at: (x: T) => number, seen: Map<string, number>): T[] {
  const fresh = xs.filter((x) => !seen.has(key(x))).sort((a, b) => at(a) - at(b));
  for (const x of fresh) seen.set(key(x), seen.size);
  return [...xs].sort((a, b) => seen.get(key(a))! - seen.get(key(b))!);
}

/** places: where the rows were put by hand (from the carried "guilds"): the workspaces' rows by
 *  key, the groups by path. groups: the groups (分组), by path. */
export function buildTree(all: Session[], workspaces: Workspace[], unsorted: string, now = Date.now(), seen = SEEN, places: Places = { groups: [], order: {}, pinned: [] }, groups: FolderGroup[] = []): Tree {
  const list = all.filter((s) => !s.subagent);
  const byId = new Map(list.map((s) => [s.id, s]));
  const kids = new Map<string, Session[]>();
  const runs = new Map<string, Run[]>();
  for (const s of all) {
    const starter = s.subagent && s.parent ? byId.get(s.parent) : undefined;
    const parent = starter?.id;
    if (!starter || !parent || !byId.has(parent)) continue;
    const at = working(s, starter, now);
    const w = s.workflow;
    if (!w) {
      if (at) kids.set(parent, [...(kids.get(parent) ?? []), s]);
      continue;
    }
    const list = runs.get(parent) ?? [];
    let r = list.find((x) => x.id === w.run);
    if (!r) list.push((r = { id: w.run, name: w.name || w.run, phase: "", done: 0, total: 0, working: [] }));
    runs.set(parent, list);
    r.total++;
    if (s.done) r.done++;
    if (at) r.working.push(s);
  }
  // A run shows while one of its agents works; its phase, the latest one's at work.
  for (const [parent, list] of runs) {
    const live = list.filter((r) => r.working.length);
    for (const r of live) {
      r.phase = [...r.working].sort((a, b) => b.updatedAt - a.updatedAt)[0]!.workflow?.phase ?? "";
      r.working = bySeen(r.working, (s) => s.id, (s) => s.updatedAt, seen);
    }
    if (live.length) runs.set(parent, bySeen(live, (r) => `run:${r.id}`, (r) => Math.min(...r.working.map((s) => s.updatedAt)), seen));
    else runs.delete(parent);
  }
  for (const [parent, list] of kids) kids.set(parent, bySeen(list, (s) => s.id, (s) => s.updatedAt, seen));
  // One that waits on you stays in its place, its lamp breathing amber: no 需要你 group of its own
  // (the user, 2026-11-08).
  const st = standing(all, workspaces);
  // A session is no row of a group: in a channel, that channel's lamp is lit by it (member); in
  // none, no row (listed all the same: the jump box finds it). Rendering only: where it stands is
  // the server's too (standing).
  const member = new Map(list.flatMap((s) => (!s.channel && !s.archived && channelOf(s) ? [[s.id, channelOf(s)!] as const] : [])));
  const live = list.filter((s) => st.rows.has(s.id) && s.channel);
  const byWs = new Map<number, Session[]>();
  const where = new Map<string, string>();
  const deep = new Map<string, string>();
  for (const s of live) {
    const ws = workspaces.some((w) => w.id === s.workspace) ? s.workspace! : 0;
    byWs.set(ws, [...(byWs.get(ws) ?? []), s]);
  }
  // A group is the workspace's of the deepest folder holding it, as the server's (discover.AddGroup):
  // not also an outer one's, a workspace in whose folder another is.
  const holder = new Map<string, number>();
  for (const g of groups) {
    let depth = -1;
    for (const w of workspaces)
      for (const r of [w.path, ...(w.folders ?? [])])
        if (g.path !== r && under(g.path, r) && r.length > depth) (depth = r.length), holder.set(g.path, w.id);
  }
  const node = (key: string, id: number, name: string, roots: string[], sessions: Session[], only?: boolean): WsNode => {
    const root = roots[0] ?? "";
    const machine = id ? machineOf(root) : undefined;
    // Its groups, every one listed (empty too: set by hand).
    const folders = new Map<string, Folder>();
    if (id && !only) {
      for (const g of groups) {
        if (holder.get(g.path) === id) folders.set(g.path, { key: `${key}/${g.path}`, name: g.name, path: g.path, sessions: [], children: [], ...(places.pinned.includes(g.path) ? { pinned: true } : {}) });
      }
    }
    const rows: Row[] = [];
    for (const s of sessions) {
      const p = groupPath(s);
      const f = s.group ? folders.get(s.group) : undefined;
      if (!id) deep.set(s.id, p);
      else {
        const base = f ? f.path : roots.filter((r) => under(p, r)).sort((x, y) => y.length - x.length)[0];
        const r = base ? rel(p, base) : "";
        if (r) deep.set(s.id, r);
      }
      if (f) f.sessions.push(s);
      else rows.push({ kind: "session", s });
    }
    const sub = [...folders.values()].sort((a, b) => folderKey(b, places.order) - folderKey(a, places.order));
    const folder = (f: Folder): Row => ({ kind: "folder", f });
    // Pinned groups above the channels right in the workspace, the rest under them.
    return { key, id, name, root, roots, rows: [...sub.filter((f) => f.pinned).map(folder), ...rows, ...sub.filter((f) => !f.pinned).map(folder)], count: sessions.length, ...(machine ? { machine } : {}), ...(only ? { only } : {}) };
  };
  // Every workspace (set by hand), in the order dragged to; 其他 last, while a channel is in it.
  const nodes = workspaces.map((w) => node(`w${w.id}`, w.id, w.name, [w.path, ...(w.folders ?? [])], byWs.get(w.id) ?? [], w.only));
  const none = byWs.get(0);
  if (none?.length) nodes.push(node(OTHER, 0, unsorted, [], none));
  const n = places.groups.length;
  const rank = (w: WsNode) => (w.id === 0 ? n + 2 : places.groups.indexOf(w.key) + 1 || n + 1);
  nodes.sort((a, b) => rank(a) - rank(b));
  // In 归档: one of this machine's, one a person opened, one in a group listed, one another started
  // (restored with it); not those of a group at another machine no one opened (DSH Desktop's
  // archive there).
  const kept = (s: Session) => !s.computer || !!s.own || (!!s.workspace && st.groups.has(s.workspace)) || (!!s.launcher && byId.has(s.launcher));
  // The last at work first, pinned or not: a pin is for the list in use (the user, 2026-11-08).
  const archived = list.filter((s) => s.archived && kept(s)).sort((a, b) => b.updatedAt - a.updatedAt);
  // Out of their place: the workspace and the folder in it, or the directory's name in none.
  for (const s of archived) {
    const p = groupPath(s);
    const w = workspaces.find((w) => w.id === s.workspace && under(p, w.path));
    const r = w && rel(p, w.path);
    where.set(s.id, w ? (r ? `${w.name}/${r}` : w.name) : (p.split("/").filter(Boolean).pop() ?? p));
  }
  const hung = new Map([...st.hung].filter(([at]) => st.rows.has(at)));
  const listed = new Set([...st.rows, ...[...hung.values()].flat().map((s) => s.id), ...archived.map((s) => s.id), ...member.keys()]);
  const unlisted = new Set(all.filter((s) => (s.subagent ? !!s.parent && byId.has(s.parent) && !listed.has(s.parent) : !listed.has(s.id))).map((s) => s.id));
  return { workspaces: nodes, top: nodes, archived, where, deep, kids, runs, hung, unlisted, member };
}

/** Where a channel is listed, as the jump box says it: its workspace, "workspace/group" in a group,
 *  其他's name in none; an archived one where it was (Tree.where). */
export function listedAt(t: Tree, s: Session): string | undefined {
  if (s.archived) return t.where.get(s.id);
  const w = t.workspaces.find((w) => w.id === (s.workspace ?? 0)) ?? t.workspaces.find((w) => w.id === 0);
  if (!w) return undefined;
  const g = s.group ? w.rows.find((r) => r.kind === "folder" && r.f.path === s.group) : undefined;
  return g?.kind === "folder" ? `${w.name}/${g.f.name}` : w.name;
}

/** The workspace listed that holds path (a group path, "<machine>:…" at another machine), as the
 *  server places: the one of the deepest of its folders holding it (one that holds only its own,
 *  Workspace.only, only that folder). None: no workspace does (其他). */
export function groupHolding(nodes: WsNode[], path: string): WsNode | undefined {
  let best: WsNode | undefined;
  let depth = -1;
  for (const w of nodes) {
    if (w.id === 0) continue;
    for (const r of w.roots) {
      if ((r === path || (!w.only && under(path, r))) && r.length > depth) (best = w), (depth = r.length);
    }
  }
  return best;
}

/** The group of workspace w that holds path, as one (none: right in the workspace). */
export function foldersHolding(w: WsNode, path: string): Folder[] {
  const fs = w.rows.flatMap((r) => (r.kind === "folder" && under(path, r.f.path) ? [r.f] : []));
  return fs.sort((a, b) => b.path.length - a.path.length).slice(0, 1);
}

/** The deepest directory all paths are in ("" for none but the root); another machine's paths
 *  ("<machine>:C:/…", "<machine>:/…") keep their machine in front. */
export function commonDir(paths: string[]): string {
  if (!paths.length) return "";
  const split = paths.map((p) => p.split("/").filter(Boolean));
  const first = split[0]!;
  let n = 0;
  while (n < first.length && split.every((p) => p[n] === first[n])) n++;
  // A lone directory is its own parent's folder: its name shows.
  if (paths.every((p) => p === paths[0]) && n > 0) n--;
  return n ? (paths[0]!.startsWith("/") ? "/" : "") + first.slice(0, n).join("/") : "";
}

/** How many sessions a folder, or a group's root, shows while the rest are folded (the user,
 *  2026-11-09): with more, the first so many as listed (the latest, pinned first) and a row for the
 *  rest, opened by hand. One kept (pinned, open, at work, waiting on you) is shown wherever it is.
 *  Not one folded alone: a row for one would hide nothing. */
export const FOLD_SHOW = 5;
export function foldRest(ss: Session[], kept: (s: Session) => boolean, n = FOLD_SHOW): { shown: Session[]; rest: number } {
  if (ss.length <= n + 1) return { shown: ss, rest: 0 };
  const shown = ss.filter((s, i) => i < n || kept(s));
  return shown.length >= ss.length - 1 ? { shown: ss, rest: 0 } : { shown, rest: ss.length - shown.length };
}

/** How many more "还有 N 个" opens a press (the user, 2026-11-22: a few at a time, not all). */
export const FOLD_STEP = 5;

/** foldRest with extra more opened by hand (FOLD_STEP a press). less: all are shown only because
 *  of those, so the row at their foot folds them again. */
export function foldMore(ss: Session[], kept: (s: Session) => boolean, extra: number): { shown: Session[]; rest: number; less: boolean } {
  const f = foldRest(ss, kept, FOLD_SHOW + extra);
  return { ...f, less: f.rest === 0 && extra > 0 && foldRest(ss, kept).rest > 0 };
}

/** A folder's sessions and its folders', as the sidebar shows them: the pinned folders, its own,
 *  the other folders. */
export const folderSessions = (f: Folder): Session[] => [...f.children.filter((c) => c.pinned).flatMap(folderSessions), ...f.sessions, ...f.children.filter((c) => !c.pinned).flatMap(folderSessions)];
/** A folder and those in it, at any depth. */
export const allFolders = (fs: Folder[]): Folder[] => fs.flatMap((f) => [f, ...allFolders(f.children)]);

const latest = (f: Folder) => Math.max(0, ...folderSessions(f).map((s) => s.updatedAt));
/** What a folder is sorted by among those in its group: where it was dragged to, else its latest
 *  session's activity (reorder.ts). */
export const folderKey = (f: Folder, order: Places["order"]) => order[f.path] || latest(f);

/** A session's row and those drawn under it: its subagents at work, its runs' agents, then the
 *  sessions hung under it (dispatched), each with its own. */
const withUnder = (t: Tree, s: Session): Session[] => [s, ...(t.kids.get(s.id) ?? []), ...(t.runs.get(s.id) ?? []).flatMap((r) => r.working)];
export const family = (t: Tree, s: Session): Session[] => [...withUnder(t, s), ...(t.hung.get(s.id) ?? []).flatMap((h) => withUnder(t, h))];

/** A group's sessions as the sidebar draws them: its rows, a folder's sessions where it is. */
const drawnIn = (w: WsNode): Session[] => w.rows.flatMap((r) => (r.kind === "session" ? [r.s] : folderSessions(r.f)));

/** The rows as the sidebar shows them from top to bottom, for Alt+↑↓ and the jump box. */
export const flat = (t: Tree) => t.top.flatMap(drawnIn).flatMap((s) => family(t, s));

/** A guest's list (docs/api.md "身份"): the folder groups given it, each with its folders, as a
 *  non-guest's (kumo, 2026-12-03); the channels given one by one in a group not given (未归类
 *  here) flat under them, no row of their own: the pinned first, then the latest (where dragged
 *  to, else its last activity). */
export function guestTree(t: Tree): Tree {
  const loose = t.top.find((w) => w.id === 0);
  if (!loose) return t;
  const all = drawnIn(loose).sort((a, b) => Number(!!b.pinned) - Number(!!a.pinned) || (b.order || b.updatedAt) - (a.order || a.updatedAt));
  const w: WsNode = { ...loose, name: "", root: "", rows: all.map((s) => ({ kind: "session", s })), count: all.length };
  const swap = (ws: WsNode[]) => ws.map((x) => (x === loose ? w : x));
  return { ...t, workspaces: swap(t.workspaces), top: swap(t.top) };
}
