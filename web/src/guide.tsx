// Concept hint popovers (classic circle-exclamation trigger, hover + click) and Settings › 导览:
// a handbook for users (guidetopics.ts), built in the settings' pure-paper design language.
import { waveLeaf } from "./wavehue";
import { Popover } from "@base-ui/react/popover";
import {
  ArrowRight,
  BookOpen,
  Check,
  ChevronRight,
  CircleAlert,
  Copy,
  Database,
  Globe,
  KeyRound,
  Link2,
  Monitor,
  Network,
  Server,
  Share2,
  ShieldCheck,
  Smartphone,
  Terminal,
  type LucideIcon,
} from "lucide-react";
import { useState, type ReactNode } from "react";
import { guideContent, guideTopicById, type GuideActionTarget, type GuideTopic, type GuideTopicId } from "./guidetopics";
import { t, useLang } from "./i18n";
import { Block, Field, KEY } from "./rows";
import { failed, toast } from "./toast";
import { writeText } from "./clipboard";
import { cn, PopoverPortal } from "./ui";

const TOPIC_ICON: Record<GuideTopicId, LucideIcon> = {
  home: BookOpen,
  setup: Terminal,
  node: Server,
  access: ShieldCheck,
  computer: Monitor,
  link: Link2,
  secrets: KeyRound,
  storage: Database,
  "q-share": Share2,
  "q-where": Smartphone,
  "q-computer": Monitor,
  "q-multiagent": Network,
  "q-remote": Globe,
  "q-secrets": KeyRound,
  "q-storage": Database,
};

export type GuideAccess = {
  me?: boolean;
  ir?: boolean;
  roles?: boolean;
  computers?: boolean;
  createLink?: boolean;
  secrets?: boolean;
  members?: boolean;
  storage?: boolean;
};

/** Formats the "何为 Iridium" definition verbatim while visually softening the × separators for readability. */
function DefinitionText({ text }: { text: string }) {
  const parts = text.split(" × ");
  if (parts.length <= 1) return <>{text}</>;
  return (
    <>
      {parts.map((part, i) => (
        <span key={i}>
          {i > 0 && <span className="mx-1 font-normal text-ink-4">×</span>}
          {part}
        </span>
      ))}
    </>
  );
}

/** Classic circle-exclamation concept hint: opens on hover or click (desktop & touch), shows a
 *  concise formal definition, and optionally jumps straight to its Settings › Guide chapter. */
export function ConceptHint({
  title,
  body,
  compact = false,
  onOpenGuide,
  className,
}: {
  title: string;
  body: string;
  compact?: boolean;
  onOpenGuide?: () => void;
  className?: string;
}) {
  const [open, setOpen] = useState(false);
  return (
    <Popover.Root open={open} onOpenChange={setOpen}>
      <Popover.Trigger
        openOnHover
        delay={180}
        closeDelay={140}
        aria-label={title}
        onClick={(e) => e.stopPropagation()}
        className={cn(
          "g-press inline-flex shrink-0 cursor-pointer items-center gap-1 rounded-full text-ink-3 transition-colors hover:g-picked hover:text-ink data-popup-open:g-picked data-popup-open:text-ink",
          compact ? "size-5 justify-center" : "h-6 px-2 text-xs font-normal",
          className,
        )}
      >
        <CircleAlert size={compact ? 12 : 13} aria-hidden className="shrink-0" />
        {!compact && <span>{title}</span>}
      </Popover.Trigger>
      <PopoverPortal>
        <Popover.Positioner side="bottom" align="start" sideOffset={6} collisionPadding={10} className="z-60">
          <Popover.Popup className="g-unfold glass thick float flex w-[min(20rem,calc(100vw-2rem))] flex-col gap-2 rounded-xl p-3.5 text-left text-ink outline-none">
            <div className="flex items-center gap-1.5 text-xs font-semibold text-ink">
              <CircleAlert size={13} aria-hidden className="shrink-0 text-ink-2" />
              <span>{title}</span>
            </div>
            <p className="m-0 text-xs leading-5 text-ink-2">{body}</p>
            {onOpenGuide && (
              <button
                type="button"
                onClick={() => {
                  setOpen(false);
                  onOpenGuide();
                }}
                className="g-press mt-0.5 inline-flex w-fit items-center gap-1 rounded-md px-1.5 py-0.5 -ml-1.5 text-xs font-medium text-ink hover:g-picked"
              >
                <span>{t("concept.openGuide")}</span>
                <ArrowRight size={12} aria-hidden />
              </button>
            )}
          </Popover.Popup>
        </Popover.Positioner>
      </PopoverPortal>
    </Popover.Root>
  );
}

