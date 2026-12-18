// 成员与 Bot (docs/access.md "成员"; kumo #733, #736, #752, #755, #760, #772, #810): one card a
// member, its row's rights on it. A card folds open where it is pressed outside its keys: 管理成员,
// Bash, ShareLink, then its Harness and groups as chips. A Link's 全部账号 card is open for good:
// what the Link shares, the default of each of its accounts and the most any of them gets.
import { useQuery } from "./api/query";
import { useId, useState, type ReactNode } from "react";
import { ChevronRight, Link2, ShieldCheck, SquareTerminal, Server, Bot as BotIcon, FileCode2, Clock } from "lucide-react";
import { api } from "./api/client";
import type { ActorInfo, Agent, Login, MachineMember, ServerLink, ServerLinkOffer } from "./api/types.gen";
import { actorsQ } from "./actors";
import { useMe, isMaster } from "./data";
import { GroupChip, GroupMark, useShownGroups, useAccessWrite, type Shown } from "./guest";
import { t } from "./i18n";
import { accessQ, isPersonLogin } from "./machineroster";
import { AGENTS, agentName, Avatar, cn, Logo, Switch } from "./ui";
import { useBinds } from "./who";

const ALL = "*";

/** A member's row as the page edits it (api.MachineGrant with its Harness and ShareLink said). */
export type Row = { admin: boolean; bash: boolean; all: boolean; guilds: number[]; harness: string[]; shareLink: boolean };

const rowOf = (m?: MachineMember): Row | undefined =>
  m && { admin: m.admin, bash: m.bash, all: !!m.all, guilds: m.guilds ?? [], harness: m.harness ?? [], shareLink: !!m.shareLink };

/** What the Master has, and what one with no row of its own has here: every kind, no group. */
const MASTER: Row = { admin: true, bash: true, all: true, guilds: [], harness: [ALL], shareLink: true };
const HOST_DEFAULT: Row = { admin: false, bash: false, all: false, guilds: [], harness: [ALL], shareLink: false };

const uses = (h: string[], k: string) => h.includes(ALL) || h.includes(k);

/** Which parts a card has: a person of this node every one; another Iridium's no ShareLink; a Bot's
 *  or a script's no 管理成员 nor ShareLink. */
type Kind = "person" | "peer" | "actor";

/** The bound sets: each login here with the logins there bound to it, as this node sees them. */
function useBoundSets() {
  const binds = useBinds();
  const sets = new Map<string, string[]>();
  for (const b of binds) {
    if (b.state !== "bound") continue;
    const s = sets.get(b.here) ?? [b.here];
    if (!s.includes(b.there)) s.push(b.there);
    sets.set(b.here, s);
  }
  return [...sets.values()];
}

const HUES = ["var(--tag-blue)", "var(--tag-purple)", "var(--tag-orange)", "var(--tag-green)", "var(--tag-red)", "var(--tag-yellow)"];

/** 已绑定 N: the accounts bound together, one colour a set (kumo #752, #760); pressed, the next of
 *  them shines where it is listed. */
export function BindTag({ who }: { who: string }) {
  const sets = useBoundSets();
  const i = sets.findIndex((s) => s.includes(who));
  if (i < 0) return null;
  const set = sets[i]!;
  const next = set[(set.indexOf(who) + 1) % set.length]!;
  return (
    <button
      type="button"
      onClick={(e) => {
        e.stopPropagation();
        const el = document.querySelector<HTMLElement>(`[data-member="${CSS.escape(next)}"]`);
        if (!el) return;
        el.scrollIntoView({ block: "nearest", behavior: "smooth" });
        el.style.setProperty("--flash", HUES[i % HUES.length]!);
        el.classList.remove("member-flash");
        void el.offsetWidth;
        el.classList.add("member-flash");
      }}
      className="g-press flex h-5 shrink-0 items-center gap-1 rounded-full pr-2 pl-1.5 text-[11px] font-medium"
      style={{ color: HUES[i % HUES.length], background: `color-mix(in oklch, ${HUES[i % HUES.length]} 11%, transparent)`, boxShadow: `inset 0 0 0 0.5px color-mix(in oklch, ${HUES[i % HUES.length]} 38%, transparent)` }}
    >
      <Link2 size={11} strokeWidth={2.4} />
      {t("members.bound", { n: set.length })}
    </button>
  );
}

