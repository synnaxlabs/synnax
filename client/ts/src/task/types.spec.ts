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

import type { task } from "@/task";

const schemas = {
  type: z.literal("typed"),
  config: z.object({ rate: z.number() }),
  statusData: z.object({ count: z.number() }),
};
type Schemas = typeof schemas;

const NEW: task.New<Schemas> = { name: "typed", type: "typed", config: { rate: 1 } };

describe("task types", () => {
  it("should type a retrieve of one task with schemas", () => {
    const retrieve = async (c: task.Client) => await c.retrieve({ key: "", schemas });
    expectTypeOf(retrieve).returns.resolves.toEqualTypeOf<task.Task<Schemas>>();
    expectTypeOf<task.Task<Schemas>["config"]>().toEqualTypeOf<{ rate: number }>();
    expectTypeOf<task.Task<Schemas>["type"]>().toEqualTypeOf<"typed">();
  });

  it("should type a retrieve of many tasks with schemas", () => {
    const retrieve = async (c: task.Client) => await c.retrieve({ where: {}, schemas });
    expectTypeOf(retrieve).returns.resolves.toEqualTypeOf<task.Task<Schemas>[]>();
  });

  it("should type a retrieve without schemas", () => {
    const one = async (c: task.Client) => await c.retrieve("");
    const many = async (c: task.Client) => await c.retrieve([""]);
    expectTypeOf(one).returns.resolves.toEqualTypeOf<task.Task>();
    expectTypeOf(many).returns.resolves.toEqualTypeOf<task.Task[]>();
  });

  it("should type a create with schemas", () => {
    const one = async (c: task.Client) => await c.create(NEW, schemas);
    const many = async (c: task.Client) => await c.create([NEW], schemas);
    expectTypeOf(one).returns.resolves.toEqualTypeOf<task.Task<Schemas>>();
    expectTypeOf(many).returns.resolves.toEqualTypeOf<task.Task<Schemas>[]>();
  });

  it("should type a configure with schemas", () => {
    const configure = async (c: task.Client) => await c.configure(NEW, schemas);
    expectTypeOf(configure).returns.resolves.toEqualTypeOf<task.Task<Schemas>>();
  });

  it("should type the status data of a typed task", () => {
    type Data = NonNullable<task.Task<Schemas>["status"]>["details"]["data"];
    expectTypeOf<Data>().toEqualTypeOf<{ count: number } | undefined>();
  });
});
