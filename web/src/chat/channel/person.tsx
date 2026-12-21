// A person's card in a channel (the user, 2026-11-13: people, apps and agents are peers): their
// face pressed opens it, as an agent's does (members.tsx Card). Their face and name; and 提及,
// "@name" in the composer.
import { Menu } from "@base-ui/react/menu";
import { useQueryClient } from "@tanstack/react-query";
import { AtSign, ChevronRight } from "lucide-react";
import { useEffect, useMemo, useRef, useState, type CSSProperties } from "react";
import { ApiError, api } from "../../api/client";
import { t } from "../../i18n";
import { isComputer, useApps, useMe } from "../../data";
import type { ChannelMembers, MachineGrant, Me, MemberAccess } from "../../api/types.gen";
import { AccessMenu, tierCaps, tierLabel, useAccessActions, useShownGroups } from "../../guest";
import { Crop } from "../../profile";
import { errText, toast } from "../../toast";
import { Avatar, cn, usePointAnchor, ROOM_SIDE, MenuPortal } from "../../ui";
import { appPrefix, isBotID, oneID, pairOf, personPattern, who } from "../../who";
import { ITEM, POPUP } from "./invite";
import { AgentCard } from "./members";
import { userOf, type AgentRow } from "./lib";
import { lendActs } from "./menu";
import { namesOf, type Named } from "./nick";
import { InlineName, ProfileCard, useCard, type CardKey } from "./profilecard";
import { hasApp, hasLogin, isLinkPerson, peopleOf } from "./setup";
import { isFar, NODE_TYPE } from "../../node";
import { NodeLine, nodeName, useNode } from "../../nodebadge";

const selfNameError = (e: unknown) => {
  if (e instanceof ApiError) {
    const code = (e.body as { nameError?: string } | undefined)?.nameError;
    if (code) return code === "taken" ? t("me.nameTaken") : t("me.nameBad");
    if ((e.body as { code?: string } | undefined)?.code === "built_in") return t("me.localOnly");
  }
  return errText(e);
};

/** user: their Satori user id (a login's, an app's login's); app: the app they came by. The one card (profilecard.tsx): their
 *  background, face, name, signature. Your own card supports inline avatar and name editing. */
