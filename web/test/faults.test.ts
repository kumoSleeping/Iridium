// What went wrong is read from the server's registered cause alone (docs/faults.md).
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { expect, test } from "vitest";
import { ApiError } from "../src/api/client";
import { FAULTS } from "../src/api/faults.gen";
import { faultOf, faultText } from "../src/faults";
import { en } from "../src/i18n/en";
import { zh } from "../src/i18n/zh";
import { errText } from "../src/toast";

const codes = Object.entries(FAULTS) as [string, { told: boolean }][];
const words = (l: object) => Object.keys(l).filter((k) => k.startsWith("code.")).map((k) => k.slice(5)).sort();

test("each cause not told by its message has its words, and no words are left without a cause", () => {
  const worded = codes.filter(([, f]) => !f.told).map(([c]) => c).sort();
  expect(words(zh)).toEqual(worded);
  expect(words(en)).toEqual(worded);
});

test("why a linked Iridium does not answer is told apart", () => {
  const said = ["node_offline", "node_sessions_down", "node_updating", "node_unanswered", "peer_old", "here_old", "offline"].map(faultText);
  expect(said).not.toContain(undefined);
  expect(new Set(said).size).toBe(said.length);
});

test("one status, many causes: the code decides, not the status", () => {
  const at = (code?: string) => errText(new ApiError(409, "as the server said", code ? { code, message: "as the server said" } : {}));
  expect(at("nick_taken")).not.toBe(at("cu_busy"));
  expect(at("bad_request")).toBe("as the server said"); // told whole
  expect(at("not_registered")).toBe("as the server said");
  expect(faultOf(new ApiError(409, "", { code: "not_registered" }))).toBeUndefined();
  expect(at()).toBe("as the server said");
});

// A status chosen for words is a guess at the cause. What a status alone tells stays: whether to
// ask again, that a range is past the end, that a picture is still being written.
const ALLOWED = new Set(["401", "404", "405", "410", "416", "425", "429", "501", "502", "503", "504", "200", "204", "206", "500"]);
const FILES = new Map([["devicekey.ts", ["400", "403"]], ["chat/pictures.tsx", ["422"]], ["chat/channel/cuscreen.tsx", ["403"]]]);

test("no page guesses a cause from a status", () => {
  const root = join(__dirname, "../src");
  const found: string[] = [];
  for (const f of readdirSync(root, { recursive: true, encoding: "utf8" })) {
    if (!/\.tsx?$/.test(f) || f.includes(".gen.")) continue;
    for (const m of readFileSync(join(root, f), "utf8").matchAll(/\bstatus\s*[!=]==?\s*(\d{3})\b/g))
      if (!ALLOWED.has(m[1]!) && !FILES.get(f)?.includes(m[1]!)) found.push(`${f}: status ${m[1]}`);
  }
  expect(found).toEqual([]);
});
