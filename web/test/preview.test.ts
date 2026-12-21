import { describe, expect, it } from "vitest";
import { decodeText, mediaPreviewURL, parseTable, previewKind, textOf } from "../src/chat/preview-lib";

const utf8 = (s: string) => new TextEncoder().encode(s);

describe("preview", () => {
  it("decodes UTF-8, UTF-16 BOM, and GB18030 text while rejecting binary bytes", () => {
    expect(textOf(utf8("héllo 你好"), false)).toBe("héllo 你好");
    expect(textOf(new Uint8Array([0x61, 0, 0x62]), false)).toBeNull();
    expect(textOf(new Uint8Array([0x61, 0x01, 0x62]), false)).toBeNull();
    // Odd byte length with UTF-16LE BOM is invalid when not cut.
    expect(textOf(new Uint8Array([0xff, 0xfe, 0x41]), false)).toBeNull();
    // Cut inside UTF-8 你 (e4 bd a0): UTF-8 drops the incomplete trailing char before fallback.
    const b = utf8("ab你");
    expect(textOf(b.subarray(0, 4), true)).toBe("ab");
    expect(textOf(b.subarray(0, 3), true)).toBe("ab");
    // Lone lead byte (e4) at EOF is neither valid UTF-8 nor valid GB18030.
    expect(textOf(b.subarray(0, 3), false)).toBeNull();
    expect(textOf(b, true)).toBe("ab你");

    // GBK / GB18030 bytes for "实验四" (ca b5 d1 e9 cb c4)
    const gbk = new Uint8Array([0xca, 0xb5, 0xd1, 0xe9, 0xcb, 0xc4]);
    expect(decodeText(gbk, false)).toEqual({ text: "实验四", encoding: "gb18030" });
    expect(decodeText(gbk.subarray(0, 5), true)).toEqual({ text: "实验", encoding: "gb18030" });

    // UTF-16LE BOM ("Hi中" -> FF FE 48 00 69 00 2D 4E)
    const u16le = new Uint8Array([0xff, 0xfe, 0x48, 0x00, 0x69, 0x00, 0x2d, 0x4e]);
    expect(decodeText(u16le, false)).toEqual({ text: "Hi中", encoding: "utf-16le" });
    expect(decodeText(u16le.subarray(0, 7), true)).toEqual({ text: "Hi", encoding: "utf-16le" });

    // UTF-16BE BOM ("Hi" -> FE FF 00 48 00 69)
    const u16be = new Uint8Array([0xfe, 0xff, 0x00, 0x48, 0x00, 0x69]);
    expect(decodeText(u16be, false)).toEqual({ text: "Hi", encoding: "utf-16be" });
  });

  it("classifies video, audio, svg, pdf and builds media preview URLs", () => {
    expect(previewKind("demo.mp4")).toBe("video");
    expect(previewKind("clip.mov")).toBe("video");
    expect(previewKind("voice.m4a")).toBe("audio");
    expect(previewKind("track.flac")).toBe("audio");
    expect(previewKind("logo.svg")).toBe("svg");
    expect(previewKind("raw", "image/svg+xml")).toBe("svg");
    expect(previewKind("report.pdf")).toBe("pdf");
    expect(mediaPreviewURL("/v1/internal/sessions/c1/files/r1?v=123")).toBe("/v1/internal/sessions/c1/files/r1?v=123&preview=media");
    expect(mediaPreviewURL("/v1/internal/sessions/c1/files/r1?download&v=123")).toBe("/v1/internal/sessions/c1/files/r1?download=&v=123");
  });

  it("splits a table, quotes and all", () => {
    expect(parseTable('a,b,c\n1,"x, y",3\r\n2,"say ""hi""","two\nlines"\n', ",").rows).toEqual([
      ["a", "b", "c"],
      ["1", "x, y", "3"],
      ["2", 'say "hi"', "two\nlines"],
    ]);
    expect(parseTable("a\tb\n1\t2", "\t").rows).toEqual([
      ["a", "b"],
      ["1", "2"],
    ]);
    expect(parseTable("h\n1\n2\n3\n", ",", 2)).toEqual({ rows: [["h"], ["1"]], more: true });
    // Cut: the last row may be half, so it is left out.
    expect(parseTable("h\n1\n2,par", ",", 10, true).rows).toEqual([["h"], ["1"]]);
  });
});