/** The Master's crown: gold, its points round (kumo #752). */
function Crown() {
  const id = useId();
  return (
    <svg viewBox="0 0 20 15" width={19} height={14} aria-hidden className="pointer-events-none absolute -top-[9px] left-1/2 -translate-x-1/2 -rotate-[9deg] drop-shadow-[0_1px_1px_oklch(0.45_0.08_75/0.35)]">
      <defs>
        <linearGradient id={id} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" stopColor="oklch(0.92 0.11 90)" />
          <stop offset=".55" stopColor="oklch(0.83 0.14 80)" />
          <stop offset="1" stopColor="oklch(0.72 0.13 70)" />
        </linearGradient>
      </defs>
      <g fill={`url(#${id})`} stroke="oklch(0.62 0.11 75)" strokeWidth=".55" strokeLinejoin="round">
        <path d="M3.2 6.2 6.9 9 10 4.6 13.1 9l3.7-2.8-1.2 6.1a1.1 1.1 0 0 1-1.1.9H5.5a1.1 1.1 0 0 1-1.1-.9Z" />
        <circle cx="3" cy="5.4" r="1.45" />
        <circle cx="10" cy="3.3" r="1.6" />
        <circle cx="17" cy="5.4" r="1.45" />
      </g>
      <path d="M5.3 12h9.4" stroke="oklch(1 0 0/.55)" strokeWidth=".7" strokeLinecap="round" />
    </svg>
  );
}

/** A member's face: the Master's crowned, 管理成员 a small shield at its lower right. */
function Face({ face, master, admin }: { face: ReactNode; master?: boolean; admin?: boolean }) {
  return (
    <span className="relative grid shrink-0 place-items-center">
      {face}
      {master ? (
        <Crown />
      ) : (
        admin && (
          <span className="absolute -right-[3px] -bottom-[2px] grid size-[15px] place-items-center rounded-full bg-ink text-paper shadow-[0_0_0_1.5px_var(--paper)]" aria-label={t("members.manage")}>
            <ShieldCheck size={9} strokeWidth={2.8} />
          </span>
        )
      )}
    </span>
  );
}

/** A chip of a kind: its mark, its name; not picked, the mark grey. */
function KindChip({ kind, on, onClick, disabled }: { kind: string; on: boolean; onClick?: () => void; disabled?: boolean }) {
  return (
    <GroupChip
      on={on}
      {...(onClick ? { onClick } : {})}
      {...(disabled ? { disabled } : {})}
      face={<span className={cn("grid transition-[filter,opacity] duration-(--dur-2)", !on && "opacity-55 grayscale")}>{kind === ALL ? null : <Logo agent={kind as Agent} size={14} />}</span>}
      name={kind === ALL ? t("members.all") : agentName(kind as Agent)}
    />
  );
}

/** The chips of a list with 全部: kinds or groups. all: 全部 picked (each of them drawn picked);
 *  options: what may be picked here; set: none, read only. */
function Chips<T extends string | number>({ label, options, all, picked, set, chip }: { label: string; options: T[]; all: boolean; picked: T[]; set?: (all: boolean, picked: T[]) => void; chip: (x: T | typeof ALL, on: boolean, onClick?: () => void) => ReactNode }) {
  const toggle = (x: T) => set?.(false, picked.includes(x) ? picked.filter((y) => y !== x) : [...picked, x]);
  return (
    <div role="group" aria-label={label} className="flex flex-wrap gap-1.5">
      {chip(ALL, all, set && (() => set(!all, all ? options.slice() : [])))}
      {options.map((x) => chip(x, all || picked.includes(x), set && !all ? () => toggle(x) : undefined))}
    </div>
  );
}

