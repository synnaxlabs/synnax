// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { deep } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Task } from "@/platform/task";
import {
  commitFieldInput,
  findFieldInput,
  renderInTaskForm,
} from "@/platform/task/testutil";

const path = deep.path<{ config: { executionRate: number } }>();

describe("fields.ExecutionRate", () => {
  it("should seed the input from config.executionRate and write changes back", async () => {
    const { form } = await renderInTaskForm(<Task.Fields.ExecutionRate />, {
      values: { config: { executionRate: 0 } },
    });
    const input = findFieldInput();
    expect(input.value).toBe("0");
    commitFieldInput(input, "2000");
    expect(form.current?.get(path.config.executionRate).value).toBe(2000);
  });
});
