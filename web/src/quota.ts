// A quota window's names: its key, for hiding it in the settings (agent, account, window), and its
// name in the page's language.
import { useQueryClient } from "@tanstack/react-query";
import { useSyncExternalStore } from "react";
import { useQuery } from "./api/query";
import { sessionQuotaQ } from "./chats";
import { api, queryClient } from "./api/client";
import type { Agent, AgentInfo, AgentQuota, Quota, QuotaWindow } from "./api/types.gen";
import { useAgents, useHostAccess } from "./data";
import { t } from "./i18n";
import type { Key } from "./i18n/zh";
import { farNode } from "./node";
import { agentName, AGENTS } from "./ui";
import type { UsageScope } from "./usagevia";

/** Each agent's account (GET /v1/internal/quota), asked again each minute while shown, not carried
 *  (kumo, 2026-11-24); one that fails keeps the last, and its read time says how old. */
export const quotaQ = { queryKey: ["quota"], queryFn: () => api.quota(), staleTime: 30_000, refetchInterval: 60_000 } as const;
export const usageQuotaQ = (scope: UsageScope) => {
  const offset = -new Date().getTimezoneOffset() * 60 || 0;
  return { ...quotaQ, queryKey: scope === "used" ? ["quota", "used", offset] : quotaQ.queryKey, queryFn: () => api.quota(scope, offset) };
};
export const useUsageQuota = (scope: UsageScope) => {
  const full = useHostAccess();
  const q = useQuery({ ...usageQuotaQ(scope), enabled: full }).data;
  return full ? q : undefined;
};
const quotaAt = (session?: string, model?: string) => (session ? sessionQuotaQ(session, model) : quotaQ);

/** Read a session's account independently of this node's accounts.
 *  Keep both behind the same permission check, including cached data. */
export const useQuota = (session?: string, model?: string, enabled = true): Quota | undefined => {
  const full = useHostAccess();
  const q = useQuery<AgentQuota | Quota | null, Error, Quota>({
    ...(quotaAt(session, model) as { queryKey: readonly string[]; queryFn: () => Promise<AgentQuota | Quota | null>; select?: (q: AgentQuota | Quota | null) => Quota; staleTime: number }),
    enabled: full && enabled,
    refetchInterval: quotaQ.refetchInterval,
  }).data;
  return full && enabled ? q : undefined;
};

/** Sessions on the same execution node sharing an (agent, provider, account) tuple share one
 *  refresh within REFRESH_EVERY so hovering several avatars does not fan out parallel CLI probes. */
function accountReadKey(agent: Agent, session?: string, client = queryClient, model?: string): string {
  if (!session) return agent;
  const cached = client.getQueryData<AgentQuota | null>(sessionQuotaQ(session).queryKey);
  const node = cached?.node || farNode(session) || "";
  const scoped = agent === "pi" || agent === "dsh" || agent === "opencode" || !!cached?.provider;
  const provider = cached?.provider ?? (scoped && model?.includes("/") ? model.slice(0, model.indexOf("/")) : "");
  const account = cached?.account ?? "";
  return `acct:${node}\u0000${agent}\u0000${provider}\u0000${account}`;
}
const reads = new Map<string, { at: number; out: boolean; slow: boolean }>();
const readSubs = new Set<() => void>();
const told = () => readSubs.forEach((f) => f());
/** A read asked for again within this is not asked: the server's own limit too (docs/api.md). */
export const REFRESH_EVERY = 60_000;
/** Out longer than this, a read says so (a quick one shows nothing). */
const SLOW = 400;

/** Pointing at, pressing and opening the bars share one refresh for the
 *  selected account. Keep the last read on failure. */
export function refreshQuota(agent: Agent, session?: string, client = queryClient, model?: string) {
  const key = accountReadKey(agent, session, client, model);
  const now = Date.now();
  for (const [k, r] of reads) if (!r.out && now - r.at >= REFRESH_EVERY) reads.delete(k);
  if (reads.has(key)) return;
  const at = { at: now, out: true, slow: false };
  reads.set(key, at);
  told();
  const slow = setTimeout(() => at.out && ((at.slow = true), told()), SLOW);
  const { queryKey } = quotaAt(session, model);
  const request = session ? api.sessionQuota(session, true) : api.quotaRefresh(agent);
  void request
    .then(async (q) => {
      // Supersede only a read of the same account, never all session queries.
      await client.cancelQueries({ queryKey, exact: true });
      client.setQueryData(queryKey, q);
      if (session && q && "agent" in q) {
        const node = q.node || farNode(session) || "";
        const acct = quotaAccountKey(q);
        reads.set(`acct:${node}\u0000${q.agent}\u0000${q.provider ?? ""}\u0000${q.account ?? ""}`, at);
        for (const entry of client.getQueryCache().findAll({ queryKey: ["quota", "session"] })) {
          const sid = entry.queryKey[2];
          if (typeof sid !== "string" || sid === session || (farNode(sid) || "") !== node) continue;
          const prev = entry.state.data as AgentQuota | null | undefined;
          if (prev && quotaAccountKey(prev) === acct) client.setQueryData(entry.queryKey, q);
        }
      }
      if (!session) void client.invalidateQueries({ queryKey: ["quota", "used"] });
    })
    .catch(() => {})
    .finally(() => {
      clearTimeout(slow);
      at.out = at.slow = false;
      told();
    });
}

