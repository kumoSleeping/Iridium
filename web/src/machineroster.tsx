// Who may use a machine (docs/access.md): one roster for every machine — this Iridium (host), an
// outgoing Link (link:<id>), a computer, a credential (secret:<NAME>). Each row a face, a name, a
// faint line and its tier on the same key; a Link's first row is the other node's default access
// (<node>/*), and its logins with no row of their own inherit its tier. The first rows shown, the
// rest under the sidebar's "还有 N 个"; at its foot, adding one.
import { useQueries, useQuery } from "./api/query";
import { Menu } from "@base-ui/react/menu";
import { ArrowRightLeft, ArrowUpRight, ChevronDown, UsersRound } from "lucide-react";
import { useQueryClient } from "@tanstack/react-query";
import { errText, toast } from "./toast";
import { useState, type ReactNode } from "react";
import { api } from "./api/client";
import type { Agent, ComputerNode, Login, MachineGrant, ServerLink } from "./api/types.gen";
import { ofWeb } from "./apps";
import { isSeat } from "./chat/channel/setup";
import { CHOOSE_KEY } from "./choose";
import { personPattern, useBinds, who } from "./who";
import { useFolderColors } from "./colors";
import { canUseAll, isMaster, useApps, useMachines, useMe } from "./data";
import { AccessPopover, canEditAccess, shownGroup, tierCaps, tierLabel, useLabel, type BindTo, type Shown, type UseRoster } from "./guest";
import { useGuilds } from "./guilds";
import { t } from "./i18n";
import { AddItemRow, Disc, ItemRow, Seen } from "./itemrow";
import { Unfold } from "./rows";
import { MenuItems, MoreRow } from "./sidebar";
import { AGENTS, Avatar, cn, IrMark, MENU_ITEM, MenuPortal } from "./ui";

/** A machine's roster (GET machines/{m}/access); written by useAccessWrite, which drops it. */
export const accessQ = (machine: string) => ({
  queryKey: ["machineAccess", machine] as const,
  queryFn: () => api.access(machine),
  staleTime: 10_000,
  // A page of the settings' window: asked for as its key is pointed at (its row's ahead).
  meta: { inside: true },
});
export const linkAccessQ = (id: string) => accessQ("link:" + id);
export const peerLoginsQ = (node: string) => ({
  queryKey: ["nodeLogins", node] as const,
  queryFn: () => api.nodeLogins(node),
  staleTime: 15_000,
  meta: { inside: true },
});

/** The rows shown before "还有 N 个" (the wildcard row apart). */
const SHOWN = 4;

const box = "g-field no-ring h-9 min-w-0 flex-1 rounded-md px-2 text-sm";

/** A row's tier, the same key on every row: the tier and a chevron where it may be changed (or
 *  这是我 offered); faint where it follows the wildcard row. */
export const TIER_KEY = cn(CHOOSE_KEY, "h-8 max-w-44 shrink-0 text-xs pointer-coarse:h-9");

function TierKey({ label, faint, live, props }: { label: string; faint?: boolean; live: boolean; props?: Record<string, unknown> }) {
  const onClick = props?.onClick as ((e: React.MouseEvent) => void) | undefined;
  return (
    <button
      type="button"
      {...props}
      disabled={!live}
      onClick={(e) => {
        // A row that opens a page of its own (a member's): the key alone opens its menu.
        e.stopPropagation();
        onClick?.(e);
      }}
      className={cn(TIER_KEY, faint ? "text-ink-3" : "text-ink", !live && "disabled:opacity-100")}
    >
      <span className="min-w-0 truncate">{label}</span>
      {live && <ChevronDown size={13} className="shrink-0 text-ink-3" aria-hidden />}
    </button>
  );
}

type Choice = { id: string; name: string };

