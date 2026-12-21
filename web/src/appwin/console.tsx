// Local Console (#console): process tree telemetry (procmon), single-layer 4-module capability
// capsule with left-aligned frosted PopSurface popovers, flat connected servers allocation with
// per-server detail PopSurface, and top bar shortcuts for updates, DND, and #prefs.
import { Popover } from "@base-ui/react/popover";
import {
  Bell,
  BellOff,
  Check,
  ChevronDown,
  ChevronRight,
  CircleArrowUp,
  FolderPlus,
  LoaderCircle,
  Monitor,
  RefreshCw,
  SlidersHorizontal,
} from "lucide-react";
import { useEffect, useMemo, useRef, useState, type CSSProperties } from "react";
import { KIND_HUES } from "../hues";
import { Segmented } from "../segmented";
import { IrMark, PopSurface, Switch, TerminalIcon, cn } from "../ui";
import { WinKeyPair } from "../winkey";
import { ask, clipboardKeys, followTheme, onAnswer, whenReady } from "./bridge";
import { takeAppLang, useWords, w } from "./words";

export type ProcSample = {
  at: number;
  cpuPercent: number;
  memBytes: number;
  readBps: number;
  writeBps: number;
  physReadBps?: number;
  physWriteBps?: number;
  procs: number;
};

export type ProcTarget = {
  id: string;
  name: string;
  kind: "internal" | "service";
  state: string;
  autoStart?: boolean;
  restart?: string;
  cron?: string;
  latest: ProcSample;
  history: ProcSample[];
};

export type ProcSnapshot = {
  at: number;
  total: ProcSample;
  history: ProcSample[];
  targets: ProcTarget[];
};

export type ConsoleAgent = {
  id: string;
  name: string;
  color?: string;
  ready: boolean;
};

export type ConsoleShortcuts = {
  global?: string;
  previous: string;
  next: string;
  digits: string; // "primary" | "alt" | "off"
};

export type ConsoleUpdate = {
  available?: string;
  updating?: boolean;
  pct?: number;
  error?: string;
  notice?: string;
  canRestart?: boolean;
  beta?: boolean;
};

export type ConsolePrefs = {
  theme: string; // "auto" | "light" | "dark"
  fun: boolean;
  lang: string; // "" | "zh" | "en"
  tint: string; // "" | "ink" | "wave" | tag color
  railTint: string; // "" | "ink" | "wave" | tag color
  faceRim: string; // "" | tag color
  zoom: number;
  railAt: string; // "left" | "top"
  railTilt: string; // "left" | "straight" | "right"
  dnd: boolean;
  hideDock: boolean;
  menuBarIcon: boolean;
  menuBarBadge: string; // "number" | "dot" | "off"
  shortcuts: ConsoleShortcuts;
  update: ConsoleUpdate;
};

export type ConsolePeer = {
  url: string;
  name: string;
  title?: string;
  host?: string;
  face?: string;
  rtt?: number;
  online?: boolean;
  loggedIn?: boolean;
  userName?: string;
  userAvatar?: string;
  computer?: string;
  nameNote?: string;
  alwaysAllow?: boolean;
  roots?: string[];
  approvalReminder?: string; // "popup" | "badge" | "silent"
  mentionReminder?: string; // "notification" | "badge" | "silent"
  shell: boolean;
  exec?: boolean;
  icu: boolean;
  agent: boolean;
};

export type ConsoleMods = {
  shell: {
    on: boolean;
    exec: boolean;
    allRoots: boolean;
    roots: string[];
  };
  icu: {
    on: boolean;
    activeWindow?: string;
    tccOk: boolean;
  };
  agent: {
    on: boolean;
    picked: string[];
    activeTurns?: number;
  };
  web: {
    on: boolean;
    addr?: string;
    publicOn: boolean;
    publicUrl?: string;
  };
};

export type ConsoleState = {
  host: string;
  version: string;
  os?: string;
  theme?: string;
  lang?: string;
  mod: ConsoleMods;
  agents: ConsoleAgent[];
  peers: ConsolePeer[];
  proc?: ProcSnapshot;
  prefs?: ConsolePrefs;
};

type MetricKey = "cpu" | "mem" | "read" | "write";
type ModKey = "shell" | "icu" | "agent" | "web";
type CapKey = "shell" | "icu" | "agent";

const AGENT_COLORS: Record<string, string> = KIND_HUES;

const ZERO_SAMPLE: ProcSample = {
  at: 0,
  cpuPercent: 0,
  memBytes: 0,
  readBps: 0,
  writeBps: 0,
  procs: 0,
};

export function defaultPrefs(st?: Partial<ConsoleState>): ConsolePrefs {
  return {
    theme: st?.theme || "auto",
    fun: false,
    lang: st?.lang || "",
    tint: "ink",
    railTint: "wave",
    faceRim: "",
    zoom: 1,
    railAt: "left",
    railTilt: "right",
    dnd: false,
    hideDock: false,
    menuBarIcon: true,
    menuBarBadge: "number",
    shortcuts: { previous: "Ctrl+Shift+Tab", next: "Ctrl+Tab", digits: "primary" },
    update: { canRestart: true },
  };
}

export function emptyConsoleState(): ConsoleState {
  return {
    host: "",
    version: "",
    mod: {
      shell: { on: false, exec: true, allRoots: true, roots: [] },
      icu: { on: false, tccOk: true },
      agent: { on: false, picked: [] },
      web: { on: false, addr: "127.0.0.1:7810", publicOn: false },
    },
    agents: [],
    peers: [],
    prefs: defaultPrefs(),
  };
}

function metricValue(s: ProcSample, m: MetricKey): number {
  switch (m) {
    case "cpu":
      return s.cpuPercent || 0;
    case "mem":
      return (s.memBytes || 0) / (1024 * 1024);
    case "read":
      return (s.readBps || 0) / 1024;
    case "write":
      return (s.writeBps || 0) / 1024;
  }
}

function formatMetric(metric: MetricKey, val: number): { num: string; unit: string } {
  const v = Number.isFinite(val) && val > 0 ? val : 0;
  if (metric === "cpu") return { num: v.toFixed(v >= 10 ? 1 : 2), unit: "%" };
  if (metric === "mem") {
    if (v >= 1024) return { num: (v / 1024).toFixed(2), unit: "GB" };
    return { num: v.toFixed(v >= 100 ? 0 : 1), unit: "MB" };
  }
  if (v >= 1024) return { num: (v / 1024).toFixed(1), unit: "MB/s" };
  return { num: String(Math.round(v)), unit: "KB/s" };
}

function formatMemCompact(bytes: number): string {
  const mb = (bytes || 0) / (1024 * 1024);
  if (mb >= 1024) return `${(mb / 1024).toFixed(2)} GB`;
  return `${mb.toFixed(mb >= 100 ? 0 : 1)} MB`;
}

function portOf(addr?: string): string {
  if (!addr) return "7810";
  const i = addr.lastIndexOf(":");
  return i >= 0 && i < addr.length - 1 ? addr.slice(i + 1) : addr;
}

function initialOf(name: string, host?: string): string {
  const s = (name || host || "?").trim();
  return [...s][0]?.toUpperCase() || "?";
}

function Lamp({ tone }: { tone: "on" | "sleep" | "need" | "off" }) {
  const cls =
    tone === "on"
      ? "bg-(--run)"
      : tone === "sleep"
        ? "bg-(--plus) opacity-55"
        : tone === "need"
          ? "bg-(--need)"
          : "bg-ink-4 opacity-45";
  return <span aria-hidden className={cn("inline-block size-1.5 shrink-0 rounded-full", cls)} />;
}

/** Single-layer capsule segment: zero box-in-box, 50% vertical hairline between segments. */
const CAP_SEG =
  "relative flex flex-1 min-w-0 h-11 items-center justify-center gap-1.5 px-2.5 whitespace-nowrap " +
  "[&+&]:before:absolute [&+&]:before:inset-y-[25%] [&+&]:before:left-0 [&+&]:before:w-px [&+&]:before:bg-edge [&+&]:before:content-['']";

const POP_ROW =
  "flex min-h-[34px] w-full items-center justify-between gap-2.5 rounded-[7px] px-2 text-[13px] text-ink outline-none";

const POP_BTN = cn(POP_ROW, "g-press text-left transition-colors duration-(--dur-1) hover:g-picked");

const DOCK_BTN =
  "g-press inline-flex h-6 shrink-0 items-center gap-[5.5px] rounded-full px-[9px] text-[11.5px] font-medium whitespace-nowrap text-ink-3 transition-[color,background-color,box-shadow] duration-(--dur-1) hover:text-ink-2 disabled:pointer-events-none disabled:opacity-40";

const CHIP_BTN =
  "g-press inline-flex h-[27px] items-center gap-1.5 rounded-full px-2.5 text-xs font-medium whitespace-nowrap text-ink-3 transition-[color,background-color,opacity] duration-(--dur-1) hover:bg-(--fill) hover:text-ink-2 disabled:pointer-events-none disabled:opacity-45";

