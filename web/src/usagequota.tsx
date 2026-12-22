// The usage window's 额度 (kumo, 2026-12-08; docs/前端设计规范.md "用量里的额度"): under the 模型
// table, each agent's quota windows, one slim bar each (its logo and name, the percent used), the
// used part split by who used it: the 来源 list's sources in their colours. A window's span (5 小时:
// the last five hours, 7 天: the last seven days; from its reset time back when it has one) is
// read in the usage: that agent's tokens (of the window's models, for one of some models) by
// source, the percent split in those shares; 来源不明 as the list has it. What the list has no
// colour for is 其他. Pure attribution (shares) for tests; the rows for the page (usage.tsx).
import type { Agent, AgentQuota, QuotaWindow, Usage, UsageRow } from "./api/types.gen";
import { t, useLang } from "./i18n";
import { creditsValue, money, windowNote } from "./chat/meters";
import { modelMatchesWindow, providerName, QUOTA_GROUPS, quotaAccountKey, quotaKey, windowName } from "./quota";
import { agentName, AGENTS, cn, Logo, PeerFace, ServerFace, Tip } from "./ui";

/** The 其他 part's key: turns no source is known for. */
export const OTHER = "\u0002other";

const HOUR = 3_600_000;

/** When a window's span began: its reset time less its length, else now less it; a span of a
 *  group not known, none. */
export function spanStart(w: QuotaWindow, now = Date.now()): number | undefined {
  const span = QUOTA_GROUPS[w.group]?.span;
  if (!span) return undefined;
  const end = w.resetsAt && w.resetsAt > now ? w.resetsAt : now;
  if (span !== "month") return end - span * HOUR;
  // Mirror quotaStart: the preceding billing date in UTC, clamped at month end.
  const start = new Date(end);
  const day = start.getUTCDate();
  start.setUTCDate(0);
  start.setUTCDate(Math.min(day, start.getUTCDate()));
  return start.getTime();
}

/** Node usage and its anonymous share both use the viewer's fixed UTC offset, including across a clock change. */
const bucketStart = (key: string, offset?: number) => {
  const stamp = key.includes("T") ? `${key}:00` : `${key}T00:00`;
  return offset === undefined ? Date.parse(stamp) : Date.parse(stamp + "Z") - offset;
};

/** Whether a row's model is the window's: a window of all models, or one whose model (any of
 *  "Claude · GPT", or Gemini including Orchestrator) matches the row's model without shorter-prefix
 *  collisions against more specific sibling windows. */
const ofModel = (w: QuotaWindow, model: string, provider?: string, all?: readonly QuotaWindow[]) => {
  if (provider) {
    if (!model.startsWith(provider + "/")) return false;
    model = model.slice(provider.length + 1);
  }
  return modelMatchesWindow(w, model, all);
};

const rowTokens = (r: UsageRow) => r.input + r.output + r.cacheRead + r.cacheWrite;
const weightedTokens = (r: UsageRow) => r.input + 4 * r.output + 0.1 * r.cacheRead + 1.25 * r.cacheWrite;

/** A window's used percent split by source: [source, percent] in the sources' order (order: the
 *  来源 list's), 其他 last; its parts add up to its percent. u: the hourly usage for a 5 小时 window,
 *  the daily for a week or month (each overlapping bucket counted whole). Weighted by costUsd when
 *  priced (falling back to cost-weighted tokens when unpriced) so cache-heavy turns do not swamp
 *  output-heavy turns. known: a source that has a name and colour; the rest are 其他. Nothing used
 *  in the span: all of it 其他. */
