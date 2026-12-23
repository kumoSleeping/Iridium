// Putting words on the clipboard. A browser has navigator.clipboard only in a secure context
// (https, localhost); Iridium is also opened over plain http, by a LAN address (docs/public.md),
// where a copy of the page's own puts them there.

/** Puts text on the clipboard. */
export async function writeText(text: string): Promise<void> {
  if (navigator.clipboard) return navigator.clipboard.writeText(text);
  copyAs({ "text/plain": text });
}

/** A copy of the page's own, what it puts there by format; throws where the browser takes none
 *  (outside a press). */
export function copyAs(data: Record<string, string>): void {
  // Said by the event, not by execCommand: WebKit answers false with nothing selected, and copies.
  let put = false;
  const copy = (e: ClipboardEvent) => {
    e.preventDefault();
    for (const [type, words] of Object.entries(data)) e.clipboardData?.setData(type, words);
    put = true;
  };
  document.addEventListener("copy", copy, { once: true });
  document.execCommand("copy");
  document.removeEventListener("copy", copy);
  if (!put) throw new Error(); // no words: "Action failed" says it all
}
