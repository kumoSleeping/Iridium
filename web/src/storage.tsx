import { useEffect, useState, type ComponentType, type ReactNode } from "react";
import { useQueryClient, type QueryClient } from "@tanstack/react-query";
import { get, write } from "./api/client";
import { useQuery } from "./api/query";
import type { Agent, Apps } from "./api/types.gen";
import { useAgents, useApps } from "./data";
import { bytes } from "./device/state";
import { t } from "./i18n";
import type { Key } from "./i18n/zh";
import { NODE_TYPE } from "./node";
import { Field } from "./rows";
import { agentName, cn, useSure } from "./ui";
import { errText, toast } from "./toast";

type Volume = { count: number; bytes: number };
export type MountStat = {
  mount: string;
  totalBytes: number;
  freeBytes: number;
  usedBytes?: number;
  usedPct: number;
};
type QueueItem = {
  id: string;
  tier: "safe" | "caution";
  scope: "disk" | "db_file" | "db_rows";
  count: number;
  bytes: number;
  needsVacuum?: boolean;
  samples?: string[];
};
type Action = "scan" | "apply" | "vacuum" | "repair" | "purge";
type Locations = {
  scratch: string;
  cache: string;
  goCache: string;
  defaultScratch: string;
  defaultCache: string;
};
type Paths = Pick<Locations, "scratch" | "cache" | "goCache">;
const locationFields = [
  ["scratch", "space.scratch", "defaultScratch"],
  ["cache", "space.thumbsPath", "defaultCache"],
  ["goCache", "space.goCache", null],
] as const;

export type Report = {
  locations?: Locations;
  mounts?: MountStat[];
  plan?: string;
  agent: Agent | "";
  days: number;
  keep: number;
  at: number;
  autoGcAt?: number;
  autoVacuum?: boolean;
  running?: string;
  progress?: string;
  error?: string;
  done?: string;
  incomplete?: boolean;
  holdIncomplete?: boolean;
  records: Record<Agent, number>;
  database: number;
  freelist?: number;
  totalReclaimable?: number;
  output: number;
  active: Volume;
  archived: Volume;
  candidates?: { id: string; agent: Agent; at: number; bytes: number; native: boolean }[];
  eligible: Volume;
  holdOnly: number;
  residual?: string[];
  queue?: QueueItem[];
};

const path = "/v1/internal/storage";
const storagePath = (node = "") => (node ? `${path}?node=${encodeURIComponent(node)}` : path);
export const storageNodeQ = (node = "") => ({
  queryKey: node ? (["disk-space", node] as const) : (["disk-space"] as const),
  queryFn: () => get<Report>(storagePath(node)),
  staleTime: 5000,
  ...(node ? { meta: { inside: true } } : {}),
});
export const storageQ = storageNodeQ();
export const storageAhead = (qc: QueryClient) => {
  void qc.prefetchQuery(storageQ);
  const apps = qc.getQueryData<Apps>(["apps"]);
  apps?.apps.forEach((a) => {
    if (a.type === NODE_TYPE && a.online) void qc.prefetchQuery(storageNodeQ(a.id));
  });
};

const key = "g-press min-h-8 rounded-md px-2 py-1.5 text-sm text-ink enabled:hover:g-picked disabled:opacity-40 pointer-coarse:min-h-10";
const input = "w-24 rounded-md bg-transparent px-2 py-1 text-right tabular-nums focus:ring-1";
const note = "px-2.5 py-1 text-xs leading-5 text-ink-3";
const amount = (v: Volume) => v.count + " / " + bytes(v.bytes);

const queueMeta: Record<string, { title: Key; desc: Key }> = {
  "disk:backups_legacy": { title: "space.q.backups_legacy", desc: "space.q.backups_legacy.desc" },
  "disk:backups_excess": { title: "space.q.backups_excess", desc: "space.q.backups_excess.desc" },
  "disk:released": { title: "space.q.released", desc: "space.q.released.desc" },
  "disk:thumbs": { title: "space.q.thumbs", desc: "space.q.thumbs.desc" },
  "disk:logs_stacks": { title: "space.q.logs_stacks", desc: "space.q.logs_stacks.desc" },
  "disk:tmp_orphans": { title: "space.q.tmp_orphans", desc: "space.q.tmp_orphans.desc" },
  "db:transient_and_legacy": { title: "space.q.transient_and_legacy", desc: "space.q.transient_and_legacy.desc" },
  "disk:hold_outlog": { title: "space.q.hold_outlog", desc: "space.q.hold_outlog.desc" },
  "disk:links_unreferenced": { title: "space.q.links_unreferenced", desc: "space.q.links_unreferenced.desc" },
  "db:injections_archived": { title: "space.q.injections_archived", desc: "space.q.injections_archived.desc" },
  "db:fts_archived": { title: "space.q.fts_archived", desc: "space.q.fts_archived.desc" },
  "disk:remote_dsh": { title: "space.q.remote_dsh", desc: "space.q.remote_dsh.desc" },
  "disk:worktrees_merged": { title: "space.q.worktrees_merged", desc: "space.q.worktrees_merged.desc" },
};

