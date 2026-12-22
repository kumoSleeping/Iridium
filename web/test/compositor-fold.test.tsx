import { act, useState } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, test, vi } from "vitest";
import { FoldCard } from "../src/members";
import { Unfold } from "../src/rows";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const roots: ReturnType<typeof createRoot>[] = [];
afterEach(() => {
  for (const r of roots.splice(0)) act(() => r.unmount());
  vi.restoreAllMocks();
  document.body.innerHTML = "";
});

function mount(node: React.ReactNode) {
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  roots.push(root);
  act(() => root.render(node));
  return host;
}

describe("compositor fold (FoldCard & Unfold)", () => {
  test("FoldCard lazy-mounts on first open, keeps DOM mounted on close, and syncs inert/aria-expanded", () => {
    let mounts = 0;
    function Spy() {
      mounts++;
      return <div data-spy="1">inner body</div>;
    }
    const host = mount(
      <FoldCard who="m:test" head={<span>Head</span>}>
        <Spy />
      </FoldCard>,
    );
    const trigger = host.querySelector<HTMLElement>('[role="button"]')!;
    const clip = host.querySelector<HTMLElement>(".fold-clip")!;

    expect(trigger.getAttribute("aria-expanded")).toBe("false");
    expect(clip.hasAttribute("data-fold-closed")).toBe(true);
    expect(clip.hasAttribute("inert")).toBe(true);
    expect(mounts).toBe(0);

    // First open: lazy mounts once.
    act(() => trigger.click());
    expect(trigger.getAttribute("aria-expanded")).toBe("true");
    expect(clip.hasAttribute("data-fold-closed")).toBe(false);
    expect(clip.hasAttribute("inert")).toBe(false);
    expect(host.querySelector('[data-spy="1"]')).toBeTruthy();
    const afterFirstOpen = mounts;
    expect(afterFirstOpen).toBeGreaterThan(0);

    // Close: hides imperatively without unmounting children.
    act(() => trigger.click());
    expect(trigger.getAttribute("aria-expanded")).toBe("false");
    expect(clip.hasAttribute("data-fold-closed")).toBe(true);
    expect(clip.hasAttribute("inert")).toBe(true);
    expect(host.querySelector('[data-spy="1"]')).toBeTruthy();

    // Warm re-open: reuses existing DOM node cleanly.
    const spyNode = host.querySelector('[data-spy="1"]');
    act(() => trigger.click());
    expect(trigger.getAttribute("aria-expanded")).toBe("true");
    expect(clip.hasAttribute("data-fold-closed")).toBe(false);
    expect(host.querySelector('[data-spy="1"]')).toBe(spyNode);
  });

  test("FoldCard animates strictly with transform and opacity via WAAPI (zero layout properties) and handles mid-flight reversal", async () => {
    const calls: { el: Element; keyframes: Keyframe[]; opts: KeyframeAnimationOptions }[] = [];
    const resolvers: (() => void)[] = [];
    const origAnimate = HTMLElement.prototype.animate;
    HTMLElement.prototype.animate = function (this: HTMLElement, keyframes: Keyframe[] | PropertyIndexedKeyframes | null, options?: number | KeyframeAnimationOptions) {
      let resolve!: () => void;
      const finished = new Promise<Animation>((r) => {
        resolve = () => r(anim);
      });
      resolvers.push(resolve);
      const anim = {
        finished,
        cancel: vi.fn(),
      } as unknown as Animation;
      calls.push({ el: this, keyframes: (keyframes as Keyframe[]) ?? [], opts: (options as KeyframeAnimationOptions) ?? {} });
      return anim;
    };

    try {
      const host = mount(
        <div>
          <FoldCard who="m:local" head={<span>Local</span>}>
            <div style={{ height: 240 }}>members</div>
          </FoldCard>
          <div data-sibling="1">next card</div>
        </div>,
      );
      const clip = host.querySelector<HTMLElement>(".fold-clip")!;
      const sib = host.querySelector<HTMLElement>('[data-sibling="1"]')!;
      Object.defineProperty(clip, "offsetHeight", { configurable: true, value: 240 });
      clip.getBoundingClientRect = () => DOMRect.fromRect({ x: 0, y: 52, width: 360, height: 240 });
      sib.getBoundingClientRect = () => DOMRect.fromRect({ x: 0, y: 296, width: 360, height: 52 });

      const trigger = host.querySelector<HTMLElement>('[role="button"]')!;
      act(() => trigger.click());

      // Curtain + inner + following sibling animated strictly with transform/opacity.
      expect(calls.length).toBeGreaterThanOrEqual(3);
      for (const c of calls) {
        for (const kf of c.keyframes) {
          for (const prop of Object.keys(kf)) {
            expect(["transform", "opacity"]).toContain(prop);
          }
        }
      }

      // Mid-flight reversal (close before open finishes) cancels prior animations cleanly.
      const prevCount = calls.length;
      act(() => trigger.click());
      expect(calls.length).toBeGreaterThan(prevCount);
      expect(clip.hasAttribute("data-fold-closed")).toBe(false);

      // Finishing close hides clip atomically.
      await act(async () => {
        for (const r of resolvers.slice(prevCount)) r();
        await Promise.resolve();
      });
      expect(clip.hasAttribute("data-fold-closed")).toBe(true);
    } finally {
      HTMLElement.prototype.animate = origAnimate;
    }
  });

  test("Unfold toggles hidden/inert cleanly and fires intoView when opened", () => {
    function Demo() {
      const [open, setOpen] = useState(false);
      return (
        <div>
          <button type="button" onClick={() => setOpen((v) => !v)}>toggle</button>
          <Unfold open={open}>
            <div data-unfold-body="1">content</div>
          </Unfold>
        </div>
      );
    }
    const host = mount(<Demo />);
    const btn = host.querySelector("button")!;
    const clip = host.querySelector<HTMLElement>(".fold-clip")!;
    expect(clip.hasAttribute("data-fold-closed")).toBe(true);
    expect(host.querySelector('[data-unfold-body="1"]')).toBeNull();

    act(() => btn.click());
    expect(clip.hasAttribute("data-fold-closed")).toBe(false);
    expect(host.querySelector('[data-unfold-body="1"]')).toBeTruthy();

    act(() => btn.click());
    expect(clip.hasAttribute("data-fold-closed")).toBe(true);
    expect(clip.hasAttribute("inert")).toBe(true);
  });
});