export function PersonCard({ user, name, avatar, app, call }: { user: string; name: string; avatar?: string; app?: string; call?: (name: string) => void }) {
  const qc = useQueryClient();
  const me = useMe().data;
  const appsData = useApps().data;
  const card = useCard(user);
  const node = useNode(user);
  const w = who(user);
  const isBotUser = isBotID(user);
  const localBot = isBotUser && !w.node ? (appsData?.apps ?? []).find((a) => a.id === w.app) : undefined;
  const botEditable = !!localBot && !!me && (me.admin || localBot.owner?.id === me.login);
  const editable = botEditable || (!!me && !node && user === me.id && (!me.local || !!me.login));
  const [picture, setPicture] = useState<string>();
  const [editingAccess, setEditingAccess] = useState(false);
  const file = useRef<HTMLInputElement>(null);
  useEffect(
    () => () => {
      if (picture) URL.revokeObjectURL(picture);
    },
    [picture],
  );
  const saveSelf = async (p: { name?: string; avatar?: Blob }) => {
    if (botEditable && localBot) {
      await api.profile(p, localBot.id);
      void qc.invalidateQueries({ queryKey: ["apps"] });
      void qc.invalidateQueries({ queryKey: ["card"] });
      void qc.invalidateQueries({ queryKey: ["members"] });
      return;
    }
    const next = await api.profile(p);
    if (me) qc.setQueryData(["me"], { ...me, name: next.name, avatar: next.avatar } satisfies Me);
    void qc.invalidateQueries({ queryKey: ["apps"] });
    void qc.invalidateQueries({ queryKey: ["card"] });
  };
  const keys: CardKey[] = [];
  if (call) keys.push({ icon: <AtSign size={14} />, label: t("channel.call"), run: () => call(name) });
  const currentName = botEditable && localBot ? localBot.name : editable && me ? me.name : name;
  const shown = nodeName(currentName, node);
  const faceSrc = botEditable && localBot ? (localBot.avatar ?? avatar ?? card?.avatar) : editable && me ? (me.avatar ?? avatar ?? card?.avatar) : (avatar ?? card?.avatar);
  const access = card?.access;
  const isLink = !!access && access.machine.startsWith("link:");
  const caps = access ? tierCaps(access, isLink) : "";

  if (editable && picture) {
    return (
      <div className="g-slide p-3.5">
        <Crop
          src={picture}
          onCancel={() => setPicture(undefined)}
          onDone={(blob) =>
            void saveSelf({ avatar: blob }).then(
              () => setPicture(undefined),
              (e) => toast(t("me.avatar"), { error: true, description: selfNameError(e) }),
            )
          }
        />
      </div>
    );
  }
  if (editingAccess && access?.manage) {
    return <PersonAccessEditor user={user} name={currentName} access={access} onClose={() => setEditingAccess(false)} />;
  }
  return (
    <>
      {editable && (
        <input
          hidden
          ref={file}
          type="file"
          accept="image/png,image/jpeg,image/webp"
          onChange={(e) => {
            const f = e.target.files?.[0];
            e.target.value = "";
            if (f) setPicture(URL.createObjectURL(f));
          }}
        />
      )}
      <ProfileCard
        face={<Avatar src={faceSrc} name={currentName} size={56} type={isBotUser ? "bot" : undefined} pattern={personPattern(user)} />}
        faceEdit={editable ? { label: t("profile.avatarChange"), onClick: () => file.current?.click() } : undefined}
        name={shown}
        title={
          editable ? (
            <InlineName
              value={currentName}
              label={t("profile.name")}
              max={botEditable ? 32 : 12}
              save={(next) => saveSelf({ name: next })}
              explain={selfNameError}
            />
          ) : undefined
        }
        sub={
          node
            ? isBotUser
              ? t("bot.node")
              : undefined
            : localBot
              ? [localBot.online ? t("bot.online") : t("bot.offline"), localBot.owner ? t("actors.creator", { name: localBot.owner.name }) : t("bot.noOwner")].join(" ")
              : app
        }
        more={
          <>
            <NodeLine node={node} />
            {access && (
              <div className="mt-2.5 flex flex-col gap-1 text-xs">
                {access.manage ? (
                  <button
                    type="button"
                    onClick={() => setEditingAccess(true)}
                    className="g-press -mx-2 flex min-h-7 items-center justify-between gap-3 rounded-md px-2 text-left hover:g-picked"
                  >
                    <span className="shrink-0 text-ink-3">{t("access.tier")}</span>
                    <span className="flex min-w-0 items-center gap-1 text-ink">
                      <span className="truncate">{tierLabel(access)}</span>
                      <ChevronRight size={13} className="shrink-0 text-ink-4" />
                    </span>
                  </button>
                ) : (
                  <div className="flex min-h-6 items-center justify-between gap-3">
                    <span className="shrink-0 text-ink-3">{t("access.tier")}</span>
                    <span className="truncate text-ink">{tierLabel(access)}</span>
                  </div>
                )}
                {caps && (
                  <div className="flex min-h-6 items-start justify-between gap-3">
                    <span className="shrink-0 text-ink-3">{t("access.caps")}</span>
                    <span className="min-w-0 text-right leading-5 text-ink-2">{caps}</span>
                  </div>
                )}
              </div>
            )}
          </>
        }
        keys={keys}
      />
    </>
  );
}

/** In-place tier editor slid inside the 320px PersonCard popover for both host and Link users. */
function PersonAccessEditor({ user, name, access, onClose }: { user: string; name: string; access: MemberAccess; onClose: () => void }) {
  const allGroups = useShownGroups();
  const isLink = access.machine.startsWith("link:");
  const groups = isLink ? allGroups : undefined;
  const [draft, setDraft] = useState<MachineGrant>(() => ({
    admin: !!access.admin,
    bash: !!access.bash,
    all: !!access.all,
    guilds: access.guilds ?? [],
  }));
  const { onPick, busy } = useAccessActions(access.machine, user);
  return (
    <div className="g-slide flex flex-col p-2">
      <AccessMenu
        value={draft}
        isLink={isLink}
        groups={groups}
        busy={busy}
        title={name}
        onBack={onClose}
        onDone={onClose}
        onPick={(next) => {
          setDraft(next);
          onPick(next);
        }}
      />
    </div>
  );
}

