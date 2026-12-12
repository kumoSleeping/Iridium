import type { ManagedAgent, Status } from "./api/types.gen";

export const BUSY = new Set<Status>(["running", "compacting", "starting"]);
export const WORKING = new Set<Status>([...BUSY, "waiting"]);

// Group by the reader's civil date. A local day across a clock change can be 23 or 25 hours.
const day = (d: Date) => Date.UTC(d.getFullYear(), d.getMonth(), d.getDate()) / 86_400_000;
const two = (n: number) => String(n).padStart(2, "0");
export const dateOf = (d: Date) => [d.getFullYear(), two(d.getMonth() + 1), two(d.getDate())].join("-");
export const timeOf = (d: Date) => two(d.getHours()) + ":" + two(d.getMinutes());

export type AgentGroup = { key: string; rows: ManagedAgent[] };

export function agentGroups(agents: ManagedAgent[], archived: boolean, search: string, now: Date): AgentGroup[] {
  const q = search.trim().toLowerCase();
  const groups = new Map<string, ManagedAgent[]>();
  const today = day(now);
  const rows = agents.filter((a) => !!a.archived === archived && (!q ||
    [a.name, a.agent, a.model, a.node, a.id].some((x) => x?.toLowerCase().includes(q)) ||
    a.in?.some((ch) => ch.name.toLowerCase().includes(q))));
  rows.sort((a, b) => b.updatedAt - a.updatedAt || a.id.localeCompare(b.id));
  const running: ManagedAgent[] = [];
  for (const a of rows) {
    if (!archived && WORKING.has(a.status)) {
      running.push(a);
      continue;
    }
    const date = new Date(a.updatedAt);
    const age = today - day(date);
    const key = !a.updatedAt ? "undated" : age <= 0 ? "today" : age === 1 ? "yesterday"
      : age < 7 ? dateOf(date) : date.getFullYear() === now.getFullYear() ? dateOf(date).slice(0, 7) : String(date.getFullYear());
    if (!groups.has(key)) groups.set(key, []);
    groups.get(key)!.push(a);
  }
  const out = Array.from(groups, ([key, rows]) => ({ key, rows }));
  if (running.length) out.unshift({ key: "working", rows: running });
  return out;
}

/** Shift applies the clicked checkbox's new value over the displayed range. */
export function pickRange(order: string[], picked: Set<string>, id: string, anchor?: string) {
  const from = anchor ? order.indexOf(anchor) : -1;
  const to = order.indexOf(id);
  const ids = from < 0 || to < 0 ? [id] : order.slice(Math.min(from, to), Math.max(from, to) + 1);
  const next = new Set(picked);
  for (const key of ids) picked.has(id) ? next.delete(key) : next.add(key);
  return next;
}

/** The preview includes attached descendants even if the search hid them. The
 * server computes the actual selection and checks every opener again. */
export function affectedAgents(rows: ManagedAgent[], picked: Set<string>, archived: boolean) {
  const children = new Map<string, ManagedAgent[]>();
  for (const row of rows) {
    if (!row.launcher) continue;
    if (!children.has(row.launcher)) children.set(row.launcher, []);
    children.get(row.launcher)!.push(row);
  }
  const seen = new Set(picked);
  for (const id of seen) {
    for (const child of children.get(id) ?? []) seen.add(child.id);
  }
  return rows.filter((r) => seen.has(r.id) && !!r.archived === archived);
}

export type AgentSection = AgentGroup & { top: number; height: number; folded: boolean };

/** Virtual layout offsets for groups; folded groups keep their sticky header but collapse their
 *  list body height to 0 while remaining in the overall selection order. */
export function agentSections(groups: readonly AgentGroup[], folded: ReadonlySet<string>, headHeight: number, rowHeight: number): AgentSection[] {
  let offset = 0;
  return groups.map((g) => {
    const isFolded = folded.has(g.key);
    const top = offset + headHeight;
    const height = isFolded ? 0 : g.rows.length * rowHeight;
    offset = top + height;
    return { ...g, top, height, folded: isFolded };
  });
}

/** Selects all ids in target; if every id in target is already picked, deselects them instead. */
export function toggleBatch(picked: ReadonlySet<string>, target: readonly string[]): Set<string> {
  if (!target.length) return new Set(picked);
  const allPicked = target.every((id) => picked.has(id));
  const next = new Set(picked);
  for (const id of target) allPicked ? next.delete(id) : next.add(id);
  return next;
}

/** All agent IDs from groupKey through the end of groups (empty for "working"). */
export function olderFromGroup(groups: readonly AgentGroup[], groupKey: string): string[] {
  if (groupKey === "working") return [];
  const idx = groups.findIndex((g) => g.key === groupKey);
  if (idx < 0) return [];
  return groups.slice(idx).flatMap((g) => g.rows.map((a) => a.id));
}

/** All agent IDs from row id through the end of groups (empty for rows in "working"). */
export function olderFromRow(groups: readonly AgentGroup[], id: string): string[] {
  for (let i = 0; i < groups.length; i++) {
    const g = groups[i]!;
    const at = g.rows.findIndex((a) => a.id === id);
    if (at < 0) continue;
    if (g.key === "working") return [];
    return [
      ...g.rows.slice(at).map((a) => a.id),
      ...groups.slice(i + 1).flatMap((later) => later.rows.map((a) => a.id)),
    ];
  }
  return [];
}

/** Non-working row IDs whose entire suffix through the end of groups is currently picked.
 *  Scans backward from the tail and stops at the first unpicked row. */
export function olderPickedSet(groups: readonly AgentGroup[], picked: ReadonlySet<string>): Set<string> {
  const out = new Set<string>();
  for (let i = groups.length - 1; i >= 0; i--) {
    const g = groups[i]!;
    if (g.key === "working") break;
    for (let j = g.rows.length - 1; j >= 0; j--) {
      const id = g.rows[j]!.id;
      if (!picked.has(id)) return out;
      out.add(id);
    }
  }
  return out;
}
