// 公网访问 (docs/public.md "网页"): a line of 管理 › Iridium, unfolding in place as 缓存 does. Off,
// the way to choose (Cloudflare or one's own address) and its steps, done by the daemon
// (public.Flow) and carried as "public"; on, how it is had and the key to turn it off.

import { ExternalLink, LoaderCircle, Power, RotateCw } from "lucide-react";
import { useState, type ComponentProps } from "react";
import { api } from "./api/client";
import { useQuery } from "./api/query";
import type { PublicFlow, PublicState } from "./api/types.gen";
import { t } from "./i18n";
import { Segmented } from "./me";
import { Field, Unfold } from "./rows";
import { useCarried } from "./store";
import { errText, toast } from "./toast";
import { cn, CopyKey, IconKey } from "./ui";

/** The public address's state: carried ("public"), else asked once. */
export function usePublic(): PublicState | undefined {
  const carried = useCarried<PublicState>("public");
  const q = useQuery({ queryKey: ["public"], queryFn: api.publicState, staleTime: 60_000, enabled: carried === undefined });
  return carried ?? q.data ?? undefined;
}

/** A step's note: a code (with a number) said in the page's language, else as it is (a version, a
 *  domain, an address). */
export function noteText(note: string): string {
  const m = /^([a-z_]+)(?: (\d+))?$/.exec(note);
  return m ? t(`public.note.${m[1]}` as Parameters<typeof t>[0], { n: m[2] ?? "" }) : note;
}

