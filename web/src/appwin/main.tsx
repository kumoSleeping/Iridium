// The desktop app's own page (app/, docs/app.md "登录"): built apart (vite.app.config.ts) into
// app/assets/ui, with the web app's own parts and look.
import { StrictMode, useEffect, useLayoutEffect, useState } from "react";
import { createRoot } from "react-dom/client";
import { textPaste } from "../editmenu";
import { FieldMenu } from "../fieldmenu";
import "../styles.css";
import { AskPanel } from "./ask";
import { ask, followTheme, onAnswer, whenReady } from "./bridge";
import { ConsolePage, defaultPrefs, emptyConsoleState, type ConsolePrefs, type ConsoleState } from "./console";
import Detail from "./detail";
import { Hub } from "./hub";
import { Login } from "./login";
import { Notice } from "./notice";
import { PrefsPage } from "./prefs";
import { takeAppLang, useWords, w } from "./words";

addEventListener("contextmenu", (e) => {
  if (!(e.target as Element).closest?.("input,textarea,[contenteditable]")) e.preventDefault();
});

function AppEditMenu() {
  useWords();
  return (
    <FieldMenu
      labels={{ cut: w("剪切"), copy: w("复制"), paste: w("粘贴"), selectAll: w("全选") }}
      readClipboard={() => textPaste(true)}
      onError={() => {}}
    />
  );
}

type HomeMode = "console" | "prefs" | "add" | "who";

function initialHomeMode(): HomeMode {
  const h = location.hash.replace(/^#/, "");
  if (h === "console") return "console";
  if (h === "prefs") return "prefs";
  if (h === "who") return "who";
  return "add";
}

/** Switches cleanly at 0ms between Login (who/add), ConsolePage (#console), and PrefsPage (#prefs)
 *  inside the main window's home pane, keeping pre-injected first-frame ConsoleState and chrome. */
export function HomeRoot({ initialMode }: { initialMode?: HomeMode } = {}) {
  const [mode, setMode] = useState<HomeMode>(() => initialMode ?? initialHomeMode());
  const [consoleData, setConsoleData] = useState<ConsoleState | null>(null);
  const [focusServer, setFocusServer] = useState<string>("");
  const [focusSeq, setFocusSeq] = useState<number>(0);
  const [shortcutError, setShortcutError] = useState<boolean>(false);
  const [chrome, setChrome] = useState<{ keys: string; inset: number } | null>(null);
  const [full, setFull] = useState(false);

  // Subscribe before Login or ConsolePage sends its greeting from a passive effect.
  useLayoutEffect(() => {
    const onHash = () => setMode(initialHomeMode());
    window.addEventListener("hashchange", onHash);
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
        setConsoleData(next);
        if (next.theme) followTheme({ theme: next.theme });
        if (typeof next.lang === "string") takeAppLang(next.lang);
      }
      if (d.shortcutError) {
        setShortcutError(true);
      }
      if (typeof d.focusServer === "string" && d.focusServer) {
        setFocusServer(d.focusServer);
        setFocusSeq((n) => n + 1);
      }
      if (d.view === "console" || d.view === "prefs" || d.view === "who" || d.view === "add") {
        setMode(d.view);
      }
    });
    return () => {
      window.removeEventListener("hashchange", onHash);
      stop();
    };
  }, []);

  useLayoutEffect(() => {
    if (location.hash !== "#" + mode) history.replaceState(null, "", "#" + mode);
  }, [mode]);

  useEffect(() => {
    if (mode === "prefs" && !consoleData) {
      whenReady(() => ask("ir:console:hello"));
    }
  }, [mode, consoleData]);

  const patchPrefs = (patch: Partial<ConsolePrefs>) => {
    setConsoleData((cur) => {
      const base = cur ?? emptyConsoleState();
      const nextPrefs = { ...(base.prefs ?? defaultPrefs(base)), ...patch };
      return {
        ...base,
        theme: patch.theme ?? base.theme,
        lang: patch.lang ?? base.lang,
        prefs: nextPrefs,
      };
    });
  };

  if (mode !== "console" && focusServer) setFocusServer("");
  if (mode === "prefs") {
    return (
      <PrefsPage
        state={consoleData ?? emptyConsoleState()}
        onBack={() => setMode("console")}
        onPatchPrefs={patchPrefs}
        chrome={chrome}
        full={full}
        shortcutError={shortcutError}
        onClearShortcutError={() => setShortcutError(false)}
      />
    );
  }
  if (mode === "console") {
    return (
      <ConsolePage
        initial={consoleData}
        chrome={chrome}
        full={full}
        focusServer={focusServer}
        focusSeq={focusSeq}
        onOpenPrefs={() => setMode("prefs")}
        onStateChange={setConsoleData}
      />
    );
  }
  return <Login initialView={mode} />;
}

const rootEl = typeof document !== "undefined" ? document.getElementById("root") : null;
if (rootEl) {
  createRoot(rootEl).render(
    <StrictMode>
      <AppEditMenu />
      {location.hash === "#ask" ? (
        <AskPanel />
      ) : location.hash === "#notice" ? (
        <Notice />
      ) : location.hash === "#detail" ? (
        <Detail />
      ) : location.hash === "#hub" || location.hash.startsWith("#hub:") ? (
        <Hub />
      ) : (
        <HomeRoot />
      )}
    </StrictMode>,
  );
}
