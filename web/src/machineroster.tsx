import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Menu } from "@base-ui/react/menu";
import { ChevronDown, Crown, Trash2 } from "lucide-react";
import { useState } from "react";
import { api } from "./api/client";
import type { Agent, LinkAccess, Login, MachineGrant } from "./api/types.gen";
import { ofWeb } from "./apps";
import { isSeat } from "./chat/channel/setup";
import { who } from "./who";
import { MainKey, SecondKey } from "./card";
import { useApps, useMe } from "./data";
import { AccessFields } from "./guest";
import { t } from "./i18n";
import { FIELD_LINE, Field, Unfold } from "./rows";
import { errText, toast } from "./toast";
import { AGENTS, cn, MENU_ITEM, MenuPortal, SureKey } from "./ui";

const box = "g-field no-ring h-9 min-w-0 flex-1 rounded-md px-2 text-sm";

function useAccessWrite(machine: string) {
  const qc = useQueryClient();
  return useMutation({
    scope: { id: "machine:" + machine },
    mutationFn: async (op: () => Promise<unknown>) => {
      await op();
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: ["apps"] }),
    onError: (error) => toast(t("guest.failed"), { error: true, description: errText(error) }),
  });
}

type Choice = { id: string; name: string };

function LoginMenu({ label, choices, pick, value }: { label: string; choices: Choice[]; pick: (id: string) => void; value?: string }) {
  return (
    <Menu.Root>
      <Menu.Trigger aria-label={value ? label + " · " + value : label} className={cn(FIELD_LINE, "data-popup-open:g-picked-row", value === undefined ? "size-10 shrink-0 justify-center" : "w-full")}>
        {value ? (
          <span className="min-w-0 flex-1 py-1 text-sm break-words">{value}</span>
        ) : (
          value !== undefined && (
            <>
              <span className="min-w-0 max-w-[60%] truncate text-sm">{label}</span>
              <span className="min-w-0 flex-1 truncate text-right text-sm text-ink-3">{t("manage.none")}</span>
            </>
          )
        )}
        <ChevronDown size={15} aria-hidden="true" className="shrink-0 text-ink-3" />
      </Menu.Trigger>
      <MenuPortal>
        <Menu.Positioner side="bottom" align="end" sideOffset={4} collisionPadding={8} className="z-50">
          <Menu.Popup
            aria-label={label}
            className="g-unfold glass thick float no-bar max-h-[min(24rem,var(--available-height))] w-[min(17rem,var(--available-width))] overflow-y-auto rounded-lg p-1.5 text-ink outline-none"
          >
            {choices.map(({ id, name }) => (
              <Menu.Item key={id} nativeButton render={<button type="button" />} className={cn(MENU_ITEM, "w-full text-left")} onClick={() => pick(id)}>
                <span className="min-w-0 truncate">{name}</span>
              </Menu.Item>
            ))}
          </Menu.Popup>
        </Menu.Positioner>
      </MenuPortal>
    </Menu.Root>
  );
}

function isPersonLogin(node: string, id: string) {
  return !!id && !isSeat(id) && who(node + "/" + id).kind === "person" && !AGENTS.includes(id as Agent);
}

/** The provider appoints a login on the receiving node. It may not have spoken here yet. */
export function MachineMaster({ machine, node, current, name, candidates, clear }: { clear?: () => void; machine: string; node: string; current?: string; name?: string; candidates: Login[] }) {
  const [open, setOpen] = useState(false);
  const [input, setInput] = useState("");
  const choices = candidates.filter((l) => node + "/" + l.id !== current && isPersonLogin(node, l.id));
  const save = useAccessWrite(machine);
  const login = input.trim();
  const who = login.includes("/") ? login : node + "/" + login;
  const valid = login && who !== current && who.startsWith(node + "/") && isPersonLogin(node, who.slice(node.length + 1));
  return (
    <>
      <div className="flex items-center gap-2">
        <div className="flex min-w-0 flex-1 flex-col">
          <Field label={clear ? t("manage.owner") : "Master"} open={open} onClick={() => setOpen(!open)}>
            <span className="truncate">{name || candidates.find((l) => node + "/" + l.id === current)?.name || current || t("manage.none")}</span>
          </Field>
        </div>
        {clear && <SecondKey onClick={clear}>{t("apps.notMine")}</SecondKey>}
      </div>
      <Unfold open={open}>
        <div className="flex items-center gap-2 px-2 py-1">
          <input
            className={box}
            aria-label={t("machines.login")}
            placeholder={t("machines.login")}
            value={input}
            onChange={(e) => setInput(e.target.value)}
            autoCapitalize="none"
            autoComplete="off"
            spellCheck={false}
          />
          {choices.length > 0 && <LoginMenu label={t("machines.login")} choices={choices} pick={setInput} />}
          {valid && (
            <SureKey
              key={who}
              className="size-9"
              label={t("access.master")}
              sure={t("access.confirm")}
              run={() =>
                save.mutate(() => api.setMaster(machine, who), {
                  onSuccess: () => {
                    setOpen(false);
                    setInput("");
                  },
                })
              }
            >
              <Crown size={16} />
            </SureKey>
          )}
        </div>
      </Unfold>
    </>
  );
}

