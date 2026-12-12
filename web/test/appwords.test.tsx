// The app's own pages in the app's language (otae-c #462: 设置 stayed Chinese in English): the
// state's lang, or one changed elsewhere, and they are drawn in it.
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, test } from "vitest";
import { Login } from "../src/appwin/login";
import { useWords, w } from "../src/appwin/words";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

function Row() {
  useWords();
  return <p>{w("外观")} · {w("已连接 {n} ms", { n: 32 })} · {w("QGI IR")}</p>;
}

test("the app's pages follow the app's language", async () => {
  const host = document.createElement("div");
  document.body.append(host);
  const tell = (detail: unknown) => window.dispatchEvent(new CustomEvent("ir-app", { detail }));
  await act(async () => tell({ lang: "zh" }));
  await act(async () => createRoot(host).render(<Row />));
  expect(host.textContent).toBe("外观 · 已连接 32 ms · QGI IR");
  await act(async () => tell({ lang: "en" }));
  expect(host.textContent).toBe("Appearance · Connected 32 ms · QGI IR");
  expect(localStorage.getItem("ir-app-lang")).toBe("en");
});

test("login window keys follow appwin words without main-app i18n", async () => {
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  const tell = (detail: unknown) => window.dispatchEvent(new CustomEvent("ir-app", { detail }));
  await act(async () => root.render(<Login />));
  await act(async () => tell({ lang: "zh", os: "linux", servers: [] }));
  expect(host.querySelector("[data-win-keys] button")?.getAttribute("aria-label")).toBe("最小化");
  await act(async () => tell({ lang: "en" }));
  expect(host.querySelector("[data-win-keys] button")?.getAttribute("aria-label")).toBe("Minimize");
  await act(async () => root.unmount());
  host.remove();
});
