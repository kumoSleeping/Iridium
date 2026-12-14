import { useEffect, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { write } from "./api/client";
import { useQuery } from "./api/query";
import { t } from "./i18n";
import { programsPath, programsQ, type Action, type Program } from "./programs";
import { errText, toast } from "./toast";
import { Field } from "./rows";
import { useSure } from "./ui";

export function usePrograms(enabled: boolean) {
  const qc = useQueryClient();
  const seen = useRef(new Map<string, number>());
  const { data } = useQuery({ ...programsQ, enabled, refetchInterval: (q) => q.state.data?.some((r) => r.running) ? 750 : 10000 });
  useEffect(() => {
    if (!enabled) return;
    for (const row of data ?? []) {
      if (!row.changed || row.running || seen.current.get(row.agent) === row.changed) continue;
      seen.current.set(row.agent, row.changed);
      for (const key of ["agents", "apps", "agent-choices"]) void qc.invalidateQueries({ queryKey: [key] });
    }
  }, [data, enabled, qc]);
  return enabled ? data : undefined;
}

function Command({ action, row, run }: { action: Action; row: Program; run: () => void }) {
  const safe = action === "check" || (!row.idle && (action === "install" || action === "upgrade"));
  const { armed, disarm, press } = useSure(run, safe, row.idle);
  const label = t(`pkg.${action}`);
  return <button type="button" className={`g-press min-h-8 rounded-md px-2 py-1.5 text-sm hover:bg-ink/6 pointer-coarse:min-h-10 ${armed || action === "uninstall" ? "text-err" : "text-ink"}`}
    onClick={press} onBlur={disarm}>{armed ? t(row.idle ? "pkg.stop" : "pkg.confirm", { action: label, n: row.idle }) : label}</button>;
}

const progress = {
  detect: "pkg.detect", check: "pkg.checking", install: "pkg.installing", upgrade: "pkg.upgrading",
  reinstall: "pkg.reinstalling", uninstall: "pkg.uninstalling",
} as const;

export function ProgramRow({ row }: { row: Program }) {
  const [pending, setPending] = useState<Action>();
  const qc = useQueryClient();
  const run = async (action: Action) => {
    setPending(action);
    try {
      const job = await write<Program>("POST", programsPath, { agent: row.agent, action, stopIdle: action !== "check" && row.idle > 0 });
      // An older poll must not overwrite the accepted job. Counts come from GET only.
      await qc.cancelQueries({ queryKey: programsQ.queryKey });
      qc.setQueryData<Program[]>(programsQ.queryKey, (rows) =>
        rows?.map((p) => p.agent === job.agent ? { ...job, idle: p.idle, busy: p.busy } : p));
      await qc.invalidateQueries({ queryKey: programsQ.queryKey });
    } catch (e) {
      toast(t(`pkg.${action}`), { error: true, description: errText(e) });
    } finally {
      setPending(undefined);
    }
  };
  const running = pending ?? row.running;
  const stage = row.running && row.running === running ? row.log?.at(-1) : undefined;
  const source = row.source === "native" ? t("pkg.native") : row.source === "manual" ? t("pkg.manual") :
    row.source === "brew" ? "Homebrew" : row.source;
  const current = !!row.version && row.version === row.latest;
  const actions = row.actions?.filter((a) => a !== "upgrade" || !current) ?? [];
  return <>
    {row.agent === "dsh" && <Field label={t("pkg.standalone")}>{row.version || (row.path ? t("home.installed") : t("home.notInstalled"))}</Field>}
    {row.path && <>
      <Field label={t("pkg.source")}>{source}</Field>
      <Field label={t("pick.path")}><span className="min-w-0 select-text truncate text-xs text-ink-3" title={row.path}>{row.path}</span></Field>
    </>}
    {!running && row.latest && <Field label={t("pkg.update")}>
      {current ? t("app.upToDate") : <>
        {row.version && actions.includes("upgrade") && <span className="font-medium text-ink">{t("pkg.available")}</span>}
        <span className="truncate tabular-nums">{row.latest}</span>
      </>}
    </Field>}
    <div className="flex min-h-10 flex-wrap items-center justify-end gap-1 px-2.5 py-1">
      {running ? <span role="status" className="text-sm text-ink-2">
        {t(progress[running])}
        {(stage === "preflight" || stage === "verify") && <span className="ml-2 text-xs text-ink-3">{t(`pkg.${stage}`)}</span>}
      </span> : <>
        <Command row={row} action="check" run={() => void run("check")} />
        {!row.busy && actions.map((a) => <Command key={a} row={row} action={a} run={() => void run(a)} />)}
      </>}
    </div>
    {!running && <div className="flex flex-col gap-1 px-2.5 text-xs leading-5 text-ink-3 empty:hidden">
      {row.error && <div role="alert" className="select-text break-all text-err">{row.error}</div>}
      {row.busy > 0 ? <span>{t("pkg.busy", { n: row.busy })}</span> : row.idle > 0 && <span>{t("pkg.idle", { n: row.idle })}</span>}
      {row.agent === "dsh" && <span>{t("pkg.desktop")}</span>}
      {row.agent === "claude" && row.source === "native" && <span>{t("pkg.keep")}</span>}
    </div>}
  </>;
}
