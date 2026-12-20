import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vitest";
import { isLinkPerson } from "../src/chat/channel/setup";
import { setLang } from "../src/i18n";
import { hasMark, ModeMark, modeName } from "../src/modes";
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
});
