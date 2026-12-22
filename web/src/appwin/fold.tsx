// Rows of the app's own pages that come and go fold open and shut, never jump (docs/前端设计规范.md
// "出现、消失都要动画"): kumo, 2026-11-22, the list jumped as this computer's row came in.
import { type ReactNode, useEffect, useRef, useState } from "react";
import { useCompositorFold } from "../fold";

export type Shown<T> = { item: T; key: string; state: "in" | "new" | "out" };

/** items as drawn: those there at the first draw just are; those after fold open; those taken
 *  away stay, folding shut, then go. */
export function useFolding<T>(
  items: T[] | null,
  key: (t: T) => string,
): Shown<T>[] {
  const [shown, setShown] = useState<Shown<T>[]>([]);
  const drawn = useRef(false);
  useEffect(() => {
    if (items === null) return;
    const first = !drawn.current;
    drawn.current = true;
    setShown((prev) => {
      const keys = new Set(items.map(key));
      const had = new Set(
        prev.filter((p) => p.state !== "out").map((p) => p.key),
      );
      const next: Shown<T>[] = items.map((item) => {
        const k = key(item);
        return { item, key: k, state: first || had.has(k) ? "in" : "new" };
      });
      // The ones gone, at their places, folding shut.
      prev.forEach((p, i) => {
        if (!keys.has(p.key))
          next.splice(Math.min(i, next.length), 0, { ...p, state: "out" });
      });
      return next;
    });
    // By the keys, not the list itself: a list made anew at each draw (a filter) drew the page
    // again without end, the picker's web process at 86% of a core, shown or hidden (kumo,
    // 2026-11-23).
  }, [items === null ? null : items.map(key).join("\n")]);
  // Those folded shut go once the fold is done.
  useEffect(() => {
    if (!shown.some((s) => s.state === "out")) return;
    const t = setTimeout(
      () => setShown((s) => s.filter((x) => x.state !== "out")),
      400,
    );
    return () => clearTimeout(t);
  }, [shown]);
  // Each row as it is now: what changed in one (its name) is drawn without the keys changing.
  const now = new Map((items ?? []).map((item) => [key(item), item]));
  return shown.map((s) =>
    now.has(s.key) ? { ...s, item: now.get(s.key)! } : s,
  );
}

/** One row folding: open when "in", opening when "new", shutting when "out" (or hidden). */
export function Fold({
  state,
  children,
}: {
  state: "in" | "new" | "out";
  children: ReactNode;
}) {
  const open = state !== "out";
  const { clipRef, curtainRef, innerRef } = useCompositorFold({
    open,
    animateInitial: state === "new",
    lazy: false,
  });
  return (
    <div
      ref={clipRef}
      aria-hidden={!open || undefined}
      inert={!open || undefined}
      className="fold-clip"
    >
      <div ref={curtainRef} className="fold-curtain">
        <div ref={innerRef} className="fold-inner">
          {children}
        </div>
      </div>
    </div>
  );
}