function Part({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div className="pt-2">
      <div className="mb-1.5 text-[11px] leading-4 font-medium tracking-[0.02em] text-ink-3">{title}</div>
      {children}
    </div>
  );
}

function SwitchLine({ icon, label, on, set }: { icon: ReactNode; label: string; on: boolean; set?: (on: boolean) => void }) {
  return (
    <div className="flex h-9 items-center gap-2.5">
      <span className="grid w-4 place-items-center text-ink-3">{icon}</span>
      <span className="min-w-0 flex-1 truncate text-sm">{label}</span>
      <Switch label={label} on={on} onChange={(v) => set?.(v)} disabled={!set} />
    </div>
  );
}

/** What a card says folded: ShareLink, Bash, the kinds' marks, its groups; 默认 where it has no row. */
function Summary({ row, kinds, groups, deflt, lead }: { row: Row; kinds: string[]; groups: number; deflt?: boolean; lead?: ReactNode }) {
  const used = row.harness.includes(ALL) ? kinds : kinds.filter((k) => row.harness.includes(k));
  const parts: ReactNode[] = [];
  if (lead) parts.push(lead);
  if (row.bash) parts.push("Bash");
  if (row.shareLink) parts.push("ShareLink");
  parts.push(
    used.length ? (
      <span className="flex items-center gap-[3px]">
        {used.map((k) => (
          <Logo key={k} agent={k as Agent} size={13} />
        ))}
      </span>
    ) : (
      t("members.noHarness")
    ),
  );
  parts.push(row.all ? t("members.allGroups") : row.guilds.length ? t("members.groupCount", { n: Math.min(row.guilds.length, groups) }) : t("members.noGroups"));
  if (deflt) parts.push(t("members.default"));
  return (
    <span className="no-bar flex h-[18px] items-center gap-2 overflow-x-auto text-[11.5px] whitespace-nowrap text-ink-3">
      {parts.map((p, i) => (
        <span key={i} className="flex shrink-0 items-center">
          {p}
        </span>
      ))}
    </span>
  );
}

/** One member's card. row: its own (none: deflt, the default it has); kinds and groups: what it may
 *  be given (a Link's member, what the Link shares); write: none, read only. */
