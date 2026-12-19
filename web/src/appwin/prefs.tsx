// Local Application Preferences (#prefs): appearance & rail, system bar / DND / updates, and
// shortcuts. Rendered directly inside mygo://localhost with 0ms switching to/from #console and
// zero imports from main-app i18n, store, data, or api modules.
import { Check, ChevronLeft, LoaderCircle, Minus, Plus, RefreshCw } from "lucide-react";
import { type ReactNode, useEffect, useRef, useState } from "react";
import { Segmented } from "../segmented";
import { COLORS, colorVar, inkOn } from "../tagcolor";
import { IconKey, Switch, cn } from "../ui";
import { WinKeyPair } from "../winkey";
import { ask, followTheme } from "./bridge";
import { defaultPrefs, type ConsolePrefs, type ConsoleShortcuts, type ConsoleState } from "./console";
import { takeAppLang, useWords, w } from "./words";

const PRESET_LABEL: Record<string, string> = {
  red: "红",
  orange: "橙",
  yellow: "黄",
  green: "绿",
  blue: "蓝",
  purple: "紫",
};

const TINT_WAVE_BG =
  "conic-gradient(oklch(0.76 0.08 200), oklch(0.76 0.08 238), oklch(0.76 0.08 285), oklch(0.76 0.08 335), oklch(0.76 0.08 50), oklch(0.76 0.08 200))";

const TINT_INK_BG = "linear-gradient(135deg, var(--ink) 50%, var(--paper) 50%)";

function PrefsBlock({ title, first, children }: { title: string; first?: boolean; children: ReactNode }) {
  return (
    <section className={cn("flex flex-col", !first && "border-t border-edge pt-5")}>
      <h2 className="m-0 px-2 pb-2 text-[13px] font-semibold text-ink">{title}</h2>
      <div className="flex flex-col">{children}</div>
    </section>
  );
}

function PrefsField({
  label,
  sub,
  children,
}: {
  label: ReactNode;
  sub?: ReactNode;
  children: ReactNode;
}) {
  return (
    <div className="flex min-h-11 items-center justify-between gap-4 px-2 py-1.5">
      <span className="flex min-w-0 flex-col">
        <span className="truncate text-[14px] text-ink">{label}</span>
        {sub !== undefined && <span className="truncate text-xs text-ink-3">{sub}</span>}
      </span>
      <span className="flex shrink-0 items-center gap-2">{children}</span>
    </div>
  );
}

function WordKey({ label, sure, run, danger }: { label: string; sure?: string; run: () => void; danger?: boolean }) {
  const [armed, setArmed] = useState(false);
  useEffect(() => {
    if (!armed) return;
    const t = setTimeout(() => setArmed(false), 4000);
    return () => clearTimeout(t);
  }, [armed]);
  return (
    <button
      type="button"
      onClick={() => (sure && !armed ? setArmed(true) : (setArmed(false), run()))}
      onBlur={() => setArmed(false)}
      className={cn(
        "g-press h-7 rounded-md px-2.5 text-[13px]",
        danger || armed ? "text-err hover:g-picked" : "text-ink-2 hover:g-picked hover:text-ink",
      )}
    >
      {armed ? sure : label}
    </button>
  );
}

type LeadOption = { key: string; label: string; fill: string; ink: string };

