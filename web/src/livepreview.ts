// A live reply changes only its channel's preview. The conversation and the sidebar use
// the same events, without waiting for another copy of the whole list.
import type { LastSaid, NodeRows, Session } from "./api/types.gen";
import { heldLog, onChannelLog } from "./chat/channel/log";
import { firstWords } from "./chat/fwdclip";
import { fromSatori } from "./chat/refs";
import { blockOf } from "./satori";
import { getCarried, onCarried, setCarried, useCarried } from "./store";
import { events, opened } from "./stream";

type Preview = LastSaid & { seq: number; at: number };
const key = (id: string) => `preview:${id}`;
const active = new Set<string>();

function show(id: string, message: Preview) {
  const text = firstWords(fromSatori(message.text), 200);
  const prev = getCarried<Preview>(key(id));
  if (!text) {
    if (prev?.seq === message.seq) clear(id);
    return;
  }
  if (prev?.seq === message.seq && prev.text === text) return;
  active.add(id);
  setCarried(key(id), { ...message, text });
}

function clear(id: string) {
  active.delete(id);
  setCarried(key(id), null);
}

// A page opened midway through a reply may already have its latest words in the conversation
// before another edit arrives. A live edit takes precedence over a fetch in flight.
onChannelLog((id) => {
  if (active.has(id)) return;
  const last = heldLog(id)?.msgs.findLast((m) => m.kind === "user" || m.kind === "progress" || m.kind === "reply");
  if (!last?.writing || !last.time || last.author.kind !== "agent") return;
  show(id, { seq: last.n, role: "assistant", at: last.time, session: last.author.session, nick: last.author.nick, text: last.text });
});

events.add((e) => {
  const id = e.channel?.id;
  if (!id) return;
  if (e.type === "channel-removed") return clear(id);
  const m = e.message;
  if (!m || (!m._data?.writing && !active.has(id))) return;
  const seq = Number(m.id);
  const prev = getCarried<Preview>(key(id));
  if (e.type === "message-deleted") {
    if (seq === prev?.seq) clear(id);
    return;
  }
  if (e.type !== "message-created" && e.type !== "message-updated") return;
  const kind = m._data?.kind ?? e._data?.kind;
  if (kind !== "progress" && kind !== "reply" && kind !== "user") return;
  if (!m.created_at || !Number.isSafeInteger(seq) || (prev && seq < prev.seq)) return;
  const text = blockOf(m).text || m._data?.wait?.text || "";
  if (kind === "user") return clear(id);
  if (!m._data?.writing && seq !== prev?.seq) {
    if (firstWords(fromSatori(text), 200)) clear(id);
    return;
  }

  // A live edit carries the full message, including any work and attachment elements.
  show(id, { seq, role: "assistant", at: m.created_at, session: m._data?.session, nick: m.user?.name, text });
});

// A list in flight can still show the first word after the final edit. Hand back to the
// list only when it has the finished message or a newer one.
onCarried((k) => {
  if (!active.size || (k !== "list" && k !== "noderows")) return;
  const rows = k === "list" ? getCarried<Session[]>(k) : getCarried<NodeRows>(k)?.channels;
  for (const { id, last } of rows ?? []) {
    if (!active.has(id) || !last?.at) continue;
    const p = getCarried<Preview>(key(id))!;
    if ((last.text && last.at > p.at) || (last.at === p.at && !last.writing)) clear(id);
  }
});

// The first screen can arrive before the socket opens. Only a reconnect can have
// previews left over from a previous stream.
let connectedBefore = false;
opened.add((node) => {
  if (node) return;
  if (connectedBefore) active.forEach(clear);
  connectedBefore = true;
});

export function useLastSaid(s: Session): LastSaid | undefined {
  const p = useCarried<Preview>(s.channel ? key(s.id) : null);
  const last = s.last;
  if (!p?.text || (last?.text && (last.at ?? 0) > p.at)) return last;
  if (last?.at !== p.at) return p;
  if (last.role !== "assistant" || (last.session && last.session !== p.session)) return last;
  return { ...last, text: p.text };
}