function sendConsoleMod(payload: Record<string, unknown>) {
  ask("ir:console:mod:" + JSON.stringify(payload));
}

function sendConsolePeer(url: string, cap: CapKey, on: boolean) {
  ask("ir:console:peer:" + JSON.stringify({ url, cap, on }));
}

function TelemetryChart({
  series,
  metric,
  hoverIdx,
  onHover,
}: {
  series: ProcSample[];
  metric: MetricKey;
  hoverIdx: number | null;
  onHover: (idx: number | null) => void;
}) {
  const W = 684;
  const H = 64;
  const padY = 8;

  const points = series.length >= 2 ? series : [series[0] ?? ZERO_SAMPLE, series[0] ?? ZERO_SAMPLE];
  const vals = points.map((s) => metricValue(s, metric));
  const floorMax = metric === "cpu" ? 8 : metric === "mem" ? 60 : 40;
  const maxV = Math.max(floorMax, ...vals) * 1.15;
  const step = W / Math.max(1, vals.length - 1);
  const coords: [number, number][] = vals.map((v, i) => [
    i * step,
    H - padY - (Math.max(0, v) / maxV) * (H - padY * 2),
  ]);

  let d = `M ${coords[0][0].toFixed(1)} ${coords[0][1].toFixed(1)}`;
  for (let i = 0; i < coords.length - 1; i++) {
    const [x1, y1] = coords[i];
    const [x2, y2] = coords[i + 1];
    const cx = ((x1 + x2) / 2).toFixed(1);
    d += ` C ${cx} ${y1.toFixed(1)}, ${cx} ${y2.toFixed(1)}, ${x2.toFixed(1)} ${y2.toFixed(1)}`;
  }

  const last = coords[coords.length - 1];
  const hi = hoverIdx !== null ? Math.max(0, Math.min(coords.length - 1, hoverIdx)) : null;
  const hPt = hi !== null ? coords[hi] : null;
  const hFmt = hi !== null ? formatMetric(metric, vals[hi]) : null;
  const latestAt = points[points.length - 1]?.at || 0;
  const hoverAt = hi !== null ? points[hi]?.at || 0 : 0;
  const secAgo =
    hi !== null
      ? latestAt > 0 && hoverAt > 0
        ? Math.max(0, Math.round((latestAt - hoverAt) / 1000))
        : (vals.length - 1 - hi) * 2
      : 0;

  return (
    <div
      className="relative h-[68px] w-full cursor-crosshair"
      onMouseMove={(ev) => {
        const r = ev.currentTarget.getBoundingClientRect();
        if (r.width <= 0) return;
        const ratio = Math.max(0, Math.min(1, (ev.clientX - r.left) / r.width));
        const idx = Math.round(ratio * (points.length - 1));
        if (hoverIdx !== idx) onHover(idx);
      }}
      onMouseLeave={() => onHover(null)}
    >
      <svg className="h-full w-full overflow-visible" viewBox={`0 0 ${W} ${H}`} preserveAspectRatio="none">
        <defs>
          <linearGradient id="irConsoleLine" x1="0" y1="0" x2="1" y2="0">
            <stop offset="0%" stopColor="var(--ink)" stopOpacity="0" />
            <stop offset="12%" stopColor="var(--ink)" stopOpacity="0.35" />
            <stop offset="92%" stopColor="var(--ink)" stopOpacity="0.7" />
            <stop offset="100%" stopColor="var(--ink)" stopOpacity="0.9" />
          </linearGradient>
          <linearGradient id="irConsoleFill" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor="var(--ink)" stopOpacity="0.065" />
            <stop offset="100%" stopColor="var(--ink)" stopOpacity="0" />
          </linearGradient>
        </defs>
        <line x1="0" y1={H - padY} x2={W} y2={H - padY} stroke="var(--edge)" strokeWidth="1" />
        <path d={`${d} L ${W} ${H - padY} L 0 ${H - padY} Z`} fill="url(#irConsoleFill)" />
        <path d={d} fill="none" stroke="url(#irConsoleLine)" strokeWidth="1.75" strokeLinecap="round" />
        <circle cx={last[0]} cy={last[1]} r="3.2" fill="var(--paper)" stroke="var(--ink)" strokeWidth="2" />
        {hPt && hFmt && (
          <>
            <line
              x1={hPt[0]}
              y1="4"
              x2={hPt[0]}
              y2={H - padY}
              stroke="var(--ink)"
              strokeOpacity="0.18"
              strokeWidth="1"
            />
            <circle cx={hPt[0]} cy={hPt[1]} r="3.5" fill="var(--ink)" stroke="var(--paper)" strokeWidth="1.5" />
            <text
              x={Math.min(W - 52, Math.max(52, hPt[0]))}
              y="11"
              textAnchor="middle"
              fill="var(--ink-2)"
              fontSize="11"
              fontWeight="500"
            >
              {secAgo === 0 ? w("此刻") : w("{n}s 前", { n: secAgo })} {hFmt.num} {hFmt.unit}
            </text>
          </>
        )}
      </svg>
    </div>
  );
}

/** Inline-editable text value inside the per-server detail PopSurface. */
function InlineEditField({
  value,
  placeholder,
  ariaLabel,
  onSave,
  alignRight,
  bold,
}: {
  value: string;
  placeholder: string;
  ariaLabel: string;
  onSave: (next: string) => void;
  alignRight?: boolean;
  bold?: boolean;
}) {
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState(value);

  useEffect(() => {
    if (!editing) setDraft(value);
  }, [value, editing]);

  const commit = () => {
    setEditing(false);
    const trimmed = draft.trim();
    if (trimmed !== value) onSave(trimmed);
  };

  if (editing) {
    return (
      <input
        autoFocus
        aria-label={ariaLabel}
        value={draft}
        onChange={(e) => setDraft(e.target.value)}
        onKeyDown={(e) => {
          clipboardKeys(e, setDraft);
          if (e.key === "Enter") {
            e.preventDefault();
            commit();
          } else if (e.key === "Escape") {
            e.preventDefault();
            e.stopPropagation();
            setDraft(value);
            setEditing(false);
          }
        }}
        onBlur={commit}
        placeholder={placeholder}
        maxLength={40}
        className={cn(
          "no-ring h-7 min-w-0 rounded-sm g-field px-1.5 text-[13px] select-text",
          alignRight ? "w-36 text-right" : "w-full",
          bold && "font-semibold",
        )}
      />
    );
  }

  return (
    <button
      type="button"
      aria-label={ariaLabel}
      onClick={() => setEditing(true)}
      className={cn(
        "g-press max-w-full truncate rounded-md px-1.5 py-0.5 transition-colors duration-(--dur-1) hover:g-picked",
        alignRight ? "max-w-[152px] text-right text-[13px] text-ink-2 hover:text-ink" : "-mx-1.5 text-left",
        bold ? "text-sm font-semibold text-ink" : "text-[13px]",
      )}
    >
      {value || placeholder || "—"}
    </button>
  );
}

/** Per-server desktop detail PopSurface: alias, remote computer name, reminders, exec/alwaysAllow,
 *  per-server folder roots, and two-step server removal. */
