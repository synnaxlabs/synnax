// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { fireEvent, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Task } from "@/platform/task";
import { renderInTaskForm } from "@/platform/task/testutil";

describe("TreeError", () => {
  it("should name the error with no tooltip", async () => {
    await renderInTaskForm(<Task.Views.TreeError message="Message has no fields" />);
    fireEvent.pointerOver(screen.getByRole("img", { name: "Message has no fields" }), {
      pointerType: "mouse",
    });
    await expect
      .poll(() => screen.queryByRole("tooltip"), { timeout: 1000 })
      .toBeNull();
  });
});
