// Cross-node member rights inside a single person card and invite form (kumo #1, #14, #114, #178, #524):
// each linked Iridium where the caller is a Member (Admin+Bash) is switched via a compact horizontal
// node bar and edited in place, writing to that peer's incoming Link roster for this node while
// keeping each node autonomous.
import { useEffect, useMemo, useState, type ReactNode } from "react";
import { useQueryClient, type QueryClient } from "@tanstack/react-query";
import { api, apiAt, clientAt } from "./api/client";
import { useQuery } from "./api/query";
import type { Agent, AgentInfo, App, Apps, Guilds, MachineAccess, Me, PeerGrant, PendingPeerGrant } from "./api/types.gen";
import { agentsQ, appsQ, farGuildsQ, meQ, settingsQ, useApps, useMe, useSettings } from "./data";
import { shownGroup, type Shown } from "./guest";
import { t } from "./i18n";
import { orderByLink } from "./linkorder";
import { accessQ } from "./machineroster";
import { EMPTY_LINK_DEFAULT, ResetKey, Rights, rowOf, type Row } from "./memberparts";
import { NODE_TYPE } from "./node";
import { isMember, serverAhead } from "./server";
import { errText, toast } from "./toast";
import { agentName, AGENTS, cn, PeerFace, ServerFace } from "./ui";
import { PillTab, PillTabTrack } from "./pills";

export type ManageablePeer = {
  id: string;
  name: string;
  avatar?: string;
  online: boolean;
  app: App;
};

function manageablePeersFrom(apps: App[], order?: string[]): ManageablePeer[] {
  const raw = apps.filter((a) => a.type === NODE_TYPE && isMember(a) && !a.inOnly);
  const ordered = orderByLink(raw, order, (a) => a.id).map((a) => ({
    id: a.id,
    name: a.name,
    ...(a.avatar ? { avatar: a.avatar } : {}),
    online: !!a.online,
    app: a,
  }));
  // Online peers first, offline peers second (preserving linkOrder within each group).
  return [...ordered.filter((p) => p.online), ...ordered.filter((p) => !p.online)];
}

/** Linked nodes where the current login has Member (Admin+Bash) rights and can edit Link rosters. */
export function useManageablePeers(): ManageablePeer[] {
  const apps = useApps().data?.apps ?? [];
  const order = useSettings().data?.linkOrder;
  return useMemo(() => manageablePeersFrom(apps, order), [apps, order]);
}

/** Prefetch manageable peers' Link metadata and incoming Link rosters ahead of opening a member card
 *  or invite form (AGENTS.md UI rule: data warm before unfolding, never flashing empty then jumping). */
export function peerMembersAhead(qc: QueryClient): void {
  const me = qc.getQueryData<Me | null>(meQ.queryKey);
  const selfNode = me?.node;
  const apps = qc.getQueryData<Apps | null>(appsQ.queryKey)?.apps ?? [];
  const order = qc.getQueryData<{ linkOrder?: string[] }>(settingsQ.queryKey)?.linkOrder;
  if (!selfNode) return;
  for (const p of manageablePeersFrom(apps, order)) {
    if (!p.online) continue;
    void serverAhead(p.id);
    const peerClient = clientAt(p.id);
    const cached = peerClient.getQueryData<Apps | null>(appsQ.queryKey);
    const prefetchRoster = (peerApps: Apps | null | undefined) => {
      const peerLink = peerApps?.links?.find((l) => l.app === selfNode);
      if (peerLink) void peerClient.prefetchQuery(accessQ(`link:${peerLink.id}`));
    };
    if (cached) {
      prefetchRoster(cached);
    } else {
      void peerClient.fetchQuery({ ...appsQ, meta: { inside: true } }).then(prefetchRoster, () => {});
    }
  }
}

function peerShownGroups(g: Guilds | null | undefined): Shown[] {
  return (g?.guilds ?? []).map((x) => shownGroup(x));
}

function peerKinds(peer: ManageablePeer, agents?: AgentInfo[] | null): string[] {
  const list = agents?.map((a) => a.agent).filter((k): k is Agent => AGENTS.includes(k as Agent));
  if (list && list.length > 0) return list;
  const offered = peer.app.received?.offered?.filter((k): k is Agent => AGENTS.includes(k as Agent));
  if (offered && offered.length > 0) return offered;
  return AGENTS;
}