function PeerDetailContent({
  peer,
  hostName,
  onPatchPeer,
  onRemoved,
}: {
  peer: ConsolePeer;
  hostName: string;
  onPatchPeer: (url: string, patch: Partial<ConsolePeer>) => void;
  onRemoved: () => void;
}) {
  const [armedRoot, setArmedRoot] = useState<string>("");
  const [armedRemove, setArmedRemove] = useState(false);

  useEffect(() => {
    setArmedRoot("");
    setArmedRemove(false);
  }, [peer.url]);

  useEffect(() => {
    if (!armedRemove) return;
    const t = setTimeout(() => setArmedRemove(false), 4000);
    return () => clearTimeout(t);
  }, [armedRemove]);

  const roots = peer.roots ?? [];
  const terms = (patch: Record<string, unknown>) => {
    ask("ir:set:" + JSON.stringify({ url: peer.url, ...patch }));
  };

  const anyCap = peer.shell || peer.icu || peer.agent;
  const statText = anyCap
    ? typeof peer.rtt === "number" && peer.rtt > 0
      ? `${peer.rtt} ms`
      : peer.online === false
        ? w("已断开")
        : w("已连接")
    : w("仅浏览");

  return (
    <div className="flex flex-col gap-1">
      {/* Header: server face, inline editable alias, host & status */}
      <div className="flex items-center gap-2.5 px-2 pt-1 pb-1.5">
        {peer.face ? (
          <img src={peer.face} alt="" draggable={false} className="size-8 shrink-0 rounded-full object-cover" />
        ) : (
          <span className="g-disc grid size-8 shrink-0 place-items-center rounded-full text-xs font-semibold text-ink-2">
            {initialOf(peer.name, peer.host)}
          </span>
        )}
        <div className="flex min-w-0 flex-1 flex-col gap-0.5">
          <InlineEditField
            value={peer.title ?? ""}
            placeholder={peer.host || peer.name}
            ariaLabel={w("编辑名称")}
            bold
            onSave={(title) => {
              onPatchPeer(peer.url, { title, name: title || peer.host || peer.url });
              ask("ir:title:" + JSON.stringify({ url: peer.url, title }));
            }}
          />
          <div className="flex items-center gap-2 text-xs text-ink-3">
            <span className="truncate">{peer.host || peer.url}</span>
            <span className="inline-flex shrink-0 items-center gap-1 tabular-nums">
              <Lamp tone={anyCap ? "on" : "off"} />
              <span>{statText}</span>
            </span>
          </div>
        </div>
      </div>

      {/* Signed-in identity */}
      {peer.loggedIn && peer.userName && (
        <div className={POP_ROW}>
          <span className="text-ink-2">{w("登录账号")}</span>
          <span className="flex max-w-[160px] items-center gap-1.5 text-xs text-ink-2">
            {peer.userAvatar && (
              <img src={peer.userAvatar} alt="" draggable={false} className="size-4 shrink-0 rounded-full object-cover" />
            )}
            <span className="truncate">{peer.userName}</span>
          </span>
        </div>
      )}

      {/* Computer name at this server */}
      <div className={POP_ROW}>
        <span className="flex min-w-0 flex-col">
          <span>{w("电脑名称")}</span>
          {peer.nameNote && <span className="truncate text-[11px] text-err">{peer.nameNote}</span>}
        </span>
        <InlineEditField
          value={peer.computer || hostName}
          placeholder={hostName}
          ariaLabel={w("电脑名称")}
          alignRight
          onSave={(name) => {
            onPatchPeer(peer.url, { computer: name || hostName, nameNote: "" });
            ask("ir:computer:" + JSON.stringify({ url: peer.url, name }));
          }}
        />
      </div>

      <div className="mx-1.5 my-1 h-px bg-edge" />

      {/* Reminders */}
      <div className="px-2 pt-0.5 text-[11.5px] font-medium text-ink-3">{w("提醒方式")}</div>
      <div className={POP_ROW}>
        <span>{w("审批提醒")}</span>
        <Segmented
          label={w("审批提醒")}
          value={peer.approvalReminder || "popup"}
          onChange={(v) => {
            onPatchPeer(peer.url, { approvalReminder: v });
            ask("ir:reminders:" + JSON.stringify({ url: peer.url, kind: "approval", value: v }));
          }}
          items={[
            { v: "popup", label: w("角落弹窗"), icon: <span className="text-[11.5px]">{w("角落弹窗")}</span> },
            { v: "badge", label: w("仅角标"), icon: <span className="text-[11.5px]">{w("仅角标")}</span> },
            { v: "silent", label: w("静默"), icon: <span className="text-[11.5px]">{w("静默")}</span> },
          ]}
        />
      </div>
      <div className={POP_ROW}>
        <span>{w("提及提醒")}</span>
        <Segmented
          label={w("提及提醒")}
          value={peer.mentionReminder || "notification"}
          onChange={(v) => {
            onPatchPeer(peer.url, { mentionReminder: v });
            ask("ir:reminders:" + JSON.stringify({ url: peer.url, kind: "mention", value: v }));
          }}
          items={[
            { v: "notification", label: w("系统通知"), icon: <span className="text-[11.5px]">{w("系统通知")}</span> },
            { v: "badge", label: w("仅角标"), icon: <span className="text-[11.5px]">{w("仅角标")}</span> },
            { v: "silent", label: w("静默"), icon: <span className="text-[11.5px]">{w("静默")}</span> },
          ]}
        />
      </div>

      <div className="mx-1.5 my-1 h-px bg-edge" />

      {/* Permissions: exec & alwaysAllow */}
      <div className="px-2 pt-0.5 text-[11.5px] font-medium text-ink-3">{w("权限与命令")}</div>
      <div className={POP_ROW}>
        <span>{w("允许执行命令")}</span>
        <Switch
          label={w("允许执行命令")}
          on={peer.exec !== false}
          onChange={(v) => {
            onPatchPeer(peer.url, { exec: v });
            terms({ shell: v });
          }}
        />
      </div>
      <div className={POP_ROW}>
        <span>{w("以后都允许")}</span>
        <Switch
          label={w("以后都允许")}
          on={!!peer.alwaysAllow}
          onChange={(v) => {
            onPatchPeer(peer.url, { alwaysAllow: v });
            terms({ alwaysAllow: v });
          }}
        />
      </div>

      <div className="mx-1.5 my-1 h-px bg-edge" />

      {/* Per-server folders */}
      <div className="flex items-center justify-between px-2 pt-0.5 text-[11.5px] text-ink-3">
        <span className="font-medium">{w("开放文件夹")}</span>
        {roots.length > 0 ? (
          <button
            type="button"
            onClick={() => {
              onPatchPeer(peer.url, { roots: [] });
              terms({ all: true });
            }}
            className="g-press rounded px-1 py-0.5 text-[11.5px] text-ink-3 transition-colors hover:text-ink"
          >
            {w("开放全部文件夹")}
          </button>
        ) : (
          <span>{w("全部文件夹")}</span>
        )}
      </div>
      {roots.map((r) => (
        <button
          key={r}
          type="button"
          className={cn(POP_BTN, "font-mono text-xs")}
          onClick={() => {
            if (armedRoot === r) {
              const nextRoots = roots.filter((x) => x !== r);
              setArmedRoot("");
              onPatchPeer(peer.url, { roots: nextRoots });
              if (nextRoots.length > 0) terms({ roots: nextRoots });
              else terms({ all: true });
            } else {
              setArmedRoot(r);
            }
          }}
        >
          <span className="truncate">{r}</span>
          <span className={cn("shrink-0 font-sans text-xs", armedRoot === r ? "text-err" : "text-ink-3")}>
            {armedRoot === r ? w("确认移除") : w("移除")}
          </span>
        </button>
      ))}
      <button
        type="button"
        className={cn(POP_BTN, "text-[12.5px] text-ink-2")}
        onClick={() => ask("ir:pickroot:" + peer.url)}
      >
        <span className="inline-flex items-center gap-1.5">
          <FolderPlus size={14} aria-hidden />
          <span>{w("添加文件夹")}</span>
        </span>
      </button>

      <div className="mx-1.5 my-1 h-px bg-edge" />

      <button
        type="button"
        onClick={() => ask("ir:open:" + peer.url)}
        className="g-press flex w-full items-center justify-between rounded-[9px] px-2.5 py-2 text-xs font-medium transition-opacity hover:opacity-90"
        style={{
          color: "color-mix(in oklch, var(--tag-blue) 76%, var(--ink))",
          background: "color-mix(in oklch, var(--tag-blue) 10%, transparent)",
        }}
      >
        <span>{w("共享成员")}</span>
        <span>{w("前往 {name} 调整", { name: peer.name || peer.host || peer.url })} ↗</span>
      </button>

      <div className="mx-1.5 my-1 h-px bg-edge" />

      {/* Two-step remove server */}
      <button
        type="button"
        onClick={() => {
          if (!armedRemove) {
            setArmedRemove(true);
            return;
          }
          setArmedRemove(false);
          ask("ir:remove:" + peer.url);
          onRemoved();
        }}
        className={cn(POP_BTN, "justify-center text-[13px] font-medium text-err")}
      >
        {armedRemove ? w("确认移除") : w("移除服务器")}
      </button>
    </div>
  );
}

/** Top-bar version & update pill in #console. */
function ConsoleUpdatePill({ version, update }: { version: string; update?: ConsoleUpdate }) {
  const [checking, setChecking] = useState(false);

  useEffect(() => {
    setChecking(false);
  }, [update?.available, update?.pct, update?.error, update?.notice, update?.updating]);

  if (update?.updating) {
    return (
      <span className="inline-flex h-[26px] items-center gap-1 px-2 text-xs text-ink-3 tabular-nums">
        <LoaderCircle size={12} aria-hidden className="animate-spin" />
        {typeof update.pct === "number" ? w("更新中 {n}%", { n: update.pct }) : w("更新中")}
      </span>
    );
  }
  if (update?.available) {
    return (
      <button
        type="button"
        onClick={() => ask("ir:update:restart")}
        className="g-press g-picked inline-flex h-[26px] items-center gap-1 rounded-full px-2.5 text-xs font-medium text-ink tabular-nums"
      >
        <CircleArrowUp size={12} aria-hidden />
        <span>{w("重启以更新到 {v}", { v: update.available })}</span>
      </button>
    );
  }
  if (typeof update?.pct === "number") {
    return (
      <span className="inline-flex h-[26px] items-center px-2 text-xs text-ink-3 tabular-nums">
        {w("下载中 {n}%", { n: update.pct })}
      </span>
    );
  }
  if (update?.error) {
    return (
      <button
        type="button"
        title={update.error}
        onClick={() => {
          setChecking(true);
          ask("ir:update");
        }}
        className="g-press inline-flex h-[26px] items-center gap-1 rounded-full px-2 text-xs text-err hover:g-picked"
      >
        <RefreshCw size={11} aria-hidden />
        <span>{w("更新失败")}</span>
      </button>
    );
  }
  if (checking) {
    return (
      <span className="inline-flex h-[26px] items-center gap-1 px-2 text-xs text-ink-3">
        <LoaderCircle size={12} aria-hidden className="animate-spin" />
        <span>{w("检查中")}</span>
      </span>
    );
  }
  const label = update?.notice === "已是最新" ? w("已是最新") : version;
  if (!label) return null;
  return (
    <button
      type="button"
      title={w("检查更新")}
      onClick={() => {
        setChecking(true);
        ask("ir:update");
      }}
      className="g-press inline-flex h-[26px] items-center gap-1 rounded-full px-2 text-xs text-ink-3 tabular-nums transition-colors duration-(--dur-1) hover:g-picked hover:text-ink"
    >
      <span>{label}</span>
    </button>
  );
}