export function shares(agent: Agent, w: QuotaWindow, u: Usage | undefined, known: (id: string) => boolean, order: readonly string[], now = Date.now(), node?: string, provider?: string, allWindows?: readonly QuotaWindow[]): [string, number][] {
  const pct = Math.max(0, Math.min(100, w.percent));
  if (pct <= 0) return [];
  const start = spanStart(w, now);
  if (start === undefined || !u) return [[OTHER, pct]];
  // A bucket that began before the span but ends in it counts too: a day or hour is not split.
  const step = u.days[0]?.includes("T") ? HOUR : 24 * HOUR;
  const offset = node === undefined ? undefined : -new Date(now).getTimezoneOffset() * 60_000;
  const matched: UsageRow[] = [];
  let pricedCost = 0;
  let pricedRaw = 0;
  let pricedWeighted = 0;
  let totalRaw = 0;
  let totalWeighted = 0;
  for (const r of u.rows) {
    if (node !== undefined && (r.machine ?? "") !== node) continue;
    if (r.agent !== agent || !ofModel(w, r.model, provider, allWindows) || bucketStart(r.day, offset) + step <= start) continue;
    const raw = rowTokens(r);
    if (raw <= 0) continue;
    const wt = weightedTokens(r);
    matched.push(r);
    totalRaw += raw;
    totalWeighted += wt;
    if ((r.costUsd ?? 0) > 0) {
      pricedCost += r.costUsd!;
      pricedRaw += raw;
      pricedWeighted += wt;
    }
  }
  const priced = pricedCost > 0;
  const by = new Map<string, number>();
  const otherRaw = Math.max(0, w.otherTokens ?? 0);
  let all = 0;
  if (otherRaw > 0) {
    const otherWeight = priced
      ? otherRaw * (pricedRaw > 0 ? pricedCost / pricedRaw : 1)
      : totalRaw > 0
        ? otherRaw * (totalWeighted / totalRaw)
        : otherRaw;
    if (otherWeight > 0) {
      by.set(OTHER, otherWeight);
      all += otherWeight;
    }
  }
  for (const r of matched) {
    const n = priced
      ? (r.costUsd ?? 0) > 0
        ? r.costUsd!
        : weightedTokens(r) * (pricedWeighted > 0 ? pricedCost / pricedWeighted : 0)
      : weightedTokens(r);
    if (n <= 0) continue;
    const id = known(r.terminal) ? r.terminal : OTHER;
    by.set(id, (by.get(id) ?? 0) + n);
    all += n;
  }
  if (all <= 0) return [[OTHER, pct]];
  const rank = (id: string) => (id === OTHER ? Infinity : order.indexOf(id) < 0 ? order.length : order.indexOf(id));
  return [...by].sort((a, b) => rank(a[0]) - rank(b[0]) || b[1] - a[1]).map(([id, n]) => [id, (n / all) * pct]);
}

/** A row's tone at its end: the percent's text, amber from 80%, red from 95% (as the bars elsewhere). */
const toneText = (pct: number) => (pct >= 95 ? "text-err" : pct >= 80 ? "text-need" : "text-ink");

/** One window: its agent's logo and name, the percent used; under it the bar, its used part in
 *  its sources' colours, gliding as they change. */
function ShareRow({ agent, w, label, parts, color, name }: { agent: Agent; w: QuotaWindow; label: string; parts: [string, number][]; color: (id: string) => string; name: (id: string) => string }) {
  const pct = Math.max(0, Math.round(w.percent));
  // When it resets, as the bars' popover says it (otae, 2026-12-09).
  const note = windowNote(w, useLang());
  return (
    <li className="flex flex-col gap-1.5">
      <span className="flex h-4 min-w-0 items-center gap-2 text-xs">
        <Logo agent={agent} size={12} />
        <span className="min-w-0 flex-1 truncate text-ink-2" title={label}>
          {label}
        </span>
        {note && <span className="shrink-0 text-ink-4 tabular-nums">{note}</span>}
        <span className={cn("shrink-0 tabular-nums transition-colors duration-(--dur-2)", toneText(pct))}>{pct}%</span>
      </span>
      <span role="meter" aria-label={label} aria-valuenow={pct} aria-valuemin={0} aria-valuemax={100} className="flex h-1.5 w-full overflow-hidden rounded-full bg-fill">
        {/* Keep separators inside each share so their widths do not add to the total. */}
        {parts.map(([id, p]) => (
          <Tip key={id} label={`${name(id)} · ${Math.round(p)}%`}>
            <span className="block h-full shrink-0 not-first:[clip-path:inset(0_0_0_min(1px,25%))] transition-[width] duration-(--dur-4) ease-(--ease-out)" style={{ width: `${p}%`, background: color(id) }} />
          </Tip>
        ))}
      </span>
    </li>
  );
}

function BalanceRow({ agent, label, note, value }: { agent: Agent; label: string; note?: string; value: string }) {
  return (
    <li data-quota-balance="" className="flex flex-col gap-0.5">
      <span className="flex h-4 min-w-0 items-center gap-2 text-xs">
        <Logo agent={agent} size={12} />
        <span className="min-w-0 flex-1 truncate text-ink-2" title={label}>
          {label}
        </span>
        {note && <span className="shrink-0 text-ink-4 tabular-nums">{note}</span>}
        <span className="shrink-0 text-ink tabular-nums">{value}</span>
      </span>
    </li>
  );
}

