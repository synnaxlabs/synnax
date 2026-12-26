// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expectTypeOf, it } from "vitest";
import * as z from "zod";

import { status } from "@/status";

const detailsSchema = z.object({ count: z.number() });
type Details = typeof detailsSchema;

describe("status types", () => {
  it("should type a retrieve with a details schema", () => {
    const retrieve = async (c: status.Client) =>
      await c.retrieve({ key: "", detailsSchema });
    expectTypeOf(retrieve).returns.resolves.toEqualTypeOf<status.Status<Details>>();
    expectTypeOf<status.Status<Details>["details"]>().toEqualTypeOf<{
      count: number;
    }>();
  });

  it("should type a retrieve without a details schema", () => {
    const one = async (c: status.Client) => await c.retrieve("");
    const many = async (c: status.Client) => await c.retrieve([""]);
    expectTypeOf(one).returns.resolves.toEqualTypeOf<status.Status>();
    expectTypeOf(many).returns.resolves.toEqualTypeOf<status.Status[]>();
  });

  it("should type a set with a details schema", () => {
    const set = async (c: status.Client) =>
      await c.set(
        { variant: "info", message: "", details: { count: 1 } },
        { detailsSchema },
      );
    expectTypeOf(set).returns.resolves.toEqualTypeOf<status.Status<Details>>();
  });

  it("should type a created status with details", () => {
    const created = status.create<Details>({
      variant: "info",
      message: "",
      details: { count: 1 },
    });
    expectTypeOf(created).toEqualTypeOf<
      status.Status<Details, z.ZodType<status.Variant>>
    >();
  });
});
