// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";
import * as z from "zod";

import { Label } from "@/schematic/node/common/label";

describe("Label.configZ", () => {
  it("should accept an empty object since every field is optional", () => {
    expect(() => Label.configZ.parse({})).not.toThrow();
  });

  it("should accept a fully-populated config", () => {
    const config = {
      text: "Tag-101",
      hidden: false,
      textStyle: { type: "fixed", size: 13, weight: 400 },
      direction: "y",
      maxInlineSize: 250,
      align: "start",
    };
    expect(Label.configZ.parse(config)).toEqual(config);
  });

  it("should reject text that is not a string", () => {
    expect(() => Label.configZ.parse({ text: 123 })).toThrow(z.ZodError);
  });

  it("should fill the default wrap width when it is not set", () => {
    expect(Label.configZ.parse({}).maxInlineSize).toBe(150);
  });

  it("should reject a fractional wrap width", () => {
    expect(() => Label.configZ.parse({ maxInlineSize: 80.5 })).toThrow(z.ZodError);
  });

  it("should reject non-numeric maxInlineSize", () => {
    expect(() => Label.configZ.parse({ maxInlineSize: "150px" })).toThrow(z.ZodError);
  });
});

describe("Label.labeledConfigZ", () => {
  it("should accept a config with both an embedded label and an outer orientation", () => {
    expect(
      Label.labeledConfigZ.parse({ label: { text: "valve" }, orientation: "top" }),
    ).toMatchObject({ label: { text: "valve" }, orientation: "top" });
  });

  it("should accept an empty config", () => {
    expect(() => Label.labeledConfigZ.parse({})).not.toThrow();
  });

  it("should reject inner labels that violate configZ", () => {
    expect(() =>
      Label.labeledConfigZ.parse({ label: { textStyle: { type: "fixed", size: 0 } } }),
    ).toThrow(z.ZodError);
  });

  it("should reject orientations that are not Outer locations", () => {
    expect(() => Label.labeledConfigZ.parse({ orientation: "center" })).toThrow(
      z.ZodError,
    );
  });
});
