// 管理's 凭据 (docs/api.md "凭据"): every credential by name — its Master's face, its
// note, when it was last used — never its value; pressed, its page, its roster (secret:<NAME>).
// 新建 stores a new one; a row's menu (a right click or a long press) deletes it. What agents' ir
// asked for of credentials waits on top.
import { useQueryClient, type QueryClient } from "@tanstack/react-query";
import { useQuery } from "./api/query";
import { Menu } from "@base-ui/react/menu";
import { LockKeyhole, Trash2 } from "lucide-react";
import { useRef, useState } from "react";
import { apiOf } from "./api/client";
import { useApi } from "./api/useapi";
import type { SecretInfo, SecretScope } from "./api/types.gen";
import { MainKey, SecondKey } from "./card";
import { ConfirmCard } from "./confirms";
import { secretsQ, useApps } from "./data";
import { AddItemRow, Disc, ItemRow } from "./itemrow";
import { rosterAhead } from "./machineroster";
import { ahead } from "./prefetch";
import { personPattern } from "./who";
import { t, useLang } from "./i18n";
import { MenuItems } from "./sidebar";
import { useConfirms } from "./store";
import { errText, toast } from "./toast";
import { ago, Avatar, cn, own, useLongPress, useMenuAt, usePointAnchor, MenuPortal } from "./ui";

const NAME = /^[A-Z][A-Z0-9_]{0,63}$/;
const BOX = "h-9 w-full min-w-0 rounded-md g-field px-2.5 text-sm outline-none placeholder:text-ink-3 pointer-coarse:h-11";

/** The credentials, the settings' 凭据 (manage.tsx): what waits on top, then each by name (pressed,
 *  its page: open), a new one at their foot. */
export function SecretsPane({ open }: { open: (name: string) => void }) {
  useLang();
  const [adding, setAdding] = useState(false);
  const q = useQuery(secretsQ);
  const confirms = useConfirms().filter((c) => c.kind === "secret_set" || c.kind === "secret_use");
  const list = q.data?.secrets ?? [];
  return (
    <div className="flex flex-col gap-5">
      {confirms.length > 0 && (
        <div className="flex flex-col gap-2">
          {confirms.map((c) => (
            <ConfirmCard key={c.id} c={c} at="secrets" />
          ))}
        </div>
      )}
      {q.isError && <p className="m-0 text-sm text-ink-3">{errText(q.error)}</p>}
      {q.data && !list.length && !adding && <p className="m-0 px-2.5 text-sm text-ink-3">{t("secrets.none")}</p>}
      <section className="flex flex-col" aria-label={t("secrets.title")}>
        {list.map((s) => (
          <SecretRow key={s.name} s={s} open={() => open(s.name)} />
        ))}
        {adding ? <NewSecret done={() => setAdding(false)} /> : <AddItemRow id="secret-add" label={t("manage.newSecret")} onClick={() => setAdding(true)} />}
      </section>
    </div>
  );
}

/** A credential's Master (<node>/<login>) as a face and a name: a login of this node by its own,
 *  else its ID. */
export function useMasterOf(master?: string): { name: string; avatar?: string } | undefined {
  const logins = useApps().data?.logins ?? [];
  if (!master) return undefined;
  const l = logins.find((x) => `${x.app}/${x.id}` === master);
  return l ? { name: l.name, avatar: l.avatar } : { name: master.slice(master.indexOf("/") + 1) || master };
}

/** Deletes a credential for good (its row's menu, its page's foot). */
export async function deleteSecret(qc: QueryClient, name: string) {
  try {
    await apiOf(qc).deleteSecret(name);
    toast(t("secrets.deleted", { name }));
  } catch (e) {
    toast(t("err.secret"), { error: true, description: errText(e) });
  }
  await qc.invalidateQueries({ queryKey: secretsQ.queryKey });
}

/** What a credential is for, in a line: its note, where it may be used, whether each use is asked. */
export const secretLine = (s: SecretInfo) => [s.note, scopeLabel(s.scope || "all"), s.always ? t("secrets.always") : ""].filter(Boolean).join("  ");