function Confirm({ label, run, disabled, danger }: { label: string; run: () => void; disabled?: boolean; danger?: boolean }) {
  const { armed, press, disarm } = useSure(run);
  return (
    <button
      type="button"
      disabled={disabled}
      className={key + (armed || danger ? " text-err!" : "")}
      onClick={press}
      onBlur={disarm}
    >
      {armed ? t("space.confirm", { action: label }) : label}
    </button>
  );
}

export function StorageRows({ Block }: { Block: ComponentType<{ title?: ReactNode; children: ReactNode }> }) {
  const qc = useQueryClient();
  const appsData = useApps().data;
  const kinds = useAgents().data ?? [];
  const [node, setNode] = useState("");
  const activeQ = storageNodeQ(node);
  const { data: d, error: loadErr } = useQuery({ ...activeQ, refetchInterval: (q) => (q.state.data?.running ? 1000 : false) });
  const [agent, choose] = useState<Agent | "">(d?.agent || "");
  const [days, age] = useState(String(d?.at ? d.days : 30));
  const [keep, retain] = useState(String(d?.keep || 3));
  const [pending, setPending] = useState(false);
  const [review, setReview] = useState("");
  const [selected, setSelected] = useState<string[]>([]);
  const [batchConfirm, setBatchConfirm] = useState(false);
  const [vacuumAfter, setVacuumAfter] = useState(false);
  const [draft, setDraft] = useState<Partial<Paths>>({});

  const ownLabel = appsData?.ownName || "Iridium";
  const peerNodes = (appsData?.apps ?? []).filter((a) => a.type === NODE_TYPE && (a.online || a.id === node));
  const nodeOptions = [{ value: "", label: ownLabel }, ...peerNodes.map((a) => ({ value: a.id, label: a.name || a.id }))];

  useEffect(() => {
    peerNodes.forEach((a) => {
      if (a.online) void qc.prefetchQuery(storageNodeQ(a.id));
    });
  }, [qc, peerNodes.map((a) => a.id).join(",")]);

  const switchNode = (next: string) => {
    if (next === node) return;
    const cached = qc.getQueryData<Report>(storageNodeQ(next).queryKey);
    setNode(next);
    choose(cached?.agent || "");
    age(String(cached?.at ? cached.days : 30));
    retain(String(cached?.keep || 3));
    setSelected([]);
    setBatchConfirm(false);
    setReview("");
    setDraft({});
  };

  const busy = !!d?.running || pending;
  const same = !!d && d.agent === agent && String(d.days) === days && String(d.keep) === keep;
  const allowed = same && !!d?.plan && !busy;
  const valid = /^\d+$/.test(days) && +days <= 36500 && /^\d+$/.test(keep) && +keep >= 1 && +keep <= 100;

  useEffect(() => {
    if (!node && (d?.done === "purge" || d?.done === "repair")) void qc.invalidateQueries({ queryKey: ["managedAgents"] });
  }, [qc, node, d?.done, d?.at]);

  useEffect(() => {
    setSelected((prev) => {
      const active = new Set((d?.queue ?? []).filter((it) => it.count > 0).map((it) => it.id));
      const next = prev.filter((id) => active.has(id));
      return next.length === prev.length ? prev : next;
    });
    setBatchConfirm(false);
  }, [node, d?.plan, d?.at]);

  const targetPath = storagePath(node);

  const run = async (action: Action, extra?: { itemIds?: string[]; vacuumAfter?: boolean }) => {
    if (busy || (action !== "scan" && !allowed)) return;
    setPending(true);
    setReview("");
    setBatchConfirm(false);
    try {
      await write(
        "POST",
        targetPath,
        action === "scan"
          ? { action, agent, days: +days, keep: +keep }
          : { action, plan: d?.plan, itemIds: extra?.itemIds, vacuumAfter: extra?.vacuumAfter },
      );
      await qc.invalidateQueries({ queryKey: activeQ.queryKey });
    } catch (e) {
      toast(t("space.title"), { error: true, description: errText(e) });
    } finally {
      setPending(false);
    }
  };

  const locations = d?.locations;
  const dirty = !!locations && locationFields.some(([name]) => draft[name] !== undefined && draft[name] !== locations[name]);
  const savePaths = async () => {
    if (!locations || !dirty || busy) return;
    setPending(true);
    try {
      const { scratch, cache, goCache } = { ...locations, ...draft };
      const updated = await write<Report>("POST", targetPath, {
        action: "locations", scratch: scratch.trim(), cache: cache.trim(), goCache: goCache.trim(),
      });
      await qc.cancelQueries({ queryKey: activeQ.queryKey });
      qc.setQueryData(activeQ.queryKey, updated);
      setDraft({});
      toast(t("manage.saved"));
    } catch (e) {
      toast(t("err.config"), { error: true, description: errText(e) });
    } finally {
      setPending(false);
    }
  };

  const queue = d?.queue ?? [];
  const safeItems = queue.filter((it) => it.tier === "safe");
  const cautionItems = queue.filter((it) => it.tier === "caution");
  const selSet = new Set(selected);
  const selItems = queue.filter((it) => selSet.has(it.id) && it.count > 0);
  const selBytes = selItems.reduce((sum, it) => sum + it.bytes, 0);
  const selHasDb = selItems.some((it) => it.needsVacuum);
  const selHasCaution = selItems.some((it) => it.tier === "caution");

  const toggleItem = (id: string) => {
    setBatchConfirm(false);
    setSelected((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]));
  };

  const freelist = d?.freelist ?? 0;
  const freePct = d?.database ? Math.round((freelist / d.database) * 100) : 0;

  const itemTitle = (id: string) => (queueMeta[id] ? t(queueMeta[id].title) : id);
  const itemDesc = (id: string) => (queueMeta[id] ? t(queueMeta[id].desc, { keep, days }) : "");

  const renderQueueRow = (it: QueueItem) => {
    const empty = it.count === 0;
    const checked = selSet.has(it.id) && !empty;
    return (
      <div key={it.id} className={"border-t border-ink/8 px-2.5 py-2 first:border-t-0" + (empty ? " opacity-50" : "")}>
        <div className="flex items-start gap-2.5">
          <input
            type="checkbox"
            className="mt-1 size-4 shrink-0 accent-current"
            checked={checked}
            disabled={!allowed || empty}
            onChange={() => toggleItem(it.id)}
          />
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-1.5 text-sm text-ink">
              <span className="font-medium">{itemTitle(it.id)}</span>
              {!empty && it.needsVacuum && <span className="g-tag rounded px-1.5 py-0.5 text-[11px] text-ink-2">{t("space.needsVacuum")}</span>}
            </div>
            <p className="mt-0.5 text-xs leading-5 text-ink-3">{itemDesc(it.id)}</p>
            {!!it.samples?.length && (
              <details className="mt-1 text-xs text-ink-3">
                <summary className="cursor-pointer select-none hover:text-ink">{t("space.samples", { n: it.samples.length })}</summary>
                <div className="mt-1 max-h-32 overflow-auto px-2 py-1 font-mono text-[11px] leading-5 text-ink-2 shadow-[inset_1px_0_0_var(--edge)]">
                  {it.samples.map((s) => <div key={s} className="break-all">{s}</div>)}
                </div>
              </details>
            )}
          </div>
          <div className="flex shrink-0 items-center gap-2">
            <div className="text-right tabular-nums">
              <div className="text-sm font-medium text-ink">{bytes(it.bytes)}</div>
              <div className="text-[11px] text-ink-3">
                {t(it.scope === "db_rows" ? "space.rows" : "space.items", { n: it.count })}
              </div>
            </div>
            {allowed && !empty && (
              <Confirm label={t("space.clean")} run={() => void run("apply", { itemIds: [it.id] })} />
            )}
          </div>
        </div>
      </div>
    );
  };

  const autoGcLabel = d?.autoVacuum ? t("space.autoGcIncremental") : t("space.autoGcHourly");
  const autoGcStatus = d?.autoGcAt
    ? `${autoGcLabel}  ${new Date(d.autoGcAt).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })}`
    : autoGcLabel;

  return <>
    {nodeOptions.length > 1 && (
      <div className="flex items-center px-2.5 pt-1 pb-2">
        <div role="radiogroup" aria-label={t("space.node")} className="flex min-w-0 flex-wrap gap-1 rounded-full p-0.5">
          {nodeOptions.map((o) => {
            const warm = () => void qc.prefetchQuery(storageNodeQ(o.value));
            const picked = o.value === node;
            return (
              <button
                key={o.value || "local"}
                type="button"
                role="radio"
                aria-checked={picked}
                onPointerEnter={warm}
                onPointerDown={warm}
                onFocus={warm}
                onClick={() => switchNode(o.value)}
                className={cn(
                  "g-press grid h-7 place-items-center rounded-full px-3 text-xs transition-colors duration-(--dur-2) pointer-coarse:h-8",
                  picked ? "g-picked font-medium text-ink" : "text-ink-3 hover:text-ink",
                )}
              >
                {o.label}
              </button>
            );
          })}
        </div>
      </div>
    )}

    {loadErr && <p className={note + " break-all text-err!"}>{errText(loadErr)}</p>}

    {!!d?.mounts?.length && (
      <Block title={t("space.mounts")}>
        {d.mounts.map((m) => {
          const level = m.usedPct >= 95 ? "danger" : m.usedPct >= 90 ? "warn" : "ok";
          const barClass = level === "danger" ? "bg-err" : level === "warn" ? "bg-amber-500" : "bg-ink/45";
          const pctClass = level === "danger" ? "font-semibold text-err" : level === "warn" ? "font-semibold text-amber-600 dark:text-amber-400" : "text-ink-2";
          return (
            <div key={m.mount} data-mount={m.mount} data-mount-level={level} className="px-2.5 py-2">
              <div className="flex items-baseline justify-between gap-3">
                <span className="shrink-0 font-mono text-sm text-ink">{m.mount}</span>
                <span className="text-xs text-ink-3 tabular-nums">
                  <span>{t("space.mountFree", { free: bytes(m.freeBytes), total: bytes(m.totalBytes) })}</span>
                  <span className={cn("ml-2", pctClass)}>{m.usedPct}%</span>
                </span>
              </div>
              <div
                role="meter"
                aria-label={m.mount}
                aria-valuenow={m.usedPct}
                aria-valuemin={0}
                aria-valuemax={100}
                className="mt-1.5 flex h-1.5 overflow-hidden rounded-full bg-ink/10"
              >
                <div className={barClass} style={{ width: `${Math.min(Math.max(m.usedPct, 0), 100)}%` }} />
              </div>
            </div>
          );
        })}
      </Block>
    )}

    {(!loadErr && (!d || d.locations)) && <Block title={t("space.locations")}>
      <form onSubmit={(e) => { e.preventDefault(); void savePaths(); }}>
        {locationFields.map(([name, label, fallback]) => {
          const value = draft[name] ?? locations?.[name] ?? "";
          const defaultPath = fallback ? locations?.[fallback] ?? "" : "";
          return (
            <div key={name} className="flex min-w-0 flex-col gap-1.5 px-2.5 py-1.5 sm:flex-row sm:items-center sm:gap-3">
              <label htmlFor={"storage-" + name} className="shrink-0 text-sm whitespace-nowrap">{t(label)}</label>
              <div className="flex min-w-0 flex-1 items-center gap-1 sm:justify-end">
                <input
                  id={"storage-" + name}
                  autoComplete="off"
                  spellCheck={false}
                  autoCapitalize="off"
                  disabled={busy || !locations}
                  value={value}
                  placeholder={fallback ? defaultPath : t("space.environment")}
                  onChange={(e) => setDraft({ ...draft, [name]: e.target.value })}
                  className="g-field h-9 min-w-0 flex-1 rounded-md px-2.5 font-mono text-xs text-ink placeholder:text-ink-3 sm:max-w-lg"
                />
                <button type="button" className={key} disabled={busy || !value || value === defaultPath}
                  aria-label={t("space.restorePath", { field: t(label) })}
                  onClick={() => setDraft({ ...draft, [name]: "" })}>{t("space.defaultPath")}</button>
              </div>
            </div>
          );
        })}
        <p className={note}>{t("space.pathScope")}</p>
        {dirty && <div className="flex justify-end gap-2 px-2.5 py-1">
          <button type="button" className={key} disabled={pending} onClick={() => setDraft({})}>{t("space.cancel")}</button>
          <button type="submit" disabled={busy} className="g-press min-h-8 rounded-md bg-ink px-3 text-sm text-on-ink disabled:opacity-50 pointer-coarse:min-h-10">
            {t("manage.save")}
          </button>
        </div>}
      </form>
    </Block>}

    {!loadErr && <Block title={t("space.filters")}>
      <Field label="Agent">
        <select className="max-w-full bg-transparent" value={agent} disabled={busy} onChange={(e) => choose(e.target.value as Agent | "")}>
          <option value="">{t("space.all")}</option>
          {kinds.map((a) => <option key={a.agent} value={a.agent}>{agentName(a.agent)}</option>)}
        </select>
      </Field>
      <Field label={t("space.days")}><input className={input} type="number" min={0} max={36500} value={days} disabled={busy} onChange={(e) => age(e.target.value)} /></Field>
      <Field label={t("space.keep")}><input className={input} type="number" min={1} max={100} value={keep} disabled={busy} onChange={(e) => retain(e.target.value)} /></Field>
      <Field label={t("space.autoGc")}><span className="text-xs text-ink-2 tabular-nums">{autoGcStatus}</span></Field>
      <div className="flex items-center justify-between px-2">
        <span className="text-xs text-ink-3">
          {d?.progress ? d.progress : d?.at ? t("space.updated") + " " + new Date(d.at).toLocaleString() : ""}
        </span>
        <button className={key} disabled={busy || !valid} onClick={() => void run("scan")}>{t(busy ? "space.scanning" : "space.scan")}</button>
      </div>
      <p className={note}>{t("space.explain")}</p>
      {d?.error && <p className={note + " break-all text-err!"}>{d.error}</p>}
      {!busy && d?.done && d.done !== "scan" && <p className={note}>{t("space.completed")}</p>}
      {!!d?.at && !busy && !allowed && <p className={note}>{t(same ? "space.noPlan" : "space.reset")}</p>}
      {(d?.incomplete || d?.holdIncomplete) && <p className={note}>{t("space.incomplete")}</p>}
    </Block>}

    {!loadErr && !!d?.at && <>
      <Block title={t("space.cache")}>
        <div className="flex flex-wrap items-center justify-between gap-2 px-2.5 py-1.5">
          <div className="flex flex-wrap items-center gap-1.5">
            <button
              type="button"
              className={key}
              disabled={!allowed || !safeItems.some((it) => it.count > 0)}
              onClick={() => { setBatchConfirm(false); setSelected(safeItems.filter((it) => it.count > 0).map((it) => it.id)); }}
            >
              {t("space.selectSafe")}
            </button>
            <button
              type="button"
              className={key}
              disabled={busy || selected.length === 0}
              onClick={() => { setBatchConfirm(false); setSelected([]); }}
            >
              {t("space.clearSel")}
            </button>
          </div>
          <span className="text-xs text-ink-3 tabular-nums">
            {selItems.length > 0
              ? t("space.selected", { n: selItems.length, bytes: bytes(selBytes) })
              : t("space.reclaimable", { bytes: bytes(d.totalReclaimable ?? 0) })}
          </span>
        </div>

        <div className="px-2.5 py-1 text-xs font-medium text-ink-2">{t("space.tierSafe")}</div>
        {safeItems.map(renderQueueRow)}

        <div className="px-2.5 py-1 text-xs font-medium text-ink-2">{t("space.tierCaution")}</div>
        {cautionItems.map(renderQueueRow)}

        <div className="border-t border-ink/8 px-2.5 py-2">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <label className={"inline-flex items-center gap-2 text-xs text-ink-2" + (selHasDb ? "" : " opacity-45")}>
              <input
                type="checkbox"
                className="size-4 accent-current"
                checked={vacuumAfter && selHasDb}
                disabled={!allowed || !selHasDb}
                onChange={(e) => setVacuumAfter(e.target.checked)}
              />
              {t("space.vacuumAfter")}
            </label>
            <button
              type="button"
              className={key + (selItems.length > 0 ? " font-medium" : "")}
              disabled={!allowed || selItems.length === 0}
              onClick={() => setBatchConfirm((v) => !v)}
            >
              {t("space.applySelected", { n: selItems.length, bytes: bytes(selBytes) })}
            </button>
          </div>
          {batchConfirm && selItems.length > 0 && (
            <div className="mt-2 rounded-lg border border-ink/12 p-2.5 text-xs">
              <div className="font-medium text-ink">{t("space.applyConfirm", { n: selItems.length })}</div>
              <ul className="mt-1 space-y-0.5 text-ink-2">
                {selItems.map((it) => (
                  <li key={it.id} className="flex justify-between gap-2 tabular-nums">
                    <span>{itemTitle(it.id)}</span>
                    <span>{bytes(it.bytes)}</span>
                  </li>
                ))}
              </ul>
              {selHasCaution && <p className="mt-1.5 text-err">{t("space.applyCaution")}</p>}
              <div className="mt-2 flex justify-end gap-2">
                <button type="button" className={key} onClick={() => setBatchConfirm(false)}>{t("space.cancel")}</button>
                <button
                  type="button"
                  className={key + (selHasCaution ? " text-err!" : "")}
                  onClick={() => void run("apply", { itemIds: selItems.map((it) => it.id), vacuumAfter: vacuumAfter && selHasDb })}
                >
                  {t("space.applyRun")}
                </button>
              </div>
            </div>
          )}
        </div>
      </Block>

      <Block title={t("space.records")}>
        {kinds.map(({ agent: a }) => <Field key={a} label={agentName(a)}>{bytes(d.records[a] ?? 0)}</Field>)}
      </Block>

      <Block title={t("space.hold")}>
        <Field label={t("space.active")}>{amount(d.active)}</Field>
        <Field label={t("space.archived")}>{amount(d.archived)}</Field>
        <Field label={t("space.output")}>{bytes(d.output)}</Field>
      </Block>

      <Block title={t("space.maintenance")}>
        <Field label="SQLite">
          <span className="tabular-nums">{bytes(d.database)}</span>
          {allowed && <Confirm label={t("space.vacuum")} run={() => void run("vacuum")} />}
        </Field>
        {d.database > 0 && (
          <div className="px-2.5 pb-1.5">
            <div className="flex h-1.5 overflow-hidden rounded-full bg-ink/10">
              <div className="bg-ink/40" style={{ width: `${100 - freePct}%` }} />
              <div className="bg-amber-500/80" style={{ width: `${freePct}%` }} />
            </div>
            <div className="mt-1 text-right text-[11px] text-ink-3 tabular-nums">
              {t("space.freelist", { bytes: bytes(freelist), pct: freePct })}
            </div>
          </div>
        )}
        <p className={note}>{t("space.lock")}</p>
        <Field label={t("space.residual")}>{d.residual?.length ?? 0}</Field>
        {!!d.residual?.length && (
          <details className={note}>
            <summary>{t("space.reviewRepair")}</summary>
            <div className="max-h-40 select-text overflow-auto break-all">{d.residual.map((id) => <div key={id}>{id}</div>)}</div>
            {allowed && <Confirm label={t("space.repair")} run={() => void run("repair")} />}
          </details>
        )}
      </Block>

      {same && (
        <Block title={t("space.main")}>
          <Field label={t("space.eligible", { n: d.eligible.count })}>{bytes(d.eligible.bytes)}</Field>
          <p className={note}>{t("space.warning")}</p>
          {d.holdOnly > 0 && <p className={note}>{t("space.holdOnly", { n: d.holdOnly })}</p>}
          {allowed && d.eligible.count > 0 && (review !== d.plan ? (
            <button className={key + " self-end text-err!"} onClick={() => setReview(d.plan!)}>{t("space.review")}</button>
          ) : (
            <div className="flex flex-wrap items-center justify-end gap-2 px-2 pb-1">
              <div className="max-h-52 w-full select-text overflow-auto text-xs">
                {d.candidates?.map((x) => (
                  <div key={x.id} className="py-1.5">
                    <div className="flex flex-wrap justify-between gap-x-2">
                      <span>{agentName(x.agent)} / {x.native ? t("space.both") : "Iridium"}</span>
                      <span>{bytes(x.bytes)}</span>
                    </div>
                    <div className="break-all text-ink-3">{new Date(x.at).toLocaleDateString()} / {x.id}</div>
                  </div>
                ))}
              </div>
              <button type="button" className={key} onClick={() => setReview("")}>{t("space.collapse")}</button>
              <Confirm label={t("space.purge")} danger run={() => void run("purge")} />
            </div>
          ))}
        </Block>
      )}
    </>}
  </>;
}