/** Whether agent's quota is being read for a while now (refreshQuota): its read time says 读取中
 *  meanwhile. */
export function useReading(agent: Agent, session?: string, model?: string): boolean {
  const client = useQueryClient();
  return useSyncExternalStore(
    (f) => (readSubs.add(f), () => readSubs.delete(f)),
    () => !!reads.get(accountReadKey(agent, session, client, model))?.slow,
  );
}

/** The agents whose quota may be read: those Iridium's computer has (its ExecAgents) that report
 *  a quota (AgentInfo.quota), and any read before (dsh's balance). */
export function quotaAgents(has: readonly { agent: string }[], infos: readonly AgentInfo[] | undefined, q: Quota | undefined): Agent[] {
  const on = has.map((x) => x.agent as Agent);
  const read = quotaRead(q).map((x) => x.agent);
  return AGENTS.filter((a) => read.includes(a) || (on.includes(a) && !!infos?.find((i) => i.agent === a)?.quota));
}

/** Iridium's quota read again (refreshQuota, each agent of quotaAgents): the usage window opened
 *  on everyone's here (usage.tsx). A guest's: nothing. */
export function useRefreshQuota(has: readonly { agent: string }[] | undefined) {
  const full = useHostAccess();
  const infos = useAgents().data ?? undefined;
  const q = useQuota();
  return () => full && quotaAgents(has ?? [], infos, q).forEach((a) => refreshQuota(a));
}

/** Forgets what was asked (tests). */
export const forgetRefreshes = () => reads.clear();

/** A cached response can cross a reset while the next read is pending. Apply
 *  the same reset as SettleQuota without changing the query cache. */
export function currentWindows(q: AgentQuota, now = Date.now()): QuotaWindow[] {
  const windows = q.windows ?? [];
  if (!windows.some((w) => w.resetsAt && w.resetsAt <= now)) return windows;
  return windows.flatMap((w) => {
    if (!w.resetsAt || w.resetsAt > now) return [w];
    return q.planType || q.plan || q.provider === "opencode-go" ? [{ ...w, percent: 0 }] : [];
  });
}

/** The accounts read with something to show, in the agents' order (AGENTS), the newest read of
 *  one agent's accounts first. */
export const quotaRead = (q: Quota | undefined): AgentQuota[] =>
  (q?.agents ?? [])
    .map((a) => ({ ...a, windows: currentWindows(a) }))
    .filter((a) => a.windows.length > 0 || (a.balance?.length ?? 0) > 0)
    .sort((a, b) => AGENTS.indexOf(a.agent) - AGENTS.indexOf(b.agent) || b.at - a.at);

/** Quota rows are separate for every provider on the same login. */
export const quotaAccountKey = (q: Pick<AgentQuota, "agent" | "provider" | "account">) => [q.agent, q.provider ?? "", q.account ?? ""].join(":");
export const quotaKey = (q: Pick<AgentQuota, "agent" | "provider" | "account">, w: QuotaWindow) => [quotaAccountKey(q), w.group, w.model ?? ""].join(":");

/** Selects the account quota for agent + model, mirroring Go Manager.QuotaFor: for provider-scoped
 *  agents (pi, dsh, opencode — or whenever entries carry a provider), only matches when the model's
 *  "provider/" prefix equals q.provider (so dsh official balance only appears for
 *  deepseek-official/*, and plugin quotas match their exact provider). */
export function quotaFor(list: readonly AgentQuota[], agent: Agent, using: readonly (string | undefined)[]): AgentQuota | undefined {
  const candidates = list.filter((a) => a.agent === agent);
  if (!candidates.length) return undefined;
  const scoped = agent === "pi" || agent === "dsh" || agent === "opencode" || candidates.some((a) => !!a.provider);
  if (!scoped) return candidates.find((a) => !a.provider);
  const model = using.find((u) => !!u && u.includes("/"));
  if (!model) return undefined;
  const provider = model.slice(0, model.indexOf("/"));
  return provider ? candidates.find((a) => a.provider === provider) : undefined;
}

