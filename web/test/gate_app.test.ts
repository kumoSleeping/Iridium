import { readFileSync } from "node:fs";
import path from "node:path";
import vm from "node:vm";
import { describe, expect, it, vi } from "vitest";

const gatePath = path.resolve(import.meta.dirname, "../../internal/webapp/web/gate.js");

function runGateApp(opts: {
  url: string;
  session: Record<string, unknown>;
  loginOptions?: { status: number; data: Record<string, unknown> };
}) {
  const src = readFileSync(gatePath, "utf8");
  const u = new URL(opts.url);
  const assign = vi.fn();
  const replace = vi.fn();
  const doc = document.implementation.createHTMLDocument("gate");
  doc.body.innerHTML = `
    <img id="face" hidden>
    <div class="spinner"></div>
    <div id="v-wait" class="view"></div>
    <div id="v-login" class="view" hidden>
      <div id="setup" hidden>
        <button id="setup-copy" type="button"><span id="setup-copy-label"></span></button>
        <code id="setup-cmd">ir invite</code>
      </div>
      <div id="pick">
        <div id="ways">
          <button id="login" type="button" hidden></button>
          <button id="add-open" type="button"></button>
          <form id="link-form">
            <input id="link" type="url">
            <button id="link-go" type="submit" disabled></button>
          </form>
        </div>
        <div id="add" class="off" aria-hidden="true"></div>
      </div>
    </div>
    <div id="v-renew" class="view" hidden></div>
    <div id="v-join" class="view" hidden></div>
    <div id="v-app" class="view" hidden></div>
    <div id="v-code" class="view" hidden></div>
    <div id="v-bind" class="view" hidden></div>
    <div id="v-bad" class="view" hidden><p class="note"></p><a id="bad-back" hidden></a></div>
    <div id="v-done" class="view" hidden></div>
    <p id="name-note"></p>
    <p id="status"></p>
  `;

  let domReady: (() => void) | null = null;
  const origAdd = doc.addEventListener.bind(doc);
  doc.addEventListener = ((type: string, fn: EventListenerOrEventListenerObject) => {
    if (type === "DOMContentLoaded" && typeof fn === "function") {
      domReady = fn as () => void;
      return;
    }
    origAdd(type, fn);
  }) as typeof doc.addEventListener;

  const fetch = vi.fn(async (reqUrl: string) => {
    if (reqUrl === "/_ir/api/session") {
      return new Response(JSON.stringify(opts.session), { status: 200 });
    }
    if (reqUrl === "/_ir/api/login/options" && opts.loginOptions) {
      return new Response(JSON.stringify(opts.loginOptions.data), { status: opts.loginOptions.status });
    }
    return new Response("{}", { status: 404 });
  });

  const sandbox: Record<string, unknown> = {
    document: doc,
    navigator: { language: "zh-CN" },
    location: {
      href: u.href,
      origin: u.origin,
      host: u.host,
      pathname: u.pathname,
      search: u.search,
      hash: u.hash,
      assign,
      replace,
    },
    history: { replaceState: vi.fn() },
    fetch,
    indexedDB: { open: () => { throw new Error("no idb"); } },
    crypto: { getRandomValues: (a: Uint8Array) => a },
    PublicKeyCredential: function () {},
    URL,
    URLSearchParams,
    btoa,
    atob,
    setTimeout,
    clearTimeout,
    sessionStorage: { getItem: () => null, setItem: () => {}, removeItem: () => {} },
    localStorage: { getItem: () => null },
    addEventListener: () => {},
  };
  sandbox.window = sandbox;

  vm.runInNewContext(src, sandbox, { filename: "gate.js" });
  expect(domReady).not.toBeNull();
  domReady!();
  return { doc, assign, replace, fetch };
}

const flush = () => new Promise((resolve) => setTimeout(resolve, 20));

describe("gate.js /_ir/app login view and error codes", () => {
  it("hides passkey button and shows invite link when passkey is unavailable", async () => {
    const { doc, assign } = runGateApp({
      url: "https://iridium.taildf15d9.ts.net/_ir/app?id=req1",
      session: { authenticated: false, passkey: false, setup: false },
    });
    await flush();

    expect(doc.getElementById("login")!.hidden).toBe(true);
    expect(doc.getElementById("add")!.hidden).toBe(true);
    expect(doc.getElementById("add-open")!.hidden).toBe(true);
    expect(doc.getElementById("setup")!.hidden).toBe(true);
    expect(doc.getElementById("link-form")!.hidden).toBe(false);
    expect(doc.getElementById("status")!.textContent).toBe("未绑定通行密钥");
    expect(doc.getElementById("status")!.classList.contains("error")).toBe(false);

    const input = doc.getElementById("link") as HTMLInputElement;
    input.value = "https://iridium.taildf15d9.ts.net/_ir/join#abcdef0123456789abcdef";
    doc.getElementById("link-form")!.dispatchEvent(new Event("submit", { cancelable: true }));
    expect(assign).toHaveBeenCalledWith(
      "https://iridium.taildf15d9.ts.net/_ir/join?app=req1#abcdef0123456789abcdef",
    );
  });

  it("does not attach app id to cross-origin invite links", async () => {
    const { doc, assign } = runGateApp({
      url: "https://iridium.taildf15d9.ts.net/_ir/app?id=req1",
      session: { authenticated: false, passkey: false, setup: false },
    });
    await flush();

    const input = doc.getElementById("link") as HTMLInputElement;
    input.value = "https://other.example/_ir/join#abcdef0123456789abcdef";
    doc.getElementById("link-form")!.dispatchEvent(new Event("submit", { cancelable: true }));
    expect(assign).toHaveBeenCalledWith("https://other.example/_ir/join#abcdef0123456789abcdef");
  });

  it("shows setup block and invite link without passkey button on first sign-in", async () => {
    const { doc } = runGateApp({
      url: "https://iridium.taildf15d9.ts.net/_ir/app?id=req1",
      session: { authenticated: false, passkey: false, setup: true },
    });
    await flush();

    expect(doc.getElementById("login")!.hidden).toBe(true);
    expect(doc.getElementById("setup")!.hidden).toBe(false);
    expect(doc.getElementById("link-form")!.hidden).toBe(false);
    expect(doc.getElementById("status")!.textContent).toBe("");
  });

  it("keeps passkey button when bound and surfaces no_passkey and bad_origin codes", async () => {
    const noPasskey = runGateApp({
      url: "https://iridium.taildf15d9.ts.net/_ir/app?id=req1",
      session: { authenticated: false, passkey: true, setup: false },
      loginOptions: { status: 409, data: { code: "no_passkey" } },
    });
    await flush();
    expect(noPasskey.doc.getElementById("login")!.hidden).toBe(false);
    expect(noPasskey.doc.getElementById("link-form")!.hidden).toBe(true);
    noPasskey.doc.getElementById("login")!.click();
    await flush();
    expect(noPasskey.doc.getElementById("status")!.textContent).toBe("未绑定通行密钥");
    expect(noPasskey.doc.getElementById("status")!.classList.contains("error")).toBe(true);

    const badOrigin = runGateApp({
      url: "https://iridium.taildf15d9.ts.net/_ir/app?id=req1",
      session: { authenticated: false, passkey: true, setup: false },
      loginOptions: { status: 403, data: { code: "bad_origin" } },
    });
    await flush();
    badOrigin.doc.getElementById("login")!.click();
    await flush();
    expect(badOrigin.doc.getElementById("status")!.textContent).toBe("来源校验未通过");
    expect(badOrigin.doc.getElementById("status")!.classList.contains("error")).toBe(true);
  });
});
