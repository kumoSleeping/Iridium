// 公网访问 (docs/public.md "网页"): a line of the settings, for one who manages this Iridium, read
// only (kumo, 2026-12-07: turning it on or off on the page was of little use and easy to press by
// mistake; ir public and the API do it). Off: 关. On: how it is had, whether it runs, and a key
// that copies the address (not written out). Being turned on: 开启中.

import { useMe } from "./data";
import { api } from "./api/client";
import { useQuery } from "./api/query";
import type { PublicState } from "./api/types.gen";
import { t } from "./i18n";
import { useCarried } from "./store";
import { cn, CopyKey } from "./ui";

/** The public address's state: carried ("public"), else asked once. */
export function usePublic(): PublicState | undefined {
  const admin = useMe().data?.admin;
  const carried = useCarried<PublicState>("public");
  const q = useQuery({ queryKey: ["public"], queryFn: api.publicState, staleTime: 60_000, enabled: !!admin && carried === undefined });
  return admin ? (carried ?? q.data ?? undefined) : undefined;
}

/** What 公网访问's line says at its right. */
export function PublicLine() {
  const st = usePublic();
  if (!st) return null;
  if (st.origin) {
    // A custom domain has no tunnel of Iridium's: up as long as Iridium is.
    const up = st.method !== "cloudflare" || !!st.tunnel;
    return (
      <>
        <span className="truncate">{t(st.method === "cloudflare" ? "public.cloudflare" : "public.url")}</span>
        <span className="flex shrink-0 items-center gap-1.5 text-ink-3">
          <span className={cn("size-1.5 rounded-full", up ? "bg-run" : "bg-ink-4")} />
          {t(up ? "public.running" : "public.stopped")}
        </span>
        <CopyKey text={st.origin} />
      </>
    );
  }
  const begun = !!st.flow?.running || !!st.flow?.steps.some((s) => s.state !== "wait");
  return <>{t(begun ? "public.starting" : "public.off")}</>;
}