function LoginMenu({ label, choices, pick }: { label: string; choices: Choice[]; pick: (id: string) => void }) {
  return (
    <Menu.Root>
      <Menu.Trigger aria-label={label} className="g-press grid size-9 shrink-0 place-items-center rounded-md text-ink-3 hover:g-picked data-popup-open:g-picked">
        <ChevronDown size={15} aria-hidden="true" />
      </Menu.Trigger>
      <MenuPortal>
        <Menu.Positioner side="bottom" align="end" sideOffset={4} collisionPadding={8} className="z-50">
          <Menu.Popup
            aria-label={label}
            className="g-unfold glass thick float no-bar max-h-[min(24rem,var(--available-height))] w-[min(17rem,var(--available-width))] overflow-y-auto rounded-lg p-1.5 text-ink outline-none"
          >
            {choices.map(({ id, name }) => (
              <Menu.Item key={id} nativeButton render={<button type="button" />} className={cn(MENU_ITEM, "w-full text-left")} onClick={() => pick(id)}>
                <span className="min-w-0 truncate">{name}</span>
              </Menu.Item>
            ))}
          </Menu.Popup>
        </Menu.Positioner>
      </MenuPortal>
    </Menu.Root>
  );
}

export function isPersonLogin(node: string, id: string) {
  return !!id && id !== "local" && !isSeat(id) && who(node + "/" + id).kind === "person" && !AGENTS.includes(id as Agent);
}

/** One row of a roster. grant: its own row's (none: it follows the wildcard row, or has none). */
export type Member = {
  who: string;
  name: string;
  avatar?: string;
  /** Its login ID, faint after the name where it is not the name. */
  login?: string;
  line?: ReactNode;
  grant?: MachineGrant & { master?: boolean };
  editable: boolean;
  bind?: BindTo;
  /** Pressed, its own page (a member of this Iridium). */
  open?: () => void;
  /** Its Master's row seen by its Master: the logins it may be given to (a computer's, a credential's). */
  give?: Choice[];
  wildcard?: boolean;
};

/** The roster drawn: the wildcard row (a Link's), the first rows, the rest under "还有 N 个", then
 *  what is added at its foot. inherit: label for a row without its own grant (inherited tier, or none). */
function RosterRows({
  machine,
  isLink,
  use,
  groups,
  wild,
  rows,
  inherit,
  foot,
}: {
  machine: string;
  isLink?: boolean;
  /** A computer's or a credential's: 使用 and 管理 (useTiers). */
  use?: UseRoster;
  groups?: Shown[];
  wild?: Member;
  rows: (Member | { key: string; node: ReactNode })[];
  inherit: string;
  foot?: ReactNode;
}) {
  const [open, setOpen] = useState(false);
  const row = (m: Member) => {
    const label = m.grant ? (use ? useLabel(m.grant, use) : tierLabel(m.grant)) : inherit;
    const live = m.editable || !!m.bind;
    const face = m.wildcard ? (
      <Disc>
        <UsersRound size={17} />
      </Disc>
    ) : (
      <Avatar src={m.avatar} name={m.name} size={36} pattern={personPattern(m.who)} />
    );
    const hidePassiveMember = !live && !use && !!m.grant && !m.grant.master && !!(m.grant.admin || m.grant.bash);
    const end = m.give?.length ? (
      <GiveKey machine={machine} label={label} to={m.give} />
    ) : live ? (
      <AccessPopover
        machine={machine}
        who={m.who}
        value={m.grant}
        wildcard={m.wildcard}
        isLink={isLink}
        use={use}
        groups={groups}
        tiers={m.editable}
        {...(m.bind ? { bind: m.bind } : {})}
      >
        {({ triggerProps }) => <TierKey label={label} faint={!m.grant} live props={triggerProps} />}
      </AccessPopover>
    ) : hidePassiveMember ? null : (
      <TierKey label={label} faint={!m.grant} live={false} />
    );
    return (
      <ItemRow
        key={m.who}
        id={`roster:${machine}:${m.who}`}
        face={face}
        name={
          <>
            <span className="truncate">{m.name}</span>
            {m.login && m.login !== m.name && <span className="truncate font-mono text-[11.5px] font-normal text-ink-4">{m.login}</span>}
          </>
        }
        line={m.line}
        end={end}
        onClick={m.open}
      />
    );
  };
  const draw = (r: Member | { key: string; node: ReactNode }) => ("node" in r ? <div key={r.key}>{r.node}</div> : row(r));
  const first = rows.slice(0, SHOWN);
  const rest = rows.slice(SHOWN);
  return (
    <div className="flex flex-col" aria-label={t("link.whoUses")}>
      {wild && row(wild)}
      {first.map(draw)}
      {rest.length > 0 && (
        <>
          <Unfold open={open}>
            <div className="flex flex-col">{rest.map(draw)}</div>
          </Unfold>
          <MoreRow
            bare
            depth={0}
            flip={`more:${machine}`}
            expanded={open}
            onClick={() => setOpen((o) => !o)}
            label={<span className="text-ink-3">{open ? t("nav.less") : t("nav.more", { n: rest.length })}</span>}
          />
        </>
      )}
      {foot}
    </div>
  );
}

