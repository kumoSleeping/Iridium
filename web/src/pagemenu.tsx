// The page's own menu in the desktop app, where nothing has one of its own: 刷新, as Iridium's
// menus are, never the web view's (Back, Refresh, Save as, Print, Inspect; otae-c #469, #472).
// What has its own menu (a row's) opens that; where one types, the system's, for cut, copy and
// paste. In a browser, the browser's.
import { Menu } from "@base-ui/react/menu";
import { RotateCw } from "lucide-react";
import { useEffect } from "react";
import { t } from "./i18n";
import { inApp } from "./irapp";
import { MenuItems } from "./sidebar";
import { MenuPortal, useMenuAt, usePointAnchor } from "./ui";

export function PageMenu() {
  const [at, setAt] = useMenuAt();
  const anchor = usePointAnchor(at);
  useEffect(() => {
    const h = (e: MouseEvent) => {
      if (e.defaultPrevented || !inApp()) return;
      if ((e.target as Element | null)?.closest?.("input,textarea,[contenteditable]")) return;
      e.preventDefault();
      setAt({ x: e.clientX, y: e.clientY });
    };
    window.addEventListener("contextmenu", h);
    return () => window.removeEventListener("contextmenu", h);
  }, [setAt]);
  return (
    <Menu.Root open={at !== null} onOpenChange={(o) => !o && setAt(null)}>
      <MenuPortal>
        <Menu.Positioner anchor={anchor} side="bottom" align="start" sideOffset={4} collisionPadding={8} className="z-50">
          <MenuItems items={[{ icon: <RotateCw size={15} />, label: t("top.reload"), run: () => location.reload() }]} />
        </Menu.Positioner>
      </MenuPortal>
    </Menu.Root>
  );
}
