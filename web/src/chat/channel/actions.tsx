// Quick-action buttons (<button type="send">) and wait/handoff status footer
// (<at ... wait="..."/>) attached directly below an agent's reply. Handed to an agent (its to,
// docs/channels.md "唤醒"): one line "→ face name" each, nothing for a person to press or tick;
// greyed, the name struck, 未唤醒, where it was not woken.
import { useQueryClient } from "@tanstack/react-query";
import { ArrowRight, Check, CornerDownRight, LoaderCircle, Pencil } from "lucide-react";
import { useState } from "react";
import { api, escapeSatori, type ReplyButton, type WaitNote, type WaitWho } from "../../api/client";
import type { ChannelMembers, Color } from "../../api/types.gen";
import type { Sent } from "../../chats";
import { Marked, useAgentColor } from "../../colors";
import { useMe } from "../../data";
import { t } from "../../i18n";
import { clearChannelNeed, optimisticClearNeed } from "../../pending";
import { useListRow } from "../../store";
import { isColor } from "../../tagcolor";
import { errText, toast } from "../../toast";
import { cn, focusIn, needForMe, Tip } from "../../ui";
import { uuid } from "../../uuid";
import { who } from "../../who";
import { ChoiceMark } from "../said";
import { MemberFace } from "./face";
import { atWords, nickSpans, type AgentRow } from "./lib";
import { fromOf, wakesFor } from "./scripts";

const replyText = (b: ReplyButton) => (b.text || b.label).trim();

function needsMention(members: ChannelMembers | undefined, author: string, text: string, viewer?: string): boolean {
  if (!members) return false;
  const target = members.members.find((m) => m.member === author);
  const nick = target?.nick || target?.name;
  return !!target && !wakesFor(fromOf(target.on ?? []), members.me ?? viewer) && !(nick && nickSpans(text, [nick]).length);
}

function WaitTargetTag({ target, agents, asleep }: { target: WaitWho; agents: AgentRow[]; asleep?: boolean }) {
  const isAgentTarget = target.kind === "agent";
  const matched = isAgentTarget && target.id ? agents.find((a) => a.member === target.id) : undefined;
  const parsed = target.id ? who(target.id) : undefined;
  const liveColor = useAgentColor(
    isAgentTarget && target.id
      ? {
          session: matched?.session ?? parsed?.session ?? "",
          member: target.id,
          ...(matched?.node ? { node: matched.node } : parsed?.node ? { node: parsed.node } : {}),
        }
      : undefined,
  );
  const color: Color | undefined = liveColor ?? (isColor(target.color) ? target.color : undefined);
  const label = matched?.nick || target.name;
  return (
    <span className={cn("inline-flex min-w-0 items-center", isAgentTarget ? "gap-1" : "gap-1.5")}>
      {target.id ? (
        <span className={cn("inline-flex shrink-0", !isAgentTarget && "size-[15px] items-center justify-center", asleep && "opacity-45")}>
          <MemberFace
            member={target.id}
            name={label}
            agent={matched?.agent}
            node={matched?.node ?? parsed?.node}
            avatar={target.avatar}
            size={14}
          />
        </span>
      ) : !isAgentTarget && <span className="size-[15px] shrink-0" aria-hidden />}
      {asleep ? (
        <span className="truncate font-medium text-ink-4 line-through">{label}</span>
      ) : isAgentTarget && color ? (
        <Marked color={color} className="truncate font-medium">
          {label}
        </Marked>
      ) : (
        <span className="truncate font-medium text-ink-2">{label}</span>
      )}
    </span>
  );
}

