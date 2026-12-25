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

// Renders the node, resizes it to 101 pixels square, and returns the handler of its
// config changes.
const resize = (node: (onConfigChange: Mock) => ReactElement): Mock => {
  const onConfigChange = vi.fn();
  render(
    <ReactFlowProvider>
      <Haul.Provider>
        <div data-id="n1">{node(onConfigChange)}</div>
      </Haul.Provider>
    </ReactFlowProvider>,
  );
  expect(resizeHandlers.length).toBeGreaterThan(0);
  resizeHandlers[0]({}, { width: 101, height: 101 });
  return onConfigChange;
};

const PROPS = { nodeKey: "n1", selected: true, name: "", onNameChange: () => {} };

describe("Resize", () => {
  beforeEach(() => {
    resizeHandlers.length = 0;
  });

  it("should round the radius of a circle to whole pixels", () => {
    const config = schematic.circleNodeConfigZ.parse({ variant: "circle" });
    const onConfigChange = resize((onConfigChange) => (
      <Circle.spec.Node {...PROPS} onConfigChange={onConfigChange} config={config} />
    ));
    // 101 / (2 * 0.8) - (2 + 1) = 60.125.
    expect(onConfigChange).toHaveBeenLastCalledWith({ radius: 60 });
  });

  it("should round the side length of a polygon to whole pixels", () => {
    const config = schematic.polygonNodeConfigZ.parse({ variant: "polygon" });
    const onConfigChange = resize((onConfigChange) => (
      <Polygon.spec.Node {...PROPS} onConfigChange={onConfigChange} config={config} />
    ));
    // A hexagon: (101 / 0.8 - 2 * (2 + 1)) * sin(π / 6) = 60.125.
    expect(onConfigChange).toHaveBeenLastCalledWith({ sideLength: 60 });
  });
});
