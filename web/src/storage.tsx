import { useEffect, useState, type ComponentType, type ReactNode } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { get, write } from "./api/client";
import { useQuery } from "./api/query";
import type { Agent } from "./api/types.gen";
import { useAgents } from "./data";
import { bytes } from "./device/state";
import { t } from "./i18n";
import { Field } from "./rows";
import { agentName, useSure } from "./ui";
import { errText, toast } from "./toast";

type Volume = { count: number; bytes: number };
const groups = ["thumbs", "links", "logs", "backups"] as const;
type Group = typeof groups[number];
type Action = Group | "vacuum" | "repair" | "purge" | "scan";
type Report = {
  plan?: string; agent: Agent | ""; days: number; keep: number; at: number;
  running?: Action; error?: string; done?: Action; incomplete?: boolean; holdIncomplete?: boolean;
  records: Record<Agent, number>; database: number; active: Volume; archived: Volume;
  candidates?: { id: string; agent: Agent; at: number; bytes: number; native: boolean }[];
  eligible: Volume; holdOnly: number; residual?: string[]; cache: Partial<Record<Group, Volume>>;
};
const path = "/v1/internal/storage";
export const storageQ = { queryKey: ["disk-space"], queryFn: () => get<Report>(path), staleTime: 5000 };
const key = "g-press min-h-8 rounded-md px-2 py-1.5 text-sm text-ink enabled:hover:bg-ink/6 disabled:opacity-40 pointer-coarse:min-h-10";
const input = "w-24 rounded-md bg-transparent px-2 py-1 text-right tabular-nums focus:ring-1";
const note = "px-2.5 py-1 text-xs leading-5 text-ink-3";
const amount = (v: Volume) => v.count + " / " + bytes(v.bytes);

function Confirm({ label, run }: { label: string; run: () => void }) {
  const { armed, press, disarm } = useSure(run);
  return <button type="button" className={key + (armed ? " text-err!" : "")} onClick={press} onBlur={disarm}>
    {armed ? t("space.confirm", { action: label }) : label}
  </button>;
}