export function MemberCard({
  who,
  face,
  name,
  kind,
  master,
  row,
  deflt,
  kinds,
  groups,
  write,
  reset,
  lead,
  detail,
}: {
  who: string;
  face: ReactNode;
  name: ReactNode;
  kind: Kind;
  master?: boolean;
  row: Row | undefined;
  deflt: Row;
  kinds: string[];
  groups: Shown[];
  write?: (next: Row) => void;
  reset?: () => void;
  lead?: ReactNode;
  /** Its own page (a login's: passkeys, name, removal). */
  detail?: () => void;
}) {
  const [open, setOpen] = useState(false);
  const shown = master ? MASTER : (row ?? deflt);
  const set = master ? undefined : write;
  const put = (p: Partial<Row>) => set?.({ ...shown, ...p });
  const groupIds = groups.map((g) => g.id);
  return (
    <div data-member={who} className={cn("rounded-xl transition-[background-color,box-shadow] duration-(--dur-2) hover:g-picked", open && "g-picked")}>
      <div role="button" tabIndex={0} aria-expanded={open} onClick={() => setOpen((o) => !o)} onKeyDown={(e) => (e.key === "Enter" || e.key === " ") && (e.preventDefault(), setOpen((o) => !o))} className="flex min-h-[50px] cursor-pointer items-center gap-2.5 px-2 py-[7px] select-none">
        <Face face={face} master={!!master} admin={!master && shown.admin} />
        <span className="flex min-w-0 flex-1 flex-col">
          <span className="truncate text-sm leading-5">{name}</span>
          <Summary row={shown} kinds={kinds} groups={groups.length} deflt={!master && !row} lead={lead} />
        </span>
        <BindTag who={who} />
        <svg viewBox="0 0 24 24" width={14} height={14} fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round" aria-hidden className={cn("shrink-0 text-ink-4 transition-transform duration-(--dur-2)", open && "rotate-90")}>
          <path d="m9 6 6 6-6 6" />
        </svg>
      </div>
      <div className={cn("grid transition-[grid-template-rows] duration-(--dur-2)", open ? "grid-rows-[1fr]" : "grid-rows-[0fr]")} inert={!open || undefined}>
        <div className="min-h-0 overflow-hidden">
          <div className={cn("pr-3 pb-3 pl-[52px] transition-opacity duration-(--dur-2)", open ? "opacity-100" : "opacity-0")}>
            <Rights kind={kind} row={shown} put={set && put} kinds={kinds} groups={groups} groupIds={groupIds} />
            {((reset && row) || detail) && (
              <div className="mt-2.5 flex gap-1.5">
                {reset && row && (
                  <button type="button" onClick={reset} className="g-press h-7 rounded-full px-3 text-xs text-ink-2 shadow-[inset_0_0_0_1px_var(--edge)] hover:text-ink">
                    {t("members.reset")}
                  </button>
                )}
                {detail && (
                  <button type="button" onClick={detail} className="g-press flex h-7 items-center gap-0.5 rounded-full pr-2 pl-3 text-xs text-ink-2 shadow-[inset_0_0_0_1px_var(--edge)] hover:text-ink">
                    {t("members.detail")}
                    <ChevronRight size={13} />
                  </button>
                )}
              </div>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}

/** A row's rights, its keys: the switches its kind has, then its Harness and groups. */
function Rights({ kind, row, put, kinds, groups, groupIds }: { kind: Kind; row: Row; put?: (p: Partial<Row>) => void; kinds: string[]; groups: Shown[]; groupIds: number[] }) {
  return (
    <>
      {kind !== "actor" && <SwitchLine icon={<ShieldCheck size={15} />} label={t("members.manage")} on={row.admin} {...(put ? { set: (admin: boolean) => put(admin ? { admin, bash: true, all: true, guilds: [] } : { admin }) } : {})} />}
      <SwitchLine icon={<SquareTerminal size={15} />} label="Bash" on={row.bash || row.admin} {...(put && !row.admin ? { set: (bash: boolean) => put({ bash }) } : {})} />
      {kind === "person" && <SwitchLine icon={<Link2 size={15} />} label="ShareLink" on={row.shareLink} {...(put ? { set: (shareLink: boolean) => put({ shareLink }) } : {})} />}
      <div className="mt-1.5 h-px bg-edge" />
      <Part title="Harness">
        <Chips
          label="Harness"
          options={kinds}
          all={row.harness.includes(ALL) || (kinds.length > 0 && kinds.every((k) => uses(row.harness, k)))}
          picked={row.harness.filter((k) => k !== ALL)}
          {...(put ? { set: (all: boolean, picked: string[]) => put({ harness: all ? [ALL] : picked }) } : {})}
          chip={(k, on, onClick) => <KindChip key={k} kind={k} on={on} {...(onClick ? { onClick } : { disabled: true })} />}
        />
      </Part>
      <Part title={t("members.groups")}>
        <Chips
          label={t("members.groups")}
          options={groupIds}
          all={row.all}
          picked={row.guilds}
          {...(put && !row.admin ? { set: (all: boolean, picked: number[]) => put({ all, guilds: all ? [] : picked }) } : {})}
          chip={(g, on, onClick) => {
            const w = g === ALL ? undefined : groups.find((x) => x.id === g);
            return <GroupChip key={String(g)} on={on} {...(onClick ? { onClick } : { disabled: true })} {...(w ? { face: <GroupMark w={w} /> } : {})} name={w ? w.name : t("members.all")} />;
          }}
        />
      </Part>
    </>
  );
}

/** Writes rows of machine: put a whole row, or take it (back to the default). */
function useRows(machine: string) {
  const save = useAccessWrite(machine);
  return {
    put: (who: string, r: Row) => save.mutate(() => api.setAccess(machine, who, r)),
    drop: (who: string) => save.mutate(() => api.revokeAccess(machine, who)),
  };
}

/** Who may change rows here: the Master and 管理成员, never their own (the server's rule). */
function useEditor() {
  const me = useMe().data;
  const may = isMaster(me) || !!me?.admin;
  const self = me?.id ?? "";
  return (who: string, master?: boolean) => may && !master && who !== self;
}

/** 本机: this node's people, their host rows. */
export function LocalMembers({ logins, open }: { logins: Login[]; open?: (login: string) => void }) {
  const { data } = useQuery(accessQ("host"));
  const groups = useShownGroups();
  const rows = useRows("host");
  const may = useEditor();
  const byWho = new Map((data?.users ?? []).map((u) => [u.who, u]));
  const ordered = [...logins.filter((l) => l.master), ...logins.filter((l) => !l.master)];
  return (
    <div className="flex flex-col gap-1">
      {ordered.map((l) => {
        const who = `${l.app}/${l.id}`;
        return (
          <MemberCard
            key={who}
            who={who}
            kind="person"
            face={<Avatar src={l.avatar} name={l.name} size={32} />}
            name={l.name}
            master={!!l.master}
            row={rowOf(byWho.get(who))}
            deflt={HOST_DEFAULT}
            kinds={AGENTS}
            groups={groups}
            {...(may(who, l.master) ? { write: (r: Row) => rows.put(who, r) } : {})}
            {...(open ? { detail: () => open(l.id) } : {})}
          />
        );
      })}
    </div>
  );
}

const ACTOR_ICON = { bot: BotIcon, script: FileCode2, cron: Clock } as const;

/** Bot 和脚本: this node's Bots, scripts and timed wakes, their host rows: Bash, Harness, groups. */
export function ActorMembers() {
  const me = useMe().data;
  const { data } = useQuery({ ...actorsQ(), enabled: !!me?.admin || isMaster(me) });
  const { data: host } = useQuery(accessQ("host"));
  const groups = useShownGroups();
  const rows = useRows("host");
  const may = useEditor();
  const byWho = new Map((host?.users ?? []).map((u) => [u.who, u]));
  const list: { a: ActorInfo; kind: keyof typeof ACTOR_ICON; line: string }[] = [
    ...(data?.bots ?? []).map((a) => ({ a, kind: "bot" as const, line: a.app ?? "Bot" })),
    ...(data?.scripts ?? []).map((a) => ({ a, kind: "script" as const, line: t("actors.scripts") })),
    ...(data?.crons ?? []).map((a) => ({ a, kind: "cron" as const, line: `${t("actors.crons")} ${a.cron ?? ""}`.trim() })),
  ];
  if (!list.length) return null;
  return (
    <div className="flex flex-col gap-1">
      {list.map(({ a, kind, line }) => {
        const Icon = ACTOR_ICON[kind];
        return (
          <MemberCard
            key={a.who}
            who={a.who}
            kind="actor"
            face={
              <span className="grid size-8 place-items-center rounded-full g-disc text-ink-2">
                <Icon size={16} />
              </span>
            }
            name={<span className={cn(!a.enabled && "text-ink-3")}>{a.name}</span>}
            row={rowOf(byWho.get(a.who))}
            deflt={{ ...HOST_DEFAULT, admin: !!a.admin, bash: !!a.admin, all: !!a.all, guilds: a.guilds ?? [] }}
            kinds={AGENTS}
            groups={groups}
            lead={line}
            {...(may(a.who) ? { write: (r: Row) => rows.put(a.who, { ...r, admin: false, shareLink: false }) } : {})}
          />
        );
      })}
    </div>
  );
}

/** A Link's kinds as it offers them. */
const offeredKinds = (l: ServerLink) => [...new Set((l.offered ?? []).map((o) => o.agent).filter((a): a is Agent => !!a))];

/** A Link's page: its 全部账号 (what it shares: each account's default and most), then each
 *  account of the other Iridium, its row on the Link's roster. */
export function LinkMembers({ l, peerName, peerFace, peerLogins, patch }: { l: ServerLink; peerName: string; peerFace: ReactNode; peerLogins: Login[]; patch?: (p: Parameters<typeof api.patchLink>[1]) => void }) {
  const manage = !!patch;
  const machine = "link:" + l.id;
  const { data } = useQuery(accessQ(machine));
  const all = useShownGroups();
  const rows = useRows(machine);
  const may = useEditor();
  const kinds = offeredKinds(l);
  const shared = l.all ? all : all.filter((g) => (l.groups ?? []).includes(g.id));
  const byWho = new Map((data?.users ?? []).map((u) => [u.who, u]));
  const ceiling: Row = { admin: false, bash: false, all: true, guilds: [], harness: kinds.length ? [ALL] : [], shareLink: false };
  const setKinds = (next: string[]) => {
    const keep = (l.offered ?? []).filter((o) => o.agent && next.includes(o.agent));
    const add = next.filter((k) => !keep.some((o) => o.agent === k)).map((k): ServerLinkOffer => ({ login: k, agent: k as Agent }));
    patch?.({ offered: [...keep.map((o): ServerLinkOffer => ({ login: o.login, agent: o.agent!, ...(o.cwd ? { cwd: o.cwd } : {}) })), ...add] });
  };
  const everyone: Row = { admin: false, bash: false, all: !!l.all, guilds: l.groups ?? [], harness: kinds, shareLink: false };
  return (
    <div className="flex flex-col gap-1">
      <div className="rounded-xl g-picked">
        <div className="flex min-h-[50px] items-center gap-2.5 px-2 py-[7px]">
          <span className="grid size-8 place-items-center rounded-full g-disc text-ink-2">{peerFace ?? <Server size={16} />}</span>
          <span className="flex min-w-0 flex-1 flex-col">
            <span className="truncate text-sm leading-5">{t("members.everyone", { node: peerName })}</span>
            <Summary row={everyone} kinds={AGENTS} groups={all.length} />
          </span>
        </div>
        <div className="pr-3 pb-3 pl-[52px]">
          <Part title="Harness">
            <Chips
              label="Harness"
              options={AGENTS as string[]}
              all={AGENTS.every((k) => kinds.includes(k))}
              picked={kinds}
              {...(manage ? { set: (on: boolean, picked: string[]) => setKinds(on ? (AGENTS as string[]) : picked) } : {})}
              chip={(k, on, onClick) => <KindChip key={k} kind={k} on={on} {...(onClick ? { onClick } : { disabled: true })} />}
            />
          </Part>
          <Part title={t("members.groups")}>
            <Chips
              label={t("members.groups")}
              options={all.map((g) => g.id)}
              all={!!l.all}
              picked={l.groups ?? []}
              {...(manage ? { set: (on: boolean, picked: number[]) => patch?.({ all: on, groups: on ? [] : picked }) } : {})}
              chip={(g, on, onClick) => {
                const w = g === ALL ? undefined : all.find((x) => x.id === g);
                return <GroupChip key={String(g)} on={on} {...(onClick ? { onClick } : { disabled: true })} {...(w ? { face: <GroupMark w={w} /> } : {})} name={w ? w.name : t("members.all")} />;
              }}
            />
          </Part>
        </div>
      </div>
      {peerLogins.filter((p) => isPersonLogin(l.app ?? "", p.id)).map((p) => {
        const who = `${l.app}/${p.id}`;
        const row = rowOf(byWho.get(who));
        const editable = manage && may(who);
        return (
          <MemberCard
            key={who}
            who={who}
            kind="peer"
            face={<Avatar src={p.avatar} name={p.name} size={32} />}
            name={p.name}
            row={row}
            deflt={ceiling}
            kinds={kinds}
            groups={shared}
            {...(editable ? { write: (r: Row) => rows.put(who, { ...r, shareLink: false }), reset: () => rows.drop(who) } : {})}
          />
        );
      })}
    </div>
  );
}
