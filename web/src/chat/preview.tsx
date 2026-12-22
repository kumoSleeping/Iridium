// A file's preview, inside the overlay files.tsx opens (plan "网页", 2026-11-12): its first MB
// fetched by a Range, as Markdown drawn, a table, code in its language's colours, plain text,
// sandboxed SVG image/source toggle, embedded PDF viewer, or compressed video/audio playback.
// An Office file is read by the server. HTML runs in a sandboxed frame. Text previews fetch their first bytes separately.
import { cn, Spinner } from "../ui";
import { useEffect, useState } from "react";
import type { DocPart, DocSheet, Document } from "../api/types.gen";
import { t } from "../i18n";
import { Diagram } from "./diagram";
import { Code } from "./hl";
import { Markdown } from "./markdown";
import { parseTable, PREVIEW_ROWS, type PreviewKind } from "./preview-lib";
import { cameText, getText, type Got } from "./preview-text";
import { type Lost, lostText, lostWhy } from "./files";
import { HTMLPreview } from "./html-preview";

/** The preview of the file at url (served inline), of kind. */
export default function PreviewBody({ url, name, kind }: { url: string; name: string; kind: PreviewKind }) {
  if (kind === "html") return <HTMLPreview url={url} name={name} />;
  if (kind === "office") return <OfficePreview url={url} />;
  if (kind === "pdf") return <PDFPreview url={url} name={name} />;
  if (kind === "video" || kind === "audio") return <MediaPreview url={url} name={name} kind={kind} />;
  if (kind === "svg") return <SvgPreview url={url} name={name} />;
  return <TextPreview url={url} name={name} kind={kind} />;
}

function PDFPreview({ url, name }: { url: string; name: string }) {
  return <iframe src={url} title={name} className="block size-full min-h-[75vh] border-0 bg-paper" />;
}

function MediaPreview({ url, name, kind }: { url: string; name: string; kind: "video" | "audio" }) {
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    setFailed(false);
  }, [url]);
  if (failed) return <div className="grid min-h-40 place-items-center text-sm text-ink-3">{t("msg.noPreview")}</div>;
  if (kind === "video") {
    return (
      <div className="grid min-h-48 place-items-center p-4">
        <video
          controls
          playsInline
          preload="metadata"
          width={960}
          height={540}
          src={url}
          onError={() => setFailed(true)}
          className="block max-h-[76vh] max-w-full rounded-lg bg-fill shadow-[0_0_0_0.5px_var(--edge)]"
          aria-label={name}
        />
      </div>
    );
  }
  return (
    <div className="grid min-h-40 place-items-center px-6 py-8">
      <audio controls preload="metadata" src={url} onError={() => setFailed(true)} className="w-full max-w-md" aria-label={name} />
    </div>
  );
}

/** SVG preview defaults to an <img> element (scripts & external loads disabled by browser spec)
 *  with a clean switch to inspect raw XML source. */
function SvgPreview({ url, name }: { url: string; name: string }) {
  const [mode, setMode] = useState<"image" | "source">("image");
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    setMode("image");
    setFailed(false);
  }, [url]);
  const tab = (active: boolean) =>
    cn("g-press rounded-md px-2.5 py-1 text-xs font-medium transition-colors", active ? "bg-paper text-ink shadow-[0_0_0_0.5px_var(--edge)]" : "text-ink-3 hover:text-ink");
  return (
    <div className="flex min-h-48 flex-col">
      <div className="flex shrink-0 items-center justify-end border-b border-edge px-4 py-1.5">
        <div role="tablist" className="inline-flex rounded-lg bg-fill p-0.5">
          <button type="button" role="tab" aria-selected={mode === "image"} onClick={() => setMode("image")} className={tab(mode === "image")}>
            {t("msg.preview")}
          </button>
          <button type="button" role="tab" aria-selected={mode === "source"} onClick={() => setMode("source")} className={tab(mode === "source")}>
            {t("msg.source")}
          </button>
        </div>
      </div>
      {mode === "image" ? (
        failed ? (
          <div className="grid min-h-40 place-items-center text-sm text-ink-3">{t("msg.noPreview")}</div>
        ) : (
          <div className="grid min-h-48 flex-1 place-items-center p-4">
            <img src={url} alt={name} onError={() => setFailed(true)} className="block max-h-[72vh] max-w-full object-contain" />
          </div>
        )
      ) : (
        <TextPreview url={url} name={name} kind="code" />
      )}
    </div>
  );
}

/** An Office file as the server reads it (?preview=document): a document's words and pictures, a
 *  workbook's sheets, a deck's slides one under another. */
function OfficePreview({ url }: { url: string }) {
  const [got, setGot] = useState<Document | { lost: Lost } | undefined>();
  useEffect(() => {
    const stop = new AbortController();
    setGot(undefined);
    fetch(url, { credentials: "same-origin", signal: stop.signal })
      .then(async (r) => {
        setGot(r.ok ? ((await r.json()) as Document) : { lost: await lostWhy(r) });
      })
      .catch(() => stop.signal.aborted || setGot({ lost: "unreadable" }));
    return () => stop.abort();
  }, [url]);

  if (got === undefined) return <Spinner className="h-full min-h-40" />;
  if ("lost" in got) return <div className="grid min-h-40 place-items-center text-sm text-ink-3">{lostText(got.lost)}</div>;
  const cut = got.cut && <div className="px-5 pt-1 pb-4 text-xs text-ink-3">{t("msg.previewPart")}</div>;
  if (got.kind === "sheets") return <Sheets sheets={got.sheets ?? []} />;
  if (got.kind === "slides")
    return (
      <>
        {got.slides?.map((s, i) => (
          <section key={i} className="border-b border-edge px-5 py-4 last:border-b-0">
            <div className="mb-1 text-xs text-ink-3 tabular-nums">{i + 1}</div>
            <Parts parts={s.parts} />
            {s.notes && (
              <div className="mt-3 text-ink-3">
                <div className="text-xs">{t("msg.slideNotes")}</div>
                <Markdown text={s.notes} />
              </div>
            )}
          </section>
        ))}
        {cut}
      </>
    );
  return (
    <>
      <div className="px-5 py-4">
        <Parts parts={got.parts ?? []} />
      </div>
      {cut}
    </>
  );
}

