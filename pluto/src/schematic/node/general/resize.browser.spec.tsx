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
import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { ReactFlowProvider } from "@xyflow/react";
import type { ReactElement } from "react";
import { beforeEach, describe, expect, it, type Mock, vi } from "vitest";

import { Circle } from "@/schematic/node/general/circle";
import { Polygon } from "@/schematic/node/general/polygon";
import { resizeHandlers } from "@/schematic/node/testutil";

vi.mock(
  "@xyflow/react",
  async (importOriginal) =>
    await (await import("@/schematic/node/testutil")).mockResizeControl(importOriginal),
);

// Renders the node, starts a resize at its drawn size, and returns the handler of its
// config changes.
const resizeAtDrawnSize = async (
  render: (onConfigChange: Mock) => ReactElement,
): Promise<Mock> => {
  const onConfigChange = vi.fn();
  const { getByTestId } = await renderThemed(
    <ReactFlowProvider>
      <Haul.Provider>
        <div data-id="n1" data-testid="node" style={{ display: "inline-block" }}>
          {render(onConfigChange)}
        </div>
      </Haul.Provider>
    </ReactFlowProvider>,
  );
  const { width, height } = getByTestId("node").element().getBoundingClientRect();
  resizeHandlers[0]({}, { width: Math.round(width), height: Math.round(height) });
  return onConfigChange;
};

const PROPS = { nodeKey: "n1", selected: true, name: "", onNameChange: () => {} };

describe("Resize", () => {
  beforeEach(() => {
    resizeHandlers.length = 0;
  });

  it("should keep the radius of a circle when a resize starts at its drawn width", async () => {
    const config = schematic.circleNodeConfigZ.parse({ variant: "circle" });
    const onConfigChange = await resizeAtDrawnSize((onConfigChange) => (
      <Circle.spec.Node {...PROPS} onConfigChange={onConfigChange} config={config} />
    ));
    expect(onConfigChange).toHaveBeenLastCalledWith({ radius: config.radius });
  });

  it("should keep the side length of a polygon when a resize starts at its drawn width", async () => {
    const config = schematic.polygonNodeConfigZ.parse({ variant: "polygon" });
    const onConfigChange = await resizeAtDrawnSize((onConfigChange) => (
      <Polygon.spec.Node {...PROPS} onConfigChange={onConfigChange} config={config} />
    ));
    expect(onConfigChange).toHaveBeenLastCalledWith({ sideLength: config.sideLength });
  });
});