/** Stores a value under a new name (or replaces one by that name). */
function NewSecret({ done }: { done: () => void }) {
  const api = useApi();
  const qc = useQueryClient();
  const [name, setName] = useState("");
  const [value, setValue] = useState("");
  const [note, setNote] = useState("");
  const [busy, setBusy] = useState(false);
  const ok = NAME.test(name) && !!value;
  const store = async () => {
    if (!ok) return;
    setBusy(true);
    try {
      await api.putSecret(name, { value, ...(note.trim() ? { note: note.trim() } : {}) });
      setValue("");
      toast(t("secrets.stored", { name }));
      await qc.invalidateQueries({ queryKey: secretsQ.queryKey });
      done();
    } catch (e) {
      toast(t("err.secret"), { error: true, description: errText(e) });
    } finally {
      setBusy(false);
    }
  };
  return (
    <form
      className="g-pop mt-2 flex flex-col gap-3 rounded-xl border border-edge/70 bg-fill/35 p-3.5"
      onSubmit={(e) => {
        e.preventDefault();
        void store();
      }}
    >
      <label className="flex flex-col gap-1">
        <span className="px-0.5 text-xs font-medium text-ink-2">{t("secrets.name")}</span>
        <input autoFocus value={name} onChange={(e) => setName(e.target.value.toUpperCase().replace(/[^A-Z0-9_]/g, "_"))} placeholder={t("secrets.namePlaceholder")} aria-label={t("secrets.name")} spellCheck={false} className={cn(BOX, "font-mono")} />
      </label>
      <label className="flex flex-col gap-1">
        <span className="px-0.5 text-xs font-medium text-ink-2">{t("secrets.value")}</span>
        <input type="password" value={value} onChange={(e) => setValue(e.target.value)} autoComplete="new-password" placeholder={t("secrets.valuePlaceholder")} aria-label={t("secrets.value")} className={cn(BOX, "font-mono")} />
      </label>
      <label className="flex flex-col gap-1">
        <span className="px-0.5 text-xs font-medium text-ink-2">{t("secrets.note")}</span>
        <input value={note} onChange={(e) => setNote(e.target.value)} maxLength={200} placeholder={t("secrets.notePlaceholder")} aria-label={t("secrets.note")} className={BOX} />
      </label>
      <div className="flex items-center justify-end gap-2 pt-1">
        <SecondKey onClick={done}>{t("me.cancel")}</SecondKey>
        <MainKey type="submit" busy={busy} disabled={!ok}>
          {t("secrets.store")}
        </MainKey>
      </div>
    </form>
  );
}

const scopeLabel = (s: SecretScope) => (s === "workspaces" ? t("secrets.scopeWorkspaces") : t("secrets.scopeAll"));

/** One credential's row: its Master's face, its name, what it is for; when last used. Pressed,
 *  its page (its roster); its menu, a right click or a long press away, deletes it. */
function SecretRow({ s, open }: { s: SecretInfo; open: () => void }) {
  const qc = useQueryClient();
  // Deleted by whom its roster lets change it (SecretInfo.manage: its Master, a roster admin, the host's own way in).
  const manage = !!s.manage;
  const master = useMasterOf(s.master);
  const [menuAt, setMenuAt] = useMenuAt();
  const busy = useRef(false);
  const lp = useLongPress((p) => manage && setMenuAt({ x: p.x, y: p.y }));
  const remove = async () => {
    if (busy.current) return;
    busy.current = true;
    await deleteSecret(qc, s.name);
    busy.current = false;
  };
  const anchor = usePointAnchor(menuAt);
  // Its page's roster asked for as it is pointed at or pressed.
  const pre = ahead(() => rosterAhead(qc, `secret:${s.name}`));
  return (
    <>
      <ItemRow
        id={`secret:${s.name}`}
        face={
          master ? (
            <Avatar src={master.avatar} name={master.name} size={36} pattern={personPattern(s.master)} />
          ) : (
            <Disc>
              <LockKeyhole size={16} />
            </Disc>
          )
        }
        name={<span className="truncate font-mono">{s.name}</span>}
        line={<span className="truncate">{secretLine(s)}</span>}
        end={<span className="shrink-0 text-xs text-ink-3 tabular-nums">{s.lastUse ? ago(s.lastUse.at) : t("secrets.unused")}</span>}
        onClick={open}
        extra={{
          ...lp,
          ...pre,
          onPointerDown: (e: React.PointerEvent) => (pre.onPointerDown(), lp.onPointerDown(e)),
          onContextMenu: (e: React.MouseEvent) => {
            if (!manage || lp.onContextMenu(e) || !own(e)) return;
            e.preventDefault();
            setMenuAt({ x: e.clientX, y: e.clientY });
          },
        }}
      />
      <Menu.Root open={manage && menuAt !== null} onOpenChange={(o) => !o && setMenuAt(null)}>
        <MenuPortal>
          <Menu.Positioner anchor={anchor} side="bottom" align="start" sideOffset={4} collisionPadding={8} className="z-50">
            <MenuItems items={[{ icon: <Trash2 size={15} />, label: t("secrets.delete"), sure: t("secrets.deleteSure"), run: () => void remove() }]} />
          </Menu.Positioner>
        </MenuPortal>
      </Menu.Root>
    </>
  );
}
