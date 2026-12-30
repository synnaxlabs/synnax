// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Task } from "@/platform/task";
import { createTaskStatus, getControlsFrame } from "@/platform/task/testutil";
import { getIconButton, renderWithConsole } from "@/testutil";

// The width of the Arc controls beside a plot in a 1440px window.
const WIDTH = 596;

describe("Controls.Bar layout", () => {
  it("should shrink a setting before the stop button leaves the bar", async () => {
    const { container } = await renderWithConsole(
      <div style={{ width: WIDTH }}>
        <Task.Controls.Bar
          status={createTaskStatus()}
          running
          drifted
          settings={
            <>
              <div style={{ flex: "1 1 auto", width: 240, minWidth: 28 }}>Driver</div>
              <div style={{ flex: "none", width: 200 }} />
            </>
          }
          onDeploy={vi.fn()}
          onStop={vi.fn()}
        />
      </div>,
    );
    const bar = getControlsFrame(container).getBoundingClientRect();
    const stop = getIconButton(container, "stop").getBoundingClientRect();
    const status = screen.getByText("Running smoothly").getBoundingClientRect();
    const driver = screen.getByText("Driver").getBoundingClientRect();
    expect(bar.width).toBe(WIDTH);
    expect(driver.left).toBeGreaterThan(status.right);
    expect(stop.right).toBeLessThan(bar.right);
  });
});
