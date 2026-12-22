// Non-modal top-anchored Managed Containers panel (prochost + procmon), mirroring CUScreenOverlay's
// non-blocking geometry so users can keep switching channels and chatting.
// Layout: Container Card Grid (overview) -> click any card to slide into MCSM-style Instance Workbench
// (SSE live console + stdin bar, startup/env/secrets config, File Browser / Terminal / Channel WebPage links).
import { useQueryClient } from "@tanstack/react-query";
import {
  ArrowLeft,
  ArrowUpRight,
  ChevronRight,
  CornerDownLeft,
  FolderOpen,
  GripVertical,
  Play,
  Plus,
  RefreshCw,
  RotateCw,
  Search,
  SendHorizontal,
  Square,
  Trash2,
  X,
} from "lucide-react";
import { useEffect, useMemo, useRef, useState, type DragEvent, type FormEvent } from "react";
import { api } from "./api/client";
import { useQuery } from "./api/query";
import type { Agent, ManagedProc, ProcDetectedStart, ProcSample } from "./api/types.gen";
import { Face } from "./chat/channel/face";
import { openStage } from "./chat/channel/stagestate";
import { PROC_DRAG, procLink } from "./chat/refs";
import { Choose, type ChooseOption } from "./choose";
import { t, useLang } from "./i18n";
import { createAt } from "./places";
import { closeProcs, consumeProcFocus, handProcToChat, procsQ, setProcDragging, useProcFocus, useProcsOpen } from "./procsopen";
import { openChat, useRoute } from "./route";
import { errText, toast } from "./toast";
import { openTermAt } from "./tty/open";
import { cn, IconKey, IrMark, MonitorCodeIcon, PHONE, TerminalIcon, Tip, useMedia } from "./ui";

function formatBytes(n?: number): string {
  if (!n || n <= 0) return "0 B";
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(n < 10 * 1024 ? 1 : 0)} KB`;
  if (n < 1024 * 1024 * 1024) return `${(n / (1024 * 1024)).toFixed(n < 100 * 1024 * 1024 ? 1 : 0)} MB`;
  return `${(n / (1024 * 1024 * 1024)).toFixed(2)} GB`;
}

function formatCPU(v?: number): string {
  if (!v || v <= 0.05) return "0%";
  return `${v.toFixed(v >= 10 ? 0 : 1)}%`;
}

function formatUptime(startedAt?: number): string {
  if (!startedAt || startedAt <= 0) return "";
  const sec = Math.max(0, Math.floor((Date.now() - startedAt) / 1000));
  if (sec < 60) return `${sec}s`;
  const min = Math.floor(sec / 60);
  if (min < 60) return `${min}m`;
  const hr = Math.floor(min / 60);
  const remMin = min % 60;
  if (hr < 24) return remMin ? `${hr}h ${remMin}m` : `${hr}h`;
  const days = Math.floor(hr / 24);
  const remHr = hr % 24;
  return remHr ? `${days}d ${remHr}h` : `${days}d`;
}

/** Splits a shell-style command line into argv tokens (respects single/double quotes). */
export function parseArgv(line: string): string[] {
  const out: string[] = [];
  let cur = "";
  let quote: "'" | '"' | "" = "";
  let has = false;
  for (let i = 0; i < line.length; i++) {
    const ch = line[i]!;
    if (quote) {
      if (ch === quote) {
        quote = "";
      } else if (ch === "\\" && quote === '"' && i + 1 < line.length) {
        cur += line[++i]!;
      } else {
        cur += ch;
      }
      has = true;
      continue;
    }
    if (ch === "'" || ch === '"') {
      quote = ch;
      has = true;
      continue;
    }
    if (/\s/.test(ch)) {
      if (has) {
        out.push(cur);
        cur = "";
        has = false;
      }
      continue;
    }
    if (ch === "\\" && i + 1 < line.length) {
      cur += line[++i]!;
    } else {
      cur += ch;
    }
    has = true;
  }
  if (has) out.push(cur);
  return out;
}

function formatArgv(argv?: string[]): string {
  if (!argv || argv.length === 0) return "";
  return argv
    .map((a) => (/[\s"'\\]/.test(a) ? `"${a.replace(/(["\\])/g, "\\$1")}"` : a))
    .join(" ");
}

function parseEnvLines(raw: string): Record<string, string> {
  const out: Record<string, string> = {};
  for (const line of raw.split(/\r?\n/)) {
    const trimmed = line.trim();
    if (!trimmed || trimmed.startsWith("#")) continue;
    const eq = trimmed.indexOf("=");
    if (eq <= 0) continue;
    const k = trimmed.slice(0, eq).trim();
    const v = trimmed.slice(eq + 1);
    if (k) out[k] = v;
  }
  return out;
}

function formatEnvLines(env?: Record<string, string>): string {
  if (!env) return "";
  return Object.keys(env)
    .sort()
    .map((k) => `${k}=${env[k] ?? ""}`)
    .join("\n");
}

function parseSecretsList(raw: string): string[] {
  return raw
    .split(/[,\n]/)
    .map((s) => s.trim())
    .filter(Boolean);
}

function stateDot(state: string, health?: string): string {
  if (state === "failed") return "bg-err";
  if (state === "starting") return "bg-need";
  if (state === "running") {
    if (health === "unhealthy") return "bg-need";
    return "bg-run";
  }
  return "bg-ink-4";
}

function stateLabel(state: string, health?: string): string {
  if (state === "running") {
    if (health === "healthy") return t("procs.healthy");
    if (health === "unhealthy") return t("procs.unhealthy");
    return t("procs.running");
  }
  if (state === "starting") return t("procs.starting");
  if (state === "failed") return t("procs.failed");
  return t("procs.stopped");
}

function restartLabel(policy?: string): string {
  if (policy === "on-failure") return t("procs.restart.onFailure");
  if (policy === "always") return t("procs.restart.always");
  return "";
}

function MiniSparkline({
  series,
  tone = "var(--run)",
  width = 64,
  height = 20,
}: {
  series?: ProcSample[];
  tone?: string;
  width?: number;
  height?: number;
}) {
  if (!series || series.length < 2) {
    return (
      <svg width={width} height={height} viewBox={`0 0 ${width} ${height}`} className="shrink-0 opacity-35" aria-hidden="true">
        <line x1={2} y1={height - 4} x2={width - 2} y2={height - 4} stroke="var(--ink-4)" strokeWidth="1.2" strokeDasharray="2 2" />
      </svg>
    );
  }
  const vals = series.map((s) => s.cpuPercent);
  const max = Math.max(10, ...vals);
  const pts = vals
    .map((v, i) => {
      const x = 2 + (i / (vals.length - 1)) * (width - 4);
      const y = height - 2 - (Math.min(v, max) / max) * (height - 4);
      return `${x.toFixed(1)},${y.toFixed(1)}`;
    })
    .join(" ");
  return (
    <svg width={width} height={height} viewBox={`0 0 ${width} ${height}`} className="shrink-0" aria-hidden="true">
      <polyline fill="none" stroke={tone} strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" points={pts} />
    </svg>
  );
}

type FilterKind = "all" | "service" | "agent" | "system";
type PanelView = { kind: "grid" } | { kind: "create" } | { kind: "detail"; id: string; tab: "console" | "config" };

