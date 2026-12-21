// Roles (docs/channels.md "角色"; kumo, 2026-11-16): a card (name, persona, face, its colour) kept
// with an agent, a model, an effort, dsh's mode and a start key (UltraCode; kumo, 2026-12-08), to
// start sessions as; each start may pick another. What every place that shows them shares: the
// list, one's face, its line ("DeepSeek · Flash · 高"), its card, and what a start as one sends.
// Shown on the "+" (create.tsx), first in a channel's 邀请 (chat/channel/invite.tsx), the empty
// channel's hand (chat/channel/hand.tsx), kept on their own page (roleboard.tsx).
import { keepPreviousData } from "@tanstack/react-query";
import { useQuery } from "./api/query";
import { useState } from "react";
import { api, catalogScope, missing, queryClient } from "./api/client";
import type { Agent, AgentInfo, App, KindUse, Me, Model, Role } from "./api/types.gen";
import { choicesQ, HERE, type At } from "./chat/choices";
import { t } from "./i18n";
import { zh, type Key } from "./i18n/zh";
import { getCarried, useCarried } from "./store";
import { agentsAt, agentsQ, appsAt, keptQuery, canUseAll, canUseHost, useMe } from "./data";
import { hostPersonasQ } from "./persona";
import { openRoles } from "./rolesopen";
import { errText, toast } from "./toast";
import { agentName, cn, Logo } from "./ui";

/** The roles, in their order; none on a daemon that has no such route. Asked again as any role
 *  changes: the carried "roles", a count (internal/server rolesChanged). node: another Iridium's
 *  (its app's ID: of its channel, farNode; its tab in a + here), its roles, to add one as (docs/link.md
 *  "对方 agent 的操作"). channel: a node's channel ("<node>/<ch>") through which node's roles are read. */
export function useRoles(node?: string, channel?: string): Role[] {
  return useRoleCatalog(node, channel).roles;
}

export function useRoleCatalog(node?: string, channel?: string) {
  const v = useCarried<number>("roles") ?? 0;
  const me = useMe().data;
  const may = canUseAll(me) || (me?.guilds?.length ?? 0) > 0 || !!node;
  const q = useQuery({ ...(node ? farRolesQ(node, channel, v) : rolesQ(v)), placeholderData: keepPreviousData, enabled: may });
  return { roles: (may && q.data) || NONE, loading: q.isLoading };
}

// Only local role lists are Role[] owned here. The same prefix also covers linked
// nodes and recent launches, including a map of last-used timestamps.
export const localRoleLists = {
  queryKey: ["roles"],
  predicate: ({ queryKey }: { queryKey: readonly unknown[] }) => queryKey.length === 2 && typeof queryKey[1] === "number",
};
export const recentKindLists = {
  queryKey: ["roles"],
  predicate: ({ queryKey }: { queryKey: readonly unknown[] }) => queryKey.length === 4 && queryKey[2] === "used" && queryKey[3] === "recent",
};

/** Cache filter matching either local role lists (node="") or a specific linked node's role list. */
export const roleListsFor = (node?: string) =>
  node
    ? {
        queryKey: ["roles"],
        predicate: ({ queryKey }: { queryKey: readonly unknown[] }) =>
          (queryKey.length === 4 && queryKey[2] === "at" && queryKey[3] === node) || (queryKey.length === 5 && queryKey[1] === "at" && queryKey[3] === node),
      }
    : localRoleLists;

/** Latest in-memory cached value matching predicate, preferring the most recently updated entry
 *  (and higher carried count v on ties, surviving server restarts where v resets). */
function latestRoleCache<T>(predicate: (q: { queryKey: readonly unknown[] }) => boolean, verOf: (key: readonly unknown[]) => number): T | undefined {
  let bestAt = -1;
  let bestVer = -1;
  let best: T | undefined;
  for (const q of queryClient.getQueryCache().findAll({ queryKey: ["roles"], predicate })) {
    if (q.state.data === undefined) continue;
    const at = q.state.dataUpdatedAt;
    const ver = verOf(q.queryKey);
    if (at > bestAt || (at === bestAt && ver > bestVer)) {
      bestAt = at;
      bestVer = ver;
      best = q.state.data as T;
    }
  }
  return best;
}