const bare = (s: string) => s.toLowerCase().replace(/[^a-z0-9]/g, "");
const VARIANT_TAIL = /^(spark|mini|nano|lite|flash|fast)/;

function windowPartMatchesBare(m: string, b: string): boolean {
  if (!m || !b) return false;
  if (m === "gemini" && b.includes("orchestrator")) return true;
  const idx = b.indexOf(m);
  if (idx < 0) return false;
  if (/\d/.test(m) && VARIANT_TAIL.test(b.slice(idx + m.length))) return false;
  return true;
}

/** Shared model-to-window matcher for both session bars (windowFor) and usage attribution
 *  (usagequota.tsx): matches Antigravity's Orchestrator models to its Gemini bucket and prevents
 *  a shorter prefix window (e.g. GPT-5.3-Codex) from claiming a more specific sibling SKU window
 *  (e.g. GPT-5.3-Codex-Spark). */
export function modelMatchesWindow(w: Pick<QuotaWindow, "model">, candidate: string, all?: readonly Pick<QuotaWindow, "model">[]): boolean {
  if (!w.model) return true;
  const b = bare(candidate);
  if (!b) return false;
  return w.model.split(" · ").some((name) => {
    const m = bare(name);
    if (!windowPartMatchesBare(m, b)) return false;
    if (!all?.length) return true;
    return !all.some((other) => {
      if (other === w || !other.model || other.model === w.model) return false;
      return other.model.split(" · ").some((oname) => {
        const om = bare(oname);
        return om.length > m.length && om.includes(m) && windowPartMatchesBare(om, b);
      });
    });
  });
}

/** Whether window w is this session's: one of all its models (no model), Claude's Fable window
 *  (always, the user, 2026-11-15), or of the models it uses (one of a window shared by several,
 *  Antigravity's "Claude · GPT-OSS", the user, 2026-11-16). using: what the
 *  session names the model it uses (its id, its pick, its name in the menu); none known, no
 *  model's window. Matched loosely, the model's name holding the window's: "Fable" is
 *  claude-fable-5-1's, "GPT-5.3-Codex-Spark" gpt-5.3-codex-spark's (not gpt-5.3-codex's). */
export function windowFor(w: QuotaWindow, using: (string | undefined)[], all?: readonly QuotaWindow[]): boolean {
  if (!w.model) return true;
  if (bare(w.model) === "fable") return true;
  return using.some((u) => !!u && modelMatchesWindow(w, u, all));
}

/** Spans for token attribution are in hours or one billing month. */
export const QUOTA_GROUPS: Record<string, { label: Key; span?: number | "month" }> = {
  session: { label: "quota.session", span: 5 },
  daily: { label: "quota.daily", span: 24 },
  weekly: { label: "quota.weekly", span: 7 * 24 },
  monthly: { label: "quota.monthly", span: "month" },
  vibe: { label: "quota.vibe" },
  api: { label: "quota.api" },
};

export const providerName = (id?: string) => id === "opencode-go" ? "OpenCode Go" : id;

/** A window's name: the agent's, its span, the models it is for ("Claude 7 天 Fable"); Antigravity's
 *  windows are its models' families' own, by them and the span ("Gemini 5 小时", the user, 2026-11-16). */
export function windowName(agent: Agent, w: QuotaWindow, provider?: string): string {
  const label = QUOTA_GROUPS[w.group]?.label;
  const base = label ? t(label) : w.group;
  if (agent === "agy" && w.model) return `${w.model} ${base}`;
  return `${providerName(provider) || agentName(agent)} ${base}${w.model ? ` ${w.model}` : ""}`;
}

/** Short window tag for a compact single-line quota strip ("5h", "7d", "Fable", or "Gemini 5h"
 *  when two windows share the same model family). */
export function shortWindowTag(w: QuotaWindow, all?: readonly QuotaWindow[]): string {
  const span = w.group === "session" ? "5h" : w.group === "daily" ? "1d" : w.group === "weekly" ? "7d" : w.group === "monthly" ? "30d" : w.group;
  if (!w.model) return span;
  const name = w.model.split(" · ")[0]!;
  const shared = all?.some((o) => o !== w && o.model === w.model);
  return shared ? `${name} ${span}` : name;
}

/** An agent's plan as its quota read says it (Claude, Antigravity), in a word: Max, Pro; none known, "". */
export const planName = (q?: { plan?: string; planType?: string }) => {
  const p = (q?.planType || q?.plan || "").trim();
  return p ? p.charAt(0).toUpperCase() + p.slice(1) : "";
};