/** An Iridium its owner allowed on a computer_node card, of all their computers; 移除 takes it back. */
function NodeRow({ machine, n }: { machine: string; n: ComputerNode }) {
  const qc = useQueryClient();
  const [busy, setBusy] = useState(false);
  const drop = () => {
    setBusy(true);
    void api
      .dropComputerNode(n.id)
      .then(
        () => qc.invalidateQueries({ queryKey: ["machineAccess"] }),
        (e) => toast(t("grant.takeOff"), { error: true, description: errText(e) }),
      )
      .finally(() => setBusy(false));
  };
  return (
    <ItemRow
      id={`roster:${machine}:node:${n.id}`}
      face={
        <Disc>
          <IrMark size={17} />
        </Disc>
      }
      name={<span className="truncate">{n.name}</span>}
      line={t("computerNode.row")}
      end={
        <button type="button" disabled={busy} onClick={drop} className={cn(TIER_KEY, "text-ink")}>
          {t("grant.takeOff")}
        </button>
      }
    />
  );
}

/** A computer's or a credential's Master's key on its own row: given to another login of this
 *  node (PUT machines/{m}/master), pressed twice, its roster cleared. */
function GiveKey({ machine, label, to }: { machine: string; label: string; to: Choice[] }) {
  const qc = useQueryClient();
  const give = (who: string, name: string) =>
    void api.setMaster(machine, who).then(
      () => Promise.all([qc.invalidateQueries({ queryKey: ["apps"] }), qc.invalidateQueries({ queryKey: ["machineAccess", machine] }), qc.invalidateQueries({ queryKey: ["secrets"] })]),
      (e) => toast(t("roster.give", { name }), { error: true, description: errText(e) }),
    );
  return (
    <Menu.Root>
      <Menu.Trigger render={(props) => <TierKey label={label} live props={props as Record<string, unknown>} />} />
      <MenuPortal>
        <Menu.Positioner side="bottom" align="end" sideOffset={4} collisionPadding={8} className="z-50">
          <MenuItems label={label} items={to.map((c) => ({ icon: <ArrowRightLeft size={15} />, label: t("roster.give", { name: c.name }), sure: t("roster.giveSure", { name: c.name }), run: () => give(c.id, c.name) }))} />
        </Menu.Positioner>
      </MenuPortal>
    </Menu.Root>
  );
}

/** + 添加成员 at a roster's foot: a login ID typed, or one picked of those known, then its tier
 *  (AccessPopover), which adds it. node: the node its logins are of. */
