// What this Iridium offers another over a Link (docs/link.md): the kinds of agent it has, each
// a row checked as pressed (kumo, 2026-12-05: a check, not a switch), none at first. No role is
// offered (kumo, 2026-12-06: a role is a card to start sessions from, nobody). The same rows where a Link
// is made (manage.tsx NewLink) and where another Iridium's asking is allowed, which links back
// (manage.tsx PairDetail, confirms.tsx PairCard), and with them the folder groups shared (the
// guest's picker, none at first; docs/link.md "共享"). The other Iridium's name there too (useLinkName).
import { useState } from "react";
import type { Agent, LinkScope, ServerLinkOffer } from "./api/types.gen";
import { useAgents, useApps } from "./data";
import { planName, useQuota } from "./quota";
import { t } from "./i18n";
import { Unfold } from "./rows";
import { badName } from "./toast";
import { Check } from "lucide-react";
import { agentName, cn, Logo } from "./ui";
import { GroupPicker } from "./guest";

/** What the other Iridium of a Link is called here, typed as the Link is made or another
 *  Iridium's asking is allowed (docs/link.md "名字"): none typed, hint (what it is called then).
 *  input, its box; said, why the gate refused it, under it (refused: e was that, said so). */
export function useLinkName(hint: string, box: string) {
  const [name, setName] = useState("");
  const [why, setWhy] = useState("");
  const [bad, setBad] = useState(false);
  const input = (
    <input
      value={name}
      maxLength={12}
      onChange={(e) => (setName(e.target.value), setBad(false))}
      placeholder={hint}
      aria-label={t("term.name")}
      aria-invalid={bad || undefined}
      autoCapitalize="none"
      autoCorrect="off"
      spellCheck={false}
      className={box}
    />
  );
  const said = (
    <Unfold open={bad}>
      <p role="alert" className="m-0 text-xs text-err">
        {why}
      </p>
    </Unfold>
  );
  const refused = (e: unknown) => {
    const w = badName(e);
    if (w) (setWhy(w), setBad(true));
    return !!w;
  };
  return { name: name.trim(), input, said, refused };
}

/** What a card says of a kind besides its name: its version, its plan (only where known). */
export type AgentAbout = (a: Agent) => { version?: string; plan?: string };

/** The kinds as cards, as many to a row as fit, the rest on the next (none cut): each its mark,
 *  its name (an ellipsis where long), its version under it, its plan at the top right where the
 *  data has one. onToggle: picked by pressing, the one picked white and lifted (g-picked) with a
 *  check, the others fainter in a hairline (g-tag; kumo #173: picked and not told apart); none:
 *  read-only, each drawn as picked. The same cards
 *  where a Link is made, where it is set and where another's is shown. */
export function AgentOfferRows({
  agents,
  selected,
  onToggle,
  about,
  locked,
}: {
  agents: readonly Agent[];
  selected?: readonly Agent[];
  onToggle?: (a: Agent) => void;
  about?: AgentAbout;
  /** Not to be ticked: its Link not given to this login (Settings › Harness). */
  locked?: (a: Agent) => boolean;
}) {
  if (!agents.length) {
    return <div className="flex h-9 items-center px-2.5 text-sm text-ink-3">{t("manage.none")}</div>;
  }
  return (
    <div className="mx-2.5 my-1.5 grid grid-cols-[repeat(auto-fill,minmax(10rem,1fr))] gap-1.5 rounded-[14px] bg-(--tray) p-1.5">
      {agents.map((a) => {
        const lit = onToggle ? !!selected?.includes(a) : true;
        const { version, plan } = about?.(a) ?? {};
        const body = (
          <>
            <span className="flex min-w-0 items-center gap-2">
              <span className={cn("grid shrink-0 transition-[opacity,filter] duration-(--dur-2)", !lit && "opacity-40 grayscale")}>
                <Logo agent={a} size={18} />
              </span>
              <span className="min-w-0 flex-1 truncate text-sm font-medium">{agentName(a)}</span>
              {plan && <span className="shrink-0 rounded-sm bg-(--fill) px-1 text-[10.5px] leading-4 font-normal text-ink-3">{plan}</span>}
            </span>
            <span className="flex h-4 items-center gap-1 pl-6.5 font-mono text-[11px] text-ink-3 tabular-nums">
              <span className="min-w-0 flex-1 truncate">{version}</span>
              {onToggle && lit && <Check size={13} className="shrink-0 text-ink-2" aria-hidden />}
            </span>
          </>
        );
        const card = cn("flex min-w-0 flex-col gap-1 rounded-[10px] px-3 py-2.5 text-left transition-[color,background-color,box-shadow] duration-(--dur-2)", lit ? "g-dock-on" : "bg-transparent text-ink-3");
        return onToggle ? (
          <button
            key={a}
            type="button"
            role="checkbox"
            aria-checked={lit}
            aria-label={agentName(a)}
            disabled={!lit && locked?.(a)}
            title={!lit && locked?.(a) ? t("offer.noLink") : undefined}
            onClick={() => onToggle(a)}
            className={cn("g-press", card, !lit && "hover:text-ink-2 disabled:pointer-events-none disabled:opacity-50")}
          >
            {body}
          </button>
        ) : (
          <div key={a} className={card}>
            {body}
          </div>
        );
      })}
    </div>
  );
}

/** What the cards say of this Iridium's kinds: the version its computer reports, the plan its quota
 *  read says (Claude, Antigravity). */
export function useAgentAbout(): AgentAbout {
  const host = (useApps().data?.apps ?? []).find((x) => x.host)?.computer?.agents;
  const quota = useQuota();
  return (a) => {
    const plan = planName(quota?.agents.find((x) => x.agent === a && (x.plan || x.planType)));
    return { version: host?.find((x) => x.agent === a)?.version, ...(plan ? { plan } : {}) };
  };
}

/** The kinds of agent here that may be offered, those chosen as a Link's offers, and their rows;
 *  the folder groups chosen to share, and their picker (a field's line of its own). */
export function useOffers(scope?: LinkScope, save?: (offers:ServerLinkOffer[])=>void, about?: AgentAbout) {
  const [groups, setGroups] = useState<number[]>(scope?.groups ?? []);
  const infos = (useAgents().data ?? []).filter((x) => !x.missing);
  const kinds = infos.map((x) => x.agent);
  const locked = (a: Agent) => !infos.find((x) => x.agent === a)?.canLink;
  const [draft, setOn] = useState<Agent[]>(() => scope?.offered?.flatMap(o => o.agent ? [o.agent] : []) ?? []);
  const active=scope?.offered??[];
  // Existing Links keep their offers. A draft may only include agents this login can still share.
  const on = save ? active.flatMap((o) => (o.agent ? [o.agent] : [])) : kinds.filter((a) => draft.includes(a) && !locked(a));
  const flip=(a:Agent)=>{
   if(save) save(on.includes(a)?active.filter(o=>o.agent!==a):[...active,{login:a,agent:a}]);
   else setOn(v=>v.includes(a)?v.filter(x=>x!==a):[...v,a]);
  };
  const chosen: ServerLinkOffer[] = kinds.filter((k) => on.includes(k)).map((a) => ({ login: a, agent: a }));
  const rows = <AgentOfferRows agents={kinds} selected={on} onToggle={flip} about={about} locked={locked} />;
  const picker = <GroupPicker picked={groups} set={setGroups} />;
  return { chosen, groups, rows, picker, count: on.length, of: kinds.length };
}
