// Personal direct-connect devices: shared module controls (used by both Account page's
// DirectComputerCard and the top-right global MyDevicesKey popover; kumo #531, #583).
import { Popover } from "@base-ui/react/popover";
import { ChevronRight, Laptop, Link2, Monitor } from "lucide-react";
import { useMemo, useRef, useState } from "react";
import type { App } from "./api/types.gen";
import { ComputerFolders, useGrant } from "./apps";
import { isComputer, useApps, useMe } from "./data";
import { t, useLang } from "./i18n";
import { ask, useApp } from "./irapp";
import { Seen } from "./itemrow";
import { ComputerFace, computerModLocks, isCurrentDesktopDevice, isDesktopAppComputer, isNoFSRoots, isStandbyComputer, osName } from "./machines";
import { LinkTag, ModBar, type ModBarItem } from "./modbar";
import { PillTab, PillTabTrack } from "./pills";
import { openSettings } from "./route";
import { Field, Unfold } from "./rows";
import { cn, PopSurface, Switch, TerminalIcon, Tip } from "./ui";

type CurSrvMods = { modShell?: boolean; modCU?: boolean; agent?: boolean; modAgent?: boolean };
type RightState = { key: string; name: string; ok: boolean };

/** Shared 终端与文件 / Computer Use / Link module bar, missing OS permission prompts, and
 *  expandable 命令行 + folders panel. Single implementation shared by Account page and top-right
 *  MyDevicesKey popover (docs/前端设计规范.md "一样东西一个实现"). */
