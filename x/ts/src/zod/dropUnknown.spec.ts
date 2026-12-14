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

import { zod } from "@/zod";

describe("zod", () => {
  describe("dropUnknown", () => {
    const schema = zod.dropUnknown(z.enum(["a", "b"]));
    it("should keep each member", () => {
      expect(schema.parse(["a", "b"])).toEqual(["a", "b"]);
    });
    it("should drop a string that no member has", () => {
      expect(schema.parse(["a", "c", "b"])).toEqual(["a", "b"]);
    });
    it("should throw for an item that is not a string", () => {
      expect(() => schema.parse(["a", 1])).toThrow(z.ZodError);
    });
  });
});