/** All rows arrive with the apps snapshot. Changes go to the provider's machine roster. */
export function MachineRoster({ machine, incoming, grant }: { machine: string; incoming?: LinkAccess; grant?: MachineGrant }) {
  const me = useMe().data;
  const people = (useApps().data?.logins ?? []).filter(ofWeb);
  const [editing, setEditing] = useState("");
  const [draft, setDraft] = useState<MachineGrant>({});
  const [candidate, setCandidate] = useState("");
  const save = useAccessWrite(machine);
  if (!me) return null;
  const full = (l: Login) => me.node + "/" + l.id;
  const master = incoming ? incoming.master : people.find((l) => l.master)?.id;
  const mine = incoming ? grant : me;
  const owns = incoming ? master === me.id : !!me.master;
  const manages = owns || !!mine?.admin;
  const mayBash = owns || !!mine?.bash;
  const groups = incoming?.folders?.filter((g) => mayBash || mine?.guilds?.includes(g.id));
  const wildcard = me.node + "/*";
  const label = (id: string) => (id === wildcard ? t("machines.everyone") : (people.find((l) => full(l) === id)?.name ?? id));
  const rows = incoming ? incoming.users : people.filter((l) => !l.master && (l.admin || l.bash || l.guilds?.length)).map((l) => ({ who: full(l), admin: !!l.admin, bash: !!l.bash, guilds: l.guilds }));
  const masterID = incoming ? master : master ? me.node + "/" + master : "";
  const choices = people.map(full).filter((who) => who !== masterID && !rows.some((r) => r.who === who));
  if (incoming && !rows.some((r) => r.who === wildcard)) choices.unshift(wildcard);
  const change = (who: string, g: MachineGrant = {}) => {
    setEditing(who);
    setDraft({ admin: g.admin, bash: g.bash, guilds: g.guilds });
  };
  const editor = (who: string, existing: boolean) => {
    const grant = !!(draft.admin || draft.bash || draft.guilds?.length);
    return (
      <div className="px-2">
        <AccessFields value={draft} set={setDraft} canAdmin={owns && who !== wildcard} canBash={mayBash} groups={incoming ? (groups ?? []) : undefined} />
        <div className="flex min-h-12 items-center justify-end gap-2">
          {existing && (
            <SureKey className="size-9" label={t("machines.remove")} sure={t("term.revokeSure")} run={() => save.mutate(() => api.revokeAccess(machine, who), { onSuccess: () => setEditing("") })}>
              <Trash2 size={15} />
            </SureKey>
          )}
          <MainKey
            busy={save.isPending}
            disabled={!who || !grant}
            onClick={() =>
              save.mutate(() => api.setAccess(machine, who, draft), {
                onSuccess: () => {
                  setEditing("");
                  setCandidate("");
                },
              })
            }
          >
            {t("manage.save")}
          </MainKey>
        </div>
      </div>
    );
  };
  return (
    <section className="py-2" aria-label={t("machines.roster")}>
      <div className="px-2 py-1 text-xs text-ink-3">{t("machines.roster")}</div>
      {(incoming || !me.local) && masterID && (
        <Field label="Master">
          <span className="truncate">{label(masterID)}</span>
        </Field>
      )}
      {!incoming && me.local && <MachineMaster machine="host" node={me.node} current={masterID} candidates={people} />}
      {rows.map((r) => {
        const editable = manages && (owns || !r.admin) && r.who !== me.id;
        const selected = editing === r.who;
        const rights = [r.admin ? t("access.admin") : "", r.bash ? t("access.bash") : r.guilds?.length ? t("guest.folders") + " · " + r.guilds.length : ""].filter(Boolean).join(" · ");
        return (
          <div key={r.who}>
            <Field label={label(r.who)} onClick={editable ? () => change(selected ? "" : r.who, r) : undefined} open={selected}>
              <span className="truncate text-ink-3">{rights}</span>
            </Field>
            {selected && editable && editor(r.who, true)}
          </div>
        );
      })}
      {manages && choices.length > 0 && (
        <>
          <LoginMenu
            label={t("machines.addUser")}
            choices={choices.map((id) => ({ id, name: label(id) }))}
            value={editing === "+" && choices.includes(candidate) ? label(candidate) : ""}
            pick={(id) => {
              setCandidate(id);
              change("+");
            }}
          />
          {editing === "+" && choices.includes(candidate) && editor(candidate, false)}
        </>
      )}
    </section>
  );
}