export function ReplyActions({
  channel,
  author,
  seq,
  wait,
  buttons,
  active,
  may,
  agents,
  onFill,
  onQuote,
  onSent,
  onSentDone,
}: {
  channel: string;
  author: string;
  seq?: number;
  wait?: WaitNote;
  buttons?: ReplyButton[];
  active: boolean;
  may: boolean;
  agents: AgentRow[];
  onFill?: (words: string) => void;
  onQuote?: () => void;
  onSent?: (sent: Sent) => void;
  onSentDone?: (sent: Sent) => void;
}) {
  const qc = useQueryClient();
  const me = useMe();
  const row = useListRow(channel);
  const [sentIdx, setSentIdx] = useState<number | null>(null);
  const [sendingIdx, setSendingIdx] = useState<number | null>(null);

  const targets = wait?.targets ?? [];
  const toAgents = targets.filter((x) => x.kind === "agent");
  const people = targets.filter((x) => x.kind !== "agent");
  // Handed to agents alone: nothing here for a person to press.
  const hasPersonTarget = targets.length === 0 || people.length > 0;
  const list = hasPersonTarget ? (buttons ?? []).filter((b) => b.type === "send") : [];
  // Working is shown only while it is the agent's latest word.
  if ((!wait || (wait.working && !active)) && !list.length) return null;

  const viewer = me.data?.id;
  const waitActive = !!wait && active && !!row?.needs && hasPersonTarget;
  // Who it waits on, faces and names as everyone sees them, the viewer's own too (kumo #473: its
  // face, not 你); none named, a need for the viewer: the viewer's.
  const shownPeople: WaitWho[] =
    people.length > 0
      ? people
      : waitActive && viewer && needForMe(row, viewer)
        ? [{ id: viewer, name: me.data?.name ?? "", avatar: me.data?.avatar, kind: "person" }]
        : [];

  // Read the current subscription at click time. A linked agent may have
  // no local session row, so address the button's author by full member ID.
  const post = async (text: string, input?: string) => {
    const members = await qc.ensureQueryData<ChannelMembers>({ queryKey: ["members", channel], queryFn: () => api.members(channel) });
    const mention = needsMention(members, author, text, viewer);
    const go = () =>
      seq !== undefined
        ? mention
          ? api.command(channel, author, text, input, seq)
          : api.send(channel, text, undefined, input, undefined, undefined, undefined, seq)
        : mention
          ? api.command(channel, author, text)
          : api.send(channel, text);
    return row?.needs ? optimisticClearNeed(channel, go) : go();
  };

  const sendReply = async (idx: number, b: ReplyButton) => {
    if (!may || !active || sendingIdx !== null || sentIdx !== null) return;
    const text = replyText(b);
    if (!text) return;
    if (onSent) {
      const cached = qc.getQueryData<ChannelMembers>(["members", channel]);
      const mention = needsMention(cached, author, text, viewer);
      const sent: Sent = {
        key: uuid(),
        made: Date.now(),
        text: mention ? `${atWords(author)} ${text}` : text,
        ...(mention ? { content: `<at id="${escapeSatori(author)}"/> ${escapeSatori(text)}` } : {}),
        files: [],
        from: 0,
        input: uuid(),
        ...(seq !== undefined ? { choice: seq } : {}),
      };
      setSentIdx(idx);
      onSent(sent);
      try {
        const ms = cached ?? (await qc.ensureQueryData<ChannelMembers>({ queryKey: ["members", channel], queryFn: () => api.members(channel) }));
        const needAt = cached ? mention : needsMention(ms, author, text, viewer);
        if (needAt && !mention) {
          sent.text = `${atWords(author)} ${text}`;
          sent.content = `<at id="${escapeSatori(author)}"/> ${escapeSatori(text)}`;
        }
        const go = () =>
          needAt
            ? api.command(channel, author, text, sent.input, seq)
            : api.send(channel, text, undefined, sent.input, undefined, undefined, undefined, seq);
        const r = await (row?.needs ? optimisticClearNeed(channel, go) : go());
        sent.input = r.input || sent.input;
        sent.queued = r.queued;
        sent.seq = r.seq;
      } catch (e) {
        setSentIdx(null);
        sent.failed = errText(e);
      }
      onSentDone?.(sent);
      return;
    }
    setSendingIdx(idx);
    try {
      await post(text);
      setSentIdx(idx);
    } catch (e) {
      toast(t("err.action"), { error: true, description: errText(e) });
    } finally {
      setSendingIdx(null);
    }
  };

  return (
    <div data-reply-actions="" className="mt-2.5 flex flex-col gap-0.5">
      {list.map((b, i) => {
        const busy = sendingIdx === i;
        const picked = sentIdx === i;
        const enabled = may && active && sentIdx === null && sendingIdx === null;
        const preview = b.text && b.text !== b.label ? b.text : undefined;
        const btn = (
          <button
            type="button"
            disabled={!enabled}
            onClick={() => void sendReply(i, b)}
            className={cn(
              "relative inline-flex min-w-0 items-start gap-1.5 rounded-l-sm px-1.5 py-[3px] last:rounded-r-sm text-left text-sm leading-[1.55] transition-[color,opacity] duration-(--dur-1) outline-none focus-visible:ring-2 focus-visible:ring-ink/25",
              enabled
                ? "cursor-pointer text-ink pointer-coarse:before:absolute pointer-coarse:before:inset-x-0 pointer-coarse:before:-inset-y-px"
                : picked
                  ? "cursor-default text-ink-2"
                  : "cursor-default text-ink-3 opacity-45",
            )}
          >
            <span className="mt-[2.5px] grid size-4 shrink-0 place-items-center">
              {busy ? (
                <LoaderCircle size={13} className="animate-spin text-ink-3" aria-hidden />
              ) : picked ? (
                <ChoiceMark small />
              ) : (
                <CornerDownRight
                  size={13}
                  className={cn(
                    "text-ink-4 transition-[color,translate] duration-(--dur-1)",
                    enabled && "group-hover/cb:translate-x-[1.5px] group-hover/cb:text-ink-2",
                  )}
                  aria-hidden
                />
              )}
            </span>
            <span className="min-w-0 break-words">{b.label}</span>
          </button>
        );
        return (
          <div
            key={`send-${i}-${b.label}`}
            {...focusIn}
            className={cn(
              "group/cb -mx-1.5 flex w-fit max-w-full rounded-md transition-colors duration-(--dur-1)",
              enabled && "hover:g-picked",
            )}
          >
            {preview ? <Tip label={preview}>{btn}</Tip> : btn}
            {enabled && onFill && (
              <Tip label={t("reply.edit")}>
                <button
                  type="button"
                  data-reply-edit=""
                  aria-label={t("reply.edit")}
                  onClick={() => {
                    const text = replyText(b);
                    if (!text) return;
                    // Keep focus in the tap that opens the keyboard. The channel already has its members.
                    const members = qc.getQueryData<ChannelMembers>(["members", channel]);
                    const mention = needsMention(members, author, text, viewer);
                    onQuote?.();
                    onFill(mention ? `${atWords(author)} ${text}` : text);
                  }}
                  className="g-press inline-flex w-6 shrink-0 items-start justify-center rounded-r-sm pt-[7px] text-ink-3 opacity-0 transition-[opacity,background-color,color] duration-(--dur-1) outline-none group-hover/cb:opacity-100 group-data-in/cb:opacity-100 hover:g-picked hover:text-ink focus-visible:opacity-100 focus-visible:ring-2 focus-visible:ring-ink/25 pointer-coarse:opacity-100"
                >
                  <Pencil size={12} aria-hidden />
                </button>
              </Tip>
            )}
          </div>
        );
      })}

      {wait?.working && active && (
        <div
          data-working-footer=""
          className={cn("flex min-w-0 items-center gap-1.5 text-xs text-ink-3", list.length ? "py-[3px] leading-[1.55]" : "leading-snug")}
        >
          <CornerDownRight size={12} className={cn("shrink-0 text-ink-4", list.length > 0 && "size-[15px] p-[1.5px]")} aria-hidden />
          <span className="min-w-0 truncate">{t("reply.working")}</span>
        </div>
      )}

      {wait && !wait.working && hasPersonTarget && (
        <div
          data-wait-footer=""
          className="group/wait flex min-w-0 items-center gap-1.5 py-[3px] text-xs leading-[1.55] text-ink-3"
        >
          {shownPeople.length > 0 ? (
            <span className="inline-flex min-w-0 shrink-0 items-center gap-1">
              {shownPeople.slice(0, 3).map((wt, i) => (
                <span key={`${wt.id ?? wt.name}-${i}`} className="inline-flex min-w-0 items-center gap-1">
                  {i > 0 && <span className="text-ink-4">、</span>}
                  <WaitTargetTag target={wt} agents={agents} />
                </span>
              ))}
            </span>
          ) : (
            <span className="size-[15px] shrink-0" aria-hidden />
          )}
          <span className="min-w-0 truncate">{wait.text}</span>
          {waitActive && may && (
            <Tip label={t("menu.markDone")}>
              <button
                type="button"
                data-need-done=""
                aria-label={t("menu.markDone")}
                onClick={() =>
                  void clearChannelNeed(channel).catch((err) =>
                    toast(t("err.action"), { error: true, description: errText(err) }),
                  )
                }
                className="g-press -my-0.5 ml-0.5 inline-flex shrink-0 items-center gap-0.5 rounded px-1.5 py-0.5 text-[11px] text-ink-3 opacity-0 transition-[opacity,background-color,color] duration-(--dur-1) outline-none group-hover/wait:opacity-100 hover:g-picked hover:text-ink focus-visible:opacity-100 focus-visible:ring-2 focus-visible:ring-ink/25 pointer-coarse:opacity-100"
              >
                <Check size={10} strokeWidth={2.5} aria-hidden />
                <span>{t("reply.done")}</span>
              </button>
            </Tip>
          )}
        </div>
      )}
      {toAgents.map((wt, i) => {
        const asleep = wt.woken === false;
        return (
          <div
            key={`${wt.id ?? wt.name}-${i}`}
            data-to-agent=""
            data-asleep={asleep || undefined}
            className={cn("flex min-w-0 items-center gap-1.5 py-[3px] text-xs leading-[1.55]", asleep ? "text-ink-4" : "text-ink-3")}
          >
            <span className="grid size-[15px] shrink-0 place-items-center">
              <ArrowRight size={12} className="text-ink-4" aria-hidden />
            </span>
            <WaitTargetTag target={wt} agents={agents} asleep={asleep} />
            {asleep && <span className="shrink-0">{t("reply.notWoken")}</span>}
          </div>
        );
      })}
    </div>
  );
}
