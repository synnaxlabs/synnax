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

import { filter } from "@/filter";

interface Where {
  and?: Where[];
  or?: Where[];
  not?: Where;
  key?: filter.Set<z.ZodString>;
}

const whereZ: z.ZodType<Where> = filter.whereZ(
  { key: filter.setZ(z.string()).optional() },
  () => whereZ,
);

describe("retrieve", () => {
  describe("orderZ", () => {
    const orderZ = filter.orderZ(z.enum(["name", "age"]));

    it("should default descending to false", () => {
      expect(orderZ.parse({ field: "name" })).toEqual({
        field: "name",
        descending: false,
      });
    });

    it("should reject a field it cannot sort by", () => {
      expect(() => orderZ.parse({ field: "height" })).toThrow();
    });
  });

  describe("retrieveRequestZ", () => {
    const requestZ = filter.retrieveRequestZ(whereZ, {
      searchTerm: z.string().optional(),
    });

    it("should read a where, the options, and a limit", () => {
      expect(
        requestZ.parse({ where: { key: { eq: "a" } }, searchTerm: "p", limit: 2 }),
      ).toEqual({ where: { key: { eq: "a" } }, searchTerm: "p", limit: 2 });
    });

    it("should read an empty request", () => {
      expect(requestZ.parse({})).toEqual({});
    });

    it("should reject an unknown option", () => {
      expect(() => requestZ.parse({ offset: 2 })).toThrow();
    });

    it("should reject a negative limit", () => {
      expect(() => requestZ.parse({ limit: -1 })).toThrow();
    });
  });

  describe("retrieveResponseZ", () => {
    const responseZ = filter.retrieveResponseZ({
      things: z
        .string()
        .array()
        .default(() => []),
    });

    it("should default the records and seq", () => {
      expect(responseZ.parse({})).toEqual({ things: [], seq: 0 });
    });

    it("should read the records and seq", () => {
      expect(responseZ.parse({ things: ["a"], seq: 3 })).toEqual({
        things: ["a"],
        seq: 3,
      });
    });
  });
});