type QuotaNodes = { order: readonly string[]; name: (id: string) => string; avatar: (id: string) => string | undefined };

const hasQuotaEntry = (q: AgentQuota) => q.windows.length > 0 || (q.balance?.length ?? 0) > 0 || (q.credits?.remaining ?? 0) > 0;

/** Quota windows and balances for the visible harnesses. The used scope groups them by execution
 *  node; hour, week and month carry the matching scope's login keys. */
export function UsageQuota({ qs, hour, week, month, hidden, order, color, name, nodes }: { qs: AgentQuota[]; hour: Usage | undefined; week: Usage | undefined; month?: Usage; hidden: ReadonlySet<Agent>; order: readonly string[]; color: (id: string) => string | undefined; name: (id: string) => string; nodes?: QuotaNodes }) {
  useLang();
  const shown = AGENTS.flatMap((a) => (hidden.has(a) ? [] : qs.filter((q) => q.agent === a && hasQuotaEntry(q))));
  if (!shown.length) return null;
  const known = (id: string) => !!color(id);
  const paint = (id: string) => (id === OTHER ? "var(--ink-4)" : (color(id) ?? "var(--ink-4)"));
  const named = (id: string) => (id === OTHER ? t("usage.other") : name(id));
  const groups = new Map<string, AgentQuota[]>();
  for (const q of shown) {
    const id = q.node ?? "";
    const group = groups.get(id) ?? [];
    group.push(q);
    groups.set(id, group);
  }
  const ids = [...groups.keys()];
  if (nodes) {
    const rank = new Map(nodes.order.map((id, i) => [id, i]));
    rank.set("", -1);
    ids.sort((a, b) => (rank.get(a) ?? rank.size) - (rank.get(b) ?? rank.size) || nodes.name(a).localeCompare(nodes.name(b)) || a.localeCompare(b));
  }
  const now = Date.now();
  const usageFor = (w: QuotaWindow) => {
    const span = QUOTA_GROUPS[w.group]?.span;
    if (span === "month") return month;
    return span && span <= 24 ? hour : week;
  };
  return (
    <section aria-label={t("quota.title")} className="g-fade flex flex-col gap-2">
      <span className="text-[length:calc(11px*var(--s))] leading-6 text-ink-4">{t("quota.title")}</span>
      {ids.map((id) => {
        const title = nodes && (ids.length > 1 || id !== "") ? nodes.name(id) : undefined;
        return (
          <div key={id} role={title ? "group" : undefined} aria-label={title} className="flex flex-col gap-2">
            {title && (
              <span className="flex min-w-0 items-center gap-1.5 text-xs text-ink-3">
                {id ? <PeerFace id={id} src={nodes?.avatar(id)} name={title} size={14} /> : <ServerFace size={14} />}
                <span className="truncate">{title}</span>
              </span>
            )}
            <ul className="m-0 flex list-none flex-col gap-3 p-0">
              {groups.get(id)!.flatMap((q) => {
                const head = providerName(q.provider) || agentName(q.agent);
                const acct = `${id}\u0000${quotaAccountKey(q)}`;
                return [
                  ...q.windows.map((w) => (
                    <ShareRow key={`${id}\u0000${quotaKey(q, w)}`} agent={q.agent} w={w} label={windowName(q.agent, w, q.provider)}
                      parts={shares(q.agent, w, usageFor(w), known, order, now, nodes ? id : undefined, q.provider, q.windows)}
                      color={paint} name={named} />
                  )),
                  ...(q.balance ?? []).map((b) => (
                    <BalanceRow
                      key={`${acct}\u0000bal:${b.currency}`}
                      agent={q.agent}
                      label={`${head} ${t("quota.balance")}`}
                      note={b.toppedUp > 0 && b.granted > 0 ? t("quota.balanceParts", { paid: money(b.currency, b.toppedUp), given: money(b.currency, b.granted) }) : undefined}
                      value={money(b.currency, b.total)}
                    />
                  )),
                  ...(q.credits && q.credits.remaining > 0 ? [
                    <BalanceRow
                      key={`${acct}\u0000credits`}
                      agent={q.agent}
                      label={`${head} ${t("quota.credits")}`}
                      value={creditsValue(q.credits)}
                    />,
                  ] : []),
                ];
              })}
            </ul>
          </div>
        );
      })}
    </section>
  );
}