function rowsEqual(a: Row, b: Row): boolean {
  if (a.admin !== b.admin || a.all !== b.all) return false;
  const gA = a.all ? [] : [...a.guilds].sort((x, y) => x - y);
  const gB = b.all ? [] : [...b.guilds].sort((x, y) => x - y);
  if (gA.length !== gB.length || gA.some((v, i) => v !== gB[i])) return false;
  const hA = [...a.harness].sort();
  const hB = [...b.harness].sort();
  return hA.length === hB.length && hA.every((v, i) => v === hB[i]);
}

function peerSyncErrorText(code?: string): string {
  switch (code) {
    case "no_admin":
      return t("members.peerSyncErr.no_admin");
    case "no_link":
      return t("members.peerSyncErr.no_link");
    case "inviter_gone":
      return t("members.peerSyncErr.inviter_gone");
    default:
      return code || "";
  }
}

function peerGrantSummary(g?: PeerGrant): string {
  if (!g) return "";
  const parts: string[] = [];
  if (g.admin) parts.push(t("members.adminTag"));
  if (g.harness?.includes("*")) {
    parts.push(`${t("members.all")} Harness`);
  } else if (g.harness?.length) {
    parts.push(g.harness.map((k) => agentName(k as Agent)).join("、"));
  }
  if (g.all) {
    parts.push(t("members.allGroups"));
  } else if (g.guilds?.length) {
    parts.push(t("members.groupCount", { n: g.guilds.length }));
  }
  return parts.join(" · ");
}

function PendingPeerGrantBanner({ pending, onCancel, nodeLabel }: { pending: PendingPeerGrant; onCancel: () => void; nodeLabel?: string }) {
  const failed = pending.state === "failed";
  const reason = failed ? peerSyncErrorText(pending.error) : "";
  const summary = peerGrantSummary(pending.grant);
  return (
    <div
      data-pending-peer-grant={pending.node}
      data-pending-state={pending.state}
      className={cn(
        "mt-1.5 flex items-start gap-2 rounded-md px-2 py-1 text-xs",
        failed ? "bg-err/10 text-err" : "bg-need/10 text-need",
      )}
    >
      <span className="min-w-0 flex-1 break-words leading-4">
        {nodeLabel ? `${nodeLabel} · ` : ""}
        {failed ? t("members.peerSyncFailed") : t("members.peerSyncPending")}
        {reason ? ` · ${reason}` : ""}
        {summary ? ` · ${summary}` : ""}
      </span>
      <button
        type="button"
        onClick={onCancel}
        className="g-press shrink-0 rounded px-1.5 py-0.5 text-xs font-medium text-ink-2 hover:g-picked hover:text-ink"
      >
        {failed ? t("members.peerSyncDismiss") : t("members.peerSyncCancel")}
      </button>
    </div>
  );
}