export default function ProcsWindow() {
  useLang();
  const open = useProcsOpen();
  const focusedID = useProcFocus();
  const phone = useMedia(PHONE);
  const route = useRoute();
  const currentChannel = route.name === "chat" ? route.id : "";
  const qc = useQueryClient();

  const [filter, setFilter] = useState<FilterKind>("all");
  const [view, setView] = useState<PanelView>({ kind: "grid" });
  const [busyID, setBusyID] = useState<string | null>(null);
  const panelRef = useRef<HTMLElement>(null);

  useEffect(() => {
    if (!open || !focusedID) return;
    const id = consumeProcFocus();
    if (id) setView({ kind: "detail", id, tab: "console" });
  }, [open, focusedID]);

  useEffect(() => {
    if (!open) setProcDragging(null);
    return () => setProcDragging(null);
  }, [open]);

  const { data, isFetching } = useQuery({
    ...procsQ,
    enabled: open,
    placeholderData: (prev) => prev,
    refetchInterval: open ? 2000 : false,
  });

  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !e.defaultPrevented) {
        const tag = (e.target as HTMLElement | null)?.tagName;
        if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT") return;
        if (view.kind !== "grid") setView({ kind: "grid" });
        else closeProcs();
      }
    };
    const onPointerDown = (e: PointerEvent) => {
      if (e.pointerType === "mouse" && e.button !== 0) return;
      const target = e.target instanceof Element ? e.target : null;
      if (!target) return;
      if (panelRef.current?.contains(target)) return;
      if (target.closest("[data-procs-trigger], [data-overlay-keep], [role='listbox'], [role='dialog'], [role='alertdialog']")) return;
      closeProcs();
    };
    window.addEventListener("keydown", onKey);
    document.addEventListener("pointerdown", onPointerDown, true);
    return () => {
      window.removeEventListener("keydown", onKey);
      document.removeEventListener("pointerdown", onPointerDown, true);
    };
  }, [open, view.kind]);

  const procs = data?.procs ?? [];
  const services = useMemo(() => procs.filter((p) => p.kind === "service"), [procs]);
  const agents = useMemo(() => procs.filter((p) => p.kind === "agent"), [procs]);
  const system = useMemo(() => procs.filter((p) => p.kind === "self" || p.kind === "tunnel"), [procs]);
  const idleAgents = useMemo(() => agents.filter((a) => !a.busy).length, [agents]);

  const visibleProcs = useMemo(() => {
    switch (filter) {
      case "service":
        return services;
      case "agent":
        return agents;
      case "system":
        return system;
      default:
        // System (Iridium first) -> Services -> Agents
        return [...system, ...services, ...agents];
    }
  }, [filter, system, services, agents]);

  const refresh = () => void qc.invalidateQueries({ queryKey: ["procs"] });

  const runAction = async (id: string, fn: () => Promise<unknown>) => {
    setBusyID(id);
    try {
      await fn();
      await qc.invalidateQueries({ queryKey: ["procs"] });
    } catch (e) {
      toast(t("err.action"), { error: true, description: errText(e) });
    } finally {
      setBusyID(null);
    }
  };

  const onClearAgents = async (all: boolean) => {
    setBusyID("__clear__");
    try {
      const res = await api.clearProcAgents(all);
      toast(t("procs.clearedAgents", { n: res.stopped }));
      await qc.invalidateQueries({ queryKey: ["procs"] });
    } catch (e) {
      toast(t("err.action"), { error: true, description: errText(e) });
    } finally {
      setBusyID(null);
    }
  };

  const openServiceWeb = async (p: ManagedProc) => {
    if (!p.port) return;
    if (!currentChannel) {
      window.open(`http://127.0.0.1:${p.port}/`, "_blank", "noopener,noreferrer");
      return;
    }
    setBusyID(p.id);
    try {
      const wp = await api.upsertWebPage({
        id: `wp-${p.id.toLowerCase().replace(/[^a-z0-9_-]/g, "-")}`,
        channel: currentChannel,
        title: p.name || p.id,
        kind: "service",
        proc_id: p.id,
        port: p.port,
      });
      await qc.invalidateQueries({ queryKey: ["webpages", currentChannel] });
      closeProcs();
      openStage(currentChannel, wp.id);
    } catch (e) {
      toast(t("err.action"), { error: true, description: errText(e) });
    } finally {
      setBusyID(null);
    }
  };

  const handToChat = (p: ManagedProc) => {
    const label = p.kind === "tunnel" ? t("procs.tunnel") : p.name;
    if (handProcToChat({ id: p.id, name: label })) {
      toast(t("procs.sentToChat"));
    }
  };

  if (!open) return null;

  const selectedProc = view.kind === "detail" ? procs.find((p) => p.id === view.id) : undefined;
  const total = data?.total;
  const runningCount = procs.filter((p) => p.state === "running" || p.state === "starting").length;
  const showPhoneIdleStrip = phone && agents.length > 0 && (filter === "all" || filter === "agent");

  return (
    <>
      {phone && (
        <div
          aria-hidden
          onClick={closeProcs}
          className="fixed inset-0 z-44 bg-black/25 dark:bg-black/50"
        />
      )}
      <aside
        ref={panelRef}
        aria-label={t("procs.title")}
        className={cn(
          "g-fade fixed z-45 flex flex-col overflow-hidden bg-paper shadow-[0_0_0_0.5px_var(--edge),var(--shadow-float)] [contain:layout_style] outline-none",
          phone
            ? "inset-x-0 bottom-0 h-[86dvh] rounded-t-2xl border-t border-edge"
            : "top-12 left-3 h-[50dvh] min-h-72 max-h-[58dvh] w-[min(46rem,62vw)] min-w-80 max-w-[calc(100vw-24px)] rounded-xl",
        )}
      >
        {phone && (
          <div aria-hidden className="flex shrink-0 justify-center pt-2 pb-0.5">
            <span className="h-1 w-9 rounded-full bg-fill-2" />
          </div>
        )}
        {view.kind === "detail" && selectedProc ? (
          <InstanceWorkbench
            key={selectedProc.id}
            p={selectedProc}
            tab={view.tab}
            onTab={(tab) => setView({ kind: "detail", id: selectedProc.id, tab })}
            onBack={() => setView({ kind: "grid" })}
            busy={busyID === selectedProc.id}
            onStart={() => void runAction(selectedProc.id, () => api.startProc(selectedProc.id))}
            onStop={() => void runAction(selectedProc.id, () => api.stopProc(selectedProc.id))}
            onRestart={() => void runAction(selectedProc.id, () => api.restartProc(selectedProc.id))}
            onDelete={() =>
              void runAction(selectedProc.id, async () => {
                await api.deleteProc(selectedProc.id);
                setView({ kind: "grid" });
              })
            }
            onOpenWeb={selectedProc.web ? () => void openServiceWeb(selectedProc) : undefined}
            onHandToChat={currentChannel ? () => handToChat(selectedProc) : undefined}
            onSaved={refresh}
          />
        ) : view.kind === "create" ? (
          <CreateContainerView
            currentChannel={currentChannel}
            onBack={() => setView({ kind: "grid" })}
            onCreated={(created) => {
              refresh();
              setView({ kind: "detail", id: created.id, tab: "console" });
            }}
          />
        ) : (
          <>
            {/* Overview Header */}
            {phone ? (
              <div className="flex h-11 shrink-0 items-center gap-2 px-3.5">
                <span className="shrink-0 text-[15px] font-semibold text-ink whitespace-nowrap">{t("procs.title")}</span>
                {total && (
                  <div className="flex min-w-0 items-center gap-1.5 truncate text-xs text-ink-3 tabular-nums whitespace-nowrap">
                    <span>{formatCPU(total.cpuPercent)}</span>
                    <span>·</span>
                    <span>{formatBytes(total.memBytes)}</span>
                  </div>
                )}
                <div className="ml-auto flex shrink-0 items-center gap-1">
                  <button
                    type="button"
                    onClick={() => setView({ kind: "create" })}
                    className="g-press inline-flex h-7 shrink-0 items-center gap-1 rounded-md bg-ink px-2.5 text-xs font-medium text-on-ink whitespace-nowrap hover:opacity-92"
                  >
                    <Plus size={13} aria-hidden="true" />
                    <span>{t("procs.newShort")}</span>
                  </button>
                  <IconKey label={t("procs.refresh")} onClick={refresh} className="size-7">
                    <RefreshCw size={13} className={cn(isFetching && "animate-spin")} />
                  </IconKey>
                  <IconKey label={t("nav.close")} onClick={closeProcs} className="size-7">
                    <X size={14} />
                  </IconKey>
                </div>
              </div>
            ) : (
              <div className="flex shrink-0 flex-wrap items-center gap-2 border-b border-edge px-3.5 py-2.5">
                <span className="shrink-0 text-sm font-semibold text-ink whitespace-nowrap">{t("procs.title")}</span>
                {total && (
                  <div className="flex items-center gap-2 text-xs text-ink-3 tabular-nums whitespace-nowrap">
                    <span>CPU {formatCPU(total.cpuPercent)}</span>
                    <span>·</span>
                    <span>{formatBytes(total.memBytes)}</span>
                    <span>·</span>
                    <span>{t("procs.count", { n: runningCount })}</span>
                    <MiniSparkline series={data?.history} width={56} height={18} />
                  </div>
                )}
                <div className="ml-auto flex shrink-0 items-center gap-1.5">
                  {agents.length > 0 && (
                    <button
                      type="button"
                      disabled={busyID !== null}
                      onClick={() => void onClearAgents(idleAgents === 0)}
                      className="g-press h-7 shrink-0 rounded-md border border-edge bg-paper px-2.5 text-xs text-ink-2 whitespace-nowrap hover:g-picked hover:text-ink disabled:opacity-45"
                    >
                      {idleAgents > 0 ? `${t("procs.clearAgents")} (${idleAgents})` : `${t("procs.clearAllAgents")} (${agents.length})`}
                    </button>
                  )}
                  <button
                    type="button"
                    onClick={() => setView({ kind: "create" })}
                    className="g-press inline-flex h-7 shrink-0 items-center gap-1 rounded-md bg-ink px-2.5 text-xs font-medium text-on-ink whitespace-nowrap hover:opacity-92"
                  >
                    <Plus size={13} aria-hidden="true" />
                    <span>{t("procs.new")}</span>
                  </button>
                  <IconKey label={t("procs.refresh")} onClick={refresh} className="size-7">
                    <RefreshCw size={13} className={cn(isFetching && "animate-spin")} />
                  </IconKey>
                  <IconKey label={t("nav.close")} onClick={closeProcs} className="size-7">
                    <X size={14} />
                  </IconKey>
                </div>
              </div>
            )}

            {/* Filter Strip */}
            <div
              className={cn(
                "flex shrink-0 items-center justify-between gap-2 px-3.5",
                phone ? "border-b border-edge pt-0.5 pb-2.5" : "pt-2.5 pb-1",
              )}
            >
              <div
                className={cn(
                  "no-bar flex items-center gap-1 overflow-x-auto",
                  phone && "rounded-lg bg-fill/75 p-0.5",
                )}
              >
                {(
                  [
                    { id: "all", label: t("procs.all"), count: procs.length },
                    { id: "service", label: t("procs.services"), count: services.length },
                    { id: "agent", label: t("procs.agents"), count: agents.length },
                    { id: "system", label: t("procs.system"), count: system.length },
                  ] as const
                ).map((item) => (
                  <button
                    key={item.id}
                    type="button"
                    onClick={() => setFilter(item.id)}
                    className={cn(
                      "g-press flex h-7 shrink-0 items-center gap-1 rounded-md px-2.5 text-xs whitespace-nowrap transition-colors",
                      filter === item.id ? "g-picked font-medium text-ink" : "text-ink-2 hover:text-ink",
                    )}
                  >
                    <span>{item.label}</span>
                    <span className="text-[11px] text-ink-3 tabular-nums">{item.count}</span>
                  </button>
                ))}
              </div>
            </div>

            {/* Phone contextual idle-agent banner (prevents colliding with + New in narrow header) */}
            {showPhoneIdleStrip && (
              <div className="flex shrink-0 items-center justify-between gap-2 border-b border-edge bg-fill/45 px-3.5 py-2 text-xs text-ink-2">
                <span className="min-w-0 truncate tabular-nums">
                  {idleAgents > 0 ? t("procs.idleAgentsCount", { n: idleAgents }) : t("procs.allAgentsCount", { n: agents.length })}
                </span>
                <button
                  type="button"
                  disabled={busyID !== null}
                  onClick={() => void onClearAgents(idleAgents === 0)}
                  className="g-press h-6.5 shrink-0 rounded-md border border-edge bg-paper px-2.5 text-xs font-medium text-ink whitespace-nowrap hover:g-picked disabled:opacity-45"
                >
                  {idleAgents > 0 ? t("procs.clearIdleShort") : t("procs.clearAllShort")}
                </button>
              </div>
            )}

            {/* Container List / Card Grid */}
            <div className={cn("no-bar min-h-0 flex-1 overflow-y-auto overscroll-contain", phone ? "" : "px-3 py-2")}>
              {visibleProcs.length === 0 ? (
                <p className="m-0 py-14 text-center text-sm text-ink-4">{t("procs.empty")}</p>
              ) : phone ? (
                <div className="divide-y divide-edge">
                  {visibleProcs.map((p) => (
                    <ProcCompactRow
                      key={p.id}
                      p={p}
                      busy={busyID === p.id}
                      onInspect={() => setView({ kind: "detail", id: p.id, tab: "console" })}
                      onOpenWeb={p.kind === "service" && p.web ? () => void openServiceWeb(p) : undefined}
                    />
                  ))}
                </div>
              ) : (
                <div className="grid grid-cols-1 gap-2 sm:grid-cols-[repeat(auto-fill,minmax(205px,1fr))]">
                  {visibleProcs.map((p) => (
                    <ContainerCard
                      key={p.id}
                      p={p}
                      busy={busyID === p.id}
                      onInspect={() => setView({ kind: "detail", id: p.id, tab: "console" })}
                      onStart={p.kind === "service" ? () => void runAction(p.id, () => api.startProc(p.id)) : undefined}
                      onStop={p.kind === "service" || p.kind === "agent" ? () => void runAction(p.id, () => api.stopProc(p.id)) : undefined}
                      onRestart={p.kind === "service" ? () => void runAction(p.id, () => api.restartProc(p.id)) : undefined}
                      onOpenWeb={p.kind === "service" && p.web ? () => void openServiceWeb(p) : undefined}
                      onHandToChat={currentChannel ? () => handToChat(p) : undefined}
                      onOpenChannel={(chID) => {
                        closeProcs();
                        openChat(chID);
                      }}
                    />
                  ))}
                </div>
              )}
            </div>
          </>
        )}
      </aside>
    </>
  );
}

