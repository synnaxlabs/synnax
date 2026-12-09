// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { filename } from "@/filename";

describe("sanitize", () => {
  it("returns ordinary names unchanged", () => {
    expect(filename.sanitize("My Project")).toEqual("My Project");
    expect(filename.sanitize("metrics_2025")).toEqual("metrics_2025");
    expect(filename.sanitize("name-with-dashes")).toEqual("name-with-dashes");
    expect(filename.sanitize("file.json")).toEqual("file.json");
  });

  it("replaces forward and back slashes", () => {
    expect(filename.sanitize("a/b")).toEqual("a_b");
    expect(filename.sanitize("a\\b")).toEqual("a_b");
    expect(filename.sanitize("path/to\\file")).toEqual("path_to_file");
  });

  it("replaces Windows-reserved characters", () => {
    expect(filename.sanitize('a<b>c:d"e|f?g*h')).toEqual("a_b_c_d_e_f_g_h");
  });

  it("replaces the control characters Windows forbids", () => {
    expect(filename.sanitize("a\x00b\x1fc")).toEqual("a_b_c");
  });

  it("leaves the delete character, which Windows allows, alone", () => {
    expect(filename.sanitize("a\x7fb")).toEqual("a\x7fb");
  });

  it("drops trailing dots and spaces", () => {
    expect(filename.sanitize("report.")).toEqual("report");
    expect(filename.sanitize("report ")).toEqual("report");
    expect(filename.sanitize("report. . ")).toEqual("report");
  });

  it("prefixes an underscore to a Windows device name", () => {
    expect(filename.sanitize("CON")).toEqual("_CON");
    expect(filename.sanitize("nul")).toEqual("_nul");
    expect(filename.sanitize("COM1")).toEqual("_COM1");
    expect(filename.sanitize("lpt9")).toEqual("_lpt9");
    expect(filename.sanitize("aux.tar")).toEqual("_aux.tar");
  });

  it("prefixes an underscore to a name starting with a dot", () => {
    expect(filename.sanitize(".hidden")).toEqual("_.hidden");
    expect(filename.sanitize(".env", ".json")).toEqual("_.env.json");
  });

  it("leaves a name that only starts with a device name alone", () => {
    expect(filename.sanitize("console")).toEqual("console");
    expect(filename.sanitize("com10")).toEqual("com10");
  });

  it("names a file that sanitizes to nothing with an underscore", () => {
    expect(filename.sanitize("")).toEqual("_");
    expect(filename.sanitize(". . ")).toEqual("_");
  });

  it("does not collapse repeated unsafe characters", () => {
    expect(filename.sanitize("a///b")).toEqual("a___b");
  });

  it("replaces a name of only unsafe characters", () => {
    expect(filename.sanitize("/:*")).toEqual("___");
  });

  it("names a file of only dots or only spaces with an underscore", () => {
    expect(filename.sanitize("...")).toEqual("_");
    expect(filename.sanitize("   ")).toEqual("_");
  });

  it("keeps leading spaces and dots inside a name", () => {
    expect(filename.sanitize(" report")).toEqual(" report");
    expect(filename.sanitize(". report")).toEqual("_. report");
    expect(filename.sanitize("a . b")).toEqual("a . b");
  });

  it("drops trailing dots and spaces after a replaced character", () => {
    expect(filename.sanitize("a/ . ")).toEqual("a_");
  });

  it("drops trailing dots and spaces from a device name", () => {
    expect(filename.sanitize("con. ")).toEqual("_con");
  });

  describe("adversarial input", () => {
    const long = 100_000;

    it("drops a long run of spaces before the end", () => {
      expect(filename.sanitize(`a${" ".repeat(long)}`)).toEqual("a");
    });

    it("cuts a long run of spaces that does not reach the end", () => {
      expect(filename.sanitize(`a${" ".repeat(long)}b`)).toEqual("a");
    });

    it("drops a long run of dots and spaces", () => {
      expect(filename.sanitize(". ".repeat(long))).toEqual("_");
    });

    it("finishes fast on a long run of spaces", () => {
      const start = performance.now();
      filename.sanitize(`a${" ".repeat(10 * long)}b`);
      expect(performance.now() - start).toBeLessThan(1000);
    });
  });

  describe("extension", () => {
    it("carries the extension", () => {
      expect(filename.sanitize("in/let", ".json")).toEqual("in_let.json");
    });

    it("names the file with an underscore when only the extension survives", () => {
      expect(filename.sanitize("...", ".json")).toEqual("_.json");
    });

    it("throws when the extension fills a filename by itself", () => {
      expect(() => filename.sanitize("report", "a".repeat(255))).toThrow(
        "leaves no room for a filename",
      );
    });
  });

  describe("length", () => {
    it("shortens a name too long for a filename", () => {
      expect(filename.sanitize("a".repeat(400))).toEqual("a".repeat(255));
    });

    it("holds the extension's bytes back", () => {
      expect(filename.sanitize("a".repeat(400), ".json")).toEqual(
        `${"a".repeat(255 - ".json".length)}.json`,
      );
    });

    it("cuts on a code point boundary", () => {
      // Each code point takes two bytes, so an odd limit cannot be filled exactly.
      expect(filename.sanitize("é".repeat(200))).toEqual("é".repeat(127));
    });

    it("cuts without splitting a surrogate pair", () => {
      // Each emoji takes four bytes, so the limit lands mid-emoji.
      const sanitized = filename.sanitize("🛰".repeat(100));
      expect(sanitized).toEqual("🛰".repeat(63));
      expect(sanitized).not.toContain("�");
    });

    it("drops a trailing space the cut exposes", () => {
      expect(filename.sanitize(`${"a".repeat(254)} b`)).toEqual("a".repeat(254));
    });

    it("holds a byte back for a device name's prefix", () => {
      const sanitized = filename.sanitize(`nul.${"a".repeat(400)}`);
      expect(sanitized).toHaveLength(255);
      expect(sanitized.startsWith("_nul.")).toBe(true);
    });
  });
});
