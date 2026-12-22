// The causes the server answers a refusal with (internal/fault, docs/faults.md), in this page's words.
// What went wrong is read from its code here, never guessed from a status: one status has many causes.
import { ApiError } from "./api/client";
import { FAULTS } from "./api/faults.gen";
import { t } from "./i18n";
import type { Key } from "./i18n/zh";

export type FaultCode = keyof typeof FAULTS;
/** The causes said by the page: all but those whose message says it itself (told). */
type Worded = { [K in FaultCode]: (typeof FAULTS)[K]["told"] extends true ? never : K }[FaultCode];

// A cause registered without its words does not compile: the error names the keys missing in i18n.
type Unworded = Exclude<`code.${Worded}`, Key>;
const worded: [Unworded] extends [never] ? true : Unworded = true;
void worded;

const known = (code: unknown): code is FaultCode => typeof code === "string" && Object.hasOwn(FAULTS, code);

/** The registered cause of a failed call; undefined: none given (the network, another program). */
export function faultOf(e: unknown): FaultCode | undefined {
  const code = e instanceof ApiError ? (e.body as { code?: unknown } | null | undefined)?.code : undefined;
  return known(code) ? code : undefined;
}

/** The same of an answer fetched by hand; its body is read. */
export async function faultIn(r: Response): Promise<FaultCode | undefined> {
  const body = (await r.json().catch(() => null)) as { code?: unknown } | null;
  return known(body?.code) ? body.code : undefined;
}

/** A cause's words; undefined: a code this page does not know, or one its own message tells. */
export function faultText(code: string | undefined): string | undefined {
  return known(code) && !FAULTS[code].told ? t(`code.${code as Worded}`) : undefined;
}