function ProcCompactRow({
  p,
  busy,
  onInspect,
  onOpenWeb,
}: {
  p: ManagedProc;
  busy: boolean;
  onInspect: () => void;
  onOpenWeb?: () => void;
}) {
  const running = p.state === "running" || p.state === "starting";
  const failed = p.state === "failed";
  const uptime = running ? formatUptime(p.startedAt) : "";
  const rLabel = restartLabel(p.restart);
  const displayName = p.kind === "tunnel" ? t("procs.tunnel") : p.name;

  const subtitle =
    p.kind === "self"
      ? [p.version, p.pid ? `#${p.pid}` : "", uptime].filter(Boolean).join(" · ")
      : p.kind === "service"
        ? [p.mode === "console" ? t("procs.preset.console") : p.web ? t("procs.preset.web") : p.port ? "" : t("procs.preset.script"), rLabel, uptime].filter(Boolean).join(" · ")
        : p.kind === "agent"
          ? [p.busy ? t("procs.busy") : t("procs.running"), p.channels?.[0]?.name || (p.pid ? `#${p.pid}` : ""), uptime].filter(Boolean).join(" · ")
          : [p.pid ? `#${p.pid}` : "", uptime].filter(Boolean).join(" · ");

  return (
    <div className="flex items-center gap-2.5 bg-paper px-3.5 py-2.5">
      <button
        type="button"
        onClick={onInspect}
        className="flex min-w-0 flex-1 items-center gap-2.5 text-left outline-none"
      >
        <span className="relative grid size-8 shrink-0 place-items-center rounded-lg bg-fill/75 text-ink">
          {p.kind === "self" ? (
            <IrMark size={16} className="text-ink" />
          ) : p.kind === "agent" && p.session ? (
            <Face id={p.session} agent={(p.agent as Agent) || "claude"} size={24} />
          ) : p.web ? (
            <MonitorCodeIcon size={15} />
          ) : (
            <TerminalIcon size={15} />
          )}
          <span
            aria-hidden
            className={cn("absolute -right-0.5 -bottom-0.5 size-2 rounded-full ring-2 ring-paper", stateDot(p.state, p.healthState))}
          />
        </span>

        <span className="min-w-0 flex-1">
          <span className="flex items-center gap-1.5">
            <span className="truncate text-[13px] font-semibold text-ink">{displayName}</span>
            {p.port ? <span className="shrink-0 font-mono text-[10px] text-ink-2">:{p.port}</span> : null}
            {p.kind === "self" && <span className="shrink-0 text-[10.5px] font-medium text-run">{t("procs.healthy")}</span>}
            {failed && <span className="shrink-0 text-[10.5px] font-medium text-err">{t("procs.failed")}</span>}
          </span>
          <span className="mt-0.5 block truncate text-[11px] text-ink-3 tabular-nums">
            {subtitle || stateLabel(p.state, p.healthState)}
          </span>
        </span>

        <span className="flex shrink-0 flex-col items-end gap-0.5 text-right tabular-nums">
          <span className="text-xs font-semibold text-ink">{running ? formatCPU(p.latest.cpuPercent) : "—"}</span>
          <span className="text-[11px] text-ink-3">{running ? formatBytes(p.latest.memBytes) : stateLabel(p.state, p.healthState)}</span>
        </span>
      </button>

      {p.kind === "service" && running && onOpenWeb && (
        <button
          type="button"
          disabled={busy}
          onClick={onOpenWeb}
          className="g-press inline-flex h-7 shrink-0 items-center gap-0.5 rounded-md border border-edge bg-paper px-2 text-[11px] font-medium text-ink whitespace-nowrap hover:g-picked disabled:opacity-45"
        >
          <span>{t("procs.openWeb")}</span>
          <ArrowUpRight size={11} />
        </button>
      )}
    </div>
  );
}

