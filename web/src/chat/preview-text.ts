// A file's text for its preview (preview.tsx): its first MB, by a Range. Asked as its key is pointed
// at or pressed (files.tsx Preview), so the window opens with it drawn.
import { queryClient } from "../api/client";
import { type Lost, lostWhy } from "./files";
import { decodeText, PREVIEW_BYTES, rangeTotal, type TextEncoding } from "./preview-lib";

export type Got = { text: string; cut: boolean; encoding: TextEncoding } | "binary" | { lost: Lost };

const key = (url: string) => ["preview-text", url];

async function read(url: string): Promise<Got> {
  try {
    const r = await fetch(url, { headers: { Range: `bytes=0-${PREVIEW_BYTES - 1}` }, credentials: "same-origin" });
    // An empty file has no first byte to give.
    if (r.status === 416) return { text: "", cut: false, encoding: "utf-8" };
    if (!r.ok) return { lost: await lostWhy(r) };
    const bytes = new Uint8Array(await r.arrayBuffer());
    const total = r.status === 206 ? rangeTotal(r.headers.get("Content-Range")) : undefined;
    const cut = total !== undefined ? total > bytes.length : bytes.length > PREVIEW_BYTES;
    const decoded = decodeText(cut ? bytes.subarray(0, PREVIEW_BYTES) : bytes, cut);
    return decoded === null ? "binary" : { text: decoded.text, cut, encoding: decoded.encoding };
  } catch {
    return { lost: "unreadable" };
  }
}

/** The text of the file at url: what came in the last ten seconds, or asked now. One that could not
 *  be read is asked again the next time. */
export async function getText(url: string): Promise<Got> {
  const got = await queryClient.fetchQuery({ queryKey: key(url), queryFn: () => read(url), staleTime: 10_000, gcTime: 60_000 });
  if (typeof got === "object" && "lost" in got) queryClient.removeQueries({ queryKey: key(url), exact: true });
  return got;
}

/** The text already come, if it has. */
export const cameText = (url: string) => queryClient.getQueryData<Got>(key(url));
