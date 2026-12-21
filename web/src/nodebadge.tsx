// What is not on this Iridium carries its node's face at its own face's lower right (kumo,
// 2026-12-08, docs/node.md "目标"): an agent or a person of another Iridium linked here, a session
// that Iridium runs, its channels and groups. No "Link" in words: pointed at, the node's name; a
// card, a line 节点：<name>. The node's face, none given its name's first letter on a disc of its
// colour (PeerFace; kumo, 2026-12-08: not Iridium's mark); not connected, greyed. One badge (NodeBadge), one lookup (useNode: a row's node, node.ts nodeOf;
// an ID's, who.ts).
import type { ReactNode } from "react";
import type { NodeRows } from "./api/types.gen";
import { useApps } from "./data";
import { t } from "./i18n";
import { badgeSize, nodeIn, nodeOf, type NodeInfo, type Placed } from "./node";
import { useCarried, useListRow, useSession } from "./store";
import { cn, PeerFace, Tip } from "./ui";
import { localSession, pairOf, selfNode, who } from "./who";

/** The node x is on: a row's own word (node.ts nodeOf), else its ID's node (who.ts), an agent's of
 *  this Iridium by its session's row (a session a node runs for this one); undefined: this
 *  Iridium. */
export function useNode(x: Placed): NodeInfo | undefined {
  const apps = useApps().data?.apps;
  const rows = useCarried<NodeRows>("noderows");
  const agent = localSession(x);
  const st = useSession(agent ?? null);
  const row = useListRow(agent);
  // A bound pair's login of the other node is the one here (who.ts): no node.
  const own = pairOf(x) ? selfNode() : nodeOf(x);
  const id = own ? (own === selfNode() ? undefined : own) : who(x).node || st?.node || row?.node;
  return id && id !== selfNode() ? nodeIn(id, apps, rows) : undefined;
}

/** The node's face on a face's lower right, ringed in the colour under it; pointed at, its name.
 *  size: the badge's own (node.ts badgeSize of the face's). Its parent is positioned. */
export function NodeBadge({ node, size }: { node: NodeInfo; size: number }) {
  const out = -Math.round(size / 4);
  return (
    <Tip label={node.name}>
      <span
        role="img"
        aria-label={node.name}
        data-node={node.id}
        className={cn("absolute grid rounded-full transition-[opacity,filter] duration-(--dur-2)", !node.online && "opacity-50 grayscale")}
        style={{ right: out, bottom: out, boxShadow: "0 0 0 1.5px var(--row-bg, var(--paper))" }}
      >
        <PeerFace src={node.face} size={size} id={node.id} name={node.name} />
      </span>
    </Tip>
  );
}

/** Formats a non-local member's display name as "<node>/<name>" (e.g. "otae/kumo") without
 *  duplicating the prefix if already present; local members (no node) stay unchanged. */
export function nodeName(name: string, node?: Pick<NodeInfo, "name">): string {
  if (!node?.name || !name) return name;
  const prefix = `${node.name}/`;
  return name.startsWith(prefix) ? name : `${prefix}${name}`;
}

/** Strips a leading "<node>/" prefix when a visual NodeChip is already rendered beside the name. */
export function stripNodePrefix(name: string, node?: Pick<NodeInfo, "name">): string {
  if (!node?.name || !name) return name;
  const prefix = `${node.name}/`;
  return name.startsWith(prefix) ? name.slice(prefix.length) : name;
}

/** Only people use a platform prefix. An agent is called by its channel nickname. */
export function useNodeName(of: Placed, name: string): string {
  const node = useNode(of);
  return who(of).kind === "agent" ? name : nodeName(name, node);
}

/** Inline pill container showing a remote node's circular PeerFace + server name (kumo, 2026-12-22):
 *  only drawn for non-local nodes; offline nodes automatically fade to greyscale; long names truncate
 *  with a hover Tip. */
