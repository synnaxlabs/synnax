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
  it("should show code in the description in its tooltip as code", async () => {
    await renderInTaskForm(
      <Task.Views.TreeError message="ICD not found" description="Add `icd_1` again." />,
    );
    fireEvent.pointerOver(screen.getByRole("img", { name: "ICD not found" }), {
      pointerType: "mouse",
    });
    const tooltip = await screen.findByRole("tooltip");
    expect(tooltip.querySelector("code")?.textContent).toBe("icd_1");
  });
});
