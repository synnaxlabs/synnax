// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, vi } from "vitest";

import { json } from "@/json";
import { scheduler } from "@/scheduler";

const encode = (text: string) => new TextEncoder().encode(text);

const parse = async (text: string) =>
  await json.parseSliced(encode(text), new scheduler.Slicer(0));

const filler = "x".repeat(1000);

describe("parseSliced", () => {
  const rows = Array.from({ length: 300 }, (_, i) => ({
    key: `row-${i}`,
    text: `a "quoted" \\ {[,:]} \u00e9\u{1F680} ${filler}`,
    cells: { a: [i, -1.5e3, null, true], "b,c:d": {} },
  }));
  const LARGE = {
    "a list": rows,
    "an object": { key: "k", rows, count: 3 },
    "nested lists": [[rows], [], [1, [rows]]],
    "a record with many fields": Object.fromEntries(rows.map((r) => [r.key, r])),
    "a large string": { key: "k", text: filler.repeat(200), after: 1 },
    "a small value": { a: 1 },
    "a list of numbers": Array.from({ length: 50_000 }, (_, i) => i),
  };

  it.each(Object.entries(LARGE))("gives what JSON.parse gives for %s", async (_, v) => {
    const compact = JSON.stringify(v);
    expect(JSON.stringify(await parse(compact))).toBe(compact);
    const spaced = JSON.stringify(v, null, 2);
    expect(await parse(` ${spaced}\n`)).toEqual(v);
  });

  it("keeps the last of two equal fields, and an own __proto__ field", async () => {
    const big = JSON.stringify(rows);
    const text = `{"a":1,"__proto__":${big},"a":2}`;
    const parsed = await parse(text);
    expect(JSON.stringify(parsed)).toBe(JSON.stringify(JSON.parse(text)));
    expect(Object.getPrototypeOf(parsed)).toBe(Object.prototype);
  });

  const big = JSON.stringify(rows);
  it.each([
    ["a comma before the close", `[${big},]`],
    ["two commas", `[${big},,1]`],
    ["a comma before a large item", `[,${big}]`],
    ["two commas before a large item", `[${big},,${big}]`],
    ["a comma before a large field", `{,"a":${big}}`],
    ["a number as the name of a large field", `{1:${big}}`],
    ["null as the name of a large field", `{null:${big}}`],
    ["a list as the name of a large field", `{[1]:${big}}`],
    ["a field with no value", `{"a":${big},"b"}`],
    ["a large field with no name", `{${big}}`],
    ["a wrong bracket", `[${big},{"a":1]]`],
    ["a string that does not end", `[${big},"a]`],
    ["a value that does not end", big.slice(0, -1)],
  ])("throws for %s", async (_, text) => {
    expect(() => JSON.parse(text)).toThrow(SyntaxError);
    await expect(parse(text)).rejects.toThrow(SyntaxError);
  });

  it.each([
    ["list", "[", "]", []],
    ["object", "{", "}", {}],
  ])("parses an empty %s with many spaces", async (_, open, close, want) => {
    expect(await parse(open + " ".repeat(100_000) + close)).toEqual(want);
  });

  it("does not ask to pause for each small item", async () => {
    const slicer = new scheduler.Slicer(0);
    const pause = vi.spyOn(slicer, "pause");
    await json.parseSliced(encode(JSON.stringify(LARGE["a list of numbers"])), slicer);
    expect(pause.mock.calls.length).toBeLessThan(20);
  });

  it("pauses between the parts of a large value", async () => {
    const slicer = new scheduler.Slicer(0);
    const pause = vi.spyOn(slicer, "pause");
    await json.parseSliced(encode(big), slicer);
    // One part holds at most 64 KiB and the member that passes it.
    expect(pause.mock.calls.length).toBeGreaterThan(big.length / (70 * 1024));
  });
});
