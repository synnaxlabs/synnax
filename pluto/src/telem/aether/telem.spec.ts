// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, Series, zod } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { telem } from "@/telem/aether";

class InvalidPropsSource extends telem.AbstractSource<z.ZodNumber> {
  schema = z.number();
  async value(): Promise<number> {
    return this.props;
  }
}

describe("telem", () => {
  it("throws a ParseError when props fail their schema", () => {
    const source = new InvalidPropsSource("nan");
    expect(() => source.props).toThrow(zod.ParseError);
  });

  describe("unitOf", () => {
    const psi = new Series({ data: new Float32Array([1]), unit: "psi", unitKey: 2 });
    it.each([
      ["its own text with no labels", undefined, "psi"],
      ["the text that its unit has now", { 1: "bar", 2: "kPa" }, "kPa"],
      ["no unit when its label was taken off", { 2: "" }, ""],
      ["its own text when no label has its key", { 1: "bar" }, "psi"],
    ])("should give %s", (_, labels, expected) => {
      expect(telem.unitOf(psi, labels)).toBe(expected);
    });

    it("should give no unit to a series with no numbers", () => {
      const text = new Series({ data: ["a"], dataType: DataType.STRING });
      expect(telem.unitOf(text, { 0: "psi" })).toBe("");
    });
  });
});
