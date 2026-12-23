// An agent's words as Markdown (mdbase.tsx: Streamdown, with the CJK fixes): quiet, no buttons of its own, code
// blocks in their language's colours (hl.tsx) with a copy key, links only to http(s), the reply's
// file links (ir:<id>, files.tsx Linked) and what it names (ir:session/…, ir:folder/…, mention.tsx
// NamedLink); Iridium's Satori elements are read as those (refs.ts fromSatori); LaTeX math
// (math-syntax.ts) drawn as math (math.tsx). Raw HTML
// shows as written: rehype-raw is not even bundled (vite.config.ts). One options object, so a
// message is not drawn again for each piece of a draft (Streamdown's memo).
import { createContext, memo, useContext, useEffect, type ComponentProps } from "react";
import { defaultComponents, defaultUrlTransform, Streamdown, useIsCodeFenceIncomplete, type ExtraProps, type StreamdownProps } from "streamdown";
import { InPopup } from "../api/inpopup";
import type { FileRef } from "../api/types.gen";
import { writeText } from "../clipboard";
import { t } from "../i18n";
import { failed } from "../toast";
import { cn } from "../ui";
import { CodeFrame, CodeText, codeOf, markdownBase, textOf } from "../mdbase";
import { Diagram, wantDiagrams } from "./diagram";
import { Linked, LinkFiles } from "./files";
import { LINK } from "./gallery-lib";
import { Code } from "./hl";
import { MathTex } from "./math";
import { remarkMath, type MathMode } from "./math-syntax";
import { NamedLink } from "./mention";
import { codeSeqParts, nickOfURL, seqOfURL } from "./channel/lib";
import { PullLink, pullOfURL } from "./pull";
import { NickLink, SeqLink, SeqRefs } from "./channel/nick";
import { draftWords, fromSatori, LOCAL, refOf } from "./refs";
import { useTyped } from "./typed";

const InLink = createContext(false);

function InlineCode(p: ComponentProps<"code"> & ExtraProps) {
  const inLink = useContext(InLink);
  const inPopup = useContext(InPopup);
  const seqs = useContext(SeqRefs);
  const parts = !inLink && !inPopup && seqs && typeof p.children === "string" ? codeSeqParts(p.children, seqs.end) : null;
  if (!parts) return <defaultComponents.code {...p} />;
  return (
    <defaultComponents.code {...p}>
      {parts.map((part, i) => (typeof part === "string" ? part : <SeqLink key={i} n={part.seq} />))}
    </defaultComponents.code>
  );
}

function CodeBlock(p: ComponentProps<"code"> & ExtraProps) {
  const incomplete = useIsCodeFenceIncomplete();
  const { code, lang } = codeOf(p);
  const mermaid = lang?.toLowerCase() === "mermaid";
  // The renderer fetched while the fence is still being written.
  useEffect(() => {
    if (mermaid) wantDiagrams();
  }, [mermaid]);
  // Replacing thousands of highlight spans on every typed character stalls scrolling.
  // Long fences keep streaming as text; closing the fence highlights it once.
  const deferColor = incomplete && code.length > 4096;
  const source = (
    <CodeText>
      <Code text={code} lang={deferColor ? undefined : lang} />
    </CodeText>
  );
  return (
    <CodeFrame code={code} lang={lang} words={{ copy: t("msg.copy"), copied: t("msg.copied") }} copy={(text, done) => void writeText(text).then(done, failed)}>
      {mermaid && !incomplete ? <Diagram source={code} fallback={source} /> : source}
    </CodeFrame>
  );
}

type LinkNode = {
  url?: string;
  position?: { start: { offset?: number }; end: { offset?: number } };
  children?: LinkNode[];
};

/** Remark plugin that keeps ir:folder/ paths literal across CommonMark unescaping (UNC
 *  backslashes) and URI encoding (literal percent signs). */
function literalFolderPaths() {
  return (tree: LinkNode, file: { value: unknown }) => {
    const text = String(file.value);
    if (!text.includes("ir:folder/")) return;
    const escape = (node: LinkNode) => {
      if (node.url?.startsWith("ir:folder/")) {
        // CommonMark may have already unescaped a pair of backslashes in the parsed URL.
        const from = node.position?.start.offset, to = node.position?.end.offset;
        const raw = from !== undefined && to !== undefined ? /\]\((?:<(ir:folder\/[^<>\n]+)>|(ir:folder\/[^\s()<>]+))\)$/.exec(text.slice(from, to)) : null;
        node.url = (raw?.[1] ?? raw?.[2] ?? node.url).replaceAll("%", "%25");
      }
      node.children?.forEach(escape);
    };
    escape(tree);
  };
}