/** Quiet typography-first scenario entry under 何为 Iridium: pure paper at rest, lifted on hover. */
function ScenarioItem({ topic, onOpen }: { topic: GuideTopic; onOpen: () => void }) {
  return (
    <button
      type="button"
      onClick={onOpen}
      className="group g-press relative flex min-w-0 items-start gap-2.5 rounded-lg px-2.5 py-2.5 text-left hover:g-picked"
    >
      <span className="flex min-w-0 flex-1 flex-col gap-0.5">
        <span className="text-[13.5px] font-medium leading-5 text-ink">{topic.title}</span>
        <span className="text-xs leading-[18px] text-ink-3">{topic.summary}</span>
      </span>
      <ChevronRight
        size={14}
        aria-hidden
        className="mt-0.5 shrink-0 text-ink-4 transition-transform duration-(--dur-2) ease-(--ease-out) group-hover:translate-x-0.5 group-hover:text-ink-2"
      />
    </button>
  );
}

/** Clean native handbook chapter row: monochrome line icon, title, concise summary, no decorative clutter. */
function TopicRow({ topic, onOpen }: { topic: GuideTopic; onOpen: () => void }) {
  const Icon = TOPIC_ICON[topic.id];
  return (
    <button
      type="button"
      onClick={onOpen}
      className="group g-press relative flex w-full min-w-0 items-start gap-3 rounded-md px-2.5 py-2.5 text-left hover:g-picked-row"
    >
      <Icon
        {...waveLeaf}
        size={15}
        aria-hidden
        className="mt-[3px] shrink-0 text-ink-3 group-hover:g-tint-accent"
      />
      <span className="flex min-w-0 flex-1 flex-col gap-0.5">
        <span className="text-sm font-medium leading-5 text-ink">{topic.title}</span>
        <span className="text-xs leading-[18px] text-ink-3">{topic.summary}</span>
      </span>
      <ChevronRight
        size={15}
        aria-hidden
        className="mt-1 shrink-0 text-ink-4 transition-transform duration-(--dur-2) ease-(--ease-out) group-hover:translate-x-0.5 group-hover:text-ink-2"
      />
    </button>
  );
}

/** Copyable command / place path strip aligned with the universal gradient accent. */
function CalloutRow({ code, note }: { code: string; note: string }) {
  const [copied, setCopied] = useState(false);
  const copy = () => {
    void writeText(code).then(() => {
      setCopied(true);
      toast(t("msg.copied"));
      setTimeout(() => setCopied(false), 1600);
    }, failed);
  };
  return (
    <div
      {...waveLeaf}
      className="group flex items-start gap-2.5 rounded-lg py-2 pr-2 pl-3 transition-colors hover:bg-fill/45"
      style={{ boxShadow: "inset 2px 0 0 color-mix(in oklch, var(--wave-deep) 55%, var(--edge))" }}
    >
      <div className="flex min-w-0 flex-1 flex-col gap-0.5">
        <code className="font-mono text-[12.5px] leading-5 break-all text-ink">{code}</code>
        <span className="text-xs leading-[18px] text-ink-3">{note}</span>
      </div>
      <button
        type="button"
        onClick={copy}
        aria-label={copied ? t("msg.copied") : t("msg.copy")}
        className="g-press mt-0.5 grid size-6 shrink-0 place-items-center rounded-md text-ink-4 opacity-70 transition-opacity hover:g-picked hover:text-ink hover:opacity-100 group-hover:opacity-100"
      >
        {copied ? <Check size={13} className="text-ok" aria-hidden /> : <Copy size={13} aria-hidden />}
      </button>
    </div>
  );
}