export function DirectComputerMods({
  a,
  isThis,
  curSrv,
  rights,
  showLink = true,
  compact = false,
  onOpenDetail,
  onJumpLink,
  className,
}: {
  a: App;
  isThis: boolean;
  curSrv?: CurSrvMods;
  rights?: RightState[];
  showLink?: boolean;
  compact?: boolean;
  onOpenDetail: () => void;
  onJumpLink: (node?: string) => void;
  className?: string;
}) {
  const grant = useGrant(a);
  const m = a.computer;
  const filesOn = !!m && !isNoFSRoots(m.roots);
  const [shellOpen, setShellOpen] = useState(false);
  const [shellAsked, setShellAsked] = useState<boolean | null>(null);
  const [cmdAsked, setCmdAsked] = useState<boolean | null>(null);
  const [cuAsked, setCUAsked] = useState<boolean | null>(null);
  const [linkAsked, setLinkAsked] = useState<boolean | null>(null);

  if (!a.online || !m) return null;

  const missingRights = (rights ?? []).filter((r) => !r.ok);
  const { shellModOff, cuModOff, canToggleFiles, linkKnown, linkOn: linkTileOn, shellHeldBy, cuHeldBy } = computerModLocks(m, {
    isThis,
    curSrv,
    cuOn: cuAsked ?? undefined,
    linkOn: isThis ? (linkAsked ?? undefined) : undefined,
  });

  const shellTileOn = !shellModOff && (shellAsked ?? (filesOn || !!m.shell));
  const cuTileOn = !cuModOff && (cuAsked ?? !!m.cu);

  const shellTone: "on" | "need" | "off" = shellModOff ? "need" : shellTileOn ? "on" : "off";
  const shellText = shellModOff
    ? t("computers.modAppOff")
    : !shellTileOn
      ? t("computers.modOffState")
      : m.roots?.length && !isNoFSRoots(m.roots)
        ? t("computers.foldersCount", { n: m.roots.length })
        : m.shell
          ? t("grant.allFolders")
          : t("computers.filesOnly");

  const cuTone: "on" | "need" | "off" = cuModOff || (isThis && missingRights.length > 0) ? "need" : cuTileOn ? "on" : "off";
  const cuText = cuModOff
    ? t("computers.modAppOff")
    : isThis && missingRights.length > 0
      ? t("computers.rightsMissingCount", { n: missingRights.length })
      : cuTileOn
        ? t("computers.modOn")
        : t("computers.modOffState");

  const linkTone: "on" | "off" = linkTileOn ? "on" : "off";
  const linkText = !linkKnown ? t("computers.oldUnknown") : linkTileOn ? t("link.connected") : t("computers.modOffState");

  const toggleShellTile = async (on: boolean) => {
    if (shellModOff) {
      if (isThis) ask("console");
      return;
    }
    if (!canToggleFiles) return;
    if (!on && shellHeldBy) return;
    setShellAsked(on);
    await grant({ files: on });
    setShellAsked(null);
  };

  const toggleCmd = async (on: boolean) => {
    if (!on && shellHeldBy) return;
    setCmdAsked(on);
    await grant({ shell: on });
    setCmdAsked(null);
  };

  const toggleCUTile = async (on: boolean) => {
    if (cuModOff) {
      if (isThis) ask("console");
      return;
    }
    if (!on && cuHeldBy) return;
    setCUAsked(on);
    await grant({ cu: on });
    setCUAsked(null);
  };

  const toggleLinkTile = (on: boolean) => {
    if (!isThis) return;
    setLinkAsked(on);
    ask("set", JSON.stringify({ link: on }));
    setTimeout(() => setLinkAsked(null), 1500);
  };

  const items: ModBarItem[] = [
    {
      key: "shell",
      label: t("computers.shellMod"),
      icon: <TerminalIcon size={18} strokeWidth={1.8} />,
      on: shellTileOn,
      tone: shellTone,
      status: shellText,
      disabled: (!!shellHeldBy && shellTileOn) || (shellModOff && !isThis) || (!shellModOff && !canToggleFiles),
      tip: shellModOff && !isThis
        ? t("computers.modOffRemote")
        : shellHeldBy && shellTileOn
          ? t("computers.heldBy", { name: shellHeldBy })
          : !shellModOff && !canToggleFiles
            ? t("computers.upgradeNeeded")
            : undefined,
      onClick: () => (isThis && shellModOff ? ask("console") : filesOn && !shellModOff ? setShellOpen((o) => !o) : onOpenDetail()),
      onToggle: (on) => void toggleShellTile(on),
    },
    {
      key: "cu",
      label: t("computers.cuMod"),
      icon: <Monitor size={18} strokeWidth={1.8} />,
      on: cuTileOn,
      tone: cuTone,
      status: cuText,
      disabled: (!!cuHeldBy && cuTileOn) || (cuModOff && !isThis),
      tip: cuModOff && !isThis
        ? t("computers.modOffRemote")
        : cuHeldBy && cuTileOn
          ? t("computers.heldBy", { name: cuHeldBy })
          : undefined,
      onClick: () => (isThis && cuModOff ? ask("console") : isThis && missingRights.length > 0 ? ask("right", missingRights[0]!.key) : onOpenDetail()),
      onToggle: (on) => void toggleCUTile(on),
    },
  ];

  if (showLink) {
    items.push({
      key: "link",
      label: "Link",
      badge: compact ? undefined : <LinkTag label={t("computers.agentTag")} />,
      icon: <Link2 size={18} strokeWidth={1.8} />,
      on: linkTileOn,
      tone: linkTone,
      status: linkText,
      disabled: !isThis,
      tip: !isThis && !linkKnown ? t("computers.upgradeNeeded") : undefined,
      onClick: () => (linkTileOn && a.node ? onJumpLink(a.node) : isThis ? ask("console") : onJumpLink()),
      onToggle: toggleLinkTile,
    });
  }

  return (
    <div className={cn("flex flex-col", className)}>
      <ModBar cols={showLink ? 3 : 2} compact={compact} className="rounded-none bg-transparent shadow-none" items={items} />

      {isThis && missingRights.length > 0 && (
        <div className="flex flex-col border-t border-edge px-2 py-1">
          {missingRights.map((r) => (
            <Field key={r.key} label={r.name}>
              <span className="flex items-center gap-2">
                <span className="text-xs text-need">{t("computers.rightMissing")}</span>
                <button
                  type="button"
                  onClick={() => ask("right", r.key)}
                  className="g-press g-picked flex h-7 shrink-0 items-center justify-center rounded-md px-2.5 text-xs font-medium text-ink"
                >
                  {t("computers.grantRight")}
                </button>
              </span>
            </Field>
          ))}
        </div>
      )}

      {!shellModOff && (
        <Unfold open={shellOpen && filesOn}>
          <div className="flex flex-col border-t border-edge px-2 py-1">
            <Field label={t("apps.shell")}>
              {(() => {
                const cmdOn = cmdAsked ?? !!m.shell;
                const cmdLocked = !!shellHeldBy && cmdOn;
                const sw = <Switch label={t("apps.shell")} on={cmdOn} disabled={cmdLocked} onChange={(on) => void toggleCmd(on)} />;
                return cmdLocked ? <Tip label={t("computers.heldBy", { name: shellHeldBy })}><span className="inline-flex">{sw}</span></Tip> : sw;
              })()}
            </Field>
            {filesOn && <ComputerFolders a={a} m={m} grant={grant} />}
          </div>
        </Unfold>
      )}
    </div>
  );
}