function ColorDotRow({
  label,
  value,
  leads,
  onChange,
  onPreview,
}: {
  label: string;
  value: string;
  leads: LeadOption[];
  onChange: (val: string) => void;
  onPreview?: (hex: string) => void;
}) {
  const custom = /^#[0-9a-f]{6}$/i.test(value) ? value : "";
  const dotCls =
    "group relative grid size-7 place-items-center rounded-md outline-none focus-visible:ring-2 focus-visible:ring-ink/20";

  return (
    <div role="group" aria-label={label} className="flex items-center gap-1">
      {leads.map((it) => {
        const selected = value === it.key || (it.key === "ink" && value === "");
        return (
          <button
            key={it.key}
            type="button"
            title={it.label}
            aria-label={it.label}
            aria-pressed={selected}
            onClick={() => onChange(it.key)}
            className={dotCls}
          >
            <span
              aria-hidden
              className={cn(
                "grid size-[18px] place-items-center rounded-full shadow-[inset_0_0_0_0.5px_var(--edge)] transition-transform duration-(--dur-1) group-hover:scale-110",
                selected && "outline-[1.5px] outline-offset-2 outline-ink",
              )}
              style={{ background: it.fill, color: it.ink }}
            >
              {selected && <Check size={11} strokeWidth={3.2} />}
            </span>
          </button>
        );
      })}
      {COLORS.map((c) => {
        const selected = value === c;
        const name = w(PRESET_LABEL[c] ?? c);
        const fill = colorVar(c);
        return (
          <button
            key={c}
            type="button"
            title={name}
            aria-label={name}
            aria-pressed={selected}
            onClick={() => onChange(selected ? (leads[0]?.key ?? "") : c)}
            className={dotCls}
          >
            <span
              aria-hidden
              className={cn(
                "grid size-[18px] place-items-center rounded-full transition-transform duration-(--dur-1) group-hover:scale-110",
                selected && "outline-[1.5px] outline-offset-2 outline-ink",
              )}
              style={{ background: fill, color: inkOn(c) }}
            >
              {selected && <Check size={11} strokeWidth={3.2} />}
            </span>
          </button>
        );
      })}
      <label title={w("自定义颜色")} className={cn(dotCls, "cursor-pointer")}>
        <input
          type="color"
          aria-label={w("自定义颜色")}
          value={custom || "#3b82f6"}
          onInput={(e) => onPreview?.(e.currentTarget.value)}
          onChange={(e) => {
            const hex = e.currentTarget.value;
            onPreview?.("");
            onChange(hex);
          }}
          onBlur={() => onPreview?.("")}
          className="sr-only"
        />
        <span
          aria-hidden
          className={cn(
            "grid size-[18px] place-items-center rounded-full shadow-[inset_0_0_0_0.5px_var(--edge)] transition-transform duration-(--dur-1) group-hover:scale-110",
            custom && "outline-[1.5px] outline-offset-2 outline-ink",
          )}
          style={{ background: custom || TINT_WAVE_BG, color: custom ? inkOn(custom) : "white" }}
        >
          {custom && <Check size={11} strokeWidth={3.2} />}
        </span>
      </label>
    </div>
  );
}

function chordLabel(chord: string, mac: boolean): string {
  const keys: Record<string, string> = {
    Up: "↑",
    Down: "↓",
    Left: "←",
    Right: "→",
    Plus: "+",
    ...(mac ? { Ctrl: "⌃", Alt: "⌥", Shift: "⇧", Cmd: "⌘" } : { Cmd: "Super" }),
  };
  return chord
    .split("+")
    .map((k) => keys[k] ?? k)
    .join(mac ? "" : "+");
}

function chordFromEvent(e: KeyboardEvent): string {
  const mods: string[] = [];
  if (e.ctrlKey) mods.push("Ctrl");
  if (e.altKey) mods.push("Alt");
  if (e.shiftKey) mods.push("Shift");
  if (e.metaKey) mods.push("Cmd");
  if (["Control", "Alt", "AltGraph", "Shift", "Meta", "OS", "Dead", "Process", "Unidentified"].includes(e.key)) {
    return "";
  }
  let key = e.key.replace(/^Arrow/, "");
  if (/^Key[A-Z]$/.test(e.code)) key = e.code.slice(3);
  else if (/^Digit[0-9]$/.test(e.code)) key = e.code.slice(5);
  else if (key === " ") key = "Space";
  else if (key === "+") key = "Plus";
  else if (key.length === 1) key = key.toUpperCase();
  return [...mods, key].join("+");
}

