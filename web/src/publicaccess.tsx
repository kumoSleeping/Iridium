// 公网访问 (docs/public.md "网页"): a line of 管理 › Iridium, unfolding in place as 缓存 does. Off,
// the way to choose (Cloudflare or one's own address) and its steps, done by the daemon
// (public.Flow) and carried as "public"; on, how it is had and the key to turn it off.

import { Check, Circle, CircleAlert, ExternalLink, LoaderCircle, RotateCw } from "lucide-react";
import { useState, type ReactNode } from "react";
import { api } from "./api/client";
import { useQuery } from "./api/query";
import type { PublicFlow, PublicState, PublicStep } from "./api/types.gen";
import { MainKey } from "./card";
import { t } from "./i18n";
import { Field, Unfold } from "./rows";
import { useCarried } from "./store";
import { errText, toast } from "./toast";
import { cn, CopyKey, IconKey } from "./ui";

const CF_STEPS = ["cloudflared", "login", "host", "tunnel", "check"];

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

function Line({ icon, label, end }: { icon?: ReactNode; label: ReactNode; end?: ReactNode }) {
  return (
    <div className="flex min-h-9 items-center gap-2.5 text-sm">
      <span className="grid w-4 shrink-0 place-items-center">{icon}</span>
      <span className="min-w-0 flex-1 truncate">{label}</span>
      {end && <span className="flex min-w-0 shrink items-center gap-1.5 text-xs text-ink-3">{end}</span>}
    </div>
  );
}

/** What went wrong while it was asked. */
const failed = (e: unknown) => toast(t("public.title"), { error: true, description: errText(e) });

function Steps({ flow }: { flow: PublicFlow }) {
  const [method, setMethod] = useState(flow.method || "cloudflare");
  const [url, setUrl] = useState("");
  const [busy, setBusy] = useState(false);
  const mine = flow.method === method;
  const run = (p: Promise<unknown>) => (setBusy(true), void p.catch(failed).finally(() => setBusy(false)));
  const steps: PublicStep[] = mine ? flow.steps : method === "cloudflare" ? CF_STEPS.map((key) => ({ key, state: "wait" })) : [{ key: "check", state: "wait" }];
  const begun = mine && (flow.running || steps.some((s) => s.state !== "wait"));
  const retry = () => run(api.publicRetry());
  return (
    <div className="flex flex-col pl-1">
      <div className="flex min-h-10 items-center gap-3 text-sm">
        <span className="flex-1">{t("public.method")}</span>
        <div role="radiogroup" aria-label={t("public.method")} className="flex rounded-md bg-fill p-0.5">
          {(["cloudflare", "url"] as const).map((m) => (
            <button
              key={m}
              type="button"
              role="radio"
              aria-checked={method === m}
              disabled={flow.running}
              onClick={() => setMethod(m)}
              className={cn("g-press h-7 rounded-[5px] px-2.5 text-xs pointer-coarse:h-9", method === m ? "bg-paper text-ink shadow-[0_0_0_0.5px_var(--edge),0_1px_2px_var(--edge)]" : "text-ink-3 hover:text-ink")}
            >
              {t(m === "cloudflare" ? "public.cloudflare" : "public.url")}
            </button>
          ))}
        </div>
      </div>
      {method === "url" && (
        <>
          <Line label={t("public.local")} end={<><span className="font-mono">{flow.local || location.origin}</span><CopyKey text={flow.local || location.origin} /></>} />
          <form
            className="flex items-center gap-2 py-1 pl-6.5"
            onSubmit={(e) => {
              e.preventDefault();
              run(api.publicStart({ method: "url", url }));
            }}
          >
            <input value={url} onChange={(e) => setUrl(e.target.value)} placeholder="https://ir.example.com" aria-label={t("public.url")} className="no-ring h-8 min-w-0 flex-1 rounded-md bg-fill px-2.5 text-sm placeholder:text-ink-4" />
            <MainKey type="submit" busy={busy || (mine && flow.running)} disabled={!url.trim()}>
              {t("public.check")}
            </MainKey>
          </form>
        </>
      )}
      {steps.map((s) => (
        <div key={s.key}>
          <Line
            icon={<StepIcon s={s} />}
            label={t(`public.step.${s.key}` as Parameters<typeof t>[0])}
            end={
              <>
                {s.note && <span className={cn("truncate", s.state === "fail" && "text-err")}>{noteText(s.note)}</span>}
                {s.state === "fail" && !flow.running && mine && !(s.key === "host" && flow.ask) && (
                  <IconKey label={t("public.retry")} onClick={retry} className="-my-2 size-6">
                    <RotateCw size={13} />
                  </IconKey>
                )}
              </>
            }
          />
          {s.key === "login" && mine && flow.link && <LinkLine link={flow.link} />}
          {s.key === "host" && mine && flow.ask && <AskLine flow={flow} />}
        </div>
      ))}
      {method === "cloudflare" && !begun && (
        <div className="flex justify-end pt-1 pb-1">
          <MainKey busy={busy} onClick={() => run(api.publicStart({ method: "cloudflare" }))}>
            {t("public.start")}
          </MainKey>
        </div>
      )}
    </div>
  );
}