/** As keptQuery, but prefers an already-loaded in-memory version of the same query family over
 *  the persisted snapshot when the carried "roles" count advances (preventing optimistic or
 *  just-saved deletes/edits from briefly flashing the stale pre-change snapshot). */
function keptRoleQuery<T>(name: string, live: () => T | undefined, fn: () => Promise<T>) {
  const k = keptQuery(name, fn);
  return {
    queryFn: k.queryFn,
    initialData: (): T | undefined => live() ?? k.initialData(),
    initialDataUpdatedAt: 0,
  };
}

/** The roles as asked for, by the carried "roles" count. */
const rolesQ = (v: number) => ({
  queryKey: ["roles", v],
  staleTime: 30_000,
  ...keptRoleQuery(
    "roles",
    () => latestRoleCache<Role[]>(localRoleLists.predicate, (k) => k[1] as number),
    () => api.roles().catch((e) => (missing(e) ? [] : Promise.reject(e))),
  ),
});
/** The same target can offer different roles to each channel host. */
export const farRolesQ = (node: string, channel?: string, v = 0) => {
  const scope = channel ? catalogScope(channel) : "";
  const predicate = channel
    ? ({ queryKey }: { queryKey: readonly unknown[] }) => queryKey.length === 5 && queryKey[1] === "at" && queryKey[2] === scope && queryKey[3] === node && typeof queryKey[4] === "number"
    : ({ queryKey }: { queryKey: readonly unknown[] }) => queryKey.length === 4 && typeof queryKey[1] === "number" && queryKey[2] === "at" && queryKey[3] === node;
  return {
    queryKey: channel ? ["roles", "at", scope, node, v] : ["roles", v, "at", node],
    staleTime: 30_000,
    ...keptRoleQuery(
      `roles:at:${node}${channel ? `:${scope}` : ""}`,
      () => latestRoleCache<Role[]>(predicate, (k) => (channel ? k[4] : k[1]) as number),
      () => (channel ? api.roles(node, channel) : api.roles(node)).catch((e) => (missing(e) ? [] : Promise.reject(e))),
    ),
  };
};

/** Caller's last-used timestamps for linked nodes' agent kinds ("<node>/<agent>" -> ms). channel:
 *  another node's channel: as that node keeps them (its linked nodes). */
export const farKindsUsedQ = (v: number, channel?: string) => {
  const scope = channel ? catalogScope(channel) : "";
  const predicate = ({ queryKey }: { queryKey: readonly unknown[] }) =>
    queryKey.length === (channel ? 5 : 4) && typeof queryKey[1] === "number" && queryKey[2] === "used" && queryKey[3] === "kinds" && (!channel || queryKey[4] === scope);
  return {
    queryKey: ["roles", v, "used", "kinds", ...(channel ? [scope] : [])],
    staleTime: 30_000,
    ...keptRoleQuery(
      `roles:used:kinds${channel ? `:${scope}` : ""}`,
      () => latestRoleCache<Record<string, number>>(predicate, (k) => k[1] as number),
      () => api.farKindsUsed(channel).catch((e) => (missing(e) ? {} : Promise.reject(e))),
    ),
  };
};
/** Caller's recent non-role launch snapshots (local & linked nodes) with exact model, effort,
 *  preset, start key and avatar. channel: another node's channel: as that node keeps them. */
export const recentKindsQ = (v: number, channel?: string) => {
  const scope = channel ? catalogScope(channel) : "";
  const predicate = ({ queryKey }: { queryKey: readonly unknown[] }) =>
    queryKey.length === (channel ? 5 : 4) && typeof queryKey[1] === "number" && queryKey[2] === "used" && queryKey[3] === "recent" && (!channel || queryKey[4] === scope);
  return {
    queryKey: ["roles", v, "used", "recent", ...(channel ? [scope] : [])],
    staleTime: 30_000,
    ...keptRoleQuery(
      `roles:used:recent${channel ? `:${scope}` : ""}`,
      () => latestRoleCache<KindUse[]>(predicate, (k) => k[1] as number),
      () => api.recentKindsUsed(channel).catch((e) => (missing(e) ? [] : Promise.reject(e))),
    ),
  };
};