/** Global top-right "My Devices" entry (kumo #531, #583): sits beside CUScreenKey on Home and
 *  Channel top bars, opening a compact PopSurface switcher over the signed-in user's own devices. */
export function MyDevicesKey({ compact = false, phone = false }: { compact?: boolean; phone?: boolean }) {
  useLang();
  const me = useMe().data;
  const apps = useApps().data?.apps ?? [];
  const appState = useApp();
  const curSrv = appState?.servers.find((s) => s.current);
  const isThisDevice = (a: App) => isCurrentDesktopDevice(a, appState);

  const ownDevices = useMemo(() => {
    const ownId = me?.login;
    if (!ownId) return [];
    const mine = apps.filter((a) => !a.host && isComputer(a) && a.owner?.id === ownId);
    return [...mine].sort((a, b) => {
      const da = Number(isCurrentDesktopDevice(a, appState)), db = Number(isCurrentDesktopDevice(b, appState));
      if (da !== db) return db - da;
      const oa = Number(!!a.online), ob = Number(!!b.online);
      if (oa !== ob) return ob - oa;
      const desktopA = Number(isDesktopAppComputer(a)), desktopB = Number(isDesktopAppComputer(b));
      if (desktopA !== desktopB) return desktopB - desktopA;
      return a.name.localeCompare(b.name);
    });
  }, [apps, me?.login, appState]);

  const [open, setOpen] = useState(false);
  const [pickedId, setPickedId] = useState("");
  const triggerRef = useRef<HTMLButtonElement>(null);

  if (ownDevices.length === 0) return null;

  const active = ownDevices.find((d) => d.id === pickedId) ?? ownDevices[0]!;
  const activeIsThis = isThisDevice(active);
  const activeDesktop = isDesktopAppComputer(active);
  const activeStandby = isStandbyComputer(active);
  const onlineCount = ownDevices.filter((d) => d.online).length;
  const anyOnline = onlineCount > 0;
  const extraCount = ownDevices.length - 1;
  const lead = ownDevices[0]!;
  const leadStandby = isStandbyComputer(lead);

  const dotTone = anyOnline ? (lead.online && leadStandby && onlineCount === 1 ? "bg-(--need)" : "bg-(--run)") : "bg-ink-4";

  const openActiveDetail = () => {
    setOpen(false);
    openSettings(activeDesktop ? "me" : "computers", `c:${active.id}`);
  };

  return (
    <Popover.Root open={open} onOpenChange={setOpen}>
      {compact || phone ? (
        <Tip label={`${t("computers.devices")} · ${lead.name}`} side="bottom">
          <Popover.Trigger
            render={
              <button
                ref={triggerRef}
                type="button"
                data-my-devices-key=""
                aria-label={t("computers.devices")}
                className={cn(
                  "g-press relative grid place-items-center rounded-md text-ink-2 transition-colors duration-(--dur-1) hover:g-picked hover:text-ink data-popup-open:g-picked data-popup-open:text-ink",
                  phone ? "h-9 w-8" : "size-8 pointer-coarse:size-10",
                )}
              >
                <Laptop size={16} strokeWidth={1.7} aria-hidden />
                <span aria-hidden className={cn("absolute top-1.5 right-1.5 size-1.5 rounded-full ring-[1.5px] ring-paper", dotTone)} />
              </button>
            }
          />
        </Tip>
      ) : (
        <Popover.Trigger
          render={
            <button
              ref={triggerRef}
              type="button"
              data-my-devices-key=""
              aria-label={t("computers.devices")}
              className="g-press mr-1 inline-flex h-8 max-w-48 items-center gap-1.5 rounded-full bg-paper/90 px-3 text-xs font-medium text-ink shadow-[0_1px_2px_rgba(0,0,0,0.04),inset_0_0_0_1px_var(--edge)] transition-colors duration-(--dur-1) hover:g-picked data-popup-open:g-picked pointer-coarse:h-9"
            >
              <span aria-hidden className={cn("size-1.5 shrink-0 rounded-full", dotTone)} />
              <span className="truncate">{lead.name}</span>
              {extraCount > 0 && <span className="shrink-0 text-[11px] font-normal text-ink-3 tabular-nums">+{extraCount}</span>}
            </button>
          }
        />
      )}
      <PopSurface
        anchor={triggerRef.current}
        align="end"
        sideOffset={6}
        className="@container flex w-[min(calc(412px*var(--s)),calc(100vw-16px))] flex-col overflow-hidden p-3"
      >
        <div data-my-devices-pop="" className="flex flex-col gap-2.5">
          {ownDevices.length > 1 && (
            <PillTabTrack count={ownDevices.length} label={t("computers.devices")} className="pb-0.5">
              {ownDevices.map((d) => {
                const on = d.id === active.id;
                const st = isStandbyComputer(d);
                const tone = d.online ? (st ? "bg-(--need)" : "bg-(--run)") : "bg-ink-4";
                return (
                  <PillTab
                    key={d.id}
                    active={on}
                    muted={!d.online}
                    data-device-tab={d.id}
                    onClick={() => setPickedId(d.id)}
                  >
                    <span aria-hidden className={cn("size-1.5 shrink-0 rounded-full", tone)} />
                    <span className="max-w-28 truncate">{d.name}</span>
                  </PillTab>
                );
              })}
            </PillTabTrack>
          )}

          <div className="flex items-center gap-2.5">
            <ComputerFace a={active} size={30} />
            <div className="flex min-w-0 flex-1 flex-col">
              <div className="flex min-w-0 items-center gap-1.5">
                <span className={cn("truncate text-sm leading-5 font-medium", !active.online && "text-ink-3")}>{active.name}</span>
                {activeIsThis && <span className="g-tag shrink-0 rounded-full px-1.5 text-[10.5px] leading-4 text-ink-2">{t("link.desktopHere")}</span>}
              </div>
              <div className="flex flex-wrap items-center gap-x-2 text-xs leading-4 text-ink-3">
                {activeStandby ? (
                  <span>{t("link.standby")}</span>
                ) : (
                  <Seen online={active.online} at={Math.max(active.computer?.seenAt ?? 0, active.lastSeenAt ?? 0) || active.createdAt || 0} />
                )}
                {osName(active.computer) && <span>{osName(active.computer)}</span>}
              </div>
            </div>
            <button
              type="button"
              data-device-detail-link=""
              onClick={openActiveDetail}
              className="g-press inline-flex shrink-0 items-center gap-0.5 rounded-md px-1.5 py-1 text-xs text-ink-2 hover:g-picked hover:text-ink"
            >
              <span>{t("computers.detail")}</span>
              <ChevronRight size={13} aria-hidden />
            </button>
          </div>

          {active.online && active.computer ? (
            <div className="overflow-hidden rounded-[14px] border border-edge bg-paper">
              <DirectComputerMods
                key={active.id}
                a={active}
                isThis={activeIsThis}
                curSrv={activeIsThis ? curSrv : undefined}
                rights={activeIsThis ? appState?.rights : undefined}
                showLink={activeDesktop}
                compact
                onOpenDetail={openActiveDetail}
                onJumpLink={() => {
                  setOpen(false);
                  openSettings("links");
                }}
              />
            </div>
          ) : (
            <div className="rounded-[12px] border border-edge px-3 py-2.5 text-xs text-ink-3">
              {t("server.offline")}
            </div>
          )}

          <div className="flex items-center justify-between border-t border-edge pt-2 text-xs text-ink-3">
            <span>{t("computers.onlineSummary", { online: onlineCount, total: ownDevices.length })}</span>
            <button
              type="button"
              onClick={() => {
                setOpen(false);
                openSettings("me");
              }}
              className="g-press inline-flex items-center gap-0.5 text-ink-2 hover:text-ink"
            >
              <span>{t("manage.accounts")}</span>
              <ChevronRight size={13} aria-hidden />
            </button>
          </div>
        </div>
      </PopSurface>
    </Popover.Root>
  );
}
