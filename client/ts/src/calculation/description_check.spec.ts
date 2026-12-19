// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, id } from "@synnaxlabs/x";
import { afterAll, describe, expect, it } from "vitest";

import { ValidationError } from "@/index";
import { createTestClient } from "@/testutil";

const EXPRESSION = "return i32(1)";
const REFUSED = "only a calculation that names no output makes one";

describe("Check: the description of a calculation output", () => {
  const client = createTestClient();
  // Its cache is empty, so each read reaches the Core.
  const reader = createTestClient();

  afterAll(async () => {
    await client.close();
    await reader.close();
  });

  it("Should refuse an input that names an output and a description", async () => {
    const output = await client.channels.create({
      name: id.create(),
      virtual: true,
      dataType: DataType.INT32,
    });
    const made = id.create();
    const create = client.calculations.create([
      { name: made, expression: EXPRESSION, description: "Made" },
      { output: output.key, expression: EXPRESSION, description: "Two" },
    ]);
    const err = await create.then(() => null).catch((e: unknown) => e);
    expect(ValidationError.matches(err)).toBe(true);
    expect(err).toHaveProperty("message", `calculations.1.description: ${REFUSED}`);
    // The refused create makes no output, though its first input made one.
    expect(await reader.channels.retrieve([made])).toHaveLength(0);
    expect((await reader.channels.retrieve(output.key)).description).toBe("");
  });
});
