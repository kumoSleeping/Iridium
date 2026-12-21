// A refusal for access is shown as the server told it: why, and who can grant it (kumo,
// 2026-12-15); other codes in the page's words.
import { expect, test } from "vitest";
import { ApiError } from "../src/api/client";
import { t } from "../src/i18n";
import { errText } from "../src/toast";

test("a refusal for access is shown whole", () => {
  const said = "Managing this is refused: it needs Admin on otae. You act here as natsu, with User; an Admin of otae can give natsu Admin in Settings › 成员.";
  expect(errText(new ApiError(403, said, { code: "no_permission", message: said }))).toBe(said);
  expect(errText(new ApiError(409, "nick taken", { code: "name_taken", message: "nick taken" }))).not.toBe("nick taken");
});

test("node_updating maps to top.updating", () => {
  expect(errText(new ApiError(503, "otae is updating", { code: "node_updating", message: "otae is updating" }))).toBe(t("top.updating"));
});
