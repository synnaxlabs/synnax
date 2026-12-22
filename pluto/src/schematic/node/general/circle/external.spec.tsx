// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import { render } from "@testing-library/react";
import { ReactFlowProvider } from "@xyflow/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { Circle } from "@/schematic/node/general/circle";
import { resizeHandlers } from "@/schematic/node/testutil";

vi.mock(
  "@xyflow/react",
  async (importOriginal) =>
    await (await import("@/schematic/node/testutil")).mockResizeControl(importOriginal),
);

describe("Circle.spec", () => {
  beforeEach(() => {
    resizeHandlers.length = 0;
  });

  it("should round the radius of a resize to whole pixels", () => {
    const onConfigChange = vi.fn();
    render(
      <ReactFlowProvider>
        <Haul.Provider>
          <div data-id="c1">
            <Circle.spec.Node
              nodeKey="c1"
              selected
              name=""
              onNameChange={() => {}}
              onConfigChange={onConfigChange}
              config={schematic.circleNodeConfigZ.parse({ variant: "circle" })}
            />
          </div>
        </Haul.Provider>
      </ReactFlowProvider>,
    );
    expect(resizeHandlers.length).toBeGreaterThan(0);
    resizeHandlers[0]({}, { width: 101, height: 101 });
    // 101 / (2 * 0.8) - (2 + 1) = 60.125.
    expect(onConfigChange).toHaveBeenLastCalledWith({ radius: 60 });
  });
});
