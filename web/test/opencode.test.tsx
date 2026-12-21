import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vitest";
import type { AgentQuota } from "../src/api/types.gen";
import { isLinkPerson } from "../src/chat/channel/setup";
import { KIND_HUES } from "../src/hues";
import { setLang } from "../src/i18n";
import { hasMark, ModeMark, modeName } from "../src/modes";
import { quotaFor } from "../src/quota";
import { Logo } from "../src/ui";

test("OpenCode modes have localized labels and distinct compact controls", () => {
  setLang("zh");
  expect(modeName({ id: "build" })).toBe("构建");
  expect(modeName({ id: "plan" })).toBe("只做计划");
  setLang("en");
  expect(modeName({ id: "build" })).toBe("Build");
  expect(modeName({ id: "plan" })).toBe("Plan only");
  setLang("zh");
  const marks = ["build", "plan"].map((id) => {
    expect(hasMark("opencode", id)).toBe(true);
    return renderToStaticMarkup(<ModeMark agent="opencode" id={id} />);
  });
  expect(marks[0]).not.toBe(marks[1]);
});

test("OpenCode is a harness with a theme-aware mark at every size", () => {
  expect(isLinkPerson("opencode")).toBe(false);
  for (const size of [12, 16, 24, 48]) {
    const svg = renderToStaticMarkup(<Logo agent="opencode" size={size} />);
    expect(svg).toContain("text-ink");
    expect(svg).toContain("currentColor");
    expect(svg).toContain(`width:${size}px`);
  }
  expect(KIND_HUES.opencode).toBeTruthy();
});

test("quotaFor scopes OpenCode quotas by provider prefix", () => {
  const go: AgentQuota = {
    agent: "opencode",
    provider: "opencode-go",
    live: true,
    at: 1,
    windows: [{ group: "monthly", percent: 25 }],
  };
  const fallback: AgentQuota = {
    agent: "opencode",
    live: true,
    at: 1,
    windows: [{ group: "session", percent: 10 }],
  };
  expect(quotaFor([go], "opencode", ["opencode-go/deepseek-v4.1-flash"])).toBe(go);
  expect(quotaFor([go], "opencode", ["opencode/deepseek-v4.1-flash"])).toBeUndefined();
  expect(quotaFor([fallback], "opencode", ["opencode/deepseek-v4.1-flash"])).toBeUndefined();
});