function canOpenTarget(target: GuideActionTarget, access?: GuideAccess): boolean {
  if (!access) return false;
  if (target === "me") return !!access.me;
  if (target === "ir") return !!access.ir;
  if (target === "roles") return !!access.roles;
  if (target === "computers") return !!access.computers;
  if (target === "new:link") return !!access.createLink;
  if (target === "members") return !!access.members;
  if (target === "storage") return !!access.storage;
  return !!access.secrets;
}

/** Detects numbered step titles ("第一步：...", "Step 1: ...") to render a clean step flow. */
function isStepTitle(title: string): boolean {
  return /^(第[一二三四五六七八九十]+步|Step\s+\d+)/i.test(title);
}

/** Settings › 导览: handbook homepage in the settings' pure-paper design language,
 *  opening with "何为 Iridium", concise scenarios, handbook chapters, and quick comparison. */
export function GuidePage({
  Head,
  onOpen,
  onJump,
  access,
}: {
  Head: (p: { name: ReactNode; figures?: ReactNode; keys?: ReactNode }) => ReactNode;
  onOpen: (x: string) => void;
  onJump?: (tab: string) => void;
  access?: GuideAccess;
}) {
  const lang = useLang();
  const content = guideContent(lang);
  const allShortcuts: { target: GuideActionTarget; label: string; icon: LucideIcon }[] = [
    { target: "ir", label: t("guide.goPublic"), icon: Server },
    { target: "computers", label: t("guide.goComputers"), icon: Monitor },
    { target: "new:link", label: t("guide.goNewLink"), icon: Link2 },
    { target: "secrets", label: t("guide.goSecrets"), icon: KeyRound },
  ];
  const shortcuts = allShortcuts.filter((s) => canOpenTarget(s.target, access));

  return (
    <div className="flex flex-1 flex-col">
      <Head name={t("guide.title")} />

      <Block title={t("guide.secWhat")}>
        <div className="mx-2.5 mt-0.5 mb-2.5 pl-3 shadow-[inset_2px_0_0_var(--edge)] select-text">
          <p className="m-0 mb-1 text-sm font-medium leading-6 text-ink">{content.tagline}</p>
          <p className="m-0 text-sm leading-6 text-ink-2">
            <DefinitionText text={content.definition} />
          </p>
        </div>

        <p className="m-0 px-2.5 pb-1.5 text-xs leading-5 text-ink-3 select-text">{content.bridge}</p>

        <div className="grid grid-cols-1 gap-x-2 gap-y-0.5 sm:grid-cols-2">
          {content.scenarios.map((sc) => (
            <ScenarioItem key={sc.id} topic={sc} onOpen={() => onOpen("g:" + sc.id)} />
          ))}
        </div>
      </Block>

      <Block title={t("guide.secHandbook")}>
        <div className="flex flex-col">
          {content.chapters.map((topic) => (
            <TopicRow key={topic.id} topic={topic} onOpen={() => onOpen("g:" + topic.id)} />
          ))}
        </div>
      </Block>

      <Block title={t("guide.secChoose")}>
        <div className="flex flex-col px-2.5 pt-1.5 pb-1.5 select-text">
          <div className="grid grid-cols-[3.5rem_minmax(0,1fr)_minmax(0,1fr)] items-center gap-x-3 border-b border-edge pb-2 text-xs font-semibold">
            <span className="text-ink-3">{t("guide.dim")}</span>
            <span className="inline-flex items-center gap-1.5 text-ink">
              <Monitor size={13} aria-hidden className="text-ink-3" />
              <span>{t("guide.colComputer")}</span>
            </span>
            <span className="inline-flex items-center gap-1.5 text-ink">
              <Link2 size={13} aria-hidden className="text-ink-3" />
              <span>{t("guide.colLink")}</span>
            </span>
          </div>
          {content.compare.map((row) => (
            <div
              key={row.dim}
              className="grid grid-cols-[3.5rem_minmax(0,1fr)_minmax(0,1fr)] gap-x-3 border-b border-edge/50 py-2.5 text-xs leading-5 last:border-b-0"
            >
              <span className="font-medium text-ink-3">{row.dim}</span>
              <span className="text-ink-2">{row.computer}</span>
              <span className="text-ink-2">{row.link}</span>
            </div>
          ))}
        </div>
        {onJump && shortcuts.length > 0 && (
          <div className="flex flex-wrap items-center gap-1.5 px-1.5 pt-2">
            {shortcuts.map((s) => {
              const Icon = s.icon;
              return (
                <button key={s.target} type="button" onClick={() => onJump(s.target)} className={cn(KEY, "px-2.5 text-xs text-ink-2 hover:text-ink")}>
                  <Icon size={13} aria-hidden className="text-ink-3" />
                  <span>{s.label}</span>
                </button>
              );
            })}
          </div>
        )}
      </Block>
    </div>
  );
}

