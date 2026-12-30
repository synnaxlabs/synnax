// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { readFileSync } from "node:fs";

import { binary, type record } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { table } from "@/table";

// The vectors pin this reducer to the reducer of the Core.
const VECTORS_URL = new URL(
  "../../../../core/testdata/table_reduce/vectors.json",
  import.meta.url,
);

const docZ = z.record(z.string(), z.unknown());

const vectorsZ = z.object({
  before: docZ,
  cases: z
    .object({
      name: z.string(),
      // The fields that differ from the start that the cases share.
      before: docZ.default({}),
      actions: z.unknown().array(),
      // The fields that the actions change.
      after: docZ,
    })
    .array(),
});

const vectors = vectorsZ.parse(JSON.parse(readFileSync(VECTORS_URL, "utf-8")));

// Decodes a value as a frame from the Core does.
const decode = <Z extends z.ZodType>(value: unknown, schema: Z): z.output<Z> =>
  binary.JSON_CODEC.decodeString(JSON.stringify(value), schema);

const start = (before: record.Unknown): table.Table =>
  decode({ ...vectors.before, ...before }, table.tableZ);

describe("reduce vectors", () => {
  it.each(vectors.cases.map((c) => [c.name, c] as const))(
    "should %s, and undo it",
    (_, { before, actions, after }) => {
      const state = start(before);
      const { next, inverse } = table.reduceAll(
        state,
        decode(actions, table.actionZ.array()),
      );
      expect(next).toEqual(start({ ...before, ...after }));
      expect(table.reduceAll(next, inverse).next).toEqual(state);
    },
  );
});