/** The roles asked for ahead (kumo, 2026-11-16: a row that comes after the "+" opened pushes
 *  the popover; docs/前端设计规范.md "后到的不撑开"): once the page is idle, and as the "+"
 *  is pointed at or pressed. node: another Iridium's, its roles. */
export const prefetchRoles = (node?: string, channel?: string) => {
  const v = getCarried<number>("roles") ?? 0;
  void queryClient.prefetchQuery(node ? farRolesQ(node, channel, v) : rolesQ(v));
};
/** Start the new channel's hand before its first render. */
export function prefetchLinkedHand(node: string, channel: string) {
  const v = getCarried<number>("roles") ?? 0;
  prefetchRoles(node);
  void queryClient.prefetchQuery(agentsAt(channel));
  const me = queryClient.getQueryData<Me>(["me"]);
  const grant = queryClient.getQueryData<{ apps: App[] }>(["apps"])?.apps.find((a) => a.id === node)?.linkGrant;
  if (!canUseHost(me) || (grant && !grant.bash)) return;
  void queryClient.prefetchQuery(recentKindsQ(v, channel));
  void queryClient.prefetchQuery(farKindsUsedQ(v, channel));
  void queryClient.fetchQuery(appsAt(channel)).then((data) => {
    for (const app of data?.apps ?? []) {
      if (app.type === "iridium" && app.online && app.far) prefetchRoles(app.id, channel);
    }
  }, () => {});
}

const NONE: Role[] = [];

/** 存为角色, wherever it is asked (编辑资料, an agent's menu, a session's row's menu; docs/前端设计规范.md
 *  "一样东西一个实现"): session's card, memory and what it runs kept as a new role, or over role
 *  over (its id; what the session does not say stays the role's, the server's rolePost). Shown on
 *  the roles' page and the hand at once (the lists asked again besides); told with a key to it. */
export async function saveAsRole(session: string, over?: string): Promise<Role | undefined> {
  try {
    const r = await api.roleOf(session, over);
    queryClient.setQueriesData<Role[]>(localRoleLists, (old) => (Array.isArray(old) ? (old.some((x) => x.id === r.id) ? old.map((x) => (x.id === r.id ? r : x)) : [...old, r]) : old));
    void queryClient.invalidateQueries({ queryKey: ["roles"] });
    toast(t("profile.roleSaved"), { description: roleCalled(r), open: () => openRoles(r.id) });
    return r;
  } catch (e) {
    toast(t("err.action"), { error: true, description: errText(e) });
    return undefined;
  }
}

/** Whether a card is a decoration card (appearance only: agentName, color, avatar, folder). */
export const isDecor = (r: Pick<Role, "kind">): boolean => r.kind === "decor";

/** Whether a card is a role card (behaviour + optional runtime preset + optional default appearance). */
export const isRoleCard = (r: Pick<Role, "kind">): boolean => r.kind !== "decor";

/** 存为装饰: copy a session's appearance (colour, avatar) into a new decoration card. */
export async function saveAsDecor(session: string): Promise<Role | undefined> {
  try {
    const r = await api.roleOf(session, undefined, "decor");
    queryClient.setQueriesData<Role[]>(localRoleLists, (old) => (Array.isArray(old) ? [...old.filter((x) => x.id !== r.id), r] : old));
    void queryClient.invalidateQueries({ queryKey: ["roles"] });
    toast(t("profile.decorSaved"), { description: roleCalled(r), open: () => openRoles(r.id) });
    return r;
  } catch (e) {
    toast(t("err.action"), { error: true, description: errText(e) });
    return undefined;
  }
}

/** The role a session named name of agent would be kept over by its name: one of that agent with
 *  that name (any case), as the server would otherwise name the new one name-2. */
export const sameRole = (roles: Role[], agent: string, name: string | undefined) => (name ? roles.find((r) => !isDecor(r) && r.agent === agent && r.name.toLowerCase() === name.toLowerCase()) : undefined);