export function StorageRows({ Block }: { Block: ComponentType<{ title?: string; children: ReactNode }> }) {
  const qc = useQueryClient();
  const kinds = useAgents().data ?? [];
  const { data: d } = useQuery({ ...storageQ, refetchInterval: (q) => q.state.data?.running ? 1000 : false });
  const [agent, choose] = useState<Agent | "">(d?.agent || "");
  const [days, age] = useState(String(d?.at ? d.days : 30));
  const [keep, retain] = useState(String(d?.keep || 3));
  const [pending, setPending] = useState(false);
  const [review, setReview] = useState("");
  const [word, setWord] = useState("");
  const busy = !!d?.running || pending;
  const same = !!d && d.agent === agent && String(d.days) === days && String(d.keep) === keep;
  const allowed = same && !!d?.plan && !busy;
  const valid = /^\d+$/.test(days) && +days <= 36500 && /^\d+$/.test(keep) && +keep >= 1 && +keep <= 100;
  useEffect(() => {
    if (d?.done === "purge" || d?.done === "repair") void qc.invalidateQueries({ queryKey: ["managedAgents"] });
  }, [qc, d?.done, d?.at]);
  const run = async (action: Action) => {
    if (busy || (action !== "scan" && !allowed)) return;
    setPending(true);
    setReview("");
    setWord("");
    try {
      await write("POST", path, action === "scan" ? { action, agent, days: +days, keep: +keep } :
        { action, plan: d?.plan, confirm: action === "purge" ? word : undefined });
      await qc.invalidateQueries({ queryKey: storageQ.queryKey });
    } catch (e) {
      toast(t("space.title"), { error: true, description: errText(e) });
    } finally { setPending(false); }
  };
  return <>
    <Block title={t("space.filters")}>
      <Field label="Agent">
        <select className="max-w-full bg-transparent" value={agent} disabled={busy} onChange={(e) => choose(e.target.value as Agent | "")}>
          <option value="">{t("space.all")}</option>
          {kinds.map((a) => <option key={a.agent} value={a.agent}>{agentName(a.agent)}</option>)}
        </select>
      </Field>
      <Field label={t("space.days")}><input className={input} type="number" min={0} max={36500} value={days} disabled={busy} onChange={(e) => age(e.target.value)} /></Field>
      <Field label={t("space.keep")}><input className={input} type="number" min={1} max={100} value={keep} disabled={busy} onChange={(e) => retain(e.target.value)} /></Field>
      <div className="flex items-center justify-between px-2">
        <span className="text-xs text-ink-3">{d?.at ? t("space.updated") + " " + new Date(d.at).toLocaleString() : ""}</span>
        <button className={key} disabled={busy || !valid} onClick={() => void run("scan")}>{t(busy ? "space.scanning" : "space.scan")}</button>
      </div>
      {d?.error && <p className={note + " break-all text-err!"}>{d.error}</p>}
      {!busy && d?.done && d.done !== "scan" && <p className={note}>{t("space.completed")}</p>}
      {!!d?.at && !busy && !allowed && <p className={note}>{t(same ? "space.noPlan" : "space.reset")}</p>}
      {(d?.incomplete || d?.holdIncomplete) && <p className={note}>{t("space.incomplete")}</p>}
    </Block>
    {!!d?.at && <>
      <Block title={t("space.records")}>
        {kinds.map(({ agent: a }) => <Field key={a} label={agentName(a)}>{bytes(d.records[a] ?? 0)}</Field>)}
      </Block>
      <Block title={t("space.hold")}>
        <Field label={t("space.active")}>{amount(d.active)}</Field>
        <Field label={t("space.archived")}>{amount(d.archived)}</Field>
      </Block>
      <Block title={t("space.cache")}>
        {groups.map((g) => <Field key={g} label={t(`space.${g}`)}>
          {bytes(d.cache[g]?.bytes ?? 0)}
          {allowed && !!d.cache[g]?.count && <Confirm label={t("space.clean")} run={() => void run(g)} />}
        </Field>)}
        <p className={note}>{t("space.explain")}</p>
      </Block>
      <Block title={t("space.maintenance")}>
        <Field label="SQLite">{bytes(d.database)}{allowed && <Confirm label={t("space.vacuum")} run={() => void run("vacuum")} />}</Field>
        <p className={note}>{t("space.lock")}</p>
        <Field label={t("space.residual")}>{d.residual?.length ?? 0}</Field>
        {!!d.residual?.length && <details className={note}><summary>{t("space.reviewRepair")}</summary>
          <div className="max-h-40 select-text overflow-auto break-all">{d.residual.map((id) => <div key={id}>{id}</div>)}</div>
          {allowed && <Confirm label={t("space.repair")} run={() => void run("repair")} />}
        </details>}
      </Block>
      {same && <Block title={t("space.main")}>
        <Field label={t("space.eligible", { n: d.eligible.count })}>{bytes(d.eligible.bytes)}</Field>
        <p className={note}>{t("space.warning")}</p>
        {d.holdOnly > 0 && <p className={note}>{t("space.holdOnly", { n: d.holdOnly })}</p>}
        {allowed && d.eligible.count > 0 && (review !== d.plan ?
          <button className={key + " self-end text-err!"} onClick={() => { setReview(d.plan!); setWord(""); }}>{t("space.review")}</button> :
          <div className="flex flex-wrap items-center justify-end gap-2 px-2">
            <div className="max-h-52 w-full select-text overflow-auto text-xs">
              {d.candidates?.map((x) => <div key={x.id} className="py-1.5">
                <div className="flex flex-wrap justify-between gap-x-2"><span>{agentName(x.agent)} / {x.native ? t("space.both") : "Iridium"}</span><span>{bytes(x.bytes)}</span></div>
                <div className="break-all text-ink-3">{new Date(x.at).toLocaleDateString()} / {x.id}</div>
              </div>)}
            </div>
            <label className="text-xs">{t("space.type")}<input value={word} className={input} autoComplete="off" onChange={(e) => setWord(e.target.value)} /></label>
            <button className={key + " text-err!"} disabled={word !== "DELETE"} onClick={() => void run("purge")}>{t("space.purge")}</button>
          </div>)}
      </Block>}
    </>}
  </>;
}
