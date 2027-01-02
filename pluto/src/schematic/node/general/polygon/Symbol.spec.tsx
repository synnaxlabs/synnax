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
import { color } from "@synnaxlabs/x";
import { render } from "@testing-library/react";
import { ReactFlowProvider } from "@xyflow/react";
import { describe, expect, it, vi } from "vitest";

import { Primitive } from "@/schematic/node/common/primitive";
import { Polygon } from "@/schematic/node/general/polygon";

const STROKE = color.construct("#112233");
const FILL = color.construct("#445566");

describe("Polygon.spec.Node", () => {
  it("should draw its stroke and its fill in the colors of its config", () => {
    const { container } = render(
      <ReactFlowProvider>
        <Haul.Provider>
          <Polygon.spec.Node
            nodeKey="p1"
            selected={false}
            name=""
            onNameChange={vi.fn()}
            onConfigChange={vi.fn()}
            config={schematic.polygonNodeConfigZ.parse({
              variant: "polygon",
              strokeColor: { type: "fixed", value: STROKE },
              fillColor: { type: "fixed", value: FILL },
            })}
          />
        </Haul.Provider>
      </ReactFlowProvider>,
    );
    expect(container.querySelector(`[fill="${color.cssString(FILL)}"]`)).not.toBeNull();
    expect(
      [...container.querySelectorAll<HTMLElement>("[style]")].map((el) =>
        el.style.getPropertyValue(Primitive.SYMBOL_COLOR),
      ),
    ).toContain(color.rgbaString(STROKE));
  });
});