/** One manageable peer's Link roster row for `who` ("<self>/<login>"), edited inside the active tab. */
function PeerMemberBlock({ peer, who, selfNode }: { peer: ManageablePeer; who: string; selfNode: string }) {
  const qc = useQueryClient();
  const peerClient = clientAt(peer.id);
  const peerApi = apiAt(peer.id);
  const pending = useApps().data?.pendingPeerGrants?.find((g) => g.who === who && g.node === peer.id);
  const login = who.includes("/") ? who.slice(who.indexOf("/") + 1) : who;

  useEffect(() => {
    if (peer.online) void serverAhead(peer.id);
  }, [peer.id, peer.online]);

  const peerApps = useQuery({ ...appsQ, enabled: peer.online, meta: { inside: true } }, peerClient).data;
  const peerAgents = useQuery({ ...agentsQ, enabled: peer.online, meta: { inside: true } }, peerClient).data;
  const peerGuilds = useQuery({ ...farGuildsQ, enabled: peer.online, meta: { inside: true } }, peerClient).data;

  const peerLink = peerApps?.links?.find((l) => l.app === selfNode);
  const machine = peerLink ? `link:${peerLink.id}` : "";
  const access = useQuery({ ...accessQ(machine), enabled: peer.online && !!machine }, peerClient);

  const [draft, setDraft] = useState<Row | null | undefined>(undefined);
  const own = draft !== undefined ? (draft ?? undefined) : rowOf(access.data?.users?.find((u) => u.who === who));
  const deflt = rowOf(access.data?.users?.find((u) => u.who === `${selfNode}/*`)) ?? EMPTY_LINK_DEFAULT;
  const shown = own ?? deflt;
  const groups = useMemo(() => peerShownGroups(peerGuilds), [peerGuilds]);
  const kinds = useMemo(() => peerKinds(peer, peerAgents), [peer, peerAgents]);

  const cancelPending = () => {
    if (!login) return;
    void api.cancelPeerGrant(peer.id, login).then(
      () => void qc.invalidateQueries({ queryKey: ["apps"] }),
      (e) => toast(t("guest.failed"), { error: true, description: errText(e) }),
    );
  };

  if (!peer.online) {
    return (
      <div data-peer-rights={peer.id} className="pt-1">
        <div className="flex h-8 items-center text-xs text-ink-3">{t("server.offline")}</div>
        {pending && <PendingPeerGrantBanner pending={pending} onCancel={cancelPending} />}
      </div>
    );
  }

  // Wait silently while peer metadata loads instead of showing a false "no link" error.
  if (peerApps === undefined) {
    return pending ? (
      <div data-peer-rights={peer.id} className="pt-1">
        <PendingPeerGrantBanner pending={pending} onCancel={cancelPending} />
      </div>
    ) : null;
  }

  if (!machine) {
    return (
      <div data-peer-rights={peer.id} className="pt-1">
        {pending ? (
          <PendingPeerGrantBanner pending={pending} onCancel={cancelPending} />
        ) : (
          <div className="flex h-8 items-center text-xs text-ink-3">{t("members.peerSyncErr.no_link")}</div>
        )}
      </div>
    );
  }

  const save = (patch: Partial<Row>) => {
    const next: Row = { ...shown, ...patch };
    setDraft(next);
    const body = {
      admin: next.admin,
      bash: next.admin,
      all: next.all,
      guilds: next.all ? [] : next.guilds,
      harness: next.harness,
    };
    void peerApi
      .setAccess(machine, who, body)
      .then(
        async (saved) => {
          peerClient.setQueryData<MachineAccess>(accessQ(machine).queryKey, (prev) => {
            if (!prev) return prev;
            const entry = { ...body, ...saved, who };
            const exists = prev.users.some((u) => u.who === who);
            return { ...prev, users: exists ? prev.users.map((u) => (u.who === who ? entry : u)) : [...prev.users, entry] };
          });
          setDraft(undefined);
          if (pending && login) {
            void api.cancelPeerGrant(peer.id, login).then(() => qc.invalidateQueries({ queryKey: ["apps"] }), () => {});
          }
          await peerClient.invalidateQueries({ queryKey: accessQ(machine).queryKey });
        },
        (e) => {
          setDraft(undefined);
          toast(t("guest.failed"), { error: true, description: errText(e) });
        },
      );
  };

  const reset = () => {
    setDraft(null);
    void peerApi.revokeAccess(machine, who).then(
      async () => {
        peerClient.setQueryData<MachineAccess>(accessQ(machine).queryKey, (prev) =>
          prev ? { ...prev, users: prev.users.filter((u) => u.who !== who) } : prev,
        );
        setDraft(undefined);
        if (pending && login) {
          void api.cancelPeerGrant(peer.id, login).then(() => qc.invalidateQueries({ queryKey: ["apps"] }), () => {});
        }
        await peerClient.invalidateQueries({ queryKey: accessQ(machine).queryKey });
      },
      (e) => {
        setDraft(undefined);
        toast(t("guest.failed"), { error: true, description: errText(e) });
      },
    );
  };

  const statusAside =
    access.data !== undefined
      ? own
        ? <ResetKey onClick={reset} />
        : <span className="shrink-0 text-[11px] text-ink-3">{t("members.default")}</span>
      : undefined;

  return (
    <div data-peer-rights={peer.id}>
      {pending && <PendingPeerGrantBanner pending={pending} onCancel={cancelPending} />}
      {access.data !== undefined && (
        <Rights
          kind="peer"
          row={shown}
          put={save}
          kinds={kinds}
          groups={groups}
          groupIds={groups.map((g) => g.id)}
          aside={statusAside}
        />
      )}
    </div>
  );
}