const hostOf = (origin: string) => origin.replace(/^https?:\/\//, "");

/** open: unfolded as it is first drawn (#/manage/public, the desktop app's globe). */
export function PublicField({ open: first = false }: { open?: boolean }) {
  const st = usePublic();
  const [open, setOpen] = useState(first);
  const on = !!st?.origin;
  const flow = st?.flow;
  const begun = !!flow?.method && flow.steps.some((s) => s.state !== "wait");
  const state = on ? (
    <>
      <span className="truncate">{hostOf(st.origin!)}</span>
      <CopyKey text={st.origin!} />
    </>
  ) : flow?.running || begun ? (
    t("public.starting")
  ) : (
    t("public.off")
  );
  return (
    <>
      <Field label={t("public.title")} onClick={() => setOpen(!open)} open={open}>
        {state}
      </Field>
      <Unfold open={open}>{st && (on ? <OnPart st={st} /> : <Steps flow={flow!} />)}</Unfold>
    </>
  );
}

/** What went wrong while it was asked. */
const failed = (e: unknown) => toast(t("public.title"), { error: true, description: errText(e) });

/** Off (otae-c, 2026-11-30: the page's own rows, not a form of its own): the method, then one row
 *  for the steps, the one at work or stopped at; under it, a row for what that step needs. Every
 *  row a Field, as 外观 and 缓存 above: one height, the value in one size at the right. */
function Steps({ flow }: { flow: PublicFlow }) {
  const [method, setMethod] = useState<"cloudflare" | "url">(flow.method === "url" ? "url" : "cloudflare");
  const [url, setUrl] = useState("");
  const [busy, setBusy] = useState(false);
  const mine = flow.method === method;
  const run = (p: Promise<unknown>) => (setBusy(true), void p.catch(failed).finally(() => setBusy(false)));
  const steps = mine ? flow.steps : [];
  const begun = mine && (flow.running || steps.some((s) => s.state !== "wait"));
  const at = steps.findIndex((s) => s.state !== "done");
  const cur = at >= 0 ? steps[at] : undefined;
  const local = flow.local || location.origin;
  return (
    <>
      <Field label={t("public.method")}>
        <Segmented
          label={t("public.method")}
          value={method}
          onChange={(m) => !flow.running && setMethod(m as "cloudflare" | "url")}
          items={[
            { v: "cloudflare", label: t("public.cloudflare"), icon: <span className="px-1 text-xs">{t("public.cloudflare")}</span> },
            { v: "url", label: t("public.url"), icon: <span className="px-1 text-xs">{t("public.url")}</span> },
          ]}
        />
      </Field>
      {method === "url" && (
        <>
          <Field label={t("public.local")}>
            <span className="truncate">{local}</span>
            <CopyKey text={local} />
          </Field>
          <Field label={t("public.address")}>
            <form
              className="flex min-w-0 flex-1 items-center justify-end gap-1"
              onSubmit={(e) => {
                e.preventDefault();
                run(api.publicStart({ method: "url", url }));
              }}
            >
              <input value={url} onChange={(e) => setUrl(e.target.value)} placeholder="https://ir.example.com" aria-label={t("public.address")} className="no-ring h-8 w-56 min-w-0 rounded-md bg-fill px-2.5 text-sm text-ink placeholder:text-ink-4" />
              <TextKey type="submit" busy={busy || (mine && flow.running)} disabled={!url.trim()}>
                {t("public.check")}
              </TextKey>
            </form>
          </Field>
        </>
      )}
      {method === "cloudflare" && !begun && (
        <Field label={t("public.cloudflareSteps")}>
          <TextKey busy={busy} onClick={() => run(api.publicStart({ method: "cloudflare" }))}>
            {t("public.start")}
          </TextKey>
        </Field>
      )}
      {begun && cur && (
        <Field label={t(`public.step.${cur.key}` as Parameters<typeof t>[0])}>
          {cur.note && <span className={cn("truncate", cur.state === "fail" && "text-err")}>{noteText(cur.note)}</span>}
          {steps.length > 1 && <span className="tabular-nums text-ink-3">{`${at + 1}/${steps.length}`}</span>}
          {flow.running ? (
            <LoaderCircle size={15} className="animate-spin text-ink-3" />
          ) : cur.state === "fail" && !(cur.key === "host" && flow.ask) ? (
            <IconKey label={t("public.retry")} onClick={() => run(api.publicRetry())} className="-my-2 size-7">
              <RotateCw size={14} />
            </IconKey>
          ) : null}
        </Field>
      )}
      {mine && flow.link && (
        <Field label={t("public.link")}>
          <CopyKey text={flow.link} />
          <a href={flow.link} target="_blank" rel="noreferrer" aria-label={t("public.openLink")} className="g-press -my-2 grid size-6 place-items-center rounded-md text-ink-3 hover:text-ink pointer-coarse:size-8">
            <ExternalLink size={13} />
          </a>
        </Field>
      )}
      {mine && flow.ask && <AskRow flow={flow} />}
    </>
  );
}

/** The subdomain asked for, in its row: the answer offered filled in, the domain after it. */
function AskRow({ flow }: { flow: PublicFlow }) {
  const [sub, setSub] = useState(flow.ask ?? "ir");
  const [busy, setBusy] = useState(false);
  const bad = flow.steps.find((s) => s.key === "host")?.state === "fail";
  return (
    <Field label={t("public.step.host")}>
      <form
        className="flex min-w-0 flex-1 items-center justify-end gap-1"
        onSubmit={(e) => {
          e.preventDefault();
          setBusy(true);
          void api.publicAnswer({ host: sub }).catch(failed).finally(() => setBusy(false));
        }}
      >
        <label className={cn("flex h-8 w-56 min-w-0 items-center rounded-md bg-fill px-2.5 text-sm", bad && "shadow-[inset_0_0_0_1px_var(--err)]")}>
          <input autoFocus value={sub} onChange={(e) => setSub(e.target.value)} aria-label={t("public.step.host")} className="no-ring w-0 min-w-6 flex-1 bg-transparent text-ink" />
          <span className="shrink-0 text-ink-3">.{flow.domain}</span>
        </label>
        <TextKey type="submit" busy={busy}>
          {t("public.go")}
        </TextKey>
      </form>
    </Field>
  );
}

/** On: how it is had and whether the tunnel runs; under it, turning it off, drawn as 退出登录
 *  is (pressed twice: the first says 确认关闭). */
function OnPart({ st }: { st: PublicState }) {
  const [sure, setSure] = useState(false);
  const [busy, setBusy] = useState(false);
  const off = () => (sure ? (setBusy(true), void api.publicOff().catch(failed).finally(() => (setBusy(false), setSure(false)))) : setSure(true));
  return (
    <>
      <Field label={t("public.method")}>
        {t(st.method === "cloudflare" ? "public.cloudflare" : "public.url")}
        {st.method === "cloudflare" && (
          <span className="flex items-center gap-1.5 text-ink-3">
            <span className={cn("size-1.5 rounded-full", st.tunnel ? "bg-run" : "bg-ink-4")} />
            {t(st.tunnel ? "public.running" : "public.stopped")}
          </span>
        )}
      </Field>
      <div className="flex justify-end">
        <button type="button" onClick={off} onBlur={() => setSure(false)} disabled={busy} className={cn("g-press -mr-1.5 flex h-8 items-center gap-1.5 rounded-md px-2 text-sm hover:bg-fill pointer-coarse:h-10", sure ? "text-err" : "text-ink-3 hover:text-ink")}>
          {busy ? <LoaderCircle size={14} className="animate-spin" /> : <Power size={14} />}
          <span key={String(sure)} className="g-fade">{t(sure ? "public.turnOffSure" : "public.turnOff")}</span>
        </button>
      </div>
    </>
  );
}

/** A key of words at a row's right, as 退出登录's: no ground till pointed at. */
function TextKey({ busy, className, children, ...p }: ComponentProps<"button"> & { busy?: boolean }) {
  return (
    <button type="button" disabled={busy || p.disabled} {...p} className={cn("g-press -mr-1.5 flex h-8 shrink-0 items-center gap-1.5 rounded-md px-2 text-sm text-ink hover:bg-fill disabled:text-ink-4 pointer-coarse:h-10", className)}>
      {busy && <LoaderCircle size={13} className="animate-spin" />}
      {children}
    </button>
  );
}
