// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/lineplot/LinePlot.css";

import { resolve } from "@synnaxlabs/lyra/styletest";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Vis } from "@/platform/vis";
import { renderWithConsole } from "@/testutil";

describe("LinePlot", () => {
  it("keeps a gap between the controls and the axis lines", async () => {
    await renderWithConsole(
      <div className="console-line-plot__container">
        <Vis.Controls>
          <button>Pause</button>
        </Vis.Controls>
      </div>,
    );
    const style = getComputedStyle(screen.getByRole("toolbar"));
    expect(style.top).toBe(resolve("1rem", "top"));
    expect(style.right).toBe(resolve("1rem", "right"));
  });
});