/** The roles' page (roleboard.tsx) whole as it opens (docs/前端设计规范.md "弹窗、页面打开时就是完整的"):
 *  its code, the roles, the kinds of agent, each kind's models (its cards' lines, its model
 *  menu) and the hosts' personas (its 设定's 导入); once idle, and as a key to it is pointed at or
 *  pressed. A guest's: none of it. */
export function rolesBoardAhead() {
  void import("./manage").catch(() => {});
  void import("./roleboard").catch(() => {});
  const me = queryClient.getQueryData<Me>(["me"]);
  // The linked Iridiums' blocks of the settings' 角色, stacked under this one's.
  for (const p of rolePeers(queryClient.getQueryData<{ apps?: App[] }>(["apps"])?.apps ?? [])) void queryClient.prefetchQuery(farRolesQ(p.id, undefined, getCarried<number>("roles") ?? 0));
  if (!canUseAll(me) && !(me?.guilds?.length)) return;
  prefetchRoles();
  void queryClient.prefetchQuery(hostPersonasQ);
  void queryClient.fetchQuery(agentsQ).then(
    (infos) => {
      const roles = queryClient.getQueryData<Role[]>(["roles", getCarried<number>("roles") ?? 0]) ?? [];
      const kinds = new Set([...((infos as AgentInfo[] | null) ?? []).filter((a) => !a.missing).map((a) => a.agent), ...roles.map((r) => r.agent).filter(Boolean)]);
      for (const k of kinds) void queryClient.prefetchQuery(choicesQ(k, HERE));
    },
    () => {},
  );
}

/** The linked Iridiums whose roles show here (the settings' 角色): those sharing agents here or
 *  letting this one's logins change or use theirs. */
export const rolePeers = (apps: readonly App[]) =>
  apps.filter((a) => a.type === "iridium" && a.far && (!!a.shares?.length || !!a.linkGrant?.admin || !!a.linkGrant?.all || !!a.linkGrant?.bash));

/** What a start as a role takes for that one session: its model ("" or none: the role's), preset
 *  and the key it starts with pressed (attach: a button's id) (none: the role's; "": the agent's
 *  own, no key), its effort ("" or none: the role's while its model is kept). */
export type RolePick = { model?: string; effort?: string; preset?: string; attach?: string; decor?: string };

/** A role as it would start: the role, and the effort of that start. */
export type RoleNow = Role & { effort?: string };

/** The role as it would start with pick: its own effort while its model is kept (the server's
 *  asRole), another model's the agent's own. */
export const picked = (role: Role, pick: RolePick = {}): RoleNow => ({ ...role, model: pick.model || role.model, effort: pick.effort || (!pick.model || pick.model === role.model ? role.effort : undefined) || undefined, preset: pick.preset ?? role.preset, attach: pick.attach ?? role.attach });

/** The entry of models the role's model is: by its value, else the id it resolves to. */
const modelOf = (role: Role, models?: Model[]) => (role.model ? (models?.find((m) => m.value === role.model) ?? models?.find((m) => m.resolved === role.model)) : undefined);

/** The role's model as shown: its name among its kind's models, else its id. */
export const roleModel = (role: Role, models?: Model[]) => modelOf(role, models)?.name ?? role.model ?? "";

/** An effort by its name in the page's language; one the page has no name for as its model
 *  names it (dsh's providers name theirs), else as it is. */
export const effortName = (level: string, m?: Model) => (`effort.${level}` in zh ? t(`effort.${level}` as Key) : (m?.effortNames?.[level] ?? level));

/** A role's line: its agent, model and the effort picked for a start ("DeepSeek · Flash · 高");
 *  what is not set is left out. agent false: its agent is shown beside it (its logo), not named. */
export const roleLine = (role: RoleNow, models?: Model[], agent = true) => [agent ? agentName(role.agent) : "", roleModel(role, models), role.effort ? effortName(role.effort, modelOf(role, models)) : modelOf(role, models)?.efforts?.length ? t("effort.default") : ""].filter(Boolean).join(" · ");

/** A start's model, effort, preset or key that is none of its role's (the server's api.NoneOfRole). */
const NONE_OF_ROLE = "-";

