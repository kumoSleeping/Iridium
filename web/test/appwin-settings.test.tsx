import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, test, vi } from "vitest";
import { Login, backServerOf } from "../src/appwin/login";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const origMatchMedia = window.matchMedia;

function installMatchMedia() {
  window.matchMedia = vi.fn().mockImplementation((q: string) => ({
    matches: false,
    media: q,
    addEventListener: () => {},
    removeEventListener: () => {},
  })) as unknown as typeof window.matchMedia;
}

afterEach(() => {
  window.matchMedia = origMatchMedia;
  delete (window as unknown as { _wails?: unknown })._wails;
  window.location.hash = "";
  document.body.innerHTML = "";
});

describe("appwin client settings header and back navigation", () => {
  test("backServerOf prefers authenticated current server then falls back to first logged-in/local", () => {
    expect(backServerOf(null)).toBeNull();
    expect(
      backServerOf({
        current: "https://unauth.example",
        servers: [
          { url: "https://unauth.example", host: "unauth.example", loggedIn: false },
          { url: "https://beta.example", host: "beta.example", title: "Beta", loggedIn: true },
        ],
      })?.url,
    ).toBe("https://beta.example");
    expect(
      backServerOf({
        current: "https://beta.example",
        servers: [
          { url: "http://127.0.0.1:7810", host: "127.0.0.1:7810", local: true, loggedIn: true },
          { url: "https://beta.example", host: "beta.example", title: "Beta", loggedIn: true },
        ],
      })?.url,
    ).toBe("https://beta.example");
    expect(
      backServerOf({
        current: "https://unauth.example",
        servers: [{ url: "https://unauth.example", host: "unauth.example", loggedIn: false }],
      }),
    ).toBeNull();
  });

  test("client settings header renders App Settings title and back button invoking ir:open", async () => {
    installMatchMedia();
    const calls: string[] = [];
    (window as unknown as { _wails: { invoke: (m: string) => void } })._wails = {
      invoke: (m) => calls.push(m),
    };
    window.location.hash = "#local";

    const host = document.createElement("div");
    document.body.append(host);
    const root = createRoot(host);
    await act(async () => root.render(<Login />));
    await act(async () => {
      window.dispatchEvent(
        new CustomEvent("ir-app", {
          detail: {
            lang: "zh",
            theme: "light",
            current: "https://beta.example",
            servers: [
              { url: "http://127.0.0.1:7810", host: "127.0.0.1:7810", local: true, loggedIn: true },
              { url: "https://beta.example", host: "beta.example", title: "Beta", loggedIn: true },
            ],
          },
        }),
      );
    });

    const header = host.querySelector("header")!;
    expect(header.textContent).toContain("客户端设置");
    const backBtn = Array.from(header.querySelectorAll("button")).find((b) =>
      b.textContent?.includes("Beta"),
    );
    expect(backBtn).toBeTruthy();
    expect(backBtn?.textContent).toContain("返回服务器");

    await act(async () => {
      backBtn!.click();
    });
    expect(calls).toContain("ir:open:https://beta.example");

    await act(async () => {
      window.dispatchEvent(new CustomEvent("ir-app", { detail: { lang: "en" } }));
    });
    expect(header.textContent).toContain("App Settings");

    await act(async () => root.unmount());
  });
});