/** What may be done to a person from a menu (their face's, the members' list): 提及, as their
 *  card has it. One implementation for every menu that has them. */
export function usePersonActs(name: string, call?: (name: string) => void) {
  // After a frame: the menu shuts first, and what opens is not shut with it.
  const later = (f: () => void) => () => requestAnimationFrame(f);
  return [
    call && { icon: <AtSign size={15} />, label: t("channel.call"), run: later(() => call(name)) },
  ].filter((x) => !!x);
}

/** usePersonActs as a menu's items. */
export function PersonItems({ name, call }: { name: string; call?: (name: string) => void }) {
  const items = usePersonActs(name, call);
  return (
    <>
      {items.map((x, i) => (
        <Menu.Item key={x.label} onClick={x.run} style={{ "--i": i } as CSSProperties} className={ITEM}>
          <span className="text-ink-2">{x.icon}</span>
          <span className="flex-1">{x.label}</span>
        </Menu.Item>
      ))}
    </>
  );
}

/** A person's face's menu, the right button or a finger held down (kumo, 2026-11-16: an agent's
 *  face has one, a person's had none): 提及, as their card has it. */
export function PersonMenu({ name, call, at, close }: { name: string; call?: (name: string) => void; at: { x: number; y: number } | null; close: () => void }) {
  const anchor = usePointAnchor(at);
  const items = usePersonActs(name, call);
  if (!items.length) return null;
  return (
    <Menu.Root open={at !== null} onOpenChange={(o) => !o && close()}>
      <MenuPortal>
        <Menu.Positioner anchor={anchor} {...ROOM_SIDE} align="start" collisionPadding={8} className="z-50">
          <Menu.Popup finalFocus={false} className={cn(POPUP, "no-bar max-h-(--available-height) min-w-52 overflow-y-auto p-1.5")}>
            <div className="g-stagger flex flex-col">
              <PersonItems name={name} call={call} />
            </div>
          </Menu.Popup>
        </Menu.Positioner>
      </MenuPortal>
    </Menu.Root>
  );
}

/** A member of a channel's people and apps as a row: an agent (who.ts) an agent's, one of a
 *  node's as this one's are (its session there: AgentFace, AgentCard, what may be done with it
 *  done there), its kind where said; anyone else a person's row. */
function rowOf({ member, agent, nick, name, avatar, node }: { member: string; agent?: AgentRow["agent"]; nick: string; name: string; avatar?: string; node?: string }): AgentRow {
  const w = who(member);
  const row: AgentRow = { session: "", member, agent: agent ?? ("" as AgentRow["agent"]), nick, name, status: "idle", on: [], ...(avatar ? { avatar } : {}), ...(node ? { node } : {}) };
  return w.kind === "agent" ? { ...row, session: w.session! } : { ...row, person: true };
}

/** A channel's people and apps as an @ names them (peers of its agents): each login among its
 *  people, each app whose all are, each by its ID (who.ts loginID; an app's all "<prefix>/*", appPrefix); no computer (not
 *  invited, the owner, 2026-11-14). A login of this page's own app has no app named beside it
 *  (kumo, 2026-12-07: Ir-Web on every row). A node's agents among them are agents' rows (rowOf;
 *  kumo, 2026-12-08: Kaede was a person). */