function AddMember({ machine, node, isLink, use, groups, known, taken }: { machine: string; node: string; isLink?: boolean; use?: UseRoster; groups?: Shown[]; known: Choice[]; taken: (who: string) => boolean }) {
  const meNode = useMe().data?.node ?? "";
  const [adding, setAdding] = useState(false);
  const [input, setInput] = useState("");
  const typed = input.trim();
  const full = (id: string) => (id.includes("/") ? id : node + "/" + id);
  const target = typed ? full(typed) : "";
  const slash = target.indexOf("/");
  const targetNode = slash > 0 ? target.slice(0, slash) : "";
  const targetLogin = slash > 0 ? target.slice(slash + 1) : "";
  const allowRemote = !!isLink || (machine !== "host" && !machine.startsWith("agent:"));
  const nodeOk = targetNode === node || (allowRemote && /^[a-z2-7]{16}$/.test(targetNode) && targetNode !== (isLink ? meNode : node));
  const valid = !!target && nodeOk && !target.endsWith("/*") && !taken(target) && isPersonLogin(targetNode, targetLogin);
  const choices = known.filter((c) => !taken(full(c.id)));
  const selected = choices.find((c) => c.id === input && c.id.includes("/"));
  return (
    <>
      <AddItemRow id={`roster-add:${machine}`} label={t("machines.addUser")} onClick={() => setAdding((v) => !v)} />
      <Unfold open={adding}>
        <div className="flex items-center gap-2 px-2 py-1">
          <input
            className={box}
            aria-label={t("machines.login")}
            placeholder={t("machines.login")}
            value={selected?.name ?? input}
            title={selected?.id}
            onChange={(e) => setInput(e.target.value)}
            autoCapitalize="none"
            autoCorrect="off"
            autoComplete="off"
            spellCheck={false}
          />
          {choices.length > 0 && <LoginMenu label={t("machines.login")} choices={choices} pick={setInput} />}
          <AccessPopover
            machine={machine}
            who={target}
            isLink={isLink}
            use={use}
            groups={groups}
            disabled={!valid}
            onSaved={() => {
              setAdding(false);
              setInput("");
            }}
          >
            {({ triggerProps }) => <TierKey label={t("link.grantMember")} live={valid} props={triggerProps} />}
          </AccessPopover>
        </div>
      </Unfold>
    </>
  );
}

/** This Iridium's roster (host): every login here, its Master first; pressed, a member's page.
 *  extra: rows after them (invites); add: the foot (邀请). */
export function HostRoster({ open, extra = [], add }: { open?: (login: string) => void; extra?: { key: string; node: ReactNode }[]; add?: ReactNode }) {
  const me = useMe().data;
  const people = (useApps().data?.logins ?? []).filter(ofWeb);
  if (!me) return null;
  const ordered = [...people.filter((l) => l.master), ...people.filter((l) => !l.master)];
  const rows: Member[] = ordered.map((l) => {
    const full = `${l.app}/${l.id}`;
    return {
      who: full,
      name: l.name,
      avatar: l.avatar,
      line: (
        <>
          <Seen online={l.online} at={l.lastSeenAt || l.createdAt || 0} />
          {!l.approvedAt && <span>{t("apps.pending")}</span>}
        </>
      ),
      grant: { master: !!l.master, admin: !!l.admin, bash: !!l.bash, all: !!l.all, guilds: l.guilds },
      editable: canEditAccess(me, full, l),
      ...(open ? { open: () => open(l.id) } : {}),
    };
  });
  return <RosterRows machine="host" rows={[...rows, ...extra]} inherit={t("access.none")} foot={add} />;
}

/** A computer's, a credential's or an agent kind's roster (machine: its app ID, secret:<NAME>,
 *  agent:<kind>; docs/access.md): 本机全体成员 first (<本机>/*: 使用 alone), its Master, then each
 *  login given it, 使用 or 管理 (an agent kind's: 使用 or Link, Link the Master's to give and take);
 *  manage: the caller may change it. */