export function NodeChip({ node, compact, className }: { node?: NodeInfo; compact?: boolean; className?: string }) {
  if (!node) return null;
  const tip = node.online ? node.name : `${node.name} · ${nodeStateText(node)}`;
  return (
    <Tip label={tip}>
      <span
        data-node-chip={node.id}
        aria-label={node.name}
        className={cn(
          "g-tag inline-flex max-w-[114px] shrink-0 items-center rounded-full bg-fill/55 font-medium text-ink-2 select-none transition-[opacity,filter] duration-(--dur-2)",
          compact ? "h-[17px] gap-1 pr-1.5 pl-[2px] text-[10.5px] leading-none" : "h-[19px] gap-1 pr-1.5 pl-[2.5px] text-[11px] leading-none",
          !node.online && "opacity-50 grayscale",
          className,
        )}
      >
        <PeerFace src={node.face} size={compact ? 13 : 14} id={node.id} name={node.name} />
        <span className="min-w-0 truncate">{node.name}</span>
      </span>
    </Tip>
  );
}

/** Convenience wrapper resolving a Placed entity's node before rendering NodeChip. */
export function NodeChipOf({ of, compact, className }: { of?: Placed; compact?: boolean; className?: string }) {
  const node = useNode(of);
  return <NodeChip node={node} compact={compact} className={className} />;
}

/** The badge alone, of the node of is on, for a face's own positioned box (size: the face's);
 *  nothing for this Iridium's. */
export function NodeOn({ of, size }: { of: Placed; size: number }) {
  const node = useNode(of);
  return node ? <NodeBadge node={node} size={badgeSize(size)} /> : null;
}

/** A card's node indicator: unified NodeChip, plus · 对方版本过旧 while it is refused as of another
 *  version (docs/link.md "版本"). Nothing for this Iridium's. */
export function NodeLine({ node }: { node?: NodeInfo }) {
  if (!node) return null;
  return (
    <span className="mt-1.5 inline-flex max-w-full flex-wrap items-center gap-1.5 text-xs leading-5 text-ink-3">
      <NodeChip node={node} />
      {node.old && <span className="text-err">{`· ${oldText(node.old)}`}</span>}
    </span>
  );
}

/** A node's connection refused as of another version (NodeInfo.old), in a word. */
export const oldText = (old: string) => t(old === "here" ? "code.here_old" : "code.peer_old");

/** A group's mark (its server/folder icon) with its linked node's avatar tucked at the lower-right
 *  corner, optionally followed inline by a trailing mark such as the remote group's custom avatar
 *  (kumo, 2026-12-14: [Server+node badge] when untitled, [Server+node badge] [group avatar] when
 *  the remote group has its own avatar). */
export function NodeGroupMark({ node, after, children }: { node?: NodeInfo; after?: ReactNode; children: ReactNode }) {
  if (!node) return <>{children}</>;
  const badge = (
    <span className="relative inline-grid size-4.5 shrink-0 place-items-center">
      {children}
      <Tip label={node.name}>
        <span
          role="img"
          aria-label={node.name}
          data-node={node.id}
          className={cn(
            "absolute inline-grid shrink-0 overflow-hidden rounded-full transition-[opacity,filter] duration-(--dur-2)",
            !node.online && "opacity-50 grayscale",
          )}
          style={{ right: -3, bottom: -2, background: "var(--row-bg, var(--paper))", boxShadow: "0 0 0 1.5px var(--row-bg, var(--paper))" }}
        >
          <PeerFace src={node.face} size={10} id={node.id} name={node.name} />
        </span>
      </Tip>
    </span>
  );
  if (!after) return badge;
  return (
    <span className="inline-flex shrink-0 items-center gap-1.5">
      {badge}
      {after}
    </span>
  );
}

/** A node's link state in words: 已连接 / 更新中 / 已断开. */
export function nodeStateText(node: Pick<NodeInfo, "online" | "updating">): string {
  return node.online ? t("group.connected") : node.updating ? t("top.updating") : t("status.offline");
}

/** After a group's name: 更新中 / 已断开 while its node is not connected, or its computer (off); 同步中
 *  while its node is connected and cached offline rows are being refreshed. */
export function NodeGroupState({ node, off, syncing }: { node?: NodeInfo; off?: boolean; syncing?: boolean }) {
  const label = off ? t("status.offline") : node && !node.online ? nodeStateText(node) : syncing ? t("status.syncing") : undefined;
  if (!label) return null;
  return <span className="g-fade ml-2 shrink-0 text-xs font-normal text-ink-3">{label}</span>;
}