function ContainerCard({
  p,
  busy,
  onInspect,
  onStart,
  onStop,
  onRestart,
  onOpenWeb,
  onHandToChat,
  onOpenChannel,
}: {
  p: ManagedProc;
  busy: boolean;
  onInspect: () => void;
  onStart?: () => void;
  onStop?: () => void;
  onRestart?: () => void;
  onOpenWeb?: () => void;
  onHandToChat?: () => void;
  onOpenChannel: (id: string) => void;
}) {
  const running = p.state === "running" || p.state === "starting";
  const failed = p.state === "failed";
  const uptime = running ? formatUptime(p.startedAt) : "";
  const rLabel = restartLabel(p.restart);
  const displayName = p.kind === "tunnel" ? t("procs.tunnel") : p.name;

  const sparkTone = failed ? "var(--err)" : p.kind === "agent" ? "var(--ink-2)" : "var(--run)";

  const subtitle =
    p.kind === "self"
      ? [p.version, p.pid ? `#${p.pid}` : "", uptime].filter(Boolean).join(" · ")
      : p.kind === "service"
        ? [p.mode === "console" ? t("procs.preset.console") : p.web ? t("procs.preset.web") : p.port ? "" : t("procs.preset.script"), rLabel, uptime].filter(Boolean).join(" · ")
        : p.kind === "agent"
          ? [p.busy ? t("procs.busy") : t("procs.running"), p.pid ? `#${p.pid}` : "", uptime].filter(Boolean).join(" · ")
          : [p.pid ? `#${p.pid}` : "", uptime].filter(Boolean).join(" · ");

  const onDragStart = (e: DragEvent<HTMLDivElement>) => {
    e.dataTransfer.setData(PROC_DRAG, JSON.stringify({ id: p.id, name: displayName }));
    e.dataTransfer.setData("text/plain", procLink(displayName, p.id));
    e.dataTransfer.effectAllowed = "copy";
    setProcDragging({ id: p.id, name: displayName });
  };

  const onDragEnd = () => {
    setProcDragging(null);
  };

  return (
    <div
      draggable
      onDragStart={onDragStart}
      onDragEnd={onDragEnd}
      title={t("procs.dragToChat")}
      className={cn(
        "group/card flex cursor-grab flex-col gap-2 rounded-xl bg-paper px-2.5 py-2.5 shadow-[0_0_0_0.5px_var(--edge),0_1px_2px_oklch(0_0_0/0.03)] transition-shadow active:cursor-grabbing hover:shadow-[0_0_0_0.5px_oklch(0_0_0/0.14),0_4px_12px_oklch(0_0_0/0.06)]",
        failed && "shadow-[0_0_0_1px_color-mix(in_oklch,var(--err)_35%,transparent),0_2px_8px_color-mix(in_oklch,var(--err)_8%,transparent)]",
      )}
    >
      {/* Top identity row (clickable to open workbench) */}
      <button
        type="button"
        onClick={onInspect}
        className="group flex w-full items-start gap-2 text-left outline-none"
      >
        <span className="relative grid size-7 shrink-0 place-items-center rounded-lg bg-fill/75 text-ink">
          {p.kind === "self" ? (
            <IrMark size={16} className="text-ink" />
          ) : p.kind === "agent" && p.session ? (
            <Face id={p.session} agent={(p.agent as Agent) || "claude"} size={22} />
          ) : p.web ? (
            <MonitorCodeIcon size={15} />
          ) : (
            <TerminalIcon size={15} />
          )}
          <span
            aria-hidden
            className={cn("absolute -right-0.5 -bottom-0.5 size-2 rounded-full ring-2 ring-paper", stateDot(p.state, p.healthState))}
          />
        </span>

        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-1">
            <span className="truncate text-[13px] font-semibold text-ink">{displayName}</span>
            {p.port ? <span className="shrink-0 font-mono text-[10px] text-ink-2">:{p.port}</span> : null}
            {p.agent && <span className="shrink-0 text-[10px] text-ink-3">{p.agent}</span>}
            <span className="ml-auto flex shrink-0 items-center text-ink-4">
              <GripVertical size={11} className="opacity-0 transition-opacity group-hover/card:opacity-65" aria-hidden="true" />
              <ChevronRight size={12} className="transition-transform group-hover:translate-x-0.5 group-hover:text-ink-2" />
            </span>
          </div>
          <div className="mt-0.5 flex items-center gap-1.5 truncate text-[10.5px] text-ink-3 tabular-nums">
            <span className="truncate">{subtitle || stateLabel(p.state, p.healthState)}</span>
            {failed && (
              <span className="shrink-0 font-medium text-err">
                {p.exitCode !== undefined && p.exitCode !== null ? `exit ${p.exitCode}` : t("procs.failed")}
              </span>
            )}
            {p.restartRequired && <span className="shrink-0 font-medium text-need">{t("procs.restartRequired")}</span>}
          </div>
        </div>
      </button>

      {/* Clean inline telemetry directly on card surface (no gray block) */}
      <div className="flex items-center justify-between gap-2 px-0.5">
        <div className="flex items-baseline gap-2.5 text-[11px] tabular-nums">
          <span className="text-ink-3">
            CPU <span className="font-semibold text-ink">{running ? formatCPU(p.latest.cpuPercent) : "—"}</span>
          </span>
          <span className="text-ink-3">
            <span className="font-semibold text-ink">{running ? formatBytes(p.latest.memBytes) : stateLabel(p.state, p.healthState)}</span>
          </span>
        </div>
        <MiniSparkline series={p.history} tone={sparkTone} width={52} height={18} />
      </div>

      {/* Footer actions */}
      <div className="flex items-center gap-1 border-t border-edge/60 pt-1.5">
        {p.kind === "self" && (
          <span className="truncate text-[10.5px] font-medium text-run">{t("procs.healthy")}</span>
        )}

        {p.kind === "agent" && p.channels && p.channels.length > 0 && (
          <div className="flex min-w-0 flex-1 items-center gap-1 overflow-hidden">
            {p.channels.slice(0, 1).map((ch) => (
              <button
                key={ch.id}
                type="button"
                onClick={() => onOpenChannel(ch.id)}
                className={cn(
                  "g-press max-w-28 truncate rounded px-1.5 py-0.5 text-[10.5px] text-ink-2 hover:g-picked hover:text-ink",
                  ch.archived && "text-ink-4",
                )}
              >
                {ch.name}
              </button>
            ))}
          </div>
        )}

        {p.kind === "service" && running && onOpenWeb && (
          <button
            type="button"
            disabled={busy}
            onClick={onOpenWeb}
            className="g-press inline-flex h-6 items-center gap-0.5 rounded-md border border-edge bg-paper px-1.5 text-[10.5px] font-medium text-ink hover:g-picked disabled:opacity-45"
          >
            <span>{t("procs.openWeb")}</span>
            <ArrowUpRight size={10} />
          </button>
        )}

        {p.kind === "service" && !running && onStart && (
          <button
            type="button"
            disabled={busy}
            onClick={onStart}
            className="g-press inline-flex h-6 items-center gap-1 rounded-md bg-ink px-2 text-[10.5px] font-medium text-on-ink hover:opacity-92 disabled:opacity-45"
          >
            <Play size={9} fill="currentColor" />
            <span>{t("procs.start")}</span>
          </button>
        )}

        <div className="ml-auto flex shrink-0 items-center gap-1">
          {onHandToChat && (
            <Tip label={t("procs.sendToChat")} side="bottom">
              <button
                type="button"
                aria-label={t("procs.sendToChat")}
                onClick={onHandToChat}
                className="g-press grid size-6 place-items-center rounded-md text-ink-3 hover:g-picked hover:text-ink"
              >
                <SendHorizontal size={11} />
              </button>
            </Tip>
          )}
          <button
            type="button"
            onClick={onInspect}
            className="g-press h-6 rounded-md px-1.5 text-[10.5px] text-ink-2 hover:g-picked hover:text-ink"
          >
            {p.kind === "service" ? t("procs.console") : t("procs.logs")}
          </button>
          {p.kind === "service" && running && onRestart && (
            <Tip label={t("procs.restart")} side="bottom">
              <button
                type="button"
                aria-label={t("procs.restart")}
                disabled={busy}
                onClick={onRestart}
                className="g-press grid size-6 place-items-center rounded-md text-ink-3 hover:g-picked hover:text-ink disabled:opacity-45"
              >
                <RotateCw size={11} />
              </button>
            </Tip>
          )}
          {running && onStop && (
            <Tip label={t("procs.stop")} side="bottom">
              <button
                type="button"
                aria-label={t("procs.stop")}
                disabled={busy}
                onClick={onStop}
                className="g-press grid size-6 place-items-center rounded-md text-ink-3 hover:g-picked hover:text-err disabled:opacity-45"
              >
                <Square size={9} fill="currentColor" />
              </button>
            </Tip>
          )}
        </div>
      </div>
    </div>
  );
}

