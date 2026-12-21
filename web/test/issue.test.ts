// 签发链接 on a login's devices (docs/web.md "签发"): one's own from a device that may let others
// in, a guest too; another's only to one that manages.
import { expect, test } from "vitest";
import type { DeviceLogin } from "../src/api/types.gen";
import { mayIssue } from "../src/devices";

const dev = (p: Partial<DeviceLogin>): DeviceLogin => ({ id: "d", platform: "", bound: true, createdAt: 0, lastSeenAt: 0, expiresAt: 0, ...p }) as DeviceLogin;

test("one's own: from a device not let in by another", () => {
  for (const via of ["issue", "passkey"] as const) expect(mayIssue(true, false, [dev({ via, current: true })])).toBe(true);
  expect(mayIssue(true, false, [dev({ via: "issue" })])).toBe(false); // not this device
  expect(mayIssue(true, true, [dev({ via: "device", current: true })])).toBe(false);
  expect(mayIssue(true, true, [dev({ via: "cli", current: true })])).toBe(false);
  expect(mayIssue(true, true, [dev({ current: true, app: true })])).toBe(false); // the app's from before
  expect(mayIssue(true, false, [dev({ current: true })])).toBe(true); // a browser's from before
  expect(mayIssue(true, true, undefined)).toBe(false); // not known yet
});

test("another's: who manages", () => {
  expect(mayIssue(false, true)).toBe(true);
  expect(mayIssue(false, false, [dev({ via: "issue", current: true })])).toBe(false);
});
