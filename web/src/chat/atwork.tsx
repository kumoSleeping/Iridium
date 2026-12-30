// A turn at work as it shows at the end of a session's own record (chat.tsx TranscriptView): the
// row of what is being written or run (Activity).
import type { Draft as Drafted, Thought } from "../chats";
import { cn } from "../ui";
import type { Tool } from "./fold";
import { Retrying, ToolDraft, Waiting } from "./live";
import { Running } from "./said";
import { Elapsed, Thinking, thoughtLine } from "./work";

/** The turn's row at the end of the conversation: the call being written, else the one running
 *  (the newest, how many more beside it), else what it thinks and how long it has, as a channel's
 *  work line says it (work.tsx Thinking), else the dots once it has gone quiet; one line high,
 *  even empty, while the turn lasts. */
/** under: in a turn's frame of its own, under the face and name (the turn's first). */
export function Activity({ calls, running, retry, thought, cwd, quiet, grew, under }: { calls: Drafted[]; running: Tool[]; retry?: string; thought?: Thought | null; cwd: string; quiet: boolean; grew: string; under?: boolean }) {
  const writing = calls.at(-1);
  const run = running.at(-1);
  return (
    <div className={cn("flex h-7 min-w-0 items-center pointer-coarse:h-9", under ? "-mt-1" : "-mt-3 pl-9.5 phone:pl-4")}>
      {/* One box for a call, written then running, under its id: it fades in once, not again
          as the call written begins to run. */}
      {retry ? <Retrying code={retry} /> : writing?.tool ? (
        <div key={writing.tool.id} className="g-fade flex min-w-0 flex-1 items-center gap-2">
          <div className="min-w-0 flex-1">
            <ToolDraft name={writing.tool.name} input={writing.text} whole={writing.whole} plain />
          </div>
        </div>
      ) : run ? (
        <div key={run.id ?? run.at} className="g-fade flex min-w-0 flex-1 items-center gap-2">
          <div className="min-w-0 flex-1">
            <Running tool={run} cwd={cwd} />
          </div>
          {running.length > 1 && <span className="shrink-0 text-xs text-ink-4 tabular-nums">+{running.length - 1}</span>}
        </div>
      ) : thought ? (
        <div className="flex min-w-0 flex-1 items-center text-sm text-ink-3">
          <Thinking since={thought.at} thought={thoughtLine(thought.text) || undefined} />
          <Elapsed key="think" since={thought.at} />
        </div>
      ) : (
        <Waiting on={quiet} quiet={grew} />
      )}
    </div>
  );
}