/** Orphaned pending/failed peer grant (e.g. caller lost admin permission on that peer after inviting). */
function OrphanPeerGrantBlock({ pending, who }: { pending: PendingPeerGrant; who: string }) {
  const qc = useQueryClient();
  const login = who.includes("/") ? who.slice(who.indexOf("/") + 1) : who;
  const cancelPending = () => {
    if (!login) return;
    void api.cancelPeerGrant(pending.node, login).then(
      () => void qc.invalidateQueries({ queryKey: ["apps"] }),
      (e) => toast(t("guest.failed"), { error: true, description: errText(e) }),
    );
  };
  return (
    <div data-peer-rights={pending.node} className="pt-1">
      <PendingPeerGrantBanner pending={pending} onCancel={cancelPending} />
    </div>
  );
}

function rowFromPeerGrant(g: PeerGrant): Row {
  return {
    admin: !!g.admin,
    all: !!g.all,
    guilds: g.guilds ?? [],
    harness: g.harness ?? [],
    shareLink: false,
  };
}

function peerGrantFromRow(node: string, r: Row): PeerGrant {
  return {
    node,
    admin: r.admin,
    bash: r.admin,
    all: r.all,
    guilds: r.all ? [] : r.guilds,
    harness: r.harness,
  };
}

function InvitePeerBlock({ peer, selfNode, grant, onChange }: { peer: ManageablePeer; selfNode: string; grant?: PeerGrant; onChange: (next: PeerGrant | null) => void }) {
  const peerClient = clientAt(peer.id);

  useEffect(() => {
    if (peer.online) void serverAhead(peer.id);
  }, [peer.id, peer.online]);

  const peerApps = useQuery({ ...appsQ, enabled: peer.online, meta: { inside: true } }, peerClient).data;
  const peerAgents = useQuery({ ...agentsQ, enabled: peer.online, meta: { inside: true } }, peerClient).data;
  const peerGuilds = useQuery({ ...farGuildsQ, enabled: peer.online, meta: { inside: true } }, peerClient).data;
  const peerLink = peerApps?.links?.find((l) => l.app === selfNode);
  const machine = peerLink ? `link:${peerLink.id}` : "";
  const access = useQuery({ ...accessQ(machine), enabled: peer.online && !!machine }, peerClient);

  const deflt = rowOf(access.data?.users?.find((u) => u.who === `${selfNode}/*`)) ?? EMPTY_LINK_DEFAULT;
  const shown = grant ? rowFromPeerGrant(grant) : deflt;
  const groups = useMemo(() => peerShownGroups(peerGuilds), [peerGuilds]);
  const kinds = useMemo(() => peerKinds(peer, peerAgents), [peer, peerAgents]);

  if (!peer.online) {
    return (
      <div data-invite-peer={peer.id} className="pt-1 opacity-70">
        <div className="flex h-8 items-center text-xs text-ink-3">{t("server.offline")}</div>
        {grant && <Rights kind="peer" row={shown} kinds={kinds} groups={groups} groupIds={groups.map((g) => g.id)} />}
      </div>
    );
  }

  if (peerApps === undefined) return null;

  if (!machine) {
    return (
      <div data-invite-peer={peer.id} className="flex h-8 items-center pt-1 text-xs text-ink-3">
        {t("members.peerSyncErr.no_link")}
      </div>
    );
  }

  const statusAside =
    access.data !== undefined
      ? grant
        ? <ResetKey onClick={() => onChange(null)} />
        : <span className="shrink-0 text-[11px] text-ink-3">{t("members.default")}</span>
      : undefined;

  return (
    <div data-invite-peer={peer.id}>
      {access.data !== undefined && (
        <Rights
          kind="peer"
          row={shown}
          put={(patch: Partial<Row>) => {
            const next: Row = { ...shown, ...patch };
            onChange(rowsEqual(next, deflt) ? null : peerGrantFromRow(peer.id, next));
          }}
          kinds={kinds}
          groups={groups}
          groupIds={groups.map((g) => g.id)}
          aside={statusAside}
        />
      )}
    </div>
  );
}

type TabBadge = "failed" | "pending" | "custom" | "default";

