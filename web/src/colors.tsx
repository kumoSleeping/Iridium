// Colour tags (the user, 2026-11-06): at the foot of a session's or a folder's menu, a row of
// presets and a colour wheel (TagDots); one press tags it, a press on its own colour takes the tag off. A session's
// is a highlighter's stroke over its name (Marked), a folder's tints the folder. Kept by the
// daemon: a session's on its row (Session.color), a folder's on its mark in the carried "guilds".
// An agent's colour is its session's tag (kumo, 2026-12-08): the stroke over its name wherever a
// channel shows it, the dots at the foot of its face's menu, so that agents of one model are told
// apart.
import { Menu } from "@base-ui/react/menu";
import { Check } from "lucide-react";
import type { CSSProperties } from "react";
import type { Color, Session, SessionState } from "./api/types.gen";
import { ColorPicker, spectrum } from "./colorwheel";
import { colorsOf, NO_GUILDS, useGuilds, type FolderColors } from "./guilds";
import { t } from "./i18n";
import { patchSessions } from "./pending";
import { useRowField, useCarriedPick } from "./store";
import { COLORS, colorVar, inkOn, isPreset } from "./tagcolor";
import { errText, toast } from "./toast";
import { cn } from "./ui";
import { isAgent, localSession, recordID, recordOf } from "./who";

export { COLORS, colorVar };
export { Marked } from "./marked";
export const colorName = (c: Color) => (isPreset(c) ? t(`color.${c}`) : c);

/** Every folder's colour tag, by path. */
export const useFolderColors = (): FolderColors => colorsOf(useGuilds() ?? NO_GUILDS);

/** A colour tag and how to set it ("" takes it off). */
export type Tags = { value?: Color; set: (c: Color | "") => void };

/** A session's colour tag, set from its menu (pending.ts: drawn at once); a guest's of a channel it
 *  is in (an archived one's none); another Iridium's set there. None for a remote computer's. */
export function sessionTags(s: Session, full = true): Tags | undefined {
  if ((!full && s.archived) || s.computer) return undefined;
  return { value: s.color, set: (c) => void patchSessions(s.id, { color: c as Color }).catch((e) => toast(t("err.action"), { error: true, description: errText(e) })) };
}

/** An agent's colour: its session's tag as the list has it (a change drawn at once), or from its
 *  live session state when the list has no row for it or the session runs on another node (a far:
 *  session, a guest's view, or another Iridium's agent). A person, nothing, none. */
export function useAgentColor(a: { session: string; member: string; node?: string; person?: boolean } | undefined): Color | undefined {
  const here = a && !a.person ? localSession(a) : undefined;
  const color = useRowField(here, (row) => row && (row.color ?? ""));
  const id = a && !a.person ? (here ?? (a.member && isAgent(a.member) ? recordOf(a) : a.node && a.session ? recordID(a.session, a.node) : null)) : null;
  return useCarriedPick<SessionState, Color | undefined>(id ? "session:" + id : null, (st) => (color !== undefined && !st?.node ? color : st?.color) || undefined);
}

const DOT_KEY = "group/tag relative grid min-w-0 flex-1 cursor-pointer place-items-center rounded-md select-none outline-none data-highlighted:bg-fill focus-visible:after:absolute focus-visible:after:bottom-0 focus-visible:after:h-0.5 focus-visible:after:w-4 focus-visible:after:rounded-full focus-visible:after:bg-ink";

function Dot({ color, selected, small, paint }: { color?: string; selected: boolean; small?: boolean; paint?: { fill: string; ink: string; halo?: boolean } }) {
  const fill = paint?.fill ?? (color ? colorVar(color) : spectrum);
  const ink = paint?.ink ?? (color ? inkOn(color) : "white");
  return (
    <span
      aria-hidden
      className={cn(
        "grid place-items-center rounded-full transition-[scale,outline-color] duration-(--dur-2) ease-(--ease-spring) group-active/tag:scale-90 motion-safe:group-hover/tag:scale-110",
        small ? "size-3.5 pointer-coarse:size-4" : "size-[18px]",
        selected && "outline-[1.5px] outline-offset-[2px]",
      )}
      style={{ background: fill, color: ink, outlineColor: selected ? `color-mix(in srgb, ${fill} 75%, var(--ink))` : undefined }}
    >
      {selected && <Check size={small ? 10 : 12} strokeWidth={3.5} className={cn("g-pop", paint?.halo && "drop-shadow-[0_0_1.5px_rgb(0_0_0/0.9)]")} />}
    </span>
  );
}

/** A dot before the colours that is no colour of its own (外观 › 颜色's 黑白, 流动; kumo #551): its
 *  name, how it is painted, and whether it is the one chosen. */
export type LeadDot = { key: string; label: string; paint: { fill: string; ink: string; halo?: boolean }; on: boolean; pick: () => void };

/** One dot's room in a row of them: every row as far apart (kumo #546). */
const DOT_ROOM = 33;

/** The last swatch becomes the selected solid colour, with the same outline as a preset. lead:
 *  dots before the colours, in the same row. */
export function ColorDots({ value, onChange, onPreview, lead = [], menu = false }: { value?: Color; onChange: (color: Color) => void; onPreview?: (c: string) => void; lead?: LeadDot[]; menu?: boolean }) {
  const custom = value?.startsWith("#") ? value : undefined;
  const keyClass = cn(DOT_KEY, menu ? "h-7 basis-7 pointer-coarse:h-9 pointer-coarse:basis-9" : "h-9 basis-8");
  return (
    <div
      className={cn("flex items-center justify-between", menu && "w-full")}
      style={menu ? undefined : { width: `min(100%, ${(COLORS.length + 1 + lead.length) * DOT_ROOM}px)` }}
      role="group"
      aria-label={t("color.tags")}
    >
      {lead.map((d) => (
        <button key={d.key} type="button" aria-pressed={d.on} aria-label={d.label} title={d.label} className={keyClass} onClick={d.pick}>
          <Dot selected={d.on} small={menu} paint={d.paint} />
        </button>
      ))}
      {COLORS.map((c) => {
        const on = value === c;
        const name = colorName(c);
        const props = {
          className: keyClass,
          onClick: () => onChange(on ? "" : c),
          "aria-label": on ? t("color.off", { color: name }) : t("color.tagged", { color: name }),
          title: name,
          children: <Dot color={c} selected={on} small={menu} />,
        };
        return menu ? <Menu.Item key={c} {...props} /> : <button key={c} type="button" aria-pressed={on} {...props} />;
      })}
      <ColorPicker value={custom} menu={menu} onChange={onChange} {...(onPreview ? { onPreview } : {})} className={keyClass}>
        <Dot color={custom} selected={!!custom} small={menu} />
      </ColorPicker>
    </div>
  );
}

export function TagDots({ tags, i }: { tags: Tags; i: number }) {
  return (
    <div style={{ "--i": i } as CSSProperties} className={cn("px-1", i > 0 ? "mt-1.5 border-t border-edge pt-1.5" : "py-0.5")}>
      <ColorDots menu value={tags.value} onChange={tags.set} />
    </div>
  );
}