/** A handbook chapter or scenario page (g:<id>): quiet lead, numbered step flows or
 *  points, copyable command callouts, direct shortcuts, and related/next links. */
export function GuideTopicPage({
  id,
  Head,
  onTopic,
  onJump,
  access,
}: {
  id: string;
  Head: (p: { name: ReactNode; figures?: ReactNode; keys?: ReactNode }) => ReactNode;
  onTopic?: (nextId: GuideTopicId) => void;
  onJump?: (tab: string) => void;
  access?: GuideAccess;
}) {
  const lang = useLang();
  const { topic, nextChapter, relatedChapter } = guideTopicById(lang, id);
  if (!topic) return null;

  const visibleActions = onJump ? (topic.actions ?? []).filter((a) => canOpenTarget(a.target, access)) : [];
  const follow = nextChapter ?? relatedChapter;
  const followLabel = nextChapter ? t("guide.nextChapter") : t("guide.relatedChapter");

  return (
    <div className="flex flex-1 flex-col">
      <Head name={topic.title} figures={topic.tag} />

      <div className="mx-2.5 mt-0.5 mb-2 pl-3 shadow-[inset_2px_0_0_var(--edge)] select-text">
        <p className="m-0 text-sm leading-6 text-ink-2">{topic.lead}</p>
      </div>

      {topic.sections.map((sec) => {
        const stepped = !!sec.points && sec.points.length >= 2 && sec.points.every((pt) => isStepTitle(pt.title));
        return (
          <Block key={sec.title} title={sec.title}>
            <div className="flex flex-col gap-3 px-2.5 py-1.5 select-text">
              {sec.text?.map((p) => (
                <p key={p} className="m-0 text-sm leading-6 text-ink-2">
                  {p}
                </p>
              ))}
              {sec.points && (
                <div className="flex flex-col gap-3.5">
                  {sec.points.map((pt, i) => (
                    <div key={pt.title} className="flex items-start gap-3">
                      {stepped ? (
                        <div className="flex flex-col items-center self-stretch pt-0.5">
                          <span {...waveLeaf} className="g-picked g-tint-accent grid size-5 shrink-0 place-items-center rounded-full font-mono text-[11px] font-semibold tabular-nums">
                            {i + 1}
                          </span>
                          {i < sec.points!.length - 1 && <span aria-hidden className="mt-1 w-px flex-1 bg-edge" />}
                        </div>
                      ) : (
                        <span aria-hidden className="mt-2 size-1.5 shrink-0 rounded-full bg-ink-4" />
                      )}
                      <div className="flex min-w-0 flex-1 flex-col gap-0.5">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span className="text-sm font-medium text-ink">{pt.title}</span>
                          {pt.tag && <code className="g-tag rounded-sm px-1.5 font-mono text-[11px] leading-4.5 text-ink-3">{pt.tag}</code>}
                        </div>
                        <p className="m-0 text-sm leading-[21px] text-ink-2">{pt.detail}</p>
                      </div>
                    </div>
                  ))}
                </div>
              )}
              {sec.callouts && (
                <div className="flex flex-col gap-1.5 pt-0.5">
                  {sec.callouts.map((c) => (
                    <CalloutRow key={c.code} code={c.code} note={c.note} />
                  ))}
                </div>
              )}
            </div>
          </Block>
        );
      })}

      {(visibleActions.length > 0 || (follow && onTopic)) && (
        <Block>
          {visibleActions.map((a) => (
            <Field key={a.target + a.label} label={a.label} onClick={() => onJump!(a.target)}>
              {""}
            </Field>
          ))}
          {follow && onTopic && (
            <Field label={followLabel} onClick={() => onTopic(follow.id)}>
              <span className="truncate">{follow.title}</span>
            </Field>
          )}
        </Block>
      )}
    </div>
  );
}
