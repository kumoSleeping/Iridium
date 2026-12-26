// A session's ask as its card draws it: an approval or a plan (Decide), a
// question (Question).
import { Menu } from "@base-ui/react/menu";
import { ArrowUp, Check, ChevronDown, ClipboardList, CodeXml, Monitor, FilePen, Globe, LoaderCircle, MessageCircleQuestionMark, PenLine, ShieldQuestion } from "lucide-react";
import { useState, type ReactNode } from "react";
import type { Ask } from "../api/types.gen";
import { CardDetails, CardHead, SecondKey } from "../card";
import { t } from "../i18n";
import { useOver } from "../keepover";
import { cn, TerminalIcon, tilde, Tip, MenuPortal, MENU_ITEM } from "../ui";
import { argOf, inputOf, kindOf, toolLabel } from "./fold";
import { Markdown } from "./markdown";

type Q = { question: string; header?: string; options: { label: string; description?: string }[]; multiSelect?: boolean };

/** What a key press answers: an option of the card's, or a choice per question and own words. */
export type Reply = { option?: string; choices?: string[]; words?: string[]; message?: string };

const ICON: Record<string, ReactNode> = {
  code: <CodeXml size={16} />,
  computer: <Monitor size={16} />,
  command: <TerminalIcon size={16} />,
  edit: <FilePen size={16} />,
  web: <Globe size={16} />,
};
export const ICON_SMALL: Record<string, ReactNode> = {
  code: <CodeXml size={14} />,
  computer: <Monitor size={14} />,
  command: <TerminalIcon size={14} />,
  edit: <FilePen size={14} />,
  web: <Globe size={14} />,
};

export function titleOf(a: Ask): string {
  if (a.kind === "plan") return t("ask.plan");
  if (a.kind === "question") return t("ask.question");
  const k = kindOf(a.tool);
  return k === "command" ? t("ask.runCommand") : k === "edit" ? t("ask.edit") : k === "web" ? t("ask.web") : k === "read" || k === "image" || k === "search" ? t("ask.read") : t("ask.useTool");
}

