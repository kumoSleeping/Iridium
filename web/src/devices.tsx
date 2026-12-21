// A login's devices (设备登录), on its identity page (manage.tsx LoginDetail): docs/web.md "设备".
// Each device a row as the sidebar's: what it is (with an App mark for the desktop app), how it
// came, when, where, and days remaining; 续签 (admin) resets expiry directly to 180 days; 锁定
// ends it at once. 签发链接 logs in one more: the login itself (a guest too), or one not a guest
// for another.
import { useQueryClient } from "@tanstack/react-query";
import { Check, Link2, RotateCw, Trash2 } from "lucide-react";
import { useState } from "react";
import { api } from "./api/client";
import { useQuery } from "./api/query";
import type { DeviceLogin, Login } from "./api/types.gen";
import { clock, DEVICE_MARKS, revoke } from "./apps";
import { manages, useMe } from "./data";
import { t, useLang } from "./i18n";
import { showSecret, useSecret } from "./secrets";
import { errText, toast } from "./toast";
import { ago, cn, CopyKey, IconKey, IrMark, SureKey } from "./ui";
import { AddItemRow, Disc, ItemRow } from "./itemrow";

/** A login's devices, asked for ahead by whatever shows their count (its identity page). */
export const devicesQ = (id: string) => ({ queryKey: ["devices", id], queryFn: () => api.devices(id) });