export function MachineRoster({ machine, manage }: { machine: string; manage: boolean }) {
  const use: UseRoster = machine.startsWith("agent:") ? "agent" : true;
  const me = useMe().data;
  const apps = useApps().data;
  const people = (apps?.logins ?? []).filter(ofWeb);
  const { data } = useQuery(accessQ(machine));
  if (!me) return null;
  const wildcard = me.node + "/*";
  // Personal computers and credentials accept explicit remote logins of linked nodes. Ownership stays local.
  const peers = new Map((apps?.apps ?? []).filter((a) => a.type === "iridium").map((a) => [a.id, a.name || a.id]));
  const peerIds = use !== "agent" ? [...peers.keys()] : [];
  const livePeerResults = useQueries({
    queries: peerIds.map((pid) => ({ ...peerLoginsQ(pid), enabled: manage })),
  });
  const remoteByWho = new Map<string, Login>();
  if (use !== "agent") {
    for (const l of apps?.logins ?? []) {
      if (peers.has(l.app) && l.approvedAt && l.id !== "local" && isPersonLogin(l.app, l.id)) {
        remoteByWho.set(`${l.app}/${l.id}`, l);
      }
    }
    for (const res of livePeerResults) {
      for (const l of res.data ?? []) {
        if (peers.has(l.app) && l.id !== "local" && isPersonLogin(l.app, l.id)) {
          remoteByWho.set(`${l.app}/${l.id}`, l);
        }
      }
    }
  }
  const remote = [...remoteByWho.values()];
  const names = [...people, ...remote].map((l) => ({ ...l, name: ofWeb(l) ? l.name : `${l.name || l.id} @ ${peers.get(l.app)}` }));
  const byWho = (id: string) => names.find((l) => `${l.app}/${l.id}` === id);
  const member = (id: string, grant: Member["grant"]): Member => {
    const l = byWho(id);
    const login = id.slice(id.indexOf("/") + 1);
    return {
      who: id,
      name: l?.name ?? login,
      avatar: l?.avatar,
      login: l ? undefined : id,
      line: l ? <Seen online={l.online} at={l.lastSeenAt || l.createdAt || 0} /> : undefined,
      grant,
      // Who may change it is the roster's own rule (its Master, a 管理 row, the host's own way in:
      // manage); an agent kind's Link row, its Master alone.
      editable: manage && !grant?.master && !(use === "agent" && grant?.admin && !isMaster(me)),
    };
  };
  const wildGrant = data?.users.find((u) => u.who === wildcard);
  const wild: Member = {
    who: wildcard,
    name: t("link.localEveryone"),
    line: t("roster.hereEveryoneLine", { node: apps?.ownName || "Iridium" }),
    ...(wildGrant ? { grant: wildGrant } : {}),
    // An agent kind's: its Master's alone (Members do not change one another's).
    editable: manage && (use !== "agent" || isMaster(me)),
    wildcard: true,
  };
  // Its Master sees its own row's key: given to another login here (docs/access.md).
  const give = use !== "agent" && data?.master && data.master === me.id ? people.filter((l) => `${l.app}/${l.id}` !== data.master).map((l) => ({ id: `${l.app}/${l.id}`, name: l.name })) : undefined;
  const master = data?.master ? [{ ...member(data.master, { master: true }), ...(give ? { give } : {}) }] : [];
  const users = (data?.users ?? []).filter((u) => u.who !== data?.master && u.who !== wildcard).map((u) => member(u.who, u));
  const taken = (id: string) => id === data?.master || users.some((u) => u.who === id);
  return (
    <RosterRows
      machine={machine}
      use={use}
      wild={wild}
      rows={[...master, ...users, ...(data?.nodes ?? []).map((n) => ({ key: "node:" + n.id, node: <NodeRow machine={machine} n={n} /> }))]}
      inherit={t("access.none")}
      foot={manage && <AddMember machine={machine} node={me.node} use={use} known={names.map((l) => ({ id: ofWeb(l) ? l.id : `${l.app}/${l.id}`, name: l.name }))} taken={taken} />}
    />
  );
}

/** Provider-side roster of an outgoing Link (link:<id>): the other node's 全体成员 first, those
 *  given a tier of their own, then its other logins as they follow it; 这是我 offered on a person's
 *  row while this login has no pair with that node (docs/link.md "账号绑定"). */
