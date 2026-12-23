// Markdown's core as the page draws it (Streamdown, with the CJK fixes): the look (prose-ir,
// styles.css), tables, the code block's frame and copy key, links only to http(s). The chat's
// Markdown (chat/markdown.tsx) is this with its heavy parts on top: math, diagrams, code in its
// language's colours, file links, @names and message numbers. Where those cannot go (the desktop
// app's own windows: appwin/detail.tsx, a plan) this is drawn alone, its words given: no
// dictionaries, stores or queries here.
import { cjk } from "@streamdown/cjk";
import { Check, Copy } from "lucide-react";
import { isValidElement, memo, useState, type ComponentProps, type ReactNode } from "react";
import { defaultComponents, defaultRemarkPlugins, Streamdown, type ExtraProps, type StreamdownProps } from "streamdown";
import { cn } from "./ui";

/** The copy key's words: copy, and copied. */
export type CodeWords = { copy: string; copied: string };
/** Copies a code block's words, then says so. */
export type CopyCode = (text: string, done: () => void) => void;

/** A table cell's least width, em of its type (kumo, 2026-12-01: on a phone a column squeezed to
 *  one letter a line): as wide as its words, a CJK letter 1em and another 0.75em (a wide fallback face too), up to CELL_MIN,
 *  so a short cell is never broken and a long one wraps no narrower; the table scrolls across
 *  where they do not fit. Its padding (styles.css) added. */
const CELL_MIN = 9;
const CJK = /[ᄀ-ᇿ⺀-꓏가-힣豈-﫿︰-﹏＀-｠￠-￦]/;
export function cellMin(text: string): string {
  let w = 0;
  for (const c of text) if ((w += CJK.test(c) ? 1 : 0.75) >= CELL_MIN) break;
  return `calc(${Math.min(w, CELL_MIN).toFixed(2)}em + 20px)`;
}

/** The words of a node's children. */
export function textOf(n: ReactNode): string {
  if (typeof n === "string" || typeof n === "number") return String(n);
  if (Array.isArray(n)) return n.map(textOf).join("");
  if (isValidElement<{ children?: ReactNode }>(n)) return textOf(n.props.children);
  return "";
}

/** A code block's text and language, as Streamdown gives its code. */
export function codeOf({ className, children }: ComponentProps<"code">): { code: string; lang?: string } {
  return { code: String(children ?? "").replace(/\n$/, ""), lang: /language-(\S+)/.exec(className ?? "")?.[1] };
}

/** A code block as words: in the frame, the key clear of them. */
export function CodeText({ children }: { children: ReactNode }) {
  return (
    <pre className="overflow-x-auto py-2.5 pr-10 pl-3 whitespace-pre">
      <code>{children}</code>
    </pre>
  );
}

/** A code block's frame: a line at its left, a copy key at its top right (the language its tip);
 *  copy says done once the words are copied. */
export function CodeFrame({ code, lang, words, copy, children }: { code: string; lang?: string; words: CodeWords; copy: CopyCode; children: ReactNode }) {
  const [copied, setCopied] = useState(false);
  return (
    <div className="group/code relative my-1 shadow-[inset_1px_0_0_var(--edge)]">
      <button
        type="button"
        aria-label={copied ? words.copied : words.copy}
        title={lang}
        onClick={() => copy(code, () => (setCopied(true), setTimeout(() => setCopied(false), 1500)))}
        className="g-press absolute top-1 right-1 grid size-7 place-items-center rounded-sm text-ink-3 opacity-0 transition-opacity group-hover/code:opacity-100 hover:g-picked hover:text-ink focus-visible:opacity-100 pointer-coarse:opacity-100"
      >
        {copied ? <Check size={14} /> : <Copy size={14} />}
      </button>
      {/* Its words clear of the key: a one-line block was written under it (the user, 2026-11-08).
          The language is the key's tip, not a label over the words. */}
      {children}
    </div>
  );
}

type Code = (p: ComponentProps<"code"> & ExtraProps) => ReactNode;

/** Streamdown's options for the page's look; code: how a code block (data-block) and inline code
 *  are drawn. */
export function markdownBase(code: Code): Partial<StreamdownProps> {
  return {
    plugins: { cjk },
    controls: false,
    components: {
      code,
      th: (p) => <defaultComponents.th {...p} style={{ ...p.style, minWidth: cellMin(textOf(p.children)) }} />,
      td: (p) => <defaultComponents.td {...p} style={{ ...p.style, minWidth: cellMin(textOf(p.children)) }} />,
    },
    lineNumbers: false,
    linkSafety: { enabled: false },
    className: "prose-ir min-w-0",
    remarkPlugins: Object.values(defaultRemarkPlugins),
    // A $$ still being written stays words, not math.
    remend: { katex: false },
    rehypePlugins: [],
    tableMaxHeight: 0,
    allowElement: (e) => e.tagName !== "a" || /^https?:/i.test(String(e.properties.href ?? "")),
    unwrapDisallowed: true,
  };
}

/** The base's options for words alone: code blocks as plain words in their frame. Made once per
 *  words, so a text is not drawn anew (Streamdown's memo). */
export function plainMarkdown(words: CodeWords, copy: CopyCode): Partial<StreamdownProps> {
  return markdownBase((p) => {
    if (!("data-block" in p)) return <defaultComponents.code {...p} />;
    const { code, lang } = codeOf(p);
    return (
      <CodeFrame code={code} lang={lang} words={words} copy={copy}>
        <CodeText>{code}</CodeText>
      </CodeFrame>
    );
  });
}

/** text whole as Markdown with options (plainMarkdown, or the chat's). */
export const MarkdownWith = memo(function MarkdownWith({ text, className, options }: { text: string; className?: string; options: Partial<StreamdownProps> }) {
  return (
    <Streamdown mode="static" {...options} className={cn("prose-ir min-w-0 text-md", className)}>
      {text}
    </Streamdown>
  );
});
