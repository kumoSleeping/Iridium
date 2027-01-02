// A small switch of words or marks (usage.tsx, device/page.tsx); not in the first screen.
import { useRef, type ReactNode } from "react";
import { useHorizontalWheel } from "./wheel";
import { cn, Tip } from "./ui";

/** A small switch: words, or marks with their names as tips, the one chosen on a lighter pill
 *  inside a soft one. */
export function Pills<T extends string>({ label, value, onChange, options, wrap }: { label: string; value: T; onChange: (v: T) => void; options: { value: T; label: string; icon?: ReactNode; onAhead?: () => void }[]; wrap?: boolean }) {
  return (
    <div role="radiogroup" aria-label={label} className={cn("flex rounded-full p-0.5", wrap ? "min-w-0 flex-wrap justify-end gap-y-0.5" : "shrink-0")}>
      {options.map((o) => {
        const key = (
          <button
            key={o.value}
            type="button"
            role="radio"
            aria-checked={o.value === value}
            aria-label={o.label}
            onPointerEnter={o.onAhead}
            onFocus={o.onAhead}
            onClick={() => onChange(o.value)}
            className={cn(
              "g-press grid h-5 place-items-center rounded-full text-[length:calc(11px*var(--s))] transition-colors duration-(--dur-2) pointer-coarse:h-7",
              o.icon ? "w-6 pointer-coarse:w-8" : "px-2.5",
              o.value === value ? "g-picked font-medium text-ink" : "text-ink-3 hover:text-ink",
            )}
          >
            {o.icon ?? o.label}
          </button>
        );
        return o.icon ? (
          <Tip key={o.value} label={o.label}>
            {key}
          </Tip>
        ) : (
          key
        );
      })}
    </div>
  );
}

/** Horizontal scrollable pill tab bar shared by multi-node member rights and MyDevicesKey. */
export function PillTabTrack({
  count,
  label,
  className,
  children,
  ...rest
}: {
  count: number;
  label?: string;
  className?: string;
  children: ReactNode;
} & Record<string, unknown>) {
  const ref = useRef<HTMLDivElement>(null);
  useHorizontalWheel(ref, count > 1);
  return (
    <div
      ref={ref}
      role="tablist"
      aria-label={label}
      {...rest}
      className={cn("no-bar flex min-w-0 flex-nowrap items-center gap-1 overflow-x-auto", className)}
    >
      {children}
    </div>
  );
}

/** One pill tab inside PillTabTrack. */
export function PillTab({
  active,
  muted,
  onClick,
  className,
  children,
  ...rest
}: {
  active: boolean;
  muted?: boolean;
  onClick: () => void;
  className?: string;
  children: ReactNode;
} & Record<string, unknown>) {
  return (
    <button
      type="button"
      role="tab"
      aria-selected={active}
      onClick={onClick}
      {...rest}
      className={cn(
        "g-press inline-flex h-7 shrink-0 items-center gap-1.5 rounded-full px-2.5 text-xs transition-colors duration-(--dur-1)",
        active ? "g-picked font-medium text-ink shadow-[inset_0_0_0_1px_var(--edge)]" : "text-ink-2 hover:g-picked hover:text-ink",
        muted && !active && "opacity-60",
        className,
      )}
    >
      {children}
    </button>
  );
}