export function ConsolePage({
  initial,
  chrome: inheritedChrome,
  full: inheritedFull,
  focusServer,
  focusSeq,
  onOpenPrefs,
  onStateChange,
}: {
  initial?: ConsoleState | null;
  chrome?: { keys: string; inset: number } | null;
  full?: boolean;
  focusServer?: string;
  focusSeq?: number;
  onOpenPrefs?: () => void;
  onStateChange?: (next: ConsoleState) => void;
}) {
  useWords();
  const [st, setSt] = useState<ConsoleState>(() => initial ?? emptyConsoleState());
  const [metric, setMetric] = useState<MetricKey>("cpu");
  const [target, setTarget] = useState<string>("all");
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);
  const [openPop, setOpenPop] = useState<ModKey | null>(null);
  const [detailUrl, setDetailUrl] = useState<string>("");
  const [armedRoot, setArmedRoot] = useState<number>(-1);
  const [full, setFull] = useState<boolean>(inheritedFull ?? false);
  const [chrome, setChrome] = useState<{ keys: string; inset: number } | null>(inheritedChrome ?? null);

  const segRefs = useRef<Record<ModKey, HTMLDivElement | null>>({
    shell: null,
    icu: null,
    agent: null,
    web: null,
  });
  const peerRowRefs = useRef<Record<string, HTMLDivElement | null>>({});
  const peersSecRef = useRef<HTMLElement | null>(null);

  const stRef = useRef<ConsoleState>(st);
  stRef.current = st;

  const commitState = (updater: (cur: ConsoleState) => ConsoleState) => {
    const next = updater(stRef.current);
    stRef.current = next;
    setSt(next);
    onStateChange?.(next);
  };

  useEffect(() => {
    if (initial) {
      setSt(initial);
      if (initial.theme) followTheme({ theme: initial.theme });
      if (typeof initial.lang === "string") takeAppLang(initial.lang);
    }
  }, [initial]);

  useEffect(() => {
    if (inheritedChrome) setChrome(inheritedChrome);
  }, [inheritedChrome]);

  useEffect(() => {
    if (typeof inheritedFull === "boolean") setFull(inheritedFull);
  }, [inheritedFull]);

  useEffect(() => {
    if (focusServer) {
      setOpenPop(null);
      setDetailUrl(focusServer);
    }
  }, [focusServer, focusSeq]);

  useEffect(() => {
    const stop = onAnswer((d) => {
      followTheme(d);
      if (typeof d.lang === "string") takeAppLang(d.lang);
      if (typeof d.max === "boolean") setFull(d.max);
      const ch = d.chrome as { keys?: unknown; inset?: unknown } | undefined;
      if (ch && typeof ch === "object") {
        setChrome({
          keys: typeof ch.keys === "string" ? ch.keys : "right",
          inset: typeof ch.inset === "number" ? ch.inset : 0,
        });
      }
      if (d.console && typeof d.console === "object") {
        const next = d.console as ConsoleState;
        setSt(next);
        if (next.theme) followTheme({ theme: next.theme });
        if (typeof next.lang === "string") takeAppLang(next.lang);
      } else if (typeof d.theme === "string") {
        setSt((cur) => ({ ...cur, theme: d.theme as string }));
      }
      if (typeof d.focusServer === "string" && d.focusServer) {
        setOpenPop(null);
        setDetailUrl(d.focusServer);
      }
    });
    whenReady(() => ask("ir:console:hello"));
    return stop;
  }, []);

  useEffect(() => {
    if (openPop !== "shell") setArmedRoot(-1);
  }, [openPop]);

  const detailPeer = useMemo(
    () => (detailUrl ? st.peers.find((p) => p.url === detailUrl) ?? null : null),
    [detailUrl, st.peers],
  );

  useEffect(() => {
    if (detailUrl && !detailPeer && st.peers.length > 0) {
      setDetailUrl("");
    }
  }, [detailUrl, detailPeer, st.peers.length]);

  const targetsById = useMemo(() => {
    const map = new Map<string, ProcTarget>();
    for (const t of st.proc?.targets ?? []) map.set(t.id, t);
    return map;
  }, [st.proc]);

  const activeTarget = target === "all" ? null : targetsById.get(target) ?? null;
  const curSeries = useMemo(() => {
    if (target === "all") return st.proc?.history ?? [];
    return activeTarget?.history ?? [];
  }, [target, st.proc, activeTarget]);

  const now: ProcSample = useMemo(() => {
    if (target === "all") return st.proc?.total ?? curSeries[curSeries.length - 1] ?? ZERO_SAMPLE;
    return activeTarget?.latest ?? curSeries[curSeries.length - 1] ?? ZERO_SAMPLE;
  }, [target, st.proc, activeTarget, curSeries]);

  const hero = formatMetric(metric, metricValue(now, metric));
  const readFmt = formatMetric("read", metricValue(now, "read"));
  const writeFmt = formatMetric("write", metricValue(now, "write"));

  const targetLabel =
    target === "all"
      ? w("本机受控进程树总计")
      : target === "ir:runtime"
        ? w("监测底座 (iridium run)")
        : target === "ir:icu"
          ? "Computer Use (cuhost)"
          : target === "ir:agents"
            ? w("Agent 驱动子进程树")
            : target === "ir:server"
              ? w("网页服务 (iridium serve)")
              : activeTarget?.name || target;

  const rtTarget = targetsById.get("ir:runtime");
  const icuTarget = targetsById.get("ir:icu");
  const agTarget = targetsById.get("ir:agents");
  const srvTarget = targetsById.get("ir:server");
  const extraServices = useMemo(
    () => (st.proc?.targets ?? []).filter((t) => t.kind === "service"),
    [st.proc],
  );

  const rtMem = rtTarget?.latest.memBytes ?? 0;
  const icuMem = icuTarget?.latest.memBytes ?? 0;
  const agMem = agTarget?.latest.memBytes ?? 0;
  const agCpu = agTarget?.latest.cpuPercent ?? 0;
  const srvMem = srvTarget?.latest.memBytes ?? 0;

  const pickedAgents = useMemo(
    () => st.agents.filter((a) => st.mod.agent.picked.includes(a.id)),
    [st.agents, st.mod.agent.picked],
  );
  const readyAgentIds = useMemo(
    () => st.agents.filter((a) => a.ready).map((a) => a.id),
    [st.agents],
  );
  const agOn = st.mod.agent.on && pickedAgents.length > 0;

  const shellTxt = !st.mod.shell.on
    ? w("关")
    : st.mod.shell.allRoots
      ? w("全部")
      : w("{n} 处", { n: st.mod.shell.roots.length });
  const icuLamp: "on" | "sleep" | "need" | "off" = !st.mod.icu.on
    ? "off"
    : !st.mod.icu.tccOk
      ? "need"
      : st.mod.icu.activeWindow
        ? "on"
        : "sleep";
  const icuTxt = !st.mod.icu.on
    ? w("关")
    : !st.mod.icu.tccOk
      ? w("未授权")
      : st.mod.icu.activeWindow
        ? w("运行中")
        : w("休眠");
  const agTxt = !agOn ? w("关") : w("{n} 项", { n: pickedAgents.length });
  const webTxt = !st.mod.web.on ? w("关") : st.mod.web.publicOn ? w("公网") : portOf(st.mod.web.addr);

  const prefs = st.prefs ?? defaultPrefs(st);
  const dndOn = !!prefs.dnd;

  const toggleDnd = () => {
    const next = !dndOn;
    commitState((cur) => ({
      ...cur,
      prefs: { ...(cur.prefs ?? defaultPrefs(cur)), dnd: next },
    }));
    ask("ir:dnd:" + (next ? "on" : "off"));
  };

  const toggleMod = (mod: ModKey) => {
    commitState((cur) => {
      const nextOn = !cur.mod[mod].on;
      const next = { ...cur, mod: { ...cur.mod } };
      if (mod === "shell") {
        next.mod.shell = { ...cur.mod.shell, on: nextOn };
        sendConsoleMod({ mod: "shell", on: nextOn });
      } else if (mod === "icu") {
        next.mod.icu = { ...cur.mod.icu, on: nextOn, activeWindow: nextOn ? cur.mod.icu.activeWindow : "" };
        sendConsoleMod({ mod: "icu", on: nextOn });
      } else if (mod === "agent") {
        const ready = cur.agents.filter((a) => a.ready).map((a) => a.id);
        const picked = nextOn && cur.mod.agent.picked.length === 0 ? ready : cur.mod.agent.picked;
        next.mod.agent = { ...cur.mod.agent, on: nextOn, picked };
        sendConsoleMod({ mod: "agent", on: nextOn, picked });
      } else {
        next.mod.web = { ...cur.mod.web, on: nextOn };
        sendConsoleMod({ mod: "web", on: nextOn });
      }
      return next;
    });
  };

  const updateShell = (patch: Partial<ConsoleMods["shell"]>) => {
    commitState((cur) => {
      const nextShell = { ...cur.mod.shell, ...patch };
      sendConsoleMod({ mod: "shell", ...patch });
      return { ...cur, mod: { ...cur.mod, shell: nextShell } };
    });
  };

  const updateWeb = (patch: Partial<ConsoleMods["web"]>) => {
    commitState((cur) => {
      const nextWeb = { ...cur.mod.web, ...patch };
      sendConsoleMod({ mod: "web", ...patch });
      return {
        ...cur,
        mod: { ...cur.mod, web: nextWeb },
      };
    });
  };

  const toggleAllAgents = () => {
    const every = readyAgentIds.length > 0 && readyAgentIds.every((id) => st.mod.agent.picked.includes(id));
    const picked = every ? [] : [...readyAgentIds];
    const on = picked.length > 0 ? true : st.mod.agent.on;
    commitState((cur) => ({ ...cur, mod: { ...cur.mod, agent: { ...cur.mod.agent, on, picked } } }));
    sendConsoleMod({ mod: "agent", on, picked });
  };

  const toggleOneAgent = (id: string) => {
    const curPicked = st.mod.agent.picked;
    const every = readyAgentIds.length > 0 && readyAgentIds.every((k) => curPicked.includes(k));
    const picked = every
      ? readyAgentIds.filter((k) => k !== id)
      : curPicked.includes(id)
        ? curPicked.filter((k) => k !== id)
        : [...curPicked, id];
    const on = picked.length > 0 ? true : st.mod.agent.on;
    commitState((cur) => ({ ...cur, mod: { ...cur.mod, agent: { ...cur.mod.agent, on, picked } } }));
    sendConsoleMod({ mod: "agent", on, picked });
  };

  const togglePeerCap = (peerUrl: string, cap: CapKey) => {
    commitState((cur) => {
      const peer = cur.peers.find((p) => p.url === peerUrl);
      if (!peer) return cur;
      const modOn = cap === "agent" ? cur.mod.agent.on && cur.mod.agent.picked.length > 0 : cur.mod[cap].on;
      const effective = modOn && peer[cap];
      const nextOn = !effective;
      const nextMod = { ...cur.mod };
      if (nextOn) {
        if (cap === "shell" && !cur.mod.shell.on) {
          nextMod.shell = { ...cur.mod.shell, on: true };
          sendConsoleMod({ mod: "shell", on: true });
        } else if (cap === "icu" && !cur.mod.icu.on) {
          nextMod.icu = { ...cur.mod.icu, on: true };
          sendConsoleMod({ mod: "icu", on: true });
        } else if (cap === "agent" && (!cur.mod.agent.on || cur.mod.agent.picked.length === 0)) {
          const ready = cur.agents.filter((a) => a.ready).map((a) => a.id);
          const picked = cur.mod.agent.picked.length > 0 ? cur.mod.agent.picked : ready;
          nextMod.agent = { ...cur.mod.agent, on: true, picked };
          sendConsoleMod({ mod: "agent", on: true, picked });
        }
      }
      sendConsolePeer(peerUrl, cap, nextOn);
      return {
        ...cur,
        mod: nextMod,
        peers: cur.peers.map((p) => (p.url === peerUrl ? { ...p, [cap]: nextOn } : p)),
      };
    });
  };

  const patchPeer = (url: string, patch: Partial<ConsolePeer>) => {
    commitState((cur) => ({
      ...cur,
      peers: cur.peers.map((p) => (p.url === url ? { ...p, ...patch } : p)),
    }));
  };

  const winKeys = () => {
    const keys = chrome?.keys ?? "right";
    if (keys !== "right" && keys !== "close") return null;
    return (
      <WinKeyPair
        mac={st.os === "darwin"}
        full={full}
        closeOnly={keys === "close"}
        ask={(v) => ask("ir:win:" + v)}
        labels={{
          min: w("最小化"),
          max: w("最大化"),
          restore: w("还原"),
          full: w("全屏"),
          unfull: w("退出全屏"),
          close: w("关闭"),
        }}
      />
    );
  };

  const metricTabs: { id: MetricKey; name: string; val: number }[] = [
    { id: "cpu", name: "CPU", val: metricValue(now, "cpu") },
    { id: "mem", name: w("内存"), val: metricValue(now, "mem") },
    { id: "read", name: w("读盘"), val: metricValue(now, "read") },
    { id: "write", name: w("写盘"), val: metricValue(now, "write") },
  ];

  const renderPopBody = (kind: ModKey) => {
    if (kind === "shell") {
      return (
        <>
          <div className="flex items-center justify-between px-2 pt-0.5 pb-1 text-[11.5px] text-ink-3">
            <span>{w("终端与文件")}</span>
            <span>{st.mod.shell.on ? w("已启用") : w("已关闭")}</span>
          </div>
          <div className={POP_ROW}>
            <span>{w("模块开关")}</span>
            <Switch on={st.mod.shell.on} onChange={(on) => updateShell({ on })} label={w("终端与文件")} />
          </div>
          <div className={POP_ROW}>
            <span>{w("允许执行命令")}</span>
            <Switch on={st.mod.shell.exec} onChange={(exec) => updateShell({ exec })} label={w("允许执行命令")} />
          </div>
          <div className={POP_ROW}>
            <span>{w("开放全部目录")}</span>
            <Switch
              on={st.mod.shell.allRoots}
              onChange={(allRoots) => updateShell({ allRoots })}
              label={w("开放全部目录")}
            />
          </div>
          {!st.mod.shell.allRoots && (
            <>
              <div className="mx-1.5 my-1 h-px bg-edge" />
              {st.mod.shell.roots.map((r, i) => (
                <button
                  key={r}
                  type="button"
                  className={cn(POP_BTN, "font-mono text-xs")}
                  onClick={() => {
                    if (armedRoot === i) {
                      const roots = st.mod.shell.roots.filter((_, idx) => idx !== i);
                      setArmedRoot(-1);
                      updateShell({ roots });
                    } else {
                      setArmedRoot(i);
                    }
                  }}
                >
                  <span className="truncate">{r}</span>
                  <span className={cn("shrink-0 font-sans text-xs", armedRoot === i ? "text-err" : "text-ink-3")}>
                    {armedRoot === i ? w("确认移除") : w("移除")}
                  </span>
                </button>
              ))}
              <button
                type="button"
                className={cn(POP_BTN, "text-[12.5px] text-ink-2")}
                onClick={() => ask("ir:console:pickfolder")}
              >
                <span>+ {w("添加文件夹")}</span>
              </button>
            </>
          )}
        </>
      );
    }

    if (kind === "icu") {
      return (
        <>
          <div className="flex items-center justify-between px-2 pt-0.5 pb-1 text-[11.5px] text-ink-3">
            <span>Computer Use</span>
            <span>{w("按需休眠")}</span>
          </div>
          <div className={POP_ROW}>
            <span>{w("模块开关")}</span>
            <Switch
              on={st.mod.icu.on}
              onChange={(on) => {
                commitState((cur) => ({
                  ...cur,
                  mod: { ...cur.mod, icu: { ...cur.mod.icu, on, activeWindow: on ? cur.mod.icu.activeWindow : "" } },
                }));
                sendConsoleMod({ mod: "icu", on });
              }}
              label="Computer Use"
            />
          </div>
          {(st.os === "darwin" || !st.mod.icu.tccOk) && (
            <div className={POP_ROW}>
              <span>{w("macOS 权限")}</span>
              <button
                type="button"
                className={cn("g-press text-[12.5px]", st.mod.icu.tccOk ? "text-ink-2" : "text-(--need)")}
                onClick={() => ask("ir:console:tcc")}
              >
                {st.mod.icu.tccOk ? w("已授权") : w("未授权")}
              </button>
            </div>
          )}
          <div className="mx-1.5 my-1 h-px bg-edge" />
          <div className={POP_ROW}>
            <span className="text-ink-2">{w("当前状态")}</span>
            <span className="truncate text-xs text-ink-3">
              {st.mod.icu.activeWindow || (st.mod.icu.on ? w("休眠") : w("已关闭"))}
            </span>
          </div>
        </>
      );
    }

    if (kind === "agent") {
      const every = readyAgentIds.length > 0 && readyAgentIds.every((id) => st.mod.agent.picked.includes(id));
      return (
        <>
          <div className="flex items-center justify-between px-2 pt-0.5 pb-1 text-[11.5px] text-ink-3">
            <span>{w("Agent 驱动")}</span>
            <span>{w("按回合唤醒")}</span>
          </div>
          <div className={POP_ROW}>
            <span>{w("模块开关")}</span>
            <Switch
              on={st.mod.agent.on}
              onChange={(on) => {
                const picked = on && st.mod.agent.picked.length === 0 ? readyAgentIds : st.mod.agent.picked;
                commitState((cur) => ({ ...cur, mod: { ...cur.mod, agent: { ...cur.mod.agent, on, picked } } }));
                sendConsoleMod({ mod: "agent", on, picked });
              }}
              label={w("Agent 驱动")}
            />
          </div>
          <div className="mx-1.5 my-1 h-px bg-edge" />
          <div className="flex flex-wrap gap-1.5 px-1 pt-0.5 pb-1">
            <button
              type="button"
              disabled={readyAgentIds.length === 0}
              style={{ "--hue": "var(--tag-blue)" } as CSSProperties}
              className={cn(CHIP_BTN, every && "g-chip-on pr-[8.5px]")}
              onClick={toggleAllAgents}
            >
              <span>{w("全部")}</span>
              {every && <Check size={11} strokeWidth={2.5} aria-hidden className="shrink-0 opacity-90" />}
            </button>
            {st.agents.map((a) => {
              const on = st.mod.agent.picked.includes(a.id);
              const color = a.color || AGENT_COLORS[a.id] || "var(--tag-blue)";
              return (
                <button
                  key={a.id}
                  type="button"
                  disabled={!a.ready}
                  style={{ "--hue": color } as CSSProperties}
                  className={cn(CHIP_BTN, on && "g-chip-on pr-[8.5px]")}
                  onClick={() => toggleOneAgent(a.id)}
                >
                  <span
                    aria-hidden
                    className="inline-block size-1.5 shrink-0 rounded-full transition-opacity duration-(--dur-1)"
                    style={{ background: color, opacity: on ? 1 : 0.35 }}
                  />
                  <span>{a.name}</span>
                  {on && <Check size={11} strokeWidth={2.5} aria-hidden className="shrink-0 opacity-90" />}
                </button>
              );
            })}
          </div>
          {typeof st.mod.agent.activeTurns === "number" && (
            <>
              <div className="mx-1.5 my-1 h-px bg-edge" />
              <div className={POP_ROW}>
                <span className="text-ink-2">{w("活跃回合")}</span>
                <span className="text-xs text-ink-2 tabular-nums">{st.mod.agent.activeTurns}</span>
              </div>
            </>
          )}
        </>
      );
    }

    return (
      <>
        <div className="flex items-center justify-between px-2 pt-0.5 pb-1 text-[11.5px] text-ink-3">
          <span>{w("网页服务")}</span>
          <span className="tabular-nums">{st.mod.web.addr || "127.0.0.1:7810"}</span>
        </div>
        <div className={POP_ROW}>
          <span>{w("运行网页服务")}</span>
          <Switch on={st.mod.web.on} onChange={(on) => updateWeb({ on })} label={w("运行网页服务")} />
        </div>
        <div className={POP_ROW}>
          <span>{w("公网隧道")}</span>
          <Switch
            on={st.mod.web.publicOn}
            onChange={(publicOn) => updateWeb({ on: publicOn ? true : st.mod.web.on, publicOn })}
            label={w("公网隧道")}
          />
        </div>
      </>
    );
  };

  const agentDots = (pickedAgents.length > 0 ? pickedAgents : st.agents.slice(0, 2)).slice(0, 3);

  return (
    <div className="flex h-full flex-col bg-paper text-ink select-none [&_*:focus-visible]:outline-none">
      {/* Top draggable header: host + version/update pill + DND toggle + App Preferences */}
      <header data-app-drag className="flex h-11 shrink-0 items-center justify-between pr-3 pl-7">
        <div className="flex min-w-0 items-center gap-2.5 text-[13px] text-ink-3">
          {!!chrome?.inset && <span aria-hidden className="shrink-0" style={{ width: chrome.inset }} />}
          <span className="truncate font-medium text-ink-2">{st.host || "Iridium"}</span>
          <span>{w("控制台")}</span>
        </div>
        <div className="flex shrink-0 items-center gap-1">
          <ConsoleUpdatePill version={st.version} update={prefs.update} />
          <button
            type="button"
            aria-pressed={dndOn}
            aria-label={w("勿扰模式")}
            onClick={toggleDnd}
            className={cn(
              "g-press inline-flex h-[26px] items-center gap-1 rounded-full px-2 text-xs transition-colors duration-(--dur-1)",
              dndOn ? "g-picked font-medium text-ink" : "text-ink-3 hover:g-picked hover:text-ink",
            )}
          >
            {dndOn ? <BellOff size={12} aria-hidden /> : <Bell size={12} aria-hidden />}
            <span>{w("勿扰")}</span>
          </button>
          <button
            type="button"
            onClick={() => (onOpenPrefs ? onOpenPrefs() : ask("ir:prefs"))}
            className="g-press inline-flex h-[26px] items-center gap-1 rounded-full px-2 text-xs text-ink-2 transition-colors duration-(--dur-1) hover:g-picked hover:text-ink"
          >
            <SlidersHorizontal size={12} aria-hidden />
            <span>{w("应用偏好")}</span>
          </button>
          {winKeys()}
        </div>
      </header>

      {/* Main console stage */}
      <main className="no-bar flex min-h-0 flex-1 flex-col overflow-y-auto">
        <div className="mx-auto my-auto flex w-full max-w-[740px] flex-col gap-[26px] px-7 pt-2 pb-7 max-[680px]:gap-5 max-[680px]:px-4">
          {/* 1. Process Tree Telemetry (procmon) */}
          <section className="flex flex-col gap-2.5">
            <div className="flex flex-wrap items-end justify-between gap-4">
              <div className="flex items-baseline gap-3.5">
                <div className="text-[44px] leading-none font-light tracking-[-0.035em] text-ink tabular-nums max-[680px]:text-[34px]">
                  {hero.num}
                  <span className="ml-[3px] text-[18px] font-light text-ink-3">{hero.unit}</span>
                </div>
                <div className="flex -translate-y-0.5 flex-col gap-[3px]">
                  <div className="flex items-center gap-2 text-xs text-ink-3">
                    <Lamp tone={now.memBytes > 0 ? "on" : "sleep"} />
                    <span>{targetLabel}</span>
                  </div>
                  <div className="flex items-center gap-3 text-[12.5px] text-ink-2 tabular-nums">
                    <span>
                      {w("读")} {readFmt.num} {readFmt.unit}
                    </span>
                    <span>
                      {w("写")} {writeFmt.num} {writeFmt.unit}
                    </span>
                  </div>
                </div>
              </div>

              <div className="flex items-center gap-3.5 pb-[3px]">
                {metricTabs.map((t) => {
                  const f = formatMetric(t.id, t.val);
                  const active = metric === t.id;
                  return (
                    <button
                      key={t.id}
                      type="button"
                      onClick={() => setMetric(t.id)}
                      className={cn(
                        "flex flex-col items-end gap-px transition-colors duration-(--dur-1)",
                        active ? "text-ink" : "text-ink-3 hover:text-ink-2",
                      )}
                    >
                      <span className="text-[11.5px]">{t.name}</span>
                      <span className={cn("text-[13px] tabular-nums", active ? "font-semibold" : "font-medium")}>
                        {f.num} {f.unit}
                      </span>
                    </button>
                  );
                })}
              </div>
            </div>

            <TelemetryChart series={curSeries} metric={metric} hoverIdx={hoverIdx} onHover={setHoverIdx} />

            {/* Process tree filter strip */}
            <div className="no-bar flex items-center gap-3.5 overflow-x-auto py-0.5 text-xs">
              <button
                type="button"
                onClick={() => setTarget("all")}
                className={cn(
                  "inline-flex shrink-0 items-center gap-1.5 border-b-[1.5px] py-[3px] whitespace-nowrap transition-colors duration-(--dur-1)",
                  target === "all"
                    ? "border-ink font-medium text-ink"
                    : "border-transparent text-ink-3 hover:text-ink-2",
                )}
              >
                <span>{w("全部进程")}</span>
              </button>

              <button
                type="button"
                onClick={() => setTarget("ir:runtime")}
                className={cn(
                  "inline-flex shrink-0 items-center gap-1.5 border-b-[1.5px] py-[3px] whitespace-nowrap transition-colors duration-(--dur-1)",
                  target === "ir:runtime"
                    ? "border-ink font-medium text-ink"
                    : "border-transparent text-ink-3 hover:text-ink-2",
                )}
              >
                <Lamp tone={rtMem > 0 || rtTarget?.state === "running" ? "on" : "sleep"} />
                <span>{w("监测底座")}</span>
                <span className={cn("font-normal tabular-nums", target === "ir:runtime" ? "text-ink-2" : "text-ink-3")}>
                  {rtMem > 0 ? formatMemCompact(rtMem) : "0.0 MB"}
                </span>
              </button>

              <button
                type="button"
                onClick={() => setTarget("ir:icu")}
                className={cn(
                  "inline-flex shrink-0 items-center gap-1.5 border-b-[1.5px] py-[3px] whitespace-nowrap transition-colors duration-(--dur-1)",
                  target === "ir:icu"
                    ? "border-ink font-medium text-ink"
                    : "border-transparent text-ink-3 hover:text-ink-2",
                )}
              >
                <Lamp tone={icuMem > 0 ? "on" : "off"} />
                <span>Computer Use</span>
                <span className={cn("font-normal tabular-nums", target === "ir:icu" ? "text-ink-2" : "text-ink-3")}>
                  {icuMem > 0 ? formatMemCompact(icuMem) : w("休眠")}
                </span>
              </button>

              <button
                type="button"
                onClick={() => setTarget("ir:agents")}
                className={cn(
                  "inline-flex shrink-0 items-center gap-1.5 border-b-[1.5px] py-[3px] whitespace-nowrap transition-colors duration-(--dur-1)",
                  target === "ir:agents"
                    ? "border-ink font-medium text-ink"
                    : "border-transparent text-ink-3 hover:text-ink-2",
                )}
              >
                <Lamp tone={agMem > 0 ? "on" : "off"} />
                <span>{w("Agent 驱动")}</span>
                <span className={cn("font-normal tabular-nums", target === "ir:agents" ? "text-ink-2" : "text-ink-3")}>
                  {agMem > 0
                    ? `${agCpu.toFixed(agCpu >= 10 ? 1 : 2)}% ${formatMemCompact(agMem)}`
                    : w("待命")}
                </span>
              </button>

              <button
                type="button"
                onClick={() => setTarget("ir:server")}
                className={cn(
                  "inline-flex shrink-0 items-center gap-1.5 border-b-[1.5px] py-[3px] whitespace-nowrap transition-colors duration-(--dur-1)",
                  target === "ir:server"
                    ? "border-ink font-medium text-ink"
                    : "border-transparent text-ink-3 hover:text-ink-2",
                )}
              >
                <Lamp tone={srvMem > 0 ? "on" : "off"} />
                <span>{w("网页服务")}</span>
                <span className={cn("font-normal tabular-nums", target === "ir:server" ? "text-ink-2" : "text-ink-3")}>
                  {srvMem > 0 ? formatMemCompact(srvMem) : w("未启动")}
                </span>
              </button>

              {extraServices.map((svc) => {
                const mem = svc.latest.memBytes ?? 0;
                const active = target === svc.id;
                return (
                  <button
                    key={svc.id}
                    type="button"
                    onClick={() => setTarget(svc.id)}
                    className={cn(
                      "inline-flex shrink-0 items-center gap-1.5 border-b-[1.5px] py-[3px] whitespace-nowrap transition-colors duration-(--dur-1)",
                      active ? "border-ink font-medium text-ink" : "border-transparent text-ink-3 hover:text-ink-2",
                    )}
                  >
                    <Lamp tone={svc.state === "running" || mem > 0 ? "on" : "off"} />
                    <span>{svc.name}</span>
                    <span className={cn("font-normal tabular-nums", active ? "text-ink-2" : "text-ink-3")}>
                      {mem > 0 ? formatMemCompact(mem) : w("已停止")}
                    </span>
                  </button>
                );
              })}

              <button
                type="button"
                disabled
                title={w("通用服务托管与定时启动预留槽位")}
                className="inline-flex shrink-0 cursor-default items-center gap-1.5 border-b-[1.5px] border-transparent py-[3px] whitespace-nowrap text-ink-3 opacity-38"
              >
                <span>{w("托管服务 (预留)")}</span>
              </button>
            </div>
          </section>

          {/* 2. Single-Layer Capsule (SEG_LOOK: zero box-in-box, 50% vertical hairline dividers) */}
          <section className="flex w-full items-center justify-between rounded-full bg-paper px-2 py-[3px] shadow-(--shadow-rest) max-[680px]:flex-wrap max-[680px]:rounded-[20px] max-[680px]:p-1.5">
            {/* Segment 1: 终端与文件 */}
            <div
              ref={(el) => {
                segRefs.current.shell = el;
              }}
              className={cn(CAP_SEG, "max-[680px]:flex-[1_1_45%]")}
            >
              <button
                type="button"
                onClick={() => toggleMod("shell")}
                className={cn(
                  "g-press inline-flex items-center gap-1.5 rounded-full text-[13.5px] transition-colors duration-(--dur-1) focus-visible:ring-2 focus-visible:ring-ink/20",
                  st.mod.shell.on ? "font-medium text-ink" : "text-ink-3 hover:text-ink",
                )}
              >
                <Lamp tone={st.mod.shell.on ? "on" : "off"} />
                <TerminalIcon size={15} strokeWidth={1.9} />
                <span>{w("终端与文件")}</span>
              </button>
              <button
                type="button"
                aria-expanded={openPop === "shell"}
                onClick={() => {
                  setDetailUrl("");
                  setOpenPop((p) => (p === "shell" ? null : "shell"));
                }}
                className={cn(
                  "g-press inline-flex items-center gap-0.5 rounded-md px-1 py-0.5 text-xs transition-colors duration-(--dur-1)",
                  openPop === "shell"
                    ? "text-ink"
                    : st.mod.shell.on
                      ? "text-ink-3 hover:text-ink"
                      : "text-ink-4 hover:text-ink",
                )}
              >
                <span>{shellTxt}</span>
                <ChevronDown
                  size={11}
                  strokeWidth={2.2}
                  aria-hidden
                  className={cn("transition-transform duration-(--dur-2)", openPop === "shell" && "rotate-180")}
                />
              </button>
            </div>

            {/* Segment 2: Computer Use */}
            <div
              ref={(el) => {
                segRefs.current.icu = el;
              }}
              className={cn(CAP_SEG, "max-[680px]:flex-[1_1_45%]")}
            >
              <button
                type="button"
                onClick={() => toggleMod("icu")}
                className={cn(
                  "g-press inline-flex items-center gap-1.5 rounded-full text-[13.5px] transition-colors duration-(--dur-1) focus-visible:ring-2 focus-visible:ring-ink/20",
                  st.mod.icu.on ? "font-medium text-ink" : "text-ink-3 hover:text-ink",
                )}
              >
                <Lamp tone={icuLamp} />
                <Monitor size={15} strokeWidth={1.9} aria-hidden className="shrink-0" />
                <span>Computer Use</span>
              </button>
              <button
                type="button"
                aria-expanded={openPop === "icu"}
                onClick={() => {
                  setDetailUrl("");
                  setOpenPop((p) => (p === "icu" ? null : "icu"));
                }}
                className={cn(
                  "g-press inline-flex items-center gap-0.5 rounded-md px-1 py-0.5 text-xs transition-colors duration-(--dur-1)",
                  openPop === "icu"
                    ? "text-ink"
                    : st.mod.icu.on
                      ? "text-ink-3 hover:text-ink"
                      : "text-ink-4 hover:text-ink",
                )}
              >
                <span>{icuTxt}</span>
                <ChevronDown
                  size={11}
                  strokeWidth={2.2}
                  aria-hidden
                  className={cn("transition-transform duration-(--dur-2)", openPop === "icu" && "rotate-180")}
                />
              </button>
            </div>

            {/* Segment 3: Agent 驱动 */}
            <div
              ref={(el) => {
                segRefs.current.agent = el;
              }}
              className={cn(CAP_SEG, "max-[680px]:flex-[1_1_45%] max-[680px]:before:hidden")}
            >
              <button
                type="button"
                onClick={() => toggleMod("agent")}
                className={cn(
                  "g-press inline-flex items-center gap-1.5 rounded-full text-[13.5px] transition-colors duration-(--dur-1) focus-visible:ring-2 focus-visible:ring-ink/20",
                  agOn ? "font-medium text-ink" : "text-ink-3 hover:text-ink",
                )}
              >
                <Lamp tone={agOn ? "on" : "off"} />
                <span aria-hidden className="inline-flex items-center">
                  {(agentDots.length > 0
                    ? agentDots
                    : [
                        { id: "claude", name: "Claude", color: AGENT_COLORS.claude, ready: false },
                        { id: "codex", name: "Codex", color: AGENT_COLORS.codex, ready: false },
                      ]
                  ).map((a, idx) => (
                    <i
                      key={a.id}
                      className={cn("block size-[7.5px] rounded-full shadow-[0_0_0_1.5px_var(--paper)]", idx > 0 && "-ml-0.5")}
                      style={{ background: agOn ? a.color || AGENT_COLORS[a.id] || "var(--ink)" : "var(--ink-4)" }}
                    />
                  ))}
                </span>
                <span>{w("Agent 驱动")}</span>
              </button>
              <button
                type="button"
                aria-expanded={openPop === "agent"}
                onClick={() => {
                  setDetailUrl("");
                  setOpenPop((p) => (p === "agent" ? null : "agent"));
                }}
                className={cn(
                  "g-press inline-flex items-center gap-0.5 rounded-md px-1 py-0.5 text-xs transition-colors duration-(--dur-1)",
                  openPop === "agent"
                    ? "text-ink"
                    : agOn
                      ? "text-ink-3 hover:text-ink"
                      : "text-ink-4 hover:text-ink",
                )}
              >
                <span>{agTxt}</span>
                <ChevronDown
                  size={11}
                  strokeWidth={2.2}
                  aria-hidden
                  className={cn("transition-transform duration-(--dur-2)", openPop === "agent" && "rotate-180")}
                />
              </button>
            </div>

            {/* Segment 4: 网页服务 */}
            <div
              ref={(el) => {
                segRefs.current.web = el;
              }}
              className={cn(CAP_SEG, "max-[680px]:flex-[1_1_45%]")}
            >
              <button
                type="button"
                onClick={() => toggleMod("web")}
                className={cn(
                  "g-press inline-flex items-center gap-1.5 rounded-full text-[13.5px] transition-colors duration-(--dur-1) focus-visible:ring-2 focus-visible:ring-ink/20",
                  st.mod.web.on ? "font-medium text-ink" : "text-ink-3 hover:text-ink",
                )}
              >
                <Lamp tone={st.mod.web.on ? "on" : "off"} />
                <IrMark size={15} />
                <span>{w("网页服务")}</span>
              </button>
              <button
                type="button"
                aria-expanded={openPop === "web"}
                onClick={() => {
                  setDetailUrl("");
                  setOpenPop((p) => (p === "web" ? null : "web"));
                }}
                className={cn(
                  "g-press inline-flex items-center gap-0.5 rounded-md px-1 py-0.5 text-xs transition-colors duration-(--dur-1)",
                  openPop === "web"
                    ? "text-ink"
                    : st.mod.web.on
                      ? "text-ink-3 hover:text-ink"
                      : "text-ink-4 hover:text-ink",
                )}
              >
                <span className="tabular-nums">{webTxt}</span>
                <ChevronDown
                  size={11}
                  strokeWidth={2.2}
                  aria-hidden
                  className={cn("transition-transform duration-(--dur-2)", openPop === "web" && "rotate-180")}
                />
              </button>
            </div>
          </section>

          {/* Anchored frosted-glass PopSurface for capsule module settings */}
          <Popover.Root open={openPop !== null} onOpenChange={(o) => !o && setOpenPop(null)}>
            {openPop && (
              <PopSurface
                anchor={segRefs.current[openPop]}
                side="bottom"
                align="start"
                sideOffset={8}
                className="flex w-[264px] flex-col gap-1 rounded-[14px] p-2.5"
              >
                {renderPopBody(openPop)}
              </PopSurface>
            )}
          </Popover.Root>

          {/* 3. Flat Connected Servers Section */}
          <section ref={peersSecRef} className="flex flex-col gap-0.5">
            <div className="flex items-center justify-between px-2.5 pb-1 text-xs text-ink-3">
              <span>{w("接入的服务器")}</span>
              <button
                type="button"
                onClick={() => ask("ir:add")}
                className="g-press h-[26px] rounded-md px-2 text-[12.5px] text-ink-3 transition-colors duration-(--dur-1) hover:text-ink"
              >
                + {w("添加服务器")}
              </button>
            </div>

            {st.peers.length === 0 ? (
              <div className="flex h-[46px] items-center justify-between px-2.5 text-xs text-ink-3">
                <span>{w("暂无服务器")}</span>
              </div>
            ) : (
              st.peers.map((p) => {
                const sOn = st.mod.shell.on && p.shell;
                const cOn = st.mod.icu.on && p.icu;
                const aOn = agOn && p.agent;
                const any = sOn || cOn || aOn;
                const statText = any
                  ? p.online === false
                    ? w("已断开")
                    : typeof p.rtt === "number" && p.rtt > 0
                      ? `${p.rtt} ms`
                      : w("已连接")
                  : w("仅浏览");
                const detailOpen = detailUrl === p.url;
                return (
                  <Popover.Root
                    key={p.url}
                    open={detailOpen}
                    onOpenChange={(o) => {
                      if (o) setOpenPop(null);
                      setDetailUrl((cur) => (o ? p.url : cur === p.url ? "" : cur));
                    }}
                  >
                    <div
                      ref={(el) => {
                        peerRowRefs.current[p.url] = el;
                      }}
                      className={cn(
                        "my-px flex h-[46px] items-center justify-between gap-3 rounded-[9px] px-2.5 transition-[background,box-shadow] duration-(--dur-1)",
                        detailOpen ? "g-picked" : "hover:g-picked",
                      )}
                    >
                      <Popover.Trigger
                        render={
                          <button
                            type="button"
                            className="flex min-w-0 flex-1 items-center gap-2.5 text-left"
                          />
                        }
                      >
                        {p.face ? (
                          <img
                            src={p.face}
                            alt=""
                            draggable={false}
                            className="size-7 shrink-0 rounded-full object-cover"
                          />
                        ) : (
                          <span className="g-disc grid size-7 shrink-0 place-items-center rounded-full text-xs font-semibold text-ink-2">
                            {initialOf(p.name, p.host)}
                          </span>
                        )}
                        <span className="flex min-w-0 flex-1 flex-col">
                          <span className="flex min-w-0 items-center gap-2">
                            <span className="truncate text-sm font-medium text-ink">{p.name || p.host || p.url}</span>
                            <span className="flex shrink-0 items-center gap-1.5 text-xs text-ink-3 max-[680px]:hidden">
                              <Lamp tone={any && p.online !== false ? "on" : "off"} />
                              <span className="tabular-nums">{statText}</span>
                            </span>
                          </span>
                          {(sOn || cOn) && (
                            <span className="truncate text-[11px] text-ink-3">
                              {w("共享成员")} · {w("前往 {name} 调整", { name: p.name || p.host || p.url })} ↗
                            </span>
                          )}
                        </span>
                      </Popover.Trigger>

                      <div className="flex shrink-0 items-center gap-1.5">
                        <div className="g-dock">
                          <button
                            type="button"
                            onClick={() => togglePeerCap(p.url, "shell")}
                            className={cn(DOCK_BTN, sOn && "g-dock-on")}
                          >
                            {sOn && <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-run" />}
                            <span>{w("终端与文件")}</span>
                          </button>
                          <button
                            type="button"
                            onClick={() => togglePeerCap(p.url, "icu")}
                            className={cn(DOCK_BTN, cOn && "g-dock-on")}
                          >
                            {cOn && <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-run" />}
                            <span>Computer Use</span>
                          </button>
                          <button
                            type="button"
                            onClick={() => togglePeerCap(p.url, "agent")}
                            className={cn(DOCK_BTN, aOn && "g-dock-on")}
                          >
                            {aOn && <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-run" />}
                            <span>{w("Agent 驱动")}</span>
                          </button>
                        </div>
                        <button
                          type="button"
                          aria-label={w("服务器详情")}
                          aria-expanded={detailOpen}
                          onClick={() => {
                            setOpenPop(null);
                            setDetailUrl((cur) => (cur === p.url ? "" : p.url));
                          }}
                          className="g-press grid size-7 place-items-center rounded-md text-ink-3 transition-colors hover:text-ink"
                        >
                          <ChevronRight size={14} aria-hidden />
                        </button>
                      </div>
                    </div>

                    <PopSurface
                      side="bottom"
                      align="start"
                      sideOffset={8}
                      className="no-bar max-h-[min(560px,78vh)] w-[356px] max-w-[calc(100vw-32px)] overflow-y-auto overscroll-contain rounded-[14px] p-3"
                    >
                      <PeerDetailContent
                        peer={p}
                        hostName={st.host}
                        onPatchPeer={patchPeer}
                        onRemoved={() => {
                          const gone = p.url;
                          setDetailUrl("");
                          commitState((cur) => ({ ...cur, peers: cur.peers.filter((x) => x.url !== gone) }));
                        }}
                      />
                    </PopSurface>
                  </Popover.Root>
                );
              })
            )}
          </section>
        </div>
      </main>
    </div>
  );
}
