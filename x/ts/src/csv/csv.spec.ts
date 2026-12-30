// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { csv } from "@/csv";

describe("csv", () => {
  describe("formatValue", () => {
    describe("numbers", () => {
      it("should format numbers correctly", () => {
        expect(csv.formatValue(123)).toBe("123");
        expect(csv.formatValue(123.456)).toBe("123.456");
        expect(csv.formatValue(12e10)).toBe("120000000000");
        expect(csv.formatValue(Infinity)).toBe("Infinity");
        expect(csv.formatValue(-Infinity)).toBe("-Infinity");
        expect(csv.formatValue(NaN)).toBe("NaN");
        expect(csv.formatValue(+0)).toBe("0");
        expect(csv.formatValue(-0)).toBe("0");
        expect(csv.formatValue(12e100)).toBe("1.2e+101");
      });
    });
    describe("booleans", () => {
      it("should format booleans correctly", () => {
        expect(csv.formatValue(true)).toBe("1");
        expect(csv.formatValue(false)).toBe("0");
      });
    });
    describe("strings", () => {
      it("should format strings correctly", () => {
        expect(csv.formatValue("hello")).toBe("hello");
        expect(csv.formatValue("hello,world")).toBe('"hello,world"');
        expect(csv.formatValue("hello\nworld")).toBe('"hello\nworld"');
        expect(csv.formatValue("hello\r\nworld")).toBe('"hello\r\nworld"');
        expect(csv.formatValue('"hello"')).toBe('"""hello"""');
      });

      it("should quote a string with spaces at its ends", () => {
        expect(csv.formatValue("hello ")).toBe('"hello "');
        expect(csv.formatValue(" hello")).toBe('" hello"');
        expect(csv.formatValue("hello world")).toBe("hello world");
      });

      it("should quote a string holding a lone carriage return", () => {
        expect(csv.formatValue("a\rb")).toBe('"a\rb"');
        expect(csv.parseBlock(csv.formatBlock([["a\rb", "c"]]))).toEqual([
          ["a\rb", "c"],
        ]);
      });
    });
    describe("formula text", () => {
      it("should put a ' before a string that a spreadsheet would run as a formula", () => {
        expect(csv.formatValue("=1+1")).toBe(`"'=1+1"`);
        expect(csv.formatValue("+cmd")).toBe(`"'+cmd"`);
        expect(csv.formatValue("-cmd")).toBe(`"'-cmd"`);
        expect(csv.formatValue("@SUM(A1)")).toBe(`"'@SUM(A1)"`);
        expect(csv.formatValue("\t=1")).toBe(`"'\t=1"`);
        expect(csv.formatValue("\r=1")).toBe(`"'\r=1"`);
        expect(csv.formatValue('=HYPERLINK("a","b")')).toBe(
          `"'=HYPERLINK(""a"",""b"")"`,
        );
        expect(csv.formatValue("-")).toBe(`"'-"`);
        expect(csv.formatValue("-.")).toBe(`"'-."`);
        expect(csv.formatValue("-1e")).toBe(`"'-1e"`);
        expect(csv.formatValue("--1")).toBe(`"'--1"`);
      });

      it("should leave a string that is only a decimal number as it is", () => {
        expect(csv.formatValue("-12.5")).toBe("-12.5");
        expect(csv.formatValue("+.5")).toBe("+.5");
        expect(csv.formatValue("-2e3")).toBe("-2e3");
        expect(csv.formatValue("+1E-3")).toBe("+1E-3");
        expect(csv.formatValue("-1.")).toBe("-1.");
      });

      it("should leave text that starts with a different character as it is", () => {
        expect(csv.formatValue("a=1")).toBe("a=1");
        expect(csv.formatValue("'1")).toBe("'1");
        expect(csv.formatValue("'-12.5")).toBe("'-12.5");
      });

      it("should put a ' before text whose leading ' characters hide formula text", () => {
        expect(csv.formatValue("'=1")).toBe(`"''=1"`);
        expect(csv.formatValue("''-flow")).toBe(`"'''-flow"`);
      });

      it("should put a ' before formula text in a block", () => {
        expect(csv.formatBlock([["=1", "-2"]])).toBe(`"'=1"\t-2`);
      });
    });

    describe("removeFormulaGuard", () => {
      it("should remove the ' that formatValue adds", () => {
        for (const value of [
          "=1+1",
          "+cmd",
          "-cmd",
          "@a",
          "\t=1",
          "\r=1",
          "'-flow",
          "''=x",
          "'abc",
          "'-12.5",
        ]) {
          const [[field = ""] = []] = csv.parseBlock(csv.formatValue(value), {
            delimiter: ",",
          });
          expect(csv.removeFormulaGuard(field)).toBe(value);
        }
      });

      it("should keep a ' that formatValue does not add", () => {
        expect(csv.removeFormulaGuard("'abc")).toBe("'abc");
        expect(csv.removeFormulaGuard("'-12.5")).toBe("'-12.5");
        expect(csv.removeFormulaGuard("'")).toBe("'");
        expect(csv.removeFormulaGuard("abc")).toBe("abc");
      });
    });

    describe("symbols", () => {
      it("should format symbols correctly", () => {
        expect(csv.formatValue(Symbol("hello"))).toBe("Symbol(hello)");
        expect(csv.formatValue(Symbol('"hello"'))).toBe('"Symbol(""hello"")"');
      });
    });
    describe("functions", () => {
      it("should format functions correctly", () => {
        expect(csv.formatValue(() => "hello")).toBe('"() => ""hello"""');
      });
    });
    describe("null", () => {
      it("should format null correctly", () => {
        expect(csv.formatValue(null)).toBe("");
      });
    });
    describe("undefined", () => {
      it("should format undefined correctly", () => {
        expect(csv.formatValue(undefined)).toBe("");
      });
    });
    describe("objects", () => {
      it("should format objects correctly", () => {
        expect(csv.formatValue({ a: 1, b: 2 })).toBe('"{""a"":1,""b"":2}"');
      });
    });
    describe("arrays", () => {
      it("should format arrays correctly", () => {
        expect(csv.formatValue([1, 2, 3])).toBe('"[1,2,3]"');
      });
    });
  });
  describe("parseBlock", () => {
    it("should split a tab delimited block into rows of fields", () => {
      expect(csv.parseBlock("1\t10\n2\t20")).toEqual([
        ["1", "10"],
        ["2", "20"],
      ]);
    });

    it("should split a comma delimited block", () => {
      expect(csv.parseBlock("1,10\n2,20")).toEqual([
        ["1", "10"],
        ["2", "20"],
      ]);
    });

    it("should split only on the delimiter it is given", () => {
      expect(csv.parseBlock("1,\t10\n2,20", { delimiter: "," })).toEqual([
        ["1", "10"],
        ["2", "20"],
      ]);
    });

    it("should keep commas inside a tab delimited field", () => {
      expect(csv.parseBlock("1,000\t2,000")).toEqual([["1,000", "2,000"]]);
    });

    it("should keep a delimiter inside a quoted field", () => {
      expect(csv.parseBlock('"a,b",c')).toEqual([["a,b", "c"]]);
    });

    it("should unescape doubled quotes", () => {
      expect(csv.parseBlock('"say ""hi""",b')).toEqual([['say "hi"', "b"]]);
    });

    it("should trim the fields", () => {
      expect(csv.parseBlock(" 1 , 10 ")).toEqual([["1", "10"]]);
    });

    it("should keep the spaces inside the quotes of a field", () => {
      expect(csv.parseBlock(' " a " ,b\n""," "')).toEqual([
        [" a ", "b"],
        ["", " "],
      ]);
    });

    it("should drop empty lines", () => {
      expect(csv.parseBlock("1,10\n\n2,20\n")).toEqual([
        ["1", "10"],
        ["2", "20"],
      ]);
    });

    it("should handle carriage returns", () => {
      expect(csv.parseBlock("1,10\r\n2,20")).toEqual([
        ["1", "10"],
        ["2", "20"],
      ]);
    });

    it("should leave ragged rows ragged", () => {
      expect(csv.parseBlock("1,10,100\n2")).toEqual([["1", "10", "100"], ["2"]]);
    });

    it("should keep a newline inside a quoted field", () => {
      expect(csv.parseBlock('"a\nb",c')).toEqual([["a\nb", "c"]]);
    });

    it("should split on commas when the only tab is inside a quoted field", () => {
      expect(csv.parseBlock('"a\tb",c')).toEqual([["a\tb", "c"]]);
    });

    it("should return no rows for empty text", () => {
      expect(csv.parseBlock("")).toEqual([]);
    });

    describe("quotes that are text", () => {
      const cases: [string, string, string[][]][] = [
        [
          "an inch mark",
          '1/4" tube\tA\n3/8" tube\tB',
          [
            ['1/4" tube', "A"],
            ['3/8" tube', "B"],
          ],
        ],
        [
          "an inch mark in one column",
          '1/4" tube\nTank, upper',
          [['1/4" tube'], ["Tank", "upper"]],
        ],
        ["a quoted word", 'Say "hi" now\tA', [['Say "hi" now', "A"]]],
        [
          "a quote at the start that nothing closes",
          '"A0\tx\n"B1\ty',
          [
            ['"A0', "x"],
            ['"B1', "y"],
          ],
        ],
        [
          "a quote that closes before the end of the field",
          '"A" side\tx',
          [['"A" side', "x"]],
        ],
        ["quotes at the end", 'A ""\tx', [['A ""', "x"]]],
      ];
      it.each(cases)("should keep %s", (_, text, rows) => {
        expect(csv.parseBlock(text)).toEqual(rows);
      });
    });

    it("should read an empty quoted field as empty", () => {
      expect(csv.parseBlock('""\tx')).toEqual([["", "x"]]);
    });

    it("should read each kind of line end as one", () => {
      const rows = [
        ["1", "10"],
        ["2", "20"],
      ];
      for (const end of ["\n", "\r\n", "\r"])
        expect(csv.parseBlock(`1\t10${end}2\t20${end}`)).toEqual(rows);
    });

    describe("keepEmptyRows", () => {
      const parse = (text: string) => csv.parseBlock(text, { keepEmptyRows: true });

      it("should keep the place of an empty row", () => {
        expect(parse("a\tb\r\n\t\r\n\r\nc\td\r\n")).toEqual([
          ["a", "b"],
          ["", ""],
          [""],
          ["c", "d"],
        ]);
      });

      it("should make no row from the line break at the end", () => {
        expect(parse("a\n")).toEqual([["a"]]);
        expect(parse("a\n\n")).toEqual([["a"], [""]]);
        expect(parse("")).toEqual([]);
      });
    });
  });

  describe("formatBlock", () => {
    it("should join rows into a tab delimited block", () => {
      expect(
        csv.formatBlock([
          [1, 10],
          [2, 20],
        ]),
      ).toBe("1\t10\n2\t20");
    });

    it("should quote a field holding a delimiter", () => {
      expect(csv.formatBlock([["a\tb", "c,d"]])).toBe('"a\tb"\t"c,d"');
    });

    it("should round-trip through parseBlock", () => {
      const rows = [
        ["a,b", 'say "hi"'],
        ["1", "2"],
      ];
      expect(csv.parseBlock(csv.formatBlock(rows))).toEqual(rows);
    });

    it("should round-trip a field holding a newline", () => {
      const rows = [["a\nb", "c"]];
      expect(csv.parseBlock(csv.formatBlock(rows))).toEqual(rows);
    });
  });
});