function ShortcutSettings({
  keys,
  mac,
  error,
  onClearError,
  onChange,
  onRecordingChange,
}: {
  keys: ConsoleShortcuts;
  mac: boolean;
  error: boolean;
  onClearError: () => void;
  onChange: (patch: Partial<ConsoleShortcuts>) => void;
  onRecordingChange: (recording: boolean) => void;
}) {
  const [record, setRecord] = useState<"" | "global" | "previous" | "next">("");
  const ref = useRef<HTMLDivElement>(null);

  useEffect(() => {
    onRecordingChange(record !== "");
  }, [record, onRecordingChange]);

  const save = (key: "global" | "previous" | "next" | "digits", value: string) => {
    onClearError();
    onChange({ [key]: value } as Partial<ConsoleShortcuts>);
    ask("ir:shortcuts:" + JSON.stringify({ key, value }));
  };

  useEffect(() => {
    const node = ref.current;
    if (!node || !record) return;

    const applyChord = (chord: string) => {
      if (chord === "Escape") {
        setRecord("");
        return;
      }
      if (record === "global" && (chord === "Backspace" || chord === "Delete")) {
        save("global", "");
        setRecord("");
        return;
      }
      if (!chord.includes("+") && !/^F\d{1,2}$/.test(chord)) return;
      save(record, chord);
      setRecord("");
    };

    const onInjected = (e: Event) => {
      applyChord((e as CustomEvent<string>).detail);
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.isComposing) return;
      const chord = chordFromEvent(e);
      if (!chord) return;
      e.preventDefault();
      e.stopPropagation();
      applyChord(chord);
    };

    node.addEventListener("ir-key-record", onInjected);
    node.addEventListener("keydown", onKeyDown);
    return () => {
      node.removeEventListener("ir-key-record", onInjected);
      node.removeEventListener("keydown", onKeyDown);
    };
  }, [record]);

  const row = (name: "global" | "previous" | "next", label: string) => (
    <PrefsField label={label}>
      <button
        type="button"
        aria-label={label}
        data-key-record={record === name ? "" : undefined}
        onClick={() => {
          onClearError();
          setRecord(name);
        }}
        onBlur={() => setRecord("")}
        className={cn(
          "g-press inline-flex h-7 items-center rounded-md px-2.5 font-mono text-xs transition-colors",
          record === name
            ? "g-picked font-sans text-ink ring-1 ring-ink"
            : keys[name]
              ? "g-tag text-ink hover:g-picked"
              : "g-tag font-sans text-ink-3 hover:g-picked hover:text-ink",
        )}
      >
        {record === name ? w("按下快捷键") : keys[name] ? chordLabel(keys[name]!, mac) : w("未设置")}
      </button>
      {name === "global" && keys.global && (
        <button
          type="button"
          onClick={() => {
            save("global", "");
            setRecord("");
          }}
          className="g-press rounded-md px-1.5 py-1 text-xs text-ink-3 hover:text-ink-2"
        >
          {w("清除")}
        </button>
      )}
    </PrefsField>
  );

  const digits = [
    { v: "primary", label: mac ? "⌘ 1–9" : "Ctrl+1–9" },
    { v: "alt", label: mac ? "⌥ 1–9" : "Alt+1–9" },
    { v: "off", label: w("关") },
  ];

  return (
    <div ref={ref} className="flex flex-col">
      {row("global", w("全局唤起窗口"))}
      {row("previous", w("上一台服务器"))}
      {row("next", w("下一台服务器"))}
      <PrefsField label={w("数字键切服")}>
        <Segmented
          label={w("数字键切服")}
          value={keys.digits || "primary"}
          onChange={(v) => save("digits", v)}
          items={digits.map((it) => ({ ...it, icon: <span className="text-xs font-medium">{it.label}</span> }))}
        />
      </PrefsField>
      {error && (
        <p role="alert" className="m-0 px-2 pt-1 text-xs text-err">
          {w("快捷键已被占用或无法注册")}
        </p>
      )}
    </div>
  );
}

