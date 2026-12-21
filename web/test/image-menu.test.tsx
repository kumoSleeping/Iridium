import { Tooltip } from "@base-ui/react/tooltip";
import { QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, test, vi } from "vitest";
import * as client from "../src/api/client";
import { Copyable } from "../src/chat/copyable";
import * as clipboard from "../src/chat/copyimage";
import { Picture } from "../src/chat/files";
import { Gallery } from "../src/chat/gallery";
import "../src/chat/react";
import { FieldMenu } from "../src/fieldmenu";
import { t } from "../src/i18n";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// The thumbnail identifies which original to copy. Recall targets the enclosing
// message, with the same permissions and confirmation as a message of words.
test("an image-only message offers both image copy and message actions", async () => {
  const host = document.body.appendChild(document.createElement("div"));
  const root = createRoot(host);
  const copy = vi.spyOn(clipboard, "copyImage").mockResolvedValue("toast");
  const send = vi.spyOn(client, "sat").mockResolvedValue({});
  const item = (label: string) => [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find((el) => el.textContent?.trim() === label);
  const open = async () => {
    const image = host.querySelectorAll("img")[1]!;
    await act(async () => void image.dispatchEvent(new MouseEvent("contextmenu", { button: 2, bubbles: true, cancelable: true })));
  };
  try {
    await act(async () => root.render(
      <QueryClientProvider client={client.queryClient}>
        <Tooltip.Provider>
          <Copyable copy="" who="Ann" act={{ channel: "room", seq: 43, may: true }} quote={() => {}}>
            <Picture src="/thumb1" full="/original1" name="one" />
            <Picture src="/thumb2" full="/original2" name="two" />
          </Copyable>
        </Tooltip.Provider>
      </QueryClientProvider>,
    ));
    await open();
    expect(item(t("msg.quote"))).toBeDefined();
    expect(item(t("msg.takeBack"))).toBeDefined();
    await act(async () => item(t("msg.copyImage"))!.click());
    expect(copy).toHaveBeenCalledExactlyOnceWith("/original2");
    await open();
    await act(async () => item(t("msg.takeBack"))!.click());
    expect(send).not.toHaveBeenCalled();
    await act(async () => item(t("msg.recallSure"))!.click());
    expect(send).toHaveBeenCalledExactlyOnceWith("message.delete", { channel_id: "room", message_id: "43" });
  } finally {
    await act(async () => root.unmount());
    host.remove();
    client.queryClient.clear();
    vi.restoreAllMocks();
  }
});

// A desktop right click belongs to the full picture, not the page or the
// thumbnail's message. A touch long press keeps the system image menu.
test("the viewer copies the original from its own mouse menu and stays open", async () => {
  const host = document.body.appendChild(document.createElement("div"));
  const root = createRoot(host);
  const copy = vi.spyOn(clipboard, "copyImage").mockResolvedValue("toast");
  const shot = { full: "/original", under: "/thumb", name: "photo" };
  let desktop = false;
  const pointer = (target: Element, type: string, pointerType: string, button = 0) => {
    const event = new PointerEvent(type, { pointerType, button, bubbles: true, cancelable: true });
    target.dispatchEvent(event);
    return event;
  };
  try {
    await act(async () => root.render(
      <Tooltip.Provider>
        <FieldMenu enabled={() => desktop} reload={t("top.reload")} labels={{ cut: "", copy: "", paste: "", selectAll: "" }} onError={vi.fn()} readClipboard={vi.fn()} />
        <Gallery shots={() => [shot]}>
          <Copyable copy="" quote={() => {}}>
            <Picture src={shot.under} full={shot.full} name={shot.name} />
          </Copyable>
        </Gallery>
      </Tooltip.Provider>,
    ));
    await act(async () => host.querySelector("button")!.click());
    const image = document.querySelector<HTMLImageElement>('img[src="/original"]')!;
    await act(async () => {
      pointer(image, "pointerdown", "touch");
      expect(pointer(image, "contextmenu", "touch").defaultPrevented).toBe(false);
      pointer(image, "pointercancel", "touch");
    });

    desktop = true;
    await act(async () => {
      pointer(image, "pointerdown", "mouse", 2);
      pointer(image, "contextmenu", "mouse", 2);
      pointer(image, "pointerup", "mouse", 2);
    });
    const items = [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')];
    expect(items.map((item) => item.textContent?.trim())).toEqual([t("msg.copyImage")]);
    const action = items[0]!;
    await act(async () => {
      pointer(action, "pointerdown", "mouse");
      pointer(action, "pointerup", "mouse");
      action.click();
    });
    expect(copy).toHaveBeenCalledExactlyOnceWith(shot.full);
    expect(image.isConnected).toBe(true);
  } finally {
    await act(async () => root.unmount());
    host.remove();
    vi.restoreAllMocks();
  }
});
