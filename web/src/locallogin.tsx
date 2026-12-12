// This machine's own page, logged in as no one (docs/node.md "本机"; kumo, 2026-12-07: no owner):
// it speaks nowhere till it is someone. Who: one of the logins here, pressed, or a new one by its
// name; the page then is that login's (本机登录, a device's login of theirs, its cookie set).
import { useState } from "react";
import { api } from "./api/client";
import { ofWeb } from "./apps";
import { useApps } from "./data";
import { t, useLang } from "./i18n";
import { errText, toast } from "./toast";
import { Avatar, cn, IrMark } from "./ui";

export function LocalLogin() {
  useLang();
  const apps = useApps().data;
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const go = async (as: { login?: string; name?: string }) => {
    if (busy) return;
    setBusy(true);
    try {
      await api.localLogin(as);
      location.reload();
    } catch (e) {
      toast(t("local.failed"), { error: true, description: errText(e) });
      setBusy(false);
    }
  };
  // Whole as it is drawn: nothing till the logins are here (kept from before, or asked at once).
  if (!apps) return null;
  const logins = apps.logins.filter((l) => ofWeb(l) && l.approvedAt);
  const typed = name.trim();
  return (
    <div className="g-fade flex min-h-dvh items-center justify-center bg-paper p-6">
      <div className="flex w-full max-w-xs flex-col gap-4">
        <div className="flex items-center gap-2 text-ink">
          <IrMark size={22} />
          <span className="text-base font-medium">{t("local.title")}</span>
        </div>
        {logins.length > 0 && (
          <div className="flex flex-col gap-1">
            {logins.map((l) => (
              <button key={l.id} type="button" disabled={busy} onClick={() => void go({ login: l.id })} className="g-press flex h-10 items-center gap-2.5 rounded-md px-2 text-left text-sm text-ink hover:g-picked">
                <Avatar src={l.avatar} name={l.name} size={24} />
                <span className="min-w-0 flex-1 truncate">{l.name}</span>
                {!l.bash && !l.admin && <span className="text-xs text-ink-3">{t("guest.tag")}</span>}
              </button>
            ))}
          </div>
        )}
        <form
          className="flex items-center gap-2"
          onSubmit={(e) => {
            e.preventDefault();
            if (typed) void go({ name: typed });
          }}
        >
          <input value={name} placeholder={t("local.name")} aria-label={t("local.name")} autoFocus={logins.length === 0} onChange={(e) => setName(e.target.value)} className="no-ring h-9 min-w-0 flex-1 rounded-md g-field px-2.5 text-sm select-text" />
          <button type="submit" disabled={!typed || busy} className={cn("g-press h-9 shrink-0 rounded-md px-3 text-sm", typed ? "bg-ink font-medium text-on-ink" : "text-ink-3")}>
            {t("local.enter")}
          </button>
        </form>
      </div>
    </div>
  );
}
