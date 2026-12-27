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

import { schematic } from "@/schematic";

// The vectors pin this reducer to the reducer of the Core.
const VECTORS_URL = new URL(
  "../../../../core/testdata/schematic_reduce/vectors.json",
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
      // The fields that the actions change. A case with neither after nor refused
      // changes nothing.
      after: docZ.optional(),
      refused: z.string().optional(),
    })
    .array(),
});

const vectors = vectorsZ.parse(JSON.parse(readFileSync(VECTORS_URL, "utf-8")));

// Decodes a value as a frame from the Core does.
const decode = <Z extends z.ZodType>(value: unknown, schema: Z): z.output<Z> =>
  binary.JSON_CODEC.decodeString(JSON.stringify(value), schema);

const start = (before: record.Unknown): schematic.Schematic =>
  decode({ ...vectors.before, ...before }, schematic.schematicZ);

const reduce = (state: schematic.Schematic, actions: unknown[]) =>
  schematic.reduceAll(state, decode(actions, schematic.actionZ.array()));

// setNode and addEdge append, so an undo of a remove loses the place in the list.
const sorted = ({ nodes, edges, ...rest }: schematic.Schematic) => ({
  ...rest,
  nodes: nodes.toSorted((a, b) => a.key.localeCompare(b.key)),
  edges: edges.toSorted((a, b) => a.key.localeCompare(b.key)),
});

const casesOf = (refused: boolean) =>
  vectors.cases
    .filter((c) => (c.refused != null) === refused)
    .map((c) => [c.name, c] as const);

describe("reduce vectors", () => {
  it.each(casesOf(false))("should %s, and undo it", (_, { before, actions, after }) => {
    const state = start(before);
    const { next, inverse } = reduce(state, actions);
    if (after == null) {
      expect(next).toBe(state);
      expect(inverse).toEqual([]);
      return;
    }
    expect(next).toEqual(start({ ...before, ...after }));
    expect(sorted(schematic.reduceAll(next, inverse).next)).toEqual(sorted(state));
  });

  it.each(casesOf(true))("should %s", (_, { before, actions }) => {
    expect(() => reduce(start(before), actions)).toThrow("[Schematic] - a path into");
  });
});
