import { useEffect, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { write } from "./api/client";
import { useQuery } from "./api/query";
import { t } from "./i18n";
import { programsPath, programsQ, type Action, type Program } from "./programs";
import { errText, toast } from "./toast";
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
  return <button type="button" className={`g-press rounded-md px-2 py-1.5 hover:g-picked ${armed || action === "uninstall" ? "text-err" : "text-ink"}`}
    onClick={press} onBlur={disarm}>{armed ? t(row.idle ? "pkg.stop" : "pkg.confirm", { action: label, n: row.idle }) : label}</button>;
}

export function ProgramRow({ row }: { row: Program }) {
  const [pending, setPending] = useState(false);
  const qc = useQueryClient();
  const run = async (action: Action) => {
    setPending(true);
    try {
      await write("POST", programsPath, { agent: row.agent, action, stopIdle: action !== "check" && row.idle > 0 });
      await qc.invalidateQueries({ queryKey: programsQ.queryKey });
    } catch (e) {
      toast(t(`pkg.${action}`), { error: true, description: errText(e) });
    } finally { setPending(false); }
  };
  const source = row.source === "native" ? t("pkg.native") : row.source === "manual" ? t("pkg.manual") : row.source;
  return <div className="min-w-0 px-2 pb-2 text-xs text-ink-3">
    {row.agent === "dsh" && <div>{t("pkg.desktop")}</div>}
    <div className="flex flex-wrap items-center gap-x-3">
      <span>{source} {row.version}</span>
      {row.latest && <span>{t("pkg.latest")} {row.latest}</span>}
      {row.latest && row.version && row.latest !== row.version &&
        <span className="rounded-md bg-ink px-1.5 py-0.5 text-[11px] font-medium text-paper">{t("pkg.available")}</span>}
      {row.idle > 0 && <span>{t("pkg.idle", { n: row.idle })}</span>}
    </div>
    {row.path && <div className="select-text break-all">{row.path}</div>}
    {row.agent === "claude" && row.source === "native" && <div>{t("pkg.keep")}</div>}
    {row.busy > 0 && <div>{t("pkg.busy", { n: row.busy })}</div>}
    {row.running || pending ? <div className="py-2">{row.running && t(`pkg.${row.running}`)}</div> :
      <div className="-mx-2 flex flex-wrap text-sm">
        {(["check", ...(row.busy ? [] : row.actions ?? [])] as Action[]).map((a) =>
          <Command key={a} row={row} action={a} run={() => void run(a)} />)}
      </div>}
    {row.log?.map((stage) => t(`pkg.${stage}`)).join(" → ")}
    {row.error && <div className="select-text break-words text-err">{row.error}</div>}
  </div>;
}