/** MCSM-style Instance Workbench sliding inside the same floating panel. */
function InstanceWorkbench({
  p,
  tab,
  onTab,
  onBack,
  busy,
  onStart,
  onStop,
  onRestart,
  onDelete,
  onOpenWeb,
  onHandToChat,
  onSaved,
}: {
  p: ManagedProc;
  tab: "console" | "config";
  onTab: (tab: "console" | "config") => void;
  onBack: () => void;
  busy: boolean;
  onStart: () => void;
  onStop: () => void;
  onRestart: () => void;
  onDelete: () => void;
  onOpenWeb?: () => void;
  onHandToChat?: () => void;
  onSaved: () => void;
}) {
  const running = p.state === "running" || p.state === "starting";
  const uptime = running ? formatUptime(p.startedAt) : "";
  const isService = p.kind === "service";

  // Live SSE console stream state
  const [logLines, setLogLines] = useState<{ stream: "out" | "err"; text: string }[]>([]);
  const [streamFilter, setStreamFilter] = useState<"all" | "err">("all");
  const [sseLive, setSseLive] = useState(false);
  const [stdinText, setStdinText] = useState("");
  const [sendingStdin, setSendingStdin] = useState(false);
  const logBoxRef = useRef<HTMLPreElement>(null);

  // Fallback query for read-only / environments where EventSource isn't available.
  const canStream = p.kind === "self" || !!p.dir;
  const fallbackLogs = useQuery({
    queryKey: ["proc-logs", p.id],
    queryFn: () => api.procLogs(p.id, { tail: 200, stream: "all" }),
    enabled: canStream && !sseLive && tab === "console",
    meta: { inside: true },
  });

  useEffect(() => {
    setLogLines([]);
    setSseLive(false);
    if (!canStream || tab !== "console" || typeof EventSource === "undefined") return;
    let connectedOnce = false;
    let replaceNext = false;
    const es = new EventSource(api.procLogsStreamURL(p.id, 200));
    es.onopen = () => {
      setSseLive(true);
      if (connectedOnce) replaceNext = true;
      connectedOnce = true;
    };
    es.onmessage = (ev) => {
      try {
        const chunk = JSON.parse(ev.data) as { stream?: "out" | "err"; text?: string };
        if (!chunk.text) return;
        const stream: "out" | "err" = chunk.stream === "err" ? "err" : "out";
        const reset = replaceNext;
        replaceNext = false;
        setLogLines((prev) => {
          const next = reset ? [{ stream, text: chunk.text! }] : [...prev, { stream, text: chunk.text! }];
          return next.length > 400 ? next.slice(-400) : next;
        });
      } catch {
        // Ignore malformed SSE chunks.
      }
    };
    es.onerror = () => {
      setSseLive(false);
      replaceNext = true;
    };
    return () => {
      es.close();
    };
  }, [canStream, p.id, tab]);

  useEffect(() => {
    const el = logBoxRef.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, [logLines.length]);

  const sendStdin = async (e: FormEvent) => {
    e.preventDefault();
    const text = stdinText.trim();
    if (!text) return;
    setSendingStdin(true);
    try {
      await api.procStdin(p.id, text);
      setLogLines((prev) => [...prev, { stream: "out", text: `> ${text}\n` }]);
      setStdinText("");
    } catch (err) {
      toast(t("err.action"), { error: true, description: errText(err) });
    } finally {
      setSendingStdin(false);
    }
  };

  // Config editor state
  const [name, setName] = useState(p.name);
  const [cmdLine, setCmdLine] = useState(formatArgv(p.argv));
  const [cwd, setCwd] = useState(p.cwd ?? "");
  const [port, setPort] = useState(p.port ? String(p.port) : "");
  const [mode, setMode] = useState<"service" | "console">(p.mode === "console" ? "console" : "service");
  const [health, setHealth] = useState(p.health ?? "");
  const [stopCmd, setStopCmd] = useState(p.stopCmd ?? "");
  const [restart, setRestart] = useState<"no" | "on-failure" | "always">((p.restart as "no" | "on-failure" | "always") || "no");
  const [envText, setEnvText] = useState(formatEnvLines(p.env));
  const [secretsText, setSecretsText] = useState((p.secrets ?? []).join(", "));
  const [saving, setSaving] = useState(false);
  const [pendingConfirm, setPendingConfirm] = useState("");
  const [armedDelete, setArmedDelete] = useState(false);

  const saveConfig = async (e: FormEvent) => {
    e.preventDefault();
    const argv = parseArgv(cmdLine);
    if (!argv.length) return;
    const portNum = port.trim() ? Number.parseInt(port.trim(), 10) : 0;
    if (Number.isNaN(portNum) || portNum < 0 || portNum > 65535) {
      toast(t("err.action"), { error: true, description: "Port must be 1..65535" });
      return;
    }
    setSaving(true);
    try {
      const res = await api.patchProc(p.id, {
        name: name.trim() || p.name,
        argv,
        cwd: cwd.trim(),
        port: portNum,
        mode,
        health: health.trim(),
        stop_cmd: stopCmd.trim(),
        restart,
        env: parseEnvLines(envText),
        secrets: parseSecretsList(secretsText),
        ...(pendingConfirm ? { confirm: pendingConfirm } : {}),
      });
      if ("need" in res) {
        setPendingConfirm(res.need.id);
        toast(t("procs.needApproval"));
        return;
      }
      setPendingConfirm("");
      toast(t("procs.saved"));
      onSaved();
    } catch (err) {
      toast(t("err.action"), { error: true, description: errText(err) });
    } finally {
      setSaving(false);
    }
  };

  const renderedLogs = useMemo(() => {
    if (logLines.length > 0) {
      return logLines.filter((l) => streamFilter === "all" || l.stream === "err");
    }
    const out: { stream: "out" | "err"; text: string }[] = [];
    if (streamFilter === "all" && fallbackLogs.data?.out) out.push({ stream: "out", text: fallbackLogs.data.out });
    if (fallbackLogs.data?.err) out.push({ stream: "err", text: fallbackLogs.data.err });
    return out;
  }, [logLines, streamFilter, fallbackLogs.data]);

  const modeOpts: ChooseOption[] = [
    { value: "service", label: t("procs.mode.service") },
    { value: "console", label: t("procs.mode.console") },
  ];
  const healthOpts: ChooseOption[] = [
    { value: "", label: t("procs.health.none") },
    { value: "port", label: t("procs.health.port") },
    { value: "http:/health", label: t("procs.health.http") },
  ];
  const restartOpts: ChooseOption[] = [
    { value: "no", label: t("procs.restart.no") },
    { value: "on-failure", label: t("procs.restart.onFailure") },
    { value: "always", label: t("procs.restart.always") },
  ];

  return (
    <div className="g-slide flex min-h-0 flex-1 flex-col">
      {/* Detail Top Bar */}
      <div className="flex shrink-0 flex-wrap items-center gap-2 border-b border-edge px-3 py-2">
        <button
          type="button"
          onClick={onBack}
          className="g-press inline-flex h-7 items-center gap-1 rounded-md border border-edge bg-paper px-2 text-xs text-ink-2 hover:g-picked hover:text-ink"
        >
          <ArrowLeft size={12} />
          <span>{t("procs.all")}</span>
        </button>
        <span aria-hidden className={cn("size-2 shrink-0 rounded-full", stateDot(p.state, p.healthState))} />
        <span className="truncate text-sm font-semibold text-ink">{p.kind === "tunnel" ? t("procs.tunnel") : p.name}</span>
        {p.port ? <span className="rounded bg-fill px-1.5 py-0.5 font-mono text-[11px] text-ink-2">:{p.port}</span> : null}
        {p.version && <span className="rounded bg-fill px-1.5 py-0.5 font-mono text-[11px] text-ink-3">{p.version}</span>}

        <div className="ml-auto flex items-center gap-1.5">
          {onHandToChat && (
            <Tip label={t("procs.sendToChat")} side="bottom">
              <button
                type="button"
                onClick={onHandToChat}
                className="g-press inline-flex h-7 items-center gap-1 rounded-md border border-edge bg-paper px-2 text-xs text-ink-2 hover:g-picked hover:text-ink"
              >
                <SendHorizontal size={11} />
                <span className="hidden sm:inline">{t("procs.sendToChat")}</span>
              </button>
            </Tip>
          )}
          {running && onOpenWeb && (
            <button
              type="button"
              onClick={onOpenWeb}
              className="g-press inline-flex h-7 items-center gap-1 rounded-md border border-edge bg-paper px-2.5 text-xs font-medium text-ink hover:g-picked"
            >
              <span>{t("procs.openWeb")}</span>
              <ArrowUpRight size={12} />
            </button>
          )}
          {isService && !running && (
            <button
              type="button"
              disabled={busy}
              onClick={onStart}
              className="g-press inline-flex h-7 items-center gap-1 rounded-md bg-ink px-2.5 text-xs font-medium text-on-ink hover:opacity-92 disabled:opacity-45"
            >
              <Play size={11} fill="currentColor" />
              <span>{t("procs.start")}</span>
            </button>
          )}
          {isService && running && (
            <button
              type="button"
              disabled={busy}
              onClick={onRestart}
              className="g-press inline-flex h-7 items-center gap-1 rounded-md border border-edge bg-paper px-2.5 text-xs text-ink-2 hover:g-picked hover:text-ink disabled:opacity-45"
            >
              <RotateCw size={11} />
              <span>{t("procs.restart")}</span>
            </button>
          )}
          {(isService || p.kind === "agent") && running && (
            <button
              type="button"
              disabled={busy}
              onClick={onStop}
              className="g-press inline-flex h-7 items-center gap-1 rounded-md border border-err/30 bg-err/8 px-2.5 text-xs font-medium text-err hover:bg-err/15 disabled:opacity-45"
            >
              <Square size={10} fill="currentColor" />
              <span>{t("procs.stop")}</span>
            </button>
          )}
          <IconKey label={t("nav.close")} onClick={closeProcs} className="size-7">
            <X size={14} />
          </IconKey>
        </div>
      </div>

      {/* Tabs + Quick Dir/Terminal Shortcuts */}
      <div className="flex shrink-0 items-center gap-3 border-b border-edge px-3.5">
        <button
          type="button"
          onClick={() => onTab("console")}
          className={cn(
            "border-b-2 py-2 text-xs transition-colors",
            tab === "console" ? "border-ink font-semibold text-ink" : "border-transparent text-ink-3 hover:text-ink",
          )}
        >
          {t("procs.console")}
        </button>
        {isService && (
          <button
            type="button"
            onClick={() => onTab("config")}
            className={cn(
              "border-b-2 py-2 text-xs transition-colors",
              tab === "config" ? "border-ink font-semibold text-ink" : "border-transparent text-ink-3 hover:text-ink",
            )}
          >
            {t("procs.config")}
          </button>
        )}
        <div className="ml-auto flex items-center gap-1.5 py-1.5">
          {p.cwd && (
            <>
              <button
                type="button"
                onClick={() => {
                  closeProcs();
                  createAt({ path: p.cwd! });
                }}
                className="g-press inline-flex h-6.5 items-center gap-1 rounded-md border border-edge bg-paper px-2 text-[11px] text-ink-2 hover:g-picked hover:text-ink"
              >
                <FolderOpen size={11} />
                <span>{t("procs.openDir")}</span>
              </button>
              <button
                type="button"
                onClick={() => {
                  closeProcs();
                  void openTermAt(p.cwd!);
                }}
                className="g-press inline-flex h-6.5 items-center gap-1 rounded-md border border-edge bg-paper px-2 text-[11px] text-ink-2 hover:g-picked hover:text-ink"
              >
                <TerminalIcon size={11} />
                <span>{t("procs.openTerm")}</span>
              </button>
            </>
          )}
        </div>
      </div>

      {tab === "console" ? (
        <div className="flex min-h-0 flex-1 flex-col gap-2.5 p-3.5">
          {/* 4-card KPI strip */}
          <div className="grid shrink-0 grid-cols-2 gap-2 sm:grid-cols-4">
            <div className="rounded-lg border border-edge bg-fill/55 px-2.5 py-1.5">
              <div className="text-[10px] text-ink-3">CPU · {t("procs.count", { n: p.latest.procs || (running ? 1 : 0) })}</div>
              <div className="mt-0.5 flex items-center justify-between gap-2">
                <span className="text-sm font-semibold text-ink tabular-nums">{running ? formatCPU(p.latest.cpuPercent) : "—"}</span>
                <MiniSparkline series={p.history} width={48} height={16} />
              </div>
            </div>
            <div className="rounded-lg border border-edge bg-fill/55 px-2.5 py-1.5">
              <div className="text-[10px] text-ink-3">{t("procs.memory")}</div>
              <div className="mt-0.5 text-sm font-semibold text-ink tabular-nums">{running ? formatBytes(p.latest.memBytes) : "—"}</div>
            </div>
            <div className="rounded-lg border border-edge bg-fill/55 px-2.5 py-1.5">
              <div className="text-[10px] text-ink-3">{t("procs.health")}</div>
              <div className={cn("mt-0.5 text-sm font-semibold", p.state === "failed" ? "text-err" : running ? "text-run" : "text-ink-3")}>
                {stateLabel(p.state, p.healthState)}
              </div>
            </div>
            <div className="rounded-lg border border-edge bg-fill/55 px-2.5 py-1.5">
              <div className="text-[10px] text-ink-3">{t("procs.uptime")}</div>
              <div className="mt-0.5 text-sm font-semibold text-ink tabular-nums">{uptime || (p.pid ? `#${p.pid}` : "—")}</div>
            </div>
          </div>

          {/* Live Console */}
          {canStream ? (
            <div className="flex min-h-56 flex-1 flex-col overflow-hidden rounded-lg border border-edge bg-[#16171b] text-[#d8dce6]">
              <div className="flex h-8 shrink-0 items-center gap-2 border-b border-white/10 px-2.5 text-[11px] text-white/65">
                <span className="flex items-center gap-1.5">
                  <span aria-hidden className={cn("size-1.5 rounded-full", sseLive ? "bg-run" : "bg-white/35")} />
                  <span>{t("procs.liveStream")}</span>
                </span>
                <div className="ml-2 flex items-center gap-1">
                  <button
                    type="button"
                    onClick={() => setStreamFilter("all")}
                    className={cn("rounded px-1.5 py-0.5 text-[10.5px]", streamFilter === "all" ? "bg-white/14 text-white" : "hover:text-white")}
                  >
                    {t("procs.all")}
                  </button>
                  <button
                    type="button"
                    onClick={() => setStreamFilter("err")}
                    className={cn("rounded px-1.5 py-0.5 text-[10.5px]", streamFilter === "err" ? "bg-white/14 text-white" : "hover:text-white")}
                  >
                    stderr
                  </button>
                </div>
                <button
                  type="button"
                  onClick={() => setLogLines([])}
                  className="ml-auto rounded px-1.5 py-0.5 text-[10.5px] hover:bg-white/10 hover:text-white"
                >
                  {t("procs.clearConsole")}
                </button>
              </div>
              <pre
                ref={logBoxRef}
                className="no-bar m-0 min-h-0 flex-1 overflow-auto px-3 py-2 font-mono text-[11.5px] leading-[1.6] break-all whitespace-pre-wrap select-text"
              >
                {renderedLogs.length === 0 ? (
                  <span className="text-white/40">{t("procs.noLogs")}</span>
                ) : (
                  renderedLogs.map((l, i) => (
                    <span key={i} className={l.stream === "err" ? "text-[#ff8f85]" : undefined}>
                      {l.text}
                    </span>
                  ))
                )}
              </pre>
              {isService && (
                <form
                  onSubmit={(e) => void sendStdin(e)}
                  className="flex h-9 shrink-0 items-center gap-2 border-t border-white/10 bg-white/4 px-2.5"
                >
                  <span className="font-mono text-xs font-bold text-run">&gt;</span>
                  <input
                    type="text"
                    disabled={!running || p.mode !== "console" || sendingStdin}
                    value={stdinText}
                    onChange={(e) => setStdinText(e.target.value)}
                    placeholder={p.mode === "console" ? t("procs.stdinPlaceholder") : t("procs.stdinReadOnly")}
                    className="min-w-0 flex-1 bg-transparent font-mono text-xs text-white placeholder:text-white/35 outline-none disabled:opacity-50"
                  />
                  {p.mode === "console" && running && (
                    <button
                      type="submit"
                      disabled={sendingStdin || !stdinText.trim()}
                      className="g-press inline-flex h-6 items-center gap-1 rounded bg-white/14 px-2 text-[11px] text-white hover:bg-white/22 disabled:opacity-40"
                    >
                      <span>{t("procs.stdinSend")}</span>
                      <CornerDownLeft size={10} />
                    </button>
                  )}
                </form>
              )}
            </div>
          ) : (
            <div className="flex flex-1 flex-col items-center justify-center gap-1.5 rounded-lg border border-edge bg-fill/40 p-6 text-xs text-ink-3">
              <IrMark size={24} className="text-ink-2" />
              <span>{t("procs.selfNote")}</span>
              {p.pid ? <span className="font-mono">PID #{p.pid}</span> : null}
            </div>
          )}
        </div>
      ) : (
        /* Config Editor Tab */
        <form onSubmit={(e) => void saveConfig(e)} className="no-bar flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto p-3.5 text-xs">
          <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
            <label className="flex flex-col gap-1">
              <span className="text-[11px] text-ink-3">{t("procs.name")}</span>
              <input
                type="text"
                value={name}
                onChange={(e) => setName(e.target.value)}
                className="h-8 rounded-md border border-edge bg-paper px-2.5 text-xs text-ink outline-none focus:border-ink-3"
              />
            </label>
            <label className="flex flex-col gap-1">
              <span className="text-[11px] text-ink-3">{t("procs.cmd")}</span>
              <input
                type="text"
                required
                value={cmdLine}
                onChange={(e) => setCmdLine(e.target.value)}
                className="h-8 rounded-md border border-edge bg-paper px-2.5 font-mono text-xs text-ink outline-none focus:border-ink-3"
              />
            </label>
            <label className="flex flex-col gap-1">
              <span className="text-[11px] text-ink-3">{t("procs.cwd")}</span>
              <input
                type="text"
                value={cwd}
                onChange={(e) => setCwd(e.target.value)}
                className="h-8 rounded-md border border-edge bg-paper px-2.5 font-mono text-xs text-ink outline-none focus:border-ink-3"
              />
            </label>
            <label className="flex flex-col gap-1">
              <span className="text-[11px] text-ink-3">{t("procs.port")}</span>
              <input
                type="text"
                inputMode="numeric"
                value={port}
                onChange={(e) => setPort(e.target.value)}
                className="h-8 rounded-md border border-edge bg-paper px-2.5 font-mono text-xs text-ink outline-none focus:border-ink-3"
              />
            </label>
            <div className="flex flex-col gap-1">
              <span className="text-[11px] text-ink-3">{t("procs.mode")}</span>
              <Choose align="start" label={t("procs.mode")} value={mode} options={modeOpts} onChange={(v) => setMode(v === "console" ? "console" : "service")} />
            </div>
            <div className="flex flex-col gap-1">
              <span className="text-[11px] text-ink-3">{t("procs.health")}</span>
              <Choose align="start" label={t("procs.health")} value={health} options={healthOpts} onChange={setHealth} />
            </div>
            <div className="flex flex-col gap-1">
              <span className="text-[11px] text-ink-3">{t("procs.restartPolicy")}</span>
              <Choose align="start" label={t("procs.restartPolicy")} value={restart} options={restartOpts} onChange={(v) => setRestart(v as "no" | "on-failure" | "always")} />
            </div>
            <label className="flex flex-col gap-1">
              <span className="text-[11px] text-ink-3">{t("procs.stopCmd")}</span>
              <input
                type="text"
                value={stopCmd}
                onChange={(e) => setStopCmd(e.target.value)}
                placeholder="stop"
                className="h-8 rounded-md border border-edge bg-paper px-2.5 font-mono text-xs text-ink outline-none focus:border-ink-3"
              />
            </label>
          </div>

          <label className="flex flex-col gap-1">
            <span className="text-[11px] text-ink-3">{t("procs.secrets")}</span>
            <input
              type="text"
              value={secretsText}
              onChange={(e) => setSecretsText(e.target.value)}
              placeholder="OPENAI_API_KEY, DATABASE_URL"
              className="h-8 rounded-md border border-edge bg-paper px-2.5 font-mono text-xs text-ink outline-none focus:border-ink-3"
            />
          </label>

          <label className="flex flex-col gap-1">
            <span className="text-[11px] text-ink-3">{t("procs.env")}</span>
            <textarea
              rows={3}
              value={envText}
              onChange={(e) => setEnvText(e.target.value)}
              placeholder="NODE_ENV=production"
              className="rounded-md border border-edge bg-paper p-2 font-mono text-xs text-ink outline-none focus:border-ink-3"
            />
          </label>

          <div className="mt-auto flex items-center justify-between border-t border-edge pt-2.5">
            <button
              type="button"
              onClick={() => {
                if (!armedDelete) return setArmedDelete(true);
                setArmedDelete(false);
                onDelete();
              }}
              className={cn(
                "g-press inline-flex h-7.5 items-center gap-1 rounded-md px-2.5 text-xs",
                armedDelete ? "bg-err text-white" : "text-err hover:bg-err/10",
              )}
            >
              <Trash2 size={12} />
              <span>{armedDelete ? t("procs.confirmDelete") : t("procs.delete")}</span>
            </button>
            <button
              type="submit"
              disabled={saving || !cmdLine.trim()}
              className="g-press h-7.5 rounded-md bg-ink px-3.5 text-xs font-medium text-on-ink hover:opacity-92 disabled:opacity-45"
            >
              {t("procs.save")}
            </button>
          </div>
        </form>
      )}
    </div>
  );
}

/** Create Container view with 3 presets + Directory Auto-Detect + optional channel webpage auto-mount. */
function CreateContainerView({
  currentChannel,
  onBack,
  onCreated,
}: {
  currentChannel: string;
  onBack: () => void;
  onCreated: (p: ManagedProc) => void;
}) {
  const [preset, setPreset] = useState<"web" | "script" | "console">("web");
  const [name, setName] = useState("");
  const [cmdLine, setCmdLine] = useState("");
  const [cwd, setCwd] = useState("");
  const [port, setPort] = useState("");
  const [mode, setMode] = useState<"service" | "console">("service");
  const [health, setHealth] = useState("port");
  const [stopCmd, setStopCmd] = useState("");
  const [restart, setRestart] = useState<"no" | "on-failure" | "always">("on-failure");
  const [secretsText, setSecretsText] = useState("");
  const [mountToChannel, setMountToChannel] = useState(!!currentChannel);
  const [detecting, setDetecting] = useState(false);
  const [detected, setDetected] = useState<ProcDetectedStart[] | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [pendingConfirm, setPendingConfirm] = useState("");

  const applyPreset = (p: "web" | "script" | "console") => {
    setPreset(p);
    if (p === "web") {
      setMode("service");
      setHealth("port");
      setStopCmd("");
    } else if (p === "script") {
      setMode("service");
      setHealth("");
      setStopCmd("");
    } else {
      setMode("console");
      setHealth("");
      setStopCmd("stop");
    }
  };

  const runDetect = async () => {
    if (!cwd.trim()) return;
    setDetecting(true);
    try {
      const res = await api.detectProcs(cwd.trim());
      setDetected(res.items ?? []);
    } catch (err) {
      toast(t("err.action"), { error: true, description: errText(err) });
    } finally {
      setDetecting(false);
    }
  };

  const pickDetected = (it: ProcDetectedStart) => {
    if (!name.trim()) setName(it.name);
    setCmdLine(formatArgv(it.argv));
    setMode(it.mode === "console" ? "console" : "service");
    setPort(it.port ? String(it.port) : "");
    setHealth(it.health ?? "");
    setStopCmd(it.stop_cmd ?? "");
  };

  const onSubmit = async (e: FormEvent) => {
    e.preventDefault();
    const argv = parseArgv(cmdLine);
    if (!argv.length) return;
    const portNum = port.trim() ? Number.parseInt(port.trim(), 10) : 0;
    if (Number.isNaN(portNum) || portNum < 0 || portNum > 65535) {
      toast(t("err.action"), { error: true, description: "Port must be 1..65535" });
      return;
    }
    setSubmitting(true);
    try {
      const res = await api.createProc({
        name: name.trim() || argv[0]!,
        argv,
        cwd: cwd.trim() || undefined,
        port: portNum || undefined,
        mode,
        health: health || undefined,
        stop_cmd: stopCmd.trim() || undefined,
        restart,
        secrets: parseSecretsList(secretsText),
        start: true,
        ...(pendingConfirm ? { confirm: pendingConfirm } : {}),
        ...(mountToChannel && currentChannel && portNum > 0
          ? { mount: { channel: currentChannel, title: name.trim() || argv[0]! } }
          : {}),
      });
      if ("need" in res) {
        setPendingConfirm(res.need.id);
        toast(t("procs.needApproval"));
        return;
      }
      setPendingConfirm("");
      onCreated(res);
    } catch (err) {
      toast(t("err.action"), { error: true, description: errText(err) });
    } finally {
      setSubmitting(false);
    }
  };

  const restartOpts: ChooseOption[] = [
    { value: "no", label: t("procs.restart.no") },
    { value: "on-failure", label: t("procs.restart.onFailure") },
    { value: "always", label: t("procs.restart.always") },
  ];
  const healthOpts: ChooseOption[] = [
    { value: "", label: t("procs.health.none") },
    { value: "port", label: t("procs.health.port") },
    { value: "http:/health", label: t("procs.health.http") },
  ];

  return (
    <div className="g-slide flex min-h-0 flex-1 flex-col">
      <div className="flex shrink-0 items-center gap-2 border-b border-edge px-3 py-2">
        <button
          type="button"
          onClick={onBack}
          className="g-press inline-flex h-7 items-center gap-1 rounded-md border border-edge bg-paper px-2 text-xs text-ink-2 hover:g-picked hover:text-ink"
        >
          <ArrowLeft size={12} />
          <span>{t("procs.all")}</span>
        </button>
        <span className="text-sm font-semibold text-ink">{t("procs.new")}</span>
        <div className="ml-auto">
          <IconKey label={t("nav.close")} onClick={closeProcs} className="size-7">
            <X size={14} />
          </IconKey>
        </div>
      </div>

      <form onSubmit={(e) => void onSubmit(e)} className="no-bar flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto p-3.5 text-xs">
        {/* Presets */}
        <div className="flex flex-wrap items-center gap-1.5">
          {(
            [
              { id: "web", label: t("procs.preset.web"), icon: <MonitorCodeIcon size={13} /> },
              { id: "script", label: t("procs.preset.script"), icon: <TerminalIcon size={13} /> },
              { id: "console", label: t("procs.preset.console"), icon: <TerminalIcon size={13} /> },
            ] as const
          ).map((item) => (
            <button
              key={item.id}
              type="button"
              onClick={() => applyPreset(item.id)}
              className={cn(
                "g-press inline-flex h-7.5 items-center gap-1.5 rounded-lg border border-edge px-2.5 text-xs",
                preset === item.id ? "g-picked border-ink/25 font-semibold text-ink" : "bg-paper text-ink-2 hover:text-ink",
              )}
            >
              {item.icon}
              <span>{item.label}</span>
            </button>
          ))}
        </div>

        {/* Directory + Auto-Detect */}
        <div className="flex flex-col gap-1.5">
          <div className="flex items-center gap-1.5">
            <input
              type="text"
              value={cwd}
              onChange={(e) => setCwd(e.target.value)}
              placeholder={t("procs.cwd")}
              className="h-8 min-w-0 flex-1 rounded-md border border-edge bg-paper px-2.5 font-mono text-xs text-ink outline-none focus:border-ink-3"
            />
            <button
              type="button"
              disabled={!cwd.trim() || detecting}
              onClick={() => void runDetect()}
              className="g-press inline-flex h-8 shrink-0 items-center gap-1 rounded-md border border-edge bg-paper px-2.5 text-xs text-ink-2 hover:g-picked hover:text-ink disabled:opacity-45"
            >
              <Search size={12} />
              <span>{t("procs.detect")}</span>
            </button>
          </div>
          {detected !== null && (
            <div className="flex flex-wrap items-center gap-1.5">
              {detected.length === 0 ? (
                <span className="text-[11px] text-ink-3">{t("procs.detectEmpty")}</span>
              ) : (
                detected.map((it, idx) => (
                  <button
                    key={`${it.source}-${idx}`}
                    type="button"
                    onClick={() => pickDetected(it)}
                    className="g-press inline-flex items-center gap-1.5 rounded-md border border-edge bg-fill/70 px-2 py-1 text-[11px] text-ink hover:g-picked"
                  >
                    <span className="font-mono font-medium">{it.label}</span>
                    {it.port ? <span className="font-mono text-ink-3">:{it.port}</span> : null}
                    <span className="text-ink-3">{it.source}</span>
                  </button>
                ))
              )}
            </div>
          )}
        </div>

        <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
          <input
            type="text"
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder={t("procs.name")}
            className="h-8 rounded-md border border-edge bg-paper px-2.5 text-xs text-ink outline-none focus:border-ink-3"
          />
          <input
            type="text"
            required
            value={cmdLine}
            onChange={(e) => setCmdLine(e.target.value)}
            placeholder={t("procs.cmd")}
            className="h-8 rounded-md border border-edge bg-paper px-2.5 font-mono text-xs text-ink outline-none focus:border-ink-3"
          />
          <input
            type="text"
            inputMode="numeric"
            value={port}
            onChange={(e) => setPort(e.target.value)}
            placeholder={t("procs.port")}
            className="h-8 rounded-md border border-edge bg-paper px-2.5 font-mono text-xs text-ink outline-none focus:border-ink-3"
          />
          <Choose align="start" label={t("procs.restartPolicy")} value={restart} options={restartOpts} onChange={(v) => setRestart(v as "no" | "on-failure" | "always")} />
          <Choose align="start" label={t("procs.health")} value={health} options={healthOpts} onChange={setHealth} />
          <input
            type="text"
            value={stopCmd}
            onChange={(e) => setStopCmd(e.target.value)}
            placeholder={t("procs.stopCmd")}
            className="h-8 rounded-md border border-edge bg-paper px-2.5 font-mono text-xs text-ink outline-none focus:border-ink-3"
          />
        </div>

        <input
          type="text"
          value={secretsText}
          onChange={(e) => setSecretsText(e.target.value)}
          placeholder={t("procs.secrets")}
          className="h-8 rounded-md border border-edge bg-paper px-2.5 font-mono text-xs text-ink outline-none focus:border-ink-3"
        />

        {currentChannel && port.trim() !== "" && (
          <label className="flex items-center gap-2 text-xs text-ink-2 select-none">
            <input
              type="checkbox"
              checked={mountToChannel}
              onChange={(e) => setMountToChannel(e.target.checked)}
              className="rounded border-edge"
            />
            <span>{t("procs.mountChannel")}</span>
          </label>
        )}

        <div className="mt-auto flex items-center justify-end gap-1.5 border-t border-edge pt-2.5">
          <button type="button" onClick={onBack} className="g-press h-7.5 rounded-md px-3 text-xs text-ink-3 hover:text-ink">
            {t("procs.cancel")}
          </button>
          <button
            type="submit"
            disabled={submitting || !cmdLine.trim()}
            className="g-press h-7.5 rounded-md bg-ink px-3.5 text-xs font-medium text-on-ink hover:opacity-92 disabled:opacity-45"
          >
            {t("procs.create")}
          </button>
        </div>
      </form>
    </div>
  );
}