/** What a start as a role sends: the role, and what pick changes of it. */
export type RoleAs = { role?: string; model?: string; effort?: string; preset?: string; attach?: string; decor?: string };

/** What starting as role sends, in a new session (NewSession) or an invite (NewMember): the
 *  role, and only what pick changes of it; a preset or key of the role's let go of, "-" (none of
 *  the role's: api.NoneOfRole). */
export function roleStart(role: Role, pick: RolePick = {}): { role: string; model?: string; effort?: string; preset?: string; attach?: string; decor?: string } {
  const differs = (v: string | undefined, own: string | undefined) => (v && v !== (own ?? "") ? v : undefined);
  const unless = (v: string | undefined, own: string | undefined) => (v === undefined || v === (own ?? "") ? undefined : v || NONE_OF_ROLE);
  const model = differs(pick.model, role.model);
  const effort = pick.effort || undefined;
  const preset = unless(pick.preset, role.preset);
  const attach = unless(pick.attach, role.attach);
  const decor = pick.decor || undefined;
  return { role: role.id, ...(model && { model }), ...(effort && { effort }), ...(preset && { preset }), ...(attach && { attach }), ...(decor && { decor }) };
}

/** A card's title (kumo, 2026-12-15): its reserved name, else 装饰 (decor card) or its kind's name
 *  (a generic role card's 通用). Its label (职位), where it has one, is said on the line under it. */
export const roleTitle = (r: Pick<Role, "agentName" | "agent" | "kind">, kind: (k: Agent) => string = agentName) =>
  r.agentName?.trim() || (r.kind === "decor" ? t("role.decor") : r.agent ? kind(r.agent) : t("role.generic"));

/** A card as it is named in a line: its title, its label after it. */
export const roleCalled = (r: Pick<Role, "agentName" | "agent" | "name" | "kind">, kind?: (k: Agent) => string) =>
  [roleTitle(r, kind), r.kind === "decor" ? "" : r.name.trim()].filter(Boolean).join(" · ");

/** The line under a card's title: its label (职位), and its kind (its mark and name, a generic
 *  card's 通用) where the title is not that already (titled: the title is its reserved name); no
 *  "·" between, its mark parts them. */
export function KindLine({ agent, kind, label, titled, logo, className }: { agent: Agent; kind: string; label?: string; titled: boolean; logo: number; className?: string }) {
  const tail = !label || titled;
  return (
    <small data-card-kind="" className={cn("relative flex min-w-0 items-center gap-1", className)}>
      {label && (
        <span data-card-label="" dir="auto" className="min-w-0 truncate">
          {label}
        </span>
      )}
      {tail && <Logo agent={agent} size={logo} className={cn("shrink-0", label && "ml-1")} />}
      {tail && <span className={label ? "shrink-0" : "truncate"}>{kind}</span>}
    </small>
  );
}

/** A role's face, round: its own, else its agent's logo. */
export function RoleFace({ role, size, className }: { role: Role; size: number; className?: string }) {
  const [broken, setBroken] = useState<string | null>(null);
  return (
    <span className={cn("relative grid shrink-0 place-items-center overflow-hidden rounded-face g-disc", className)} style={{ width: size, height: size }}>
      {role.avatar && broken !== role.avatar ? <img src={role.avatar} alt="" draggable={false} onError={() => setBroken(role.avatar!)} className="size-full object-cover" /> : <Logo agent={role.agent} size={Math.round(size * 0.64)} />}
    </span>
  );
}

/** A role's line where its agent would run (at), its model by its kind's name for it. logo:
 *  where room is short, the agent by its logo, not its name. */
export function RoleLine({ role, at, logo, className }: { role: RoleNow; at: At; logo?: boolean; className?: string }) {
  const models = useQuery(choicesQ(role.agent, at)).data?.models;
  if (!logo) return <span className={className}>{roleLine(role, models)}</span>;
  return (
    <span className={cn("flex min-w-0 items-center gap-1", className)}>
      <Logo agent={role.agent} size={12} className="shrink-0" />
      <span className="sr-only">{agentName(role.agent)}</span>
      <span className="min-w-0 truncate">{roleLine(role, models, false)}</span>
    </span>
  );
}
