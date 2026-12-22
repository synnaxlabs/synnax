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
import { beforeEach, describe, expect, it, vi } from "vitest";

import { Polygon } from "@/schematic/node/general/polygon";
import { resizeHandlers } from "@/schematic/node/testutil";

vi.mock(
  "@xyflow/react",
  async (importOriginal) =>
    await (await import("@/schematic/node/testutil")).mockResizeControl(importOriginal),
);

describe("Polygon resize", () => {
  beforeEach(() => {
    resizeHandlers.length = 0;
  });

  it("should keep its side length when a resize starts at its drawn width", async () => {
    const onConfigChange = vi.fn();
    const config = schematic.polygonNodeConfigZ.parse({ variant: "polygon" });
    const { getByTestId } = await renderThemed(
      <ReactFlowProvider>
        <Haul.Provider>
          <div data-id="n1" data-testid="node" style={{ display: "inline-block" }}>
            <Polygon.spec.Node
              nodeKey="n1"
              selected
              name=""
              onNameChange={() => {}}
              onConfigChange={onConfigChange}
              config={config}
            />
          </div>
        </Haul.Provider>
      </ReactFlowProvider>,
    );
    const { width, height } = getByTestId("node").element().getBoundingClientRect();
    resizeHandlers[0]({}, { width: Math.round(width), height: Math.round(height) });
    expect(onConfigChange).toHaveBeenLastCalledWith({ sideLength: config.sideLength });
  });
});
