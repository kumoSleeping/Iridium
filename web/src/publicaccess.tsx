// 公网访问 (docs/public.md "网页"): a line of 管理 › Iridium, unfolding in place as 缓存 does. Off,
// the way to choose (Cloudflare or one's own address) and its steps, done by the daemon
// (public.Flow) and carried as "public"; on, how it is had and the key to turn it off.

import { ExternalLink, LoaderCircle, Power, RotateCw } from "lucide-react";
import { useState, type ComponentProps } from "react";
import { api } from "./api/client";
import { useQuery } from "./api/query";
import type { PublicFlow, PublicState } from "./api/types.gen";
import { t } from "./i18n";
import { Pills } from "./pills";
import { Field, Item, Unfold } from "./rows";
import { useCarried } from "./store";
import { errText, toast } from "./toast";
import { cn, CopyKey, IconKey, SureKey } from "./ui";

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

/** Off: the method, then one line for the steps (otae-c, 2026-11-30: five rows were too long):
 *  the one at work, stopped at or next, its note and n/5; done ones are not drawn. Under it, what
 *  that step needs (Cloudflare's login link, the subdomain asked). Flat rows, as 缓存's. */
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
      <Item label={t("public.method")}>
        <Pills
          label={t("public.method")}
          value={method}
          onChange={(m) => !flow.running && setMethod(m)}
          options={[
            { value: "cloudflare", label: t("public.cloudflare") },
            { value: "url", label: t("public.url") },
          ]}
        />
      </Item>
      {method === "url" && (
        <>
          <Item label={t("public.local")}>
            <span className="flex items-center gap-1.5 text-xs text-ink-3">
              <span className="font-mono">{local}</span>
              <CopyKey text={local} />
            </span>
          </Item>
          <form
            className="flex items-center gap-2 py-1"
            onSubmit={(e) => {
              e.preventDefault();
              run(api.publicStart({ method: "url", url }));
            }}
          >
            <input value={url} onChange={(e) => setUrl(e.target.value)} placeholder="https://ir.example.com" aria-label={t("public.url")} className="no-ring h-8 min-w-0 flex-1 rounded-md bg-fill px-2.5 text-sm placeholder:text-ink-4 pointer-coarse:h-10" />
            <RowKey type="submit" busy={busy || (mine && flow.running)} disabled={!url.trim()}>
              {t("public.check")}
            </RowKey>
          </form>
        </>
      )}
      {method === "cloudflare" && !begun && (
        <Item label={t("public.cloudflareSteps")}>
          <RowKey busy={busy} onClick={() => run(api.publicStart({ method: "cloudflare" }))}>
            {t("public.start")}
          </RowKey>
        </Item>
      )}
      {begun && cur && (
        <Item label={<span className="flex items-center gap-2">{t(`public.step.${cur.key}` as Parameters<typeof t>[0])}</span>}>
          <span className="flex items-center gap-2 text-xs text-ink-3 tabular-nums">
            {cur.note && <span className={cn("truncate", cur.state === "fail" && "text-err")}>{noteText(cur.note)}</span>}
            {steps.length > 1 && <span>{`${at + 1}/${steps.length}`}</span>}
            {flow.running ? (
              <LoaderCircle size={14} className="animate-spin" />
            ) : cur.state === "fail" && !(cur.key === "host" && flow.ask) ? (
              <IconKey label={t("public.retry")} onClick={() => run(api.publicRetry())} className="-my-2 size-7">
                <RotateCw size={14} />
              </IconKey>
            ) : null}
          </span>
        </Item>
      )}
      {mine && flow.link && <LinkLine link={flow.link} />}
      {mine && flow.ask && <AskLine flow={flow} />}
    </>
  );
}

/** Cloudflare's login link, while it waits (cloudflared opens it too, where it can). */
function LinkLine({ link }: { link: string }) {
  return (
    <div className="flex min-h-8 items-center gap-1.5 pb-1 text-xs text-ink-2">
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
      className="flex items-center gap-2 pb-1"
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
      <RowKey type="submit" busy={busy}>
        {t("public.go")}
      </RowKey>
    </form>
  );
}

/** On: one line, how it is had and (Cloudflare) whether the tunnel runs, the key that turns it
 *  off at its right (pressed twice, as 缓存's clearing). */
function OnPart({ st }: { st: PublicState }) {
  return (
    <Item label={t("public.method")}>
      <span className="flex items-center gap-2 text-xs text-ink-3">
        {t(st.method === "cloudflare" ? "public.cloudflare" : "public.url")}
        {st.method === "cloudflare" && (
          <>
            <span className={cn("ml-1 size-1.5 rounded-full", st.tunnel ? "bg-run" : "bg-ink-4")} />
            {t(st.tunnel ? "public.running" : "public.stopped")}
          </>
        )}
        <SureKey label={t("public.turnOff")} sure={t("public.turnOffSure")} run={() => void api.publicOff().catch(failed)} className="size-7">
          <Power size={14} />
        </SureKey>
      </span>
    </Item>
  );
}

/** A small key at a row's right, as Pills are small (otae-c, 2026-11-30: the main key was heavy). */
function RowKey({ busy, className, children, ...p }: ComponentProps<"button"> & { busy?: boolean }) {
  return (
    <button type="button" disabled={busy || p.disabled} {...p} className={cn("g-press flex h-6 shrink-0 items-center gap-1 rounded-full bg-fill px-2.5 text-[11px] font-medium text-ink-2 hover:bg-fill-2 hover:text-ink disabled:opacity-50 pointer-coarse:h-8", className)}>
      {busy && <LoaderCircle size={11} className="animate-spin" />}
      {children}
    </button>
  );
}