export function usePeople(members?: ChannelMembers): AgentRow[] {
  const apps = useApps().data;
  return useMemo(() => {
    if (!members) return [];
    // A node's channel (api.ts farMembers): its members and logins as its node gave them.
    const out: AgentRow[] = [];
    if (isFar(members.channel)) {
      const seenMembers = new Set<string>();
      for (const m of members.members) {
        seenMembers.add(m.member);
        out.push(rowOf({ member: m.member, agent: m.agent, nick: m.name || m.member, name: "", avatar: m.avatar, node: m.node }));
      }
      const links = new Set((members.apps ?? []).filter((a) => a.type === NODE_TYPE).map((a) => a.id));
      for (const l of members.logins ?? []) {
        if (seenMembers.has(l.member) || (links.has(l.app) && !isLinkPerson(l.id))) continue;
        seenMembers.add(l.member);
        out.push(rowOf({ member: l.member, nick: l.name || l.member, name: "", avatar: l.avatar, node: l.node }));
      }
    } else {
      const ps = peopleOf(members);
      for (const a of apps?.apps ?? []) {
        if (isComputer(a)) continue;
        // All of this page's logins are no one to name: each of them is here (kumo, 2026-12-08:
        // never Ir-Web).
        const app = appPrefix(a);
        if (hasApp(ps, app) && !a.web) out.push(rowOf({ member: `${app}/*`, nick: a.name, name: t("channel.app"), avatar: a.avatar }));
        const link = a.type === NODE_TYPE;
        for (const l of (apps?.logins ?? []).filter((x) => x.app === a.id)) {
          // Under a Link app, apps.logins also carries peer agent sessions (agent:*), scripts, and
          // shared agent kinds; peer agents belong in a channel only via members.members.
          if (link && !isLinkPerson(l.id)) continue;
          const member = `${app}/${l.id}`;
          // Of another Iridium (its app's login): its node's badge says so, not its app's name.
          const node = who(member).node;
          if (hasLogin(ps, app, l.id)) out.push(rowOf({ member, nick: l.name, name: a.web || node ? "" : a.name, avatar: l.avatar, node }));
        }
      }
    }
    // A bound pair's two logins are one row (docs/link.md "账号绑定"): its name and face, no node.
    const seen = new Set<string>();
    return out.flatMap((r) => {
      const pair = pairOf(r.member);
      if (!pair) return [r];
      if (seen.has(pair.here)) return [];
      seen.add(pair.here);
      const { node: _node, ...rest } = r;
      return [{ ...rest, nick: pair.name, name: "", ...(pair.avatar ? { avatar: pair.avatar } : {}) }];
    });
  }, [apps, members]);
}

/** A channel's members as its words name them (nick.tsx Nicks) and as its composer's @ lists
 *  them: named, for the words (the one looking among them: others name it); others, the people
 *  and apps but the one looking, for the @ list. Pressed in the words, a member's card: the one
 *  its face opens. call: "@name" into the composer; record: as an agent's face takes it. */
export function useNamed({ channel, agents, members, may, call, record }: { channel: string; agents: AgentRow[]; members?: ChannelMembers; may: boolean; call: (name: string) => void; record?: (session: string, name?: string) => void }): { named: Named; others: AgentRow[] } {
  const people = usePeople(members);
  const me = members?.me;
  // As they are now, for a card opened later.
  const fns = useRef({ call, record });
  fns.current = { call, record };
  // Lent to the member's menu opened from the bar's list (menu.ts): the same @, the same way
  // to a session's record, as the faces here have.
  useEffect(() => lendActs(channel, { call: may ? (n) => fns.current.call(n) : undefined, record: record && ((x, n) => fns.current.record?.(x, n)) }), [channel, may, !record]);
  const named = useMemo<Named>(
    () => ({
      agents,
      people,
      channel,
      may,
      names: namesOf(agents, people),
      card: (m, done) => {
        const name = (n: string) => (done(), fns.current.call(n));
        if (m.person) return <PersonCard user={userOf(m.member)} name={m.nick} avatar={m.avatar} app={m.name} call={may ? name : undefined} />;
        return <AgentCard channel={channel} a={m} call={may ? name : undefined} record={fns.current.record && ((x, n) => fns.current.record?.(x, n))} may={may} done={done} />;
      },
    }),
    [channel, agents, people, may, !!record],
  );
  // An app's all is no one to @ (kumo, 2026-12-04): Iridium marks logins, so its row would put
  // the very "@name" its login's does, twice in the list. Its logins are there. Agents already
  // present in the channel's agent rows are excluded so they are never listed twice without model.
  const others = useMemo(() => {
    const agentIds = new Set(agents.map((a) => a.member));
    return people.filter((p) => (!me || oneID(p.member) !== oneID(me)) && !p.member.endsWith("/*") && !agentIds.has(p.member));
  }, [agents, people, me]);
  return { named, others };
}