function Parts({ parts }: { parts: DocPart[] }) {
  return parts.map((p, i) => (p.image ? <img key={i} src={p.image} alt="" className="my-3 block max-h-[72vh] max-w-full object-contain" /> : <Markdown key={i} text={p.text ?? ""} />));
}

/** A workbook: the sheet picked, the names of them all kept at the bottom. */
function Sheets({ sheets }: { sheets: DocSheet[] }) {
  const [at, setAt] = useState(0);
  const sheet = sheets[at];
  if (!sheet) return <div className="grid min-h-40 place-items-center text-sm text-ink-3">{t("msg.noPreview")}</div>;
  return (
    <div className="flex min-h-full flex-col">
      <div className="flex-1">
        {sheet.rows.length ? <Table key={at} rows={sheet.rows} more={false} /> : <div className="grid min-h-40 place-items-center text-sm text-ink-3">{t("msg.emptySheet")}</div>}
        {sheet.cut && <div className="px-5 pt-2 pb-1 text-xs text-ink-3">{t("msg.previewPart")}</div>}
      </div>
      {sheets.length > 1 && (
        <div role="tablist" className="no-bar sticky bottom-0 left-0 flex w-full shrink-0 gap-0.5 overflow-x-auto border-t border-edge bg-paper px-3 py-1.5">
          {sheets.map((s, i) => (
            <button
              key={i}
              type="button"
              role="tab"
              aria-selected={i === at}
              onClick={() => setAt(i)}
              className={cn("g-press shrink-0 rounded-md px-2.5 py-1 text-xs whitespace-nowrap", i === at ? "bg-fill font-medium text-ink" : "text-ink-3 hover:text-ink")}
            >
              {s.name}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}

function TextPreview({ url, name, kind }: { url: string; name: string; kind: PreviewKind }) {
  // What came ahead (files.tsx Preview) is drawn in the first frame.
  const [came, setCame] = useState<{ url: string; got: Got }>();
  useEffect(() => {
    let on = true;
    void getText(url).then((got) => on && setCame({ url, got }));
    return () => void (on = false);
  }, [url]);
  const got = came?.url === url ? came.got : cameText(url);

  if (got === undefined) return <Spinner className="h-full min-h-40" />;
  if (got === "binary" || "lost" in got) return <div className="grid min-h-40 place-items-center text-sm text-ink-3">{got === "binary" ? t("msg.noPreview") : lostText(got.lost)}</div>;
  const note = [got.cut ? t("msg.previewCut") : "", got.encoding !== "utf-8" ? got.encoding.toUpperCase() : ""].filter(Boolean).join(" · ");
  return (
    <>
      <Shown text={got.text} name={name} kind={kind} cut={got.cut} />
      {note && <div className="px-5 pt-1 pb-4 text-xs text-ink-3">{note}</div>}
    </>
  );
}

function Shown({ text, name, kind, cut }: { text: string; name: string; kind: PreviewKind; cut: boolean }) {
  if (kind === "markdown") return <Markdown text={text} className="px-5 py-4" />;
  if (kind === "csv" || kind === "tsv") return <Table {...parseTable(text, kind === "csv" ? "," : "\t", PREVIEW_ROWS, cut)} />;
  const source = (
    <pre className="px-4 py-3 font-mono text-sm leading-[1.55] break-words whitespace-pre-wrap">
      <code>{kind === "code" ? <Code text={text} lang={name} /> : text}</code>
    </pre>
  );
  return kind === "mermaid" && !cut ? <Diagram source={text} fallback={source} /> : source;
}

/** A table: its first row the head, kept at the top as the rest scrolls under it. */
function Table({ rows, more }: { rows: string[][]; more: boolean }) {
  const [head, ...body] = rows;
  if (!head) return <div className="grid min-h-40 place-items-center text-sm text-ink-3">{t("msg.noPreview")}</div>;
  const cols = rows.reduce((n, r) => Math.max(n, r.length), 0);
  const cell = "max-w-90 border-b border-edge px-2.5 py-1.5 text-left align-top break-words whitespace-pre-wrap";
  return (
    <>
      <table className="min-w-full border-separate border-spacing-0 text-sm tabular-nums">
        <thead>
          <tr>
            {Array.from({ length: cols }, (_, i) => (
              <th key={i} className={`${cell} sticky top-0 bg-paper font-medium text-ink`}>
                {head[i] ?? ""}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {body.map((r, i) => (
            <tr key={i}>
              {Array.from({ length: cols }, (_, j) => (
                <td key={j} className={`${cell} text-ink-2`}>
                  {r[j] ?? ""}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
      {more && <div className="px-5 pt-2 pb-1 text-xs text-ink-3">{t("msg.previewRows", { n: PREVIEW_ROWS })}</div>}
    </>
  );
}
