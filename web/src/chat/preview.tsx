// A file's preview, inside the overlay files.tsx opens (plan "网页", 2026-11-12): its first MB
// fetched by a Range, as Markdown drawn, a table, code in its language's colours, plain text,
// sandboxed SVG image/source toggle, embedded PDF viewer, or compressed video/audio playback.
// HTML runs in a sandboxed frame. Text previews fetch their first bytes separately.
import { cn, Spinner } from "../ui";
import { useEffect, useState } from "react";
import { t } from "../i18n";
import { Diagram } from "./diagram";
import { Code } from "./hl";
import { Markdown } from "./markdown";
import { decodeText, parseTable, PREVIEW_BYTES, PREVIEW_ROWS, rangeTotal, type PreviewKind, type TextEncoding } from "./preview-lib";
import { type Lost, lostText, lostWhy } from "./files";
import { HTMLPreview } from "./html-preview";

type Got = { text: string; cut: boolean; encoding: TextEncoding } | "binary" | { lost: Lost };

/** The preview of the file at url (served inline), of kind. */
export default function PreviewBody({ url, name, kind }: { url: string; name: string; kind: PreviewKind }) {
  if (kind === "html") return <HTMLPreview url={url} name={name} />;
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

function TextPreview({ url, name, kind }: { url: string; name: string; kind: PreviewKind }) {
  const [got, setGot] = useState<Got | undefined>();
  useEffect(() => {
    const stop = new AbortController();
    setGot(undefined);
    fetch(url, { headers: { Range: `bytes=0-${PREVIEW_BYTES - 1}` }, credentials: "same-origin", signal: stop.signal })
      .then(async (r) => {
        // An empty file has no first byte to give.
        if (r.status === 416) return setGot({ text: "", cut: false, encoding: "utf-8" });
        if (!r.ok) return setGot({ lost: await lostWhy(r) });
        const bytes = new Uint8Array(await r.arrayBuffer());
        const total = r.status === 206 ? rangeTotal(r.headers.get("Content-Range")) : undefined;
        const cut = total !== undefined ? total > bytes.length : bytes.length > PREVIEW_BYTES;
        const decoded = decodeText(cut ? bytes.subarray(0, PREVIEW_BYTES) : bytes, cut);
        setGot(decoded === null ? "binary" : { text: decoded.text, cut, encoding: decoded.encoding });
      })
      .catch(() => stop.signal.aborted || setGot({ lost: "unreadable" }));
    return () => stop.abort();
  }, [url]);

  if (got === undefined) return <Spinner className="min-h-40" />;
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
  if (kind === "csv" || kind === "tsv") return <Table text={text} sep={kind === "csv" ? "," : "\t"} cut={cut} />;
  const source = (
    <pre className="px-4 py-3 font-mono text-sm leading-[1.55] break-words whitespace-pre-wrap">
      <code>{kind === "code" ? <Code text={text} lang={name} /> : text}</code>
    </pre>
  );
  return kind === "mermaid" && !cut ? <Diagram source={text} fallback={source} /> : source;
}

/** A table: its first row the head, kept at the top as the rest scrolls under it. */
function Table({ text, sep, cut }: { text: string; sep: string; cut: boolean }) {
  const { rows, more } = parseTable(text, sep, PREVIEW_ROWS, cut);
  const [head, ...body] = rows;
  if (!head) return <div className="grid min-h-40 place-items-center text-sm text-ink-3">{t("msg.noPreview")}</div>;
  const cols = Math.max(...rows.map((r) => r.length));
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