function StepIcon({ s }: { s: PublicStep }) {
  if (s.state === "done") return <Check size={14} className="text-plus" />;
  if (s.state === "run") return <LoaderCircle size={14} className="animate-spin text-ink-3" />;
  if (s.state === "fail") return <CircleAlert size={14} className="text-err" />;
  return <Circle size={11} className="text-ink-4" />;
}

/** Cloudflare's login link, while it waits (cloudflared opens it too, where it can). */
function LinkLine({ link }: { link: string }) {
  return (
    <div className="flex min-h-8 items-center gap-1.5 pl-6.5 text-xs text-ink-2">
      <span className="no-bar min-w-0 flex-1 overflow-x-auto font-mono whitespace-nowrap">{link}</span>
      <CopyKey text={link} />
      <a href={link} target="_blank" rel="noreferrer" aria-label={t("public.openLink")} className="g-press grid size-6 place-items-center rounded-md text-ink-3 hover:text-ink">
        <ExternalLink size={13} />
      </a>
    </div>
  );
}

/** The subdomain asked for: the answer offered filled in, the domain after it. */
function AskLine({ flow }: { flow: PublicFlow }) {
  const [sub, setSub] = useState(flow.ask ?? "ir");
  const [busy, setBusy] = useState(false);
  const bad = flow.steps.find((s) => s.key === "host")?.state === "fail";
  return (
    <form
      className="flex items-center gap-2 py-1 pl-6.5"
      onSubmit={(e) => {
        e.preventDefault();
        setBusy(true);
        void api.publicAnswer({ host: sub }).catch(failed).finally(() => setBusy(false));
      }}
    >
      <label className={cn("flex h-8 min-w-0 flex-1 items-center rounded-md bg-fill px-2.5 text-sm", bad && "shadow-[inset_0_0_0_1px_var(--err)]")}>
        <input autoFocus value={sub} onChange={(e) => setSub(e.target.value)} aria-label={t("public.step.host")} className="no-ring w-0 min-w-8 flex-1 bg-transparent" />
        <span className="shrink-0 text-ink-3">.{flow.domain}</span>
      </label>
      <MainKey type="submit" busy={busy}>
        {t("public.go")}
      </MainKey>
    </form>
  );
}

function OnPart({ st }: { st: PublicState }) {
  const [sure, setSure] = useState(false);
  const [busy, setBusy] = useState(false);
  const off = () => {
    if (!sure) return setSure(true);
    setBusy(true);
    void api.publicOff().catch(failed).finally(() => (setBusy(false), setSure(false)));
  };
  return (
    <div className="flex flex-col pl-1">
      <Line label={t("public.method")} end={t(st.method === "cloudflare" ? "public.cloudflare" : "public.url")} />
      {st.method === "cloudflare" && (
        <Line
          label={t("public.state")}
          end={
            <>
              <span className={cn("size-1.5 rounded-full", st.tunnel ? "bg-run" : "bg-ink-4")} />
              {t(st.tunnel ? "public.running" : "public.stopped")}
            </>
          }
        />
      )}
      <button type="button" onClick={off} onBlur={() => setSure(false)} disabled={busy} className="g-press -mx-2 flex min-h-9 items-center gap-2 rounded-md px-2 text-left text-sm text-err hover:bg-wash">
        {busy && <LoaderCircle size={13} className="animate-spin" />}
        {t(sure ? "public.turnOffSure" : "public.turnOff")}
      </button>
    </div>
  );
}