function NodeTabButton({
  id,
  name,
  face,
  active,
  badge,
  offline,
  onPick,
}: {
  id: string;
  name: string;
  face: ReactNode;
  active: boolean;
  badge?: TabBadge;
  offline?: boolean;
  onPick: (id: string) => void;
}) {
  return (
    <PillTab
      active={active}
      muted={offline}
      data-node-tab={id}
      data-node-badge={badge}
      onClick={() => onPick(id)}
    >
      {face}
      <span className="max-w-28 truncate">{name}</span>
      {badge === "failed" && <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-err" />}
      {badge === "pending" && <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-need" />}
      {badge === "custom" && <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-(--run)" />}
      {badge === "default" && <span className="shrink-0 text-[10.5px] font-normal text-ink-3">{t("members.default")}</span>}
    </PillTab>
  );
}

/** One peer tab inside MemberNodeRights: reflects live custom vs 默认 state (green dot vs 默认). */
function PeerMemberTab({
  peer,
  who,
  selfNode,
  pending,
  active,
  onPick,
}: {
  peer: ManageablePeer;
  who: string;
  selfNode: string;
  pending?: PendingPeerGrant;
  active: boolean;
  onPick: (id: string) => void;
}) {
  const peerClient = clientAt(peer.id);
  const peerApps = useQuery({ ...appsQ, enabled: peer.online, meta: { inside: true } }, peerClient).data;
  const peerLink = peerApps?.links?.find((l) => l.app === selfNode);
  const machine = peerLink ? `link:${peerLink.id}` : "";
  const access = useQuery({ ...accessQ(machine), enabled: peer.online && !!machine }, peerClient).data;

  let badge: TabBadge | undefined;
  if (pending) {
    badge = pending.state === "failed" ? "failed" : "pending";
  } else if (peer.online && access !== undefined) {
    badge = access.users.some((u) => u.who === who) ? "custom" : "default";
  }

  return (
    <NodeTabButton
      id={peer.id}
      name={peer.name}
      face={<PeerFace src={peer.avatar} id={peer.id} name={peer.name} size={16} />}
      active={active}
      badge={badge}
      offline={!peer.online}
      onPick={onPick}
    />
  );
}

function NodeTabTrack({ count, children }: { count: number; children: ReactNode }) {
  return (
    <PillTabTrack count={count} data-node-switcher="" className="mb-1.5 border-b border-edge pb-2">
      {children}
    </PillTabTrack>
  );
}

/** Unified local + cross-node member rights with top horizontal node switcher (kumo #524 Option B). */
export function MemberNodeRights({
  who,
  row,
  put,
  kinds,
  groups,
}: {
  who: string;
  row: Row;
  put?: (p: Partial<Row>) => void;
  kinds: string[];
  groups: Shown[];
}) {
  const qc = useQueryClient();
  const me = useMe().data;
  const data = useApps().data;
  const selfNode = me?.node ?? "";
  const ownName = data?.ownName || t("settings.local");
  const peers = useManageablePeers();
  const apps = data?.apps ?? [];
  const pendingForWho = (data?.pendingPeerGrants ?? []).filter((g) => g.who === who);
  const orphaned = pendingForWho.filter((g) => !peers.some((p) => p.id === g.node));
  const [active, setActive] = useState("local");

  const validIds = useMemo(
    () => new Set(["local", ...peers.map((p) => p.id), ...orphaned.map((g) => g.node)]),
    [peers, orphaned],
  );
  const current = validIds.has(active) ? active : "local";

  if (!selfNode || (peers.length === 0 && orphaned.length === 0)) {
    return <Rights kind="person" row={row} put={put} kinds={kinds} groups={groups} groupIds={groups.map((g) => g.id)} />;
  }

  const activePeer = peers.find((p) => p.id === current);
  const activeOrphan = orphaned.find((g) => g.node === current);
  const hiddenPending = pendingForWho.filter((g) => g.node !== current);
  const login = who.includes("/") ? who.slice(who.indexOf("/") + 1) : who;

  const cancelPending = (node: string) => {
    if (!login) return;
    void api.cancelPeerGrant(node, login).then(
      () => void qc.invalidateQueries({ queryKey: ["apps"] }),
      (e) => toast(t("guest.failed"), { error: true, description: errText(e) }),
    );
  };

  return (
    <div data-member-node-rights="">
      <NodeTabTrack count={1 + peers.length + orphaned.length}>
        <NodeTabButton
          id="local"
          name={ownName}
          face={<ServerFace here size={16} />}
          active={current === "local"}
          onPick={setActive}
        />
        {peers.map((p) => (
          <PeerMemberTab
            key={p.id}
            peer={p}
            who={who}
            selfNode={selfNode}
            pending={pendingForWho.find((g) => g.node === p.id)}
            active={current === p.id}
            onPick={setActive}
          />
        ))}
        {orphaned.map((g) => {
          const app = apps.find((a) => a.id === g.node);
          const name = app?.name || g.node;
          return (
            <NodeTabButton
              key={g.node}
              id={g.node}
              name={name}
              face={<PeerFace src={app?.avatar} id={g.node} name={name} size={16} />}
              active={current === g.node}
              badge={g.state === "failed" ? "failed" : "pending"}
              onPick={setActive}
            />
          );
        })}
      </NodeTabTrack>
      {current === "local" && (
        <div data-local-rights="">
          <Rights kind="person" row={row} put={put} kinds={kinds} groups={groups} groupIds={groups.map((g) => g.id)} />
        </div>
      )}
      {activePeer && <PeerMemberBlock key={activePeer.id} peer={activePeer} who={who} selfNode={selfNode} />}
      {activeOrphan && <OrphanPeerGrantBlock key={activeOrphan.node} pending={activeOrphan} who={who} />}
      {hiddenPending.map((g) => {
        const peerName = peers.find((p) => p.id === g.node)?.name || apps.find((a) => a.id === g.node)?.name || g.node;
        return <PendingPeerGrantBanner key={g.node} pending={g} nodeLabel={peerName} onCancel={() => cancelPending(g.node)} />;
      })}
    </div>
  );
}

/** Unified local + cross-node invite rights with top horizontal node switcher (kumo #524 Option B). */
export function InviteNodeRights({
  row,
  put,
  kinds,
  groups,
  peers: value,
  setPeers,
}: {
  row: Row;
  put: (p: Partial<Row>) => void;
  kinds: string[];
  groups: Shown[];
  peers: PeerGrant[];
  setPeers: (next: PeerGrant[]) => void;
}) {
  const me = useMe().data;
  const data = useApps().data;
  const selfNode = me?.node ?? "";
  const ownName = data?.ownName || t("settings.local");
  const manageable = useManageablePeers();
  const [active, setActive] = useState("local");

  const validIds = useMemo(() => new Set(["local", ...manageable.map((p) => p.id)]), [manageable]);

  if (!selfNode || manageable.length === 0) {
    return <Rights kind="person" row={row} put={put} kinds={kinds} groups={groups} groupIds={groups.map((g) => g.id)} />;
  }

  const current = validIds.has(active) ? active : "local";
  const activePeer = manageable.find((p) => p.id === current);
  const update = (node: string, next: PeerGrant | null) => {
    const rest = value.filter((g) => g.node !== node);
    setPeers(next ? [...rest, next] : rest);
  };

  return (
    <div data-invite-node-rights="">
      <NodeTabTrack count={1 + manageable.length}>
        <NodeTabButton
          id="local"
          name={ownName}
          face={<ServerFace here size={16} />}
          active={current === "local"}
          onPick={setActive}
        />
        {manageable.map((p) => (
          <NodeTabButton
            key={p.id}
            id={p.id}
            name={p.name}
            face={<PeerFace src={p.avatar} id={p.id} name={p.name} size={16} />}
            active={current === p.id}
            badge={value.some((g) => g.node === p.id) ? "custom" : p.online ? "default" : undefined}
            offline={!p.online}
            onPick={setActive}
          />
        ))}
      </NodeTabTrack>
      {current === "local" && (
        <div data-local-rights="">
          <Rights kind="person" row={row} put={put} kinds={kinds} groups={groups} groupIds={groups.map((g) => g.id)} />
        </div>
      )}
      {activePeer && (
        <InvitePeerBlock
          key={activePeer.id}
          peer={activePeer}
          selfNode={selfNode}
          grant={value.find((g) => g.node === activePeer.id)}
          onChange={(next) => update(activePeer.id, next)}
        />
      )}
    </div>
  );
}