/** Decode Markdown's URI encoding on ir:folder/ links before parsing them into a Mention. */
function markdownRef(url: string, label: string) {
  if (url.startsWith("ir:folder/")) {
    try { url = decodeURI(url); } catch {}
  }
  return refOf(url, label);
}

const BASE = markdownBase((p) => {
  // Math (math-syntax.ts: a code of its own, data-math) first; Streamdown's own pre marks the
  // code inside as a block (data-block): that one is ours.
  const math = p as { "data-math"?: MathMode; "data-tex"?: string };
  if (math["data-math"]) return <MathTex mode={math["data-math"]} tex={math["data-tex"] ?? ""} source={textOf(p.children)} />;
  return "data-block" in p ? <CodeBlock {...p} /> : <InlineCode {...p} />;
});

/** The page's Markdown (mdbase.tsx) with its heavy parts: math, diagrams, colours, file links,
 *  @names, message numbers, pull requests, ir: names. */
export const MARKDOWN: Partial<StreamdownProps> = {
  ...BASE,
  components: {
    ...BASE.components,
    img: (p) => {
      if (linkID(p.src)) return <Linked id={linkID(p.src)!} label={p.alt ?? ""} inline={false} />;
      // A file by its path, in words still being written: its link once they are said (docs/api.md "文件链接").
      if (typeof p.src === "string" && LOCAL(p.src)) return <span className="text-ink-3">{p.alt}</span>;
      return <defaultComponents.img {...p} />;
    },
    a: (p) => {
      if (linkID(p.href)) return <Linked id={linkID(p.href)!} label={textOf(p.children)} inline />;
      // An agent of the channel called by its nick (chat/channel: lib.ts linkNicks).
      const nick = nickOfURL(p.href);
      if (nick) return <NickLink nick={nick} />;
      // A message of the channel by its number (lib.ts linkNicks: refSpans).
      const seq = seqOfURL(p.href);
      if (seq) return <SeqLink n={seq} />;
      // A GitHub pull request (pull.tsx): its card; a bare address drawn by its name.
      const pr = pullOfURL(p.href);
      if (pr) return <InLink.Provider value={true}><PullLink p={pr} label={textOf(p.children) === p.href ? undefined : p.children} /></InLink.Provider>;
      const r = typeof p.href === "string" ? markdownRef(p.href, textOf(p.children)) : undefined;
      return r ? <NamedLink m={r} /> : <InLink.Provider value={true}><defaultComponents.a {...p} /></InLink.Provider>;
    },
  },
  remarkPlugins: [...(BASE.remarkPlugins ?? []), literalFolderPaths, remarkMath],
  urlTransform: (url, key, node) => (linkID(url) || markdownRef(url, "") || nickOfURL(url) || seqOfURL(url) ? url : defaultUrlTransform(url, key, node)),
  allowElement: (e) => e.tagName !== "a" || /^(https?|ir):/i.test(String(e.properties.href ?? "")),
};

/** The id of a file link (ir:<id>, a node's ir:<node>/<id>), if url is one. */
function linkID(url: unknown): string | undefined {
  return typeof url === "string" ? LINK.exec(url)?.[1] : undefined;
}

/** What the agent said, whole. files: the reply's (Block.files), its file links among them. */
export const Markdown = memo(function Markdown({ text, className, session, files }: { text: string; className?: string; session?: string; files?: FileRef[] }) {
  const md = (
    <Streamdown mode="static" {...MARKDOWN} className={cn("prose-ir min-w-0 text-md", className)}>
      {text}
    </Streamdown>
  );
  return session ? (
    <LinkFiles session={session} files={files ?? []}>
      {md}
    </LinkFiles>
  ) : (
    md
  );
});

/** What the agent said as this page saw it written, whole or not yet: drawn piece by piece as a
 *  draft is (Streamdown's own way with what grows), and still so once it is whole, so that the
 *  pieces drawn stay as they are when the draft becomes its block. live: words still come. */
export function Streamed({ text, live, className, session, files }: { text: string; live: boolean; className?: string; session: string; files?: FileRef[] }) {
  // Typed out as it comes (typed.ts).
  const shown = useTyped(text, live);
  return (
    <LinkFiles session={session} files={files ?? []}>
      <Streamdown {...MARKDOWN} isAnimating={live || shown !== text} className={cn("prose-ir min-w-0 text-md", className)}>
        {shown}
      </Streamdown>
    </LinkFiles>
  );
}

/** What the agent is writing: Markdown half written shows as it will be, its title line left out
 *  (draftWords). live: words still come. No caret after them (the user, 2026-11-06). */
export function Draft({ text, live }: { text: string; live: boolean }) {
  return (
    <Streamdown {...MARKDOWN} isAnimating={live} className="chat-body-text prose-ir min-w-0">
      {draftWords(fromSatori(text), live)}
    </Streamdown>
  );
}
