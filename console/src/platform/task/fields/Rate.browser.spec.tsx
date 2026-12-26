// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, it } from "vitest";
import * as z from "zod";

import { Task } from "@/platform/task";
import {
  commitFieldInput,
  findFieldInput,
  renderInTaskForm,
} from "@/platform/task/testutil";
import { expectFieldStatus } from "@/testutil";

const { ExecutionRate, SampleRate, StateUpdateRate, StreamRate } = Task.Fields;

describe("fields.Rate", () => {
  it.each([
    ["Sample rate", "sampleRate", SampleRate],
    ["Stream rate", "streamRate", StreamRate],
    ["State update rate", "stateRate", StateUpdateRate],
    ["Execution rate", "executionRate", ExecutionRate],
  ])("should show the whole error of %s in its tooltip", async (label, key, Field) => {
    const message = `${label} must be greater than or equal to 0`;
    await renderInTaskForm(<Field />, {
      values: { config: { [key]: 25 } },
      schema: z.object({ config: z.object({ [key]: z.number().min(0, message) }) }),
    });
    commitFieldInput(findFieldInput(), "-3");
    await expectFieldStatus(label, "error", message);
  });
});
