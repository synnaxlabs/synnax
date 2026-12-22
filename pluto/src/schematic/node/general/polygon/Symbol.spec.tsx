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

import { Polygon } from "@/schematic/node/general/polygon";
import { resizeHandlers } from "@/schematic/node/testutil";

vi.mock(
  "@xyflow/react",
  async (importOriginal) =>
    await (await import("@/schematic/node/testutil")).mockResizeControl(importOriginal),
);

describe("Polygon.spec.Node", () => {
  beforeEach(() => {
    resizeHandlers.length = 0;
  });

  it("should round the side length of a resize to whole pixels", () => {
    const onConfigChange = vi.fn();
    render(
      <ReactFlowProvider>
        <Haul.Provider>
          <div data-id="p1">
            <Polygon.spec.Node
              nodeKey="p1"
              selected
              name=""
              onNameChange={() => {}}
              onConfigChange={onConfigChange}
              config={schematic.polygonNodeConfigZ.parse({ variant: "polygon" })}
            />
          </div>
        </Haul.Provider>
      </ReactFlowProvider>,
    );
    expect(resizeHandlers.length).toBeGreaterThan(0);
    resizeHandlers[0]({}, { width: 101, height: 101 });
    // A hexagon: (101 / 0.8 - 2 * (2 + 1)) * sin(π / 6) = 60.125.
    expect(onConfigChange).toHaveBeenLastCalledWith({ sideLength: 60 });
  });
});