/** An approval or a plan: allow (with "always" for approvals) or deny, a reason in the details. */
/** wait: no keys, what it waits on in their place, if anything (useWait). */
export function Decide({ a, cwd, busy, wait, send }: { a: Ask; cwd: string; busy: boolean; wait?: string; send: (r: Reply) => void }) {
  const [open, setOpen] = useState(false);
  const [why, setWhy] = useOver(`ask:${a.requestId}:why`, "");
  const input = JSON.stringify(a.input ?? {});
  const plan = a.kind === "plan" ? String(inputOf(input).plan ?? "") : "";
  const { arg } = plan ? { arg: plan.split("\n").find((l) => l.trim())?.replace(/^#+\s*/, "") ?? "" } : argOf({ name: a.tool, input }, cwd);
  const icon = a.kind === "plan" ? <ClipboardList size={16} /> : (ICON[kindOf(a.tool)] ?? <ShieldQuestion size={16} />);
  const details = (() => {
    if (a.kind === "plan") return null;
    if (kindOf(a.tool) === "code") {
      const { code, ...options } = inputOf(input);
      if (typeof code === "string") return Object.keys(options).length ? code + "\n\n" + JSON.stringify(options, null, 2) : code;
    }
    return JSON.stringify(a.input ?? {}, null, 2);
  })();
  const isPlan = a.kind === "plan";
  return (
    <>
      <CardHead
        icon={icon}
        title={titleOf(a)}
        tag={a.kind === "permission" ? toolLabel(a.tool) || a.tool : undefined}
        summary={arg || a.description || a.tool}
        mono={a.kind === "permission"}
        open={open}
        setOpen={setOpen}
        // A step asked with the agent's reason (POST …/confirm, session/approval.go), and any
        // escalation note from an agent approver: shown before the keys.
        extra={
          a.kind === "permission" && (a.description || a.escalated) ? (
            <div className="flex flex-col gap-0.5 text-xs text-ink-3 [overflow-wrap:anywhere]">
              {a.description && <p className="m-0">{a.description}</p>}
              {a.escalated && (
                <p className="m-0 text-ink-2">
                  {a.escalated.reason ? t("ask.escalatedWhy", { name: a.escalated.name || "", reason: a.escalated.reason }) : t("ask.escalated", { name: a.escalated.name || "" })}
                </p>
              )}
            </div>
          ) : undefined
        }
        keys={
          wait !== undefined ? (
            <span className="flex h-8 items-center text-xs text-ink-3 pointer-coarse:h-10">{wait}</span>
          ) : (
            <>
              <SecondKey disabled={busy} onClick={() => send({ option: isPlan ? "reject" : "deny", message: why.trim() || undefined })}>
                {isPlan ? t("ask.keepPlanning") : t("ask.deny")}
              </SecondKey>
              <div className="flex">
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => send({ option: isPlan ? "approve" : "allow" })}
                  className={cn("g-press flex h-8 items-center gap-1.5 bg-ink pr-2.5 pl-3 text-sm font-medium text-on-ink disabled:opacity-60 pointer-coarse:h-10", a.kind === "permission" ? "rounded-l-md" : "rounded-md pr-3")}
                >
                  {busy && <LoaderCircle size={13} className="animate-spin" />}
                  {isPlan ? t("ask.approve") : t("ask.allow")}
                </button>
                {a.kind === "permission" && (
                  <Menu.Root>
                    <Menu.Trigger
                      disabled={busy}
                      aria-label={t("ask.always")}
                      className="grid h-8 w-7 place-items-center rounded-r-md bg-ink text-on-ink/80 shadow-[inset_1px_0_0_color-mix(in_oklch,var(--on-ink)_22%,transparent)] hover:text-on-ink pointer-coarse:h-10 pointer-coarse:w-9"
                    >
                      <ChevronDown size={14} />
                    </Menu.Trigger>
                    <MenuPortal>
                      <Menu.Positioner side="top" align="end" sideOffset={6} collisionPadding={8} className="z-50">
                        <Menu.Popup className="g-unfold glass thick float rounded-lg p-1.5 text-ink outline-none">
                          <Menu.Item onClick={() => send({ option: "always" })} className={MENU_ITEM}>
                            {t("ask.always")}
                            {a.pattern && <span className="font-mono text-xs text-ink-3">{a.pattern}</span>}
                          </Menu.Item>
                        </Menu.Popup>
                      </Menu.Positioner>
                    </MenuPortal>
                  </Menu.Root>
                )}
              </div>
            </>
          )
        }
      />
      {open && (
        <CardDetails>
          {plan ? (
            <div className="shadow-[inset_1px_0_0_var(--edge)] px-3 py-2">
              <Markdown text={plan} className="text-base" />
            </div>
          ) : (
            <dl className="m-0 grid grid-cols-[auto_1fr] gap-x-3 gap-y-1">
              <dt className="text-ink-3">{t("ask.cwd")}</dt>
              <dd className="m-0 font-mono text-xs leading-5 break-all text-ink-2">{tilde(cwd)}</dd>
              {a.description && (
                <>
                  <dt className="text-ink-3">{t("ask.why")}</dt>
                  <dd className="m-0 text-ink-2">{a.description}</dd>
                </>
              )}
              {details && (
                <>
                  <dt className="text-ink-3">{t("ask.input")}</dt>
                  <dd className="m-0 font-mono text-xs leading-5 break-all whitespace-pre-wrap text-ink-2">{details}</dd>
                </>
              )}
            </dl>
          )}
          {wait === undefined && <input value={why} onChange={(e) => setWhy(e.target.value)} placeholder={t("ask.reason")} aria-label={t("ask.reason")} disabled={busy} className="no-ring h-8 rounded-md g-field px-2.5 text-sm placeholder:text-ink-3" />}
        </CardDetails>
      )}
    </>
  );
}

/** An option's mark, a solid disc (a rounded square for a multiple choice): grey with its number,
 *  ink with a check once picked (the user, 2026-11-06: solid, not a small ring). */
function Mark({ n, on, square }: { n: number; on: boolean; square: boolean }) {
  return (
    <span
      aria-hidden
      className={cn(
        "grid size-5 shrink-0 place-items-center text-[length:calc(11px*var(--s))] font-semibold tabular-nums transition-[background-color,color,transform] duration-(--dur-2) ease-(--ease-out)",
        square ? "rounded-[calc(6px*var(--s))]" : "rounded-full",
        on ? "scale-105 bg-ink text-on-ink" : "g-disc text-ink-2 group-hover:text-ink-2",
      )}
    >
      {on ? <Check size={12} strokeWidth={3} /> : n}
    </span>
  );
}

/** Questions: each its options as keys, picked, then sent: no answer on a pick alone (a tap landed
 *  on one as the card came in and answered it, the user 2026-11-08). Your own words answer too. The card's option ids are
 *  "<question>.<option>", by place. */
/** wait: its questions and options shown, nothing to pick or send, what it waits on under them
 *  (useWait). */
export function Question({ a, busy, wait, send }: { a: Ask; busy: boolean; wait?: string; send: (r: Reply) => void }) {
  const qs = ((a.input as { questions?: Q[] } | null)?.questions ?? []).filter((q) => q?.question);
  // Kept over a load for a new build (keepover.ts).
  const [picked, setPicked] = useOver<number[][]>(`ask:${a.requestId}:picked`, () => qs.map(() => []));
  const [own, setOwn] = useOver<string[]>(`ask:${a.requestId}:own`, () => qs.map(() => ""));
  const reply = (p = picked, w = own): Reply => ({
    choices: p.flatMap((js, i) => (w[i]!.trim() ? [] : js.map((j) => `${i}.${j}`))),
    words: w.some((x) => x.trim()) ? w.map((x) => x.trim()) : undefined,
  });
  const ready = qs.every((_, i) => own[i]!.trim() || picked[i]!.length);
  const pick = (i: number, j: number) => {
    setPicked((p) => p.map((was, k) => (k !== i ? was : was.includes(j) ? was.filter((x) => x !== j) : qs[i]!.multiSelect ? [...was, j] : [j])));
  };
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        if (ready && !busy) send(reply());
      }}
      // Enter sends from anywhere in the card, an option key focused too (Space picks it); not
      // while an input method composes, nor with Shift.
      onKeyDown={(e) => {
        if (e.key !== "Enter" || e.shiftKey || e.nativeEvent.isComposing || e.keyCode === 229) return;
        e.preventDefault();
        if (ready && !busy) send(reply());
      }}
      className="flex flex-col gap-4"
    >
      {qs.map((q, i) => {
        const last = i === qs.length - 1;
        const typed = !!own[i]!.trim();
        return (
          <fieldset key={i} disabled={busy} className="m-0 flex min-w-0 flex-col gap-2.5 border-0 p-0">
            <legend className="mb-2.5 flex w-full items-start gap-2.5 p-0">
              <MessageCircleQuestionMark size={16} className="mt-0.5 shrink-0 text-ink-2" />
              {/* The header a faint word before the question, on its line. */}
              <span className="min-w-0 text-sm leading-5.25 whitespace-pre-wrap [overflow-wrap:anywhere]">
                {(q.header || q.multiSelect) && (
                  <span className="mr-2 text-ink-3">
                    {q.header}
                    {q.multiSelect && `${q.header ? " · " : ""}${t("ask.multi")}`}
                  </span>
                )}
                {q.question}
              </span>
            </legend>
            {/* The options, plain rows lined up with the question, a soft ground under the one you
                point at or picked; your own words the last row. */}
            <div className="ml-4 flex flex-col gap-px">
              {q.options.map((o, j) => {
                const on = picked[i]!.includes(j) && !typed;
                if (wait !== undefined)
                  return (
                    <div key={j} className="flex w-full items-center gap-2.5 px-2.5 py-1.5 text-sm pointer-coarse:py-2.5">
                      <Mark n={j + 1} on={false} square={!!q.multiSelect} />
                      <span className="flex min-w-0 flex-1 flex-col">
                        <span>{o.label}</span>
                        {o.description && <span className="text-xs leading-4.5 text-ink-3">{o.description}</span>}
                      </span>
                    </div>
                  );
                return (
                  <button
                    key={j}
                    type="button"
                    aria-pressed={on}
                    onClick={() => pick(i, j)}
                    className={cn(
                      "group flex w-full items-center gap-2.5 rounded-md border-0 px-2.5 py-1.5 text-left text-sm transition-colors duration-(--dur-1) pointer-coarse:py-2.5",
                      on ? "g-picked-in" : "hover:g-picked/70",
                    )}
                  >
                    <Mark n={j + 1} on={on} square={!!q.multiSelect} />
                    <span className="flex min-w-0 flex-1 flex-col">
                      <span>{o.label}</span>
                      {o.description && <span className="text-xs leading-4.5 text-ink-3">{o.description}</span>}
                    </span>
                  </button>
                );
              })}
              {wait === undefined && (
                <label className="flex items-center gap-2.5 rounded-md py-0.5 pr-0.5 pl-2.5 focus-within:g-picked-in">
                  <PenLine size={13} className="shrink-0 text-ink-4" />
                  <input
                    value={own[i]}
                    onChange={(e) => setOwn((w) => w.map((x, j) => (j === i ? e.target.value : x)))}
                    placeholder={t("ask.own")}
                    aria-label={t("ask.own")}
                    className="no-ring h-8 min-w-0 flex-1 bg-transparent text-sm placeholder:text-ink-3"
                  />
                  {last && (
                    // The composer's send key: an arrow in a rounded square.
                    <Tip label={t("ask.send")}>
                      <button type="submit" aria-label={t("ask.send")} disabled={busy || !ready} className="group/send g-press grid size-8 shrink-0 place-items-center pointer-coarse:size-10">
                        <span className="grid size-7 place-items-center rounded-[calc(9px*var(--s))] bg-ink text-on-ink transition-opacity duration-(--dur-1) group-disabled/send:opacity-25 pointer-coarse:size-8 pointer-coarse:rounded-[calc(10px*var(--s))]">
                          {busy ? <LoaderCircle size={14} className="animate-spin" /> : <ArrowUp size={16} strokeWidth={2.25} />}
                        </span>
                      </button>
                    </Tip>
                  )}
                </label>
              )}
            </div>
          </fieldset>
        );
      })}
      {wait && <p className="m-0 pl-6.5 text-xs text-ink-3">{wait}</p>}
    </form>
  );
}