const day = (ms: number) => {
  const d = new Date(ms);
  return `${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
};

const region = (code: string, lang: string) => {
  try {
    return new Intl.DisplayNames([lang === "zh" ? "zh-CN" : "en"], { type: "region" }).of(code) ?? code;
  } catch {
    return code;
  }
};

const VIA_KEY = {
  issue: "devices.via.issue",
  device: "devices.via.device",
  passkey: "devices.via.passkey",
  cli: "devices.via.cli",
  local: "devices.via.local",
} as const;

function viaLabel(via?: string) {
  return t((via && via in VIA_KEY ? VIA_KEY[via as keyof typeof VIA_KEY] : "devices.via.old") as "devices.via.issue");
}

function useChanged(id: string) {
  const qc = useQueryClient();
  return () => {
    void qc.invalidateQueries({ queryKey: ["devices", id] });
    void qc.invalidateQueries({ queryKey: ["apps"] });
  };
}

/** The devices' line's value: how many are logged in now. */
export function DevicesCount({ login }: { login: Login }) {
  const d = useQuery(devicesQ(login.id)).data;
  const n = d?.devices.filter((x) => !x.expired).length ?? login.sessions ?? 0;
  return <>{t("devices.count", { n })}</>;
}

/** Its devices, newest first; the links issued for it not used yet; 签发链接 (mayIssue). */
export function DevicesFold({ login }: { login: Login }) {
  useLang();
  const me = useMe().data;
  const full = manages(me);
  const canRenew = full && (!login.master || login.id === me?.login || !!me?.local);
  const q = useQuery(devicesQ(login.id));
  const changed = useChanged(login.id);
  const qc = useQueryClient();
  const at = `devices:${login.id}`;
  const issues = mayIssue(login.id === me?.login, full, q.data?.devices);
  // The link just issued, kept in this page alone (the server keeps none): its row's copy key.
  const secret = useSecret();
  const just = secret && "invite" in secret && secret.at === at ? secret.invite : null;
  const issue = async () => {
    try {
      showSecret({ invite: await api.issue(login.id), passkey: true, at });
      changed();
    } catch (e) {
      toast(t("devices.issue"), { error: true, description: errText(e) });
    }
  };
  return (
    <div className="flex flex-col">
      {q.isError && <p className="m-0 text-sm text-ink-3">{errText(q.error)}</p>}
      {q.data?.devices.map((d) => <DeviceRow key={d.id} login={login.id} d={d} canRenew={canRenew} changed={changed} />)}
      {q.data?.links.map((l) => (
        <ItemRow
          key={l.id}
          id={`link:${l.id}`}
          face={<Disc faint><Link2 size={18} /></Disc>}
          name={<span className="truncate text-ink-2">{t("devices.waiting")}</span>}
          line={t("term.until", { time: clock(l.expiresAt) })}
          end={
            // An issued link is a row of the list, its copy key at the right while this page has
            // it, not a card over the list (kumo, 2026-12-02).
            <span className="flex items-center gap-0.5">
              {just?.id === l.id && <CopyKey text={just.url} />}
              <SureKey label={t("term.revoke")} sure={t("term.revokeSure")} run={() => void revoke(qc, l.id, "").then(changed)}>
                <Trash2 size={14} />
              </SureKey>
            </span>
          }
        />
      ))}
      {/* No 添加设备 here (kumo, 2026-12-07): a new device comes in by a link issued here or a
          passkey; one that shows a code says where to type it (/_ir/app). */}
      {issues && <AddItemRow id={`issue:${login.id}`} label={t("devices.issue")} onClick={() => void issue()} />}
    </div>
  );
}

/** 签发链接 is offered: for its own login (a guest too; kumo, 2026-12-07) from this device when it
 *  may let others in (not one let in by 添加设备 or the terminal, nor the app's from before: the
 *  server says added_device); for another login, to one that manages. */
export function mayIssue(mine: boolean, full: boolean, devices?: DeviceLogin[]) {
  if (!mine) return full;
  const cur = devices?.find((d) => d.current);
  return !!cur && cur.via !== "device" && cur.via !== "cli" && !(!cur.via && cur.app);
}

function DeviceRow({ login, d, canRenew, changed }: { login: string; d: DeviceLogin; canRenew: boolean; changed: () => void }) {
  const lang = useLang();
  const [renewing, setRenewing] = useState(false);
  const Mark = DEVICE_MARKS[d.device ?? "computer"] ?? DEVICE_MARKS.computer;
  const lock = async () => {
    try {
      await api.lockDevice(login, d.id);
      toast(t("devices.locked"));
      changed();
    } catch (e) {
      toast(t("devices.lock"), { error: true, description: errText(e) });
    }
  };
  const renew = async () => {
    setRenewing(true);
    try {
      await api.renewDevice(login, d.id);
      toast(t("devices.renewed"));
      changed();
    } catch (e) {
      toast(t("devices.renew"), { error: true, description: errText(e) });
    } finally {
      setRenewing(false);
    }
  };
  const unbound = !d.bound && !d.legacy && d.via !== "local";
  const left = Math.max(0, Math.ceil((d.expiresAt - Date.now()) / 86_400_000));
  const full180 = !d.expired && !unbound && left >= 180;
  const meta = [viaLabel(d.via), day(d.createdAt), ago(d.lastSeenAt), d.place ? region(d.place, lang) : ""].filter(Boolean).join("  ");
  const state = d.expired ? (
    <span className="font-medium text-err">{t("devices.expired")}</span>
  ) : unbound ? (
    <span>{t("devices.unbound")}</span>
  ) : (
    <span className={cn(left <= 14 && "font-medium text-need")}>{t("devices.left", { n: left })}</span>
  );
  return (
    <ItemRow
      id={d.id}
      faded={d.expired}
      face={
        <span className="relative grid">
          <Disc><Mark size={18} /></Disc>
          {d.app && (
            <IrMark
              size={15}
              className="absolute -right-0.5 -bottom-0.5 rounded-[4.5px] text-ink shadow-[0_0_0_1.5px_var(--paper)]"
            />
          )}
        </span>
      }
      name={
        <>
          <span className="truncate">{d.platform || t("devices.unknown")}</span>
          {d.app && (
            <span className="inline-flex h-4.5 shrink-0 items-center rounded-full bg-fill px-1.5 text-[10.5px] font-semibold tracking-[0.02em] text-ink-2 shadow-[inset_0_0_0_1px_var(--edge)]">
              {t("devices.app")}
            </span>
          )}
          {d.current && <span className="shrink-0 text-xs text-ink-3">{t("term.this")}</span>}
        </>
      }
      line={
        <>
          <span>{meta}</span>
          {state}
        </>
      }
      end={
        <span className="flex items-center gap-0.5">
          {canRenew && !unbound ? (
            full180 ? (
              <IconKey label={t("devices.renewFull")} disabled className="text-run/70">
                <Check size={14} />
              </IconKey>
            ) : (
              <IconKey label={t(d.expired ? "devices.renewExpired" : "devices.renew")} disabled={renewing} onClick={() => void renew()}>
                <RotateCw size={14} className={renewing ? "animate-spin" : undefined} />
              </IconKey>
            )
          ) : null}
          {/* 删除: its login ends now, its row goes (kumo, 2026-12-02: a lock read as not deleting). */}
          <SureKey label={t("devices.lock")} sure={t("devices.lockSure")} run={() => void lock()}>
            <Trash2 size={14} />
          </SureKey>
        </span>
      }
    />
  );
}