export function LinkRoster({ link, peerName, candidates }: { link: ServerLink; peerName: string; candidates: Login[] }) {
  const me = useMe().data;
  const machine = "link:" + link.id;
  const node = link.app ?? "";
  const { data } = useQuery({ ...linkAccessQ(link.id), enabled: !!node && !link.pairing });
  const guilds = useGuilds();
  const colors = useFolderColors();
  const machines = useMachines();
  const binds = useBinds();
  if (!me || !node || link.pairing) return null;

  const manages = !!me.admin;
  const mayUser = canUseAll(me);
  const allGuilds = (guilds?.guilds ?? []).map((g) => shownGroup({ ...g, root: g.path }, colors, machines));
  const groups = allGuilds.filter((g) => mayUser || me.guilds?.includes(g.id));
  const users = data?.users ?? [];
  const wildcard = node + "/*";
  const wildGrant = users.find((u) => u.who === wildcard);
  const full = (l: Login) => node + "/" + l.id;
  const people = candidates.filter((l) => isPersonLogin(node, l.id));
  const byWho = new Map(people.map((l) => [full(l), l]));
  const groupNames = (ids?: number[]) => (ids ?? []).map((id) => allGuilds.find((g) => g.id === id)?.name).filter(Boolean).join("、");

  const myBind = binds.find((b) => b.here === me.id && b.peer === node);
  const waits = (id: string) => myBind?.state === "sent" && myBind.there === id;
  const bindTo = (id: string, name: string, avatar?: string): BindTo | undefined => (me.web && me.login && !myBind ? { there: id, name, ...(avatar ? { avatar } : {}), node: peerName } : undefined);
  const requests = link.url ? link.url.replace(/\/+$/, "") + "/#/settings/requests" : "";
  const waitKey = (id: string) =>
    waits(id) &&
    requests && (
      <a
        href={requests}
        target="_blank"
        rel="noopener noreferrer"
        aria-label={t("bind.waiting", { node: peerName })}
        onClick={(e) => e.stopPropagation()}
        className="g-press grid size-6 shrink-0 place-items-center rounded-md text-ink-3 hover:g-picked hover:text-ink"
      >
        <ArrowUpRight size={13} aria-hidden />
      </a>
    );
  const line = (id: string, l: Login | undefined, said: string) => (
    <>
      {l && <Seen online={l.online} at={l.lastSeenAt || l.createdAt || 0} />}
      <span className="truncate">{waits(id) ? t("bind.waiting", { node: peerName }) : said}</span>
      {waitKey(id)}
    </>
  );

  const wild: Member = {
    who: wildcard,
    name: t("link.peerEveryone", { node: peerName }),
    line: <span className="whitespace-normal text-balance">{t("link.peerEveryoneLine")}</span>,
    ...(wildGrant ? { grant: wildGrant } : {}),
    editable: manages && (groups.length > 0 || mayUser),
    wildcard: true,
  };
  const given: Member[] = users
    .filter((u) => u.who !== wildcard)
    .map((u) => {
      const l = byWho.get(u.who);
      const login = u.who.startsWith(node + "/") ? u.who.slice(node.length + 1) : u.who;
      const name = l?.name || login;
      const cap = !u.admin && !u.bash && !u.all && u.guilds?.length ? groupNames(u.guilds) || tierCaps(u, true) : tierCaps(u, true);
      const bind = u.who.startsWith(node + "/") ? bindTo(u.who, name, l?.avatar) : undefined;
      return { who: u.who, name, avatar: l?.avatar, login, line: line(u.who, l, cap), grant: u, editable: canEditAccess(me, u.who, u), ...(bind ? { bind } : {}) };
    });
  const following: Member[] = people
    .filter((l) => !users.some((u) => u.who === full(l)))
    .map((l) => {
      const id = full(l);
      const bind = bindTo(id, l.name, l.avatar);
      return { who: id, name: l.name, avatar: l.avatar, line: line(id, l, ""), editable: manages, ...(bind ? { bind } : {}) };
    });
  const wildTier = wildGrant ? tierLabel(wildGrant) : "";
  const inherit = wildTier && wildTier !== t("access.none") ? t("link.inheritsRule", { tier: wildTier }) : t("access.none");
  return (
    <RosterRows
      machine={machine}
      isLink
      groups={groups}
      wild={wild}
      rows={[...given, ...following]}
      inherit={inherit}
      foot={manages && <AddMember machine={machine} node={node} isLink groups={groups} known={people.map((l) => ({ id: l.id, name: l.name }))} taken={(id) => users.some((u) => u.who === id)} />}
    />
  );
}
