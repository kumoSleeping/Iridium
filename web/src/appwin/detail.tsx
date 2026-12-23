// The detail beside a corner card (internal/desktop/noticedetail.go; kumo #198): the whole of what
// it asks, drawn by the page's own card of a session's ask (chat/askcard.tsx: the whole command or
// tool input, the plan, the questions), each of its options answered through the app; a channel's
// note whole; 打开频道 last. The app shows the window once this page has drawn it whole (ready),
// its data fetched as the card came up.
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { Ask } from "../api/types.gen";
import { SecondKey } from "../card";
import { Decide, Question, type Reply } from "../chat/askcard";
import { MarkdownWith, plainMarkdown } from "../mdbase";
import { askSay } from "./askwords";
import { ask, followTheme, onAnswer, whenReady } from "./bridge";
import { NoticeHead, type NoticeCard } from "./notice";
import { useWords, w } from "./words";

/** What the app fetched of the card (noticeDetail): a session's ask and its folder, or a note. */
type Detail = { kind: "ask" | "note"; ask?: Ask; cwd?: string; text?: string };
type DetailState = { serial: number; detail: Detail; notice: NoticeCard; failed: boolean };

/** Markdown's options in the app's words (mdbase.tsx: the page's look, no math, diagrams or
 *  colours), a code block copied through the app. */
const markdownIn = () => plainMarkdown({ copy: w("复制"), copied: w("已复制") }, (text, done) => (ask("ir:copy:" + text), done()));

function tell(op: string, more: Record<string, unknown> = {}) {
  ask("ir:detail:" + JSON.stringify({ op, ...more }));
}

// An answer sent through the app, its promise kept till the app says how it went.
const pending = new Map<number, { ok: (v: unknown) => void; no: (e: Error) => void }>();
let calls = 0;
onAnswer((d) => {
  if (typeof d.detailReply !== "number") return;
  const p = pending.get(d.detailReply);
  if (!p) return;
  pending.delete(d.detailReply);
  if (typeof d.error === "string") p.no(new Error(d.error));
  else p.ok(d.result ?? {});
});

function call(op: "ask", serial: number, body: Record<string, unknown>): Promise<unknown> {
  const id = ++calls;
  return new Promise((ok, no) => {
    pending.set(id, { ok, no });
    if (!ask("ir:detail:" + JSON.stringify({ op, serial, id, ...body }))) {
      pending.delete(id);
      no(new Error("no app"));
    }
  });
}

export default function DetailPage() {
  const lang = useWords();
  // Made again as the language changes (its copy key's words).
  const md = useMemo(markdownIn, [lang]);
  const root = useRef<HTMLDivElement>(null);
  const body = useRef<HTMLDivElement>(null);
  const inner = useRef<HTMLDivElement>(null);
  const [st, setState] = useState<DetailState>();
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    const stop = onAnswer((d) => {
      if (!d.detail || typeof d.serial !== "number") return;
      followTheme(d);
      setState(d as DetailState);
    });
    whenReady(() => tell("hello"));
    return stop;
  }, []);
  const serial = st?.serial;
  // Its whole height (the body's scrolled part too), first drawn and as it changes: the app sizes
  // the window to it, as the screen allows.
  useLayoutEffect(() => {
    const r = root.current, b = body.current, i = inner.current;
    if (!serial || !r || !b || !i) return;
    const height = () => Math.ceil(r.getBoundingClientRect().height - b.clientHeight + b.scrollHeight);
    tell("ready", { serial, height: height() });
    const seen = new ResizeObserver(() => tell("size", { serial, height: height() }));
    seen.observe(i);
    return () => seen.disconnect();
  }, [serial]);
  useEffect(() => {
    if (!serial) return;
    const esc = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !e.defaultPrevented && !document.querySelector('[role="menu"]')) tell("dismiss", { serial });
    };
    window.addEventListener("keydown", esc);
    return () => window.removeEventListener("keydown", esc);
  }, [serial]);

  if (!st) return null;
  const { detail: d, notice: card } = st;
  const answer = async (r: Reply) => {
    setBusy(true);
    try {
      await call("ask", st.serial, { reply: r });
    } catch {
      // The app says it failed (failed).
    } finally {
      setBusy(false);
    }
  };
  return (
    <div key={st.serial} ref={root} className="flex max-h-screen flex-col gap-3 bg-paper p-3.5 text-ink">
      <div className="shrink-0 px-1 pt-0.5">
        <NoticeHead card={card} />
      </div>
      <div ref={body} className="no-bar min-h-0 flex-1 overflow-y-auto overscroll-contain px-1">
        <div ref={inner} className="@container">
          {d.kind === "ask" && d.ask ? (
            d.ask.kind === "question" ? (
              <Question a={d.ask} busy={busy} send={(r) => void answer(r)} say={askSay} />
            ) : (
              <Decide a={d.ask} cwd={d.cwd ?? ""} busy={busy} send={(r) => void answer(r)} say={askSay} plan={(text) => <MarkdownWith text={text} className="text-base" options={md} />} opened />
            )
          ) : (
            <p className="m-0 text-sm leading-5 whitespace-pre-wrap wrap-anywhere text-ink-2">{d.text}</p>
          )}
        </div>
      </div>
      <div className="flex shrink-0 items-center gap-2">
        <span className="min-w-0 flex-1 truncate px-1 text-xs" role="status">
          {st.failed && <span className="text-err">{w("操作失败")}</span>}
        </span>
        <SecondKey onClick={() => tell("open", { serial: st.serial })}>{w("打开频道")}</SecondKey>
      </div>
    </div>
  );
}
