// Bars that stay (styles.css "classic-bars"): where the system's scrollbars take room (macOS's
// 始终显示滚动条, a mouse, Windows), html has classic-bars and the bars are the page's own, with
// no track and no hairline beside them (kumo #29). Read at load and as the window comes back (a
// mouse plugged in meanwhile).

/** The system's bars take room: a box that must scroll is narrower inside than out. */
function classic(): boolean {
  const probe = document.createElement("div");
  probe.style.cssText =
    "position:absolute;top:-999px;width:100px;height:100px;overflow:scroll;scrollbar-width:auto";
  document.body.append(probe);
  const room = probe.offsetWidth - probe.clientWidth;
  probe.remove();
  return room > 0;
}

export function watchScrollbars() {
  const read = () =>
    document.documentElement.classList.toggle("classic-bars", classic());
  read();
  addEventListener("focus", read);
}