export function PrefsPage({
  state,
  onBack,
  onPatchPrefs,
  chrome,
  full,
  shortcutError,
  onClearShortcutError,
}: {
  state: ConsoleState;
  onBack: () => void;
  onPatchPrefs: (patch: Partial<ConsolePrefs>) => void;
  chrome?: { keys: string; inset: number } | null;
  full?: boolean;
  shortcutError?: boolean;
  onClearShortcutError?: () => void;
}) {
  useWords();
  const prefs = state.prefs ?? defaultPrefs(state);
  const mac = state.os === "darwin";
  const [checking, setChecking] = useState(false);
  const [recordingKey, setRecordingKey] = useState(false);

  useEffect(() => {
    setChecking(false);
  }, [prefs.update.available, prefs.update.pct, prefs.update.error, prefs.update.notice, prefs.update.updating]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || recordingKey) return;
      const el = e.target as HTMLElement | null;
      if (el && (el.tagName === "INPUT" || el.tagName === "TEXTAREA")) return;
      e.preventDefault();
      onBack();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onBack, recordingKey]);

  const winKeys = () => {
    const keys = chrome?.keys ?? "right";
    if (keys !== "right" && keys !== "close") return null;
    return (
      <WinKeyPair
        mac={mac}
        full={!!full}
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

  const upd = prefs.update;

  return (
    <div className="flex h-full flex-col bg-paper text-ink select-none [&_*:focus-visible]:outline-none">
      <header data-app-drag className="flex h-11 shrink-0 items-center justify-between pr-3 pl-5">
        <div className="flex min-w-0 items-center gap-2">
          {!!chrome?.inset && <span aria-hidden className="shrink-0" style={{ width: chrome.inset }} />}
          <button
            type="button"
            onClick={onBack}
            className="g-press inline-flex h-7 items-center gap-1 rounded-md px-2 text-[13px] text-ink-3 transition-colors duration-(--dur-1) hover:g-picked hover:text-ink"
          >
            <ChevronLeft size={15} aria-hidden />
            <span>{w("本机控制台")}</span>
          </button>
          <span className="text-[13px] font-medium text-ink">{w("应用偏好")}</span>
        </div>
        <div className="flex shrink-0 items-center gap-1">{winKeys()}</div>
      </header>

      <main className="no-bar flex min-h-0 flex-1 flex-col overflow-y-auto">
        <div className="mx-auto flex w-full max-w-[700px] flex-col gap-6 px-7 pt-3 pb-10 max-[680px]:px-4">
          {/* Section 1: 外观与窗口栏 */}
          <PrefsBlock title={w("外观与窗口栏")} first>
            <PrefsField label={w("外观主题")}>
              <Segmented
                label={w("外观主题")}
                value={prefs.theme || "auto"}
                onChange={(v) => {
                  followTheme({ theme: v });
                  onPatchPrefs({ theme: v });
                  ask("ir:theme:" + v);
                }}
                items={[
                  { v: "auto", label: w("跟随系统"), icon: <span className="text-xs">{w("跟随系统")}</span> },
                  { v: "light", label: w("浅色"), icon: <span className="text-xs">{w("浅色")}</span> },
                  { v: "dark", label: w("深色"), icon: <span className="text-xs">{w("深色")}</span> },
                ]}
              />
            </PrefsField>

            <PrefsField label={w("强调色")}>
              <ColorDotRow
                label={w("强调色")}
                value={prefs.tint || "ink"}
                leads={[
                  { key: "ink", label: w("黑白"), fill: TINT_INK_BG, ink: "var(--on-ink)" },
                  { key: "wave", label: w("流动"), fill: TINT_WAVE_BG, ink: "white" },
                ]}
                onChange={(v) => {
                  onPatchPrefs({ tint: v });
                  ask("ir:tint:" + v);
                }}
              />
            </PrefsField>

            <PrefsField label={w("侧栏底色")}>
              <ColorDotRow
                label={w("侧栏底色")}
                value={prefs.railTint || "wave"}
                leads={[
                  { key: "ink", label: w("黑白"), fill: TINT_INK_BG, ink: "var(--on-ink)" },
                  { key: "wave", label: w("流动"), fill: TINT_WAVE_BG, ink: "white" },
                ]}
                onChange={(v) => {
                  onPatchPrefs({ railTint: v });
                  ask("ir:railtint:" + v);
                }}
                onPreview={(c) => ask("ir:preview:rail:" + c)}
              />
            </PrefsField>

            <PrefsField label={w("头像框")}>
              <ColorDotRow
                label={w("头像框")}
                value={prefs.faceRim || ""}
                leads={[{ key: "", label: w("默认"), fill: TINT_INK_BG, ink: "var(--on-ink)" }]}
                onChange={(v) => {
                  onPatchPrefs({ faceRim: v });
                  ask("ir:frame:" + v);
                }}
                onPreview={(c) => ask("ir:preview:frame:" + c)}
              />
            </PrefsField>

            <PrefsField label={w("缩放")}>
              <span className="flex items-center gap-1">
                <IconKey label={w("缩小")} onClick={() => ask("ir:zoom:out")}>
                  <Minus size={15} />
                </IconKey>
                <button
                  type="button"
                  aria-label={w("实际大小")}
                  onClick={() => ask("ir:zoom:reset")}
                  className="g-press w-12 rounded-md text-center text-sm text-ink-2 tabular-nums hover:g-picked hover:text-ink"
                >
                  {Math.round((prefs.zoom || 1) * 100)}%
                </button>
                <IconKey label={w("放大")} onClick={() => ask("ir:zoom:in")}>
                  <Plus size={15} />
                </IconKey>
              </span>
            </PrefsField>

            <PrefsField label={w("服务器栏位置")}>
              <Segmented
                label={w("服务器栏位置")}
                value={prefs.railAt || "left"}
                onChange={(v) => {
                  onPatchPrefs({ railAt: v });
                  ask("ir:railat:" + v);
                }}
                items={[
                  { v: "left", label: w("左侧"), icon: <span className="text-xs">{w("左侧")}</span> },
                  { v: "top", label: w("顶部"), icon: <span className="text-xs">{w("顶部")}</span> },
                ]}
              />
            </PrefsField>

            <PrefsField label={w("侧栏图标倾角")}>
              <Segmented
                label={w("侧栏图标倾角")}
                value={prefs.railTilt || "right"}
                onChange={(v) => {
                  onPatchPrefs({ railTilt: v });
                  ask("ir:railtilt:" + v);
                }}
                items={[
                  { v: "left", label: w("左倾"), icon: <span className="text-xs">{w("左倾")}</span> },
                  { v: "straight", label: w("端正"), icon: <span className="text-xs">{w("端正")}</span> },
                  { v: "right", label: w("右倾"), icon: <span className="text-xs">{w("右倾")}</span> },
                ]}
              />
            </PrefsField>

            <PrefsField label={w("风味装饰")}>
              <Switch
                label={w("风味装饰")}
                on={!!prefs.fun}
                onChange={(v) => {
                  onPatchPrefs({ fun: v });
                  ask("ir:fun:" + (v ? "1" : "0"));
                }}
              />
            </PrefsField>

            <PrefsField label={w("语言")}>
              <Segmented
                label={w("语言")}
                value={prefs.lang || ""}
                onChange={(v) => {
                  takeAppLang(v);
                  onPatchPrefs({ lang: v });
                  ask("ir:lang:" + v);
                }}
                items={[
                  { v: "", label: w("跟随系统"), icon: <span className="text-xs">{w("跟随系统")}</span> },
                  { v: "zh", label: "中文", icon: <span className="text-xs">中文</span> },
                  { v: "en", label: "English", icon: <span className="text-xs">English</span> },
                ]}
              />
            </PrefsField>
          </PrefsBlock>

          {/* Section 2: 系统栏、勿扰与更新 */}
          <PrefsBlock title={w("系统栏、勿扰与更新")}>
            <PrefsField label={w("勿扰模式")}>
              <Switch
                label={w("勿扰模式")}
                on={!!prefs.dnd}
                onChange={(v) => {
                  onPatchPrefs({ dnd: v });
                  ask("ir:dnd:" + (v ? "on" : "off"));
                }}
              />
            </PrefsField>

            {mac && (
              <>
                <PrefsField label={w("隐藏程序坞图标")}>
                  <Switch
                    label={w("隐藏程序坞图标")}
                    on={!!prefs.hideDock && prefs.menuBarIcon}
                    disabled={!prefs.menuBarIcon}
                    onChange={(v) => {
                      onPatchPrefs({ hideDock: v });
                      ask("ir:hidedock:" + (v ? "on" : "off"));
                    }}
                  />
                </PrefsField>

                <PrefsField label={w("显示菜单栏图标")}>
                  <Switch
                    label={w("显示菜单栏图标")}
                    on={prefs.menuBarIcon}
                    onChange={(v) => {
                      onPatchPrefs({ menuBarIcon: v });
                      ask("ir:menubar:" + (v ? "show" : "hide"));
                    }}
                  />
                </PrefsField>

                {prefs.menuBarIcon && (
                  <PrefsField label={w("菜单栏角标")}>
                    <Segmented
                      label={w("菜单栏角标")}
                      value={prefs.menuBarBadge || "number"}
                      onChange={(v) => {
                        onPatchPrefs({ menuBarBadge: v });
                        ask("ir:menubar:" + v);
                      }}
                      items={[
                        { v: "number", label: w("数字"), icon: <span className="text-xs">{w("数字")}</span> },
                        { v: "dot", label: w("圆点"), icon: <span className="text-xs">{w("圆点")}</span> },
                        { v: "off", label: w("关"), icon: <span className="text-xs">{w("关")}</span> },
                      ]}
                    />
                  </PrefsField>
                )}

                <PrefsField label={w("辅助功能授权")}>
                  <WordKey label={w("打开")} run={() => ask("ir:accessibility")} />
                </PrefsField>
              </>
            )}

            <PrefsField label={w("版本与更新")} sub={state.version || undefined}>
              {upd.updating ? (
                <span className="inline-flex items-center gap-1.5 text-[13px] text-ink-3 tabular-nums">
                  <LoaderCircle size={13} aria-hidden className="animate-spin" />
                  {typeof upd.pct === "number" ? w("更新中 {n}%", { n: upd.pct }) : w("更新中")}
                </span>
              ) : upd.available ? (
                <>
                  <span className="text-xs text-ink-2 tabular-nums">{upd.available}</span>
                  <WordKey label={w("更新并重启")} run={() => ask("ir:update:restart")} />
                </>
              ) : typeof upd.pct === "number" ? (
                <span className="text-[13px] text-ink-3 tabular-nums">{w("下载中 {n}%", { n: upd.pct })}</span>
              ) : checking ? (
                <span className="inline-flex items-center gap-1.5 text-[13px] text-ink-3">
                  <LoaderCircle size={13} aria-hidden className="animate-spin" />
                  {w("检查中")}
                </span>
              ) : (
                <>
                  {upd.error ? (
                    <button
                      type="button"
                      title={upd.error}
                      onClick={() => {
                        setChecking(true);
                        ask("ir:update");
                      }}
                      className="g-press text-[13px] text-err"
                    >
                      {w("更新失败")}
                    </button>
                  ) : (
                    <button
                      type="button"
                      onClick={() => {
                        setChecking(true);
                        ask("ir:update");
                      }}
                      className="g-press inline-flex h-7 items-center gap-1.5 rounded-md px-2 text-[13px] text-ink-2 hover:g-picked hover:text-ink"
                    >
                      <RefreshCw size={13} aria-hidden />
                      <span>{upd.notice === "已是最新" ? w("已是最新") : w("检查更新")}</span>
                    </button>
                  )}
                  {upd.canRestart && (
                    <WordKey label={w("重启应用")} sure={w("确认重启")} run={() => ask("ir:restart")} />
                  )}
                </>
              )}
            </PrefsField>

            {typeof upd.beta === "boolean" && (
              <PrefsField label={w("Beta 更新")}>
                <Switch
                  label={w("Beta 更新")}
                  on={upd.beta}
                  onChange={(v) => {
                    onPatchPrefs({ update: { ...upd, beta: v } });
                    ask("ir:beta:" + (v ? "on" : "off"));
                  }}
                />
              </PrefsField>
            )}
          </PrefsBlock>

          {/* Section 3: 快捷键 */}
          <PrefsBlock title={w("快捷键")}>
            <ShortcutSettings
              keys={prefs.shortcuts}
              mac={mac}
              error={!!shortcutError}
              onClearError={() => onClearShortcutError?.()}
              onRecordingChange={setRecordingKey}
              onChange={(patch) => onPatchPrefs({ shortcuts: { ...prefs.shortcuts, ...patch } })}
            />
          </PrefsBlock>
        </div>
      </main>
    </div>
  );
}
