// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { render } from "@testing-library/react";
import { ReactFlowProvider } from "@xyflow/react";
import { assert, describe, expect, it } from "vitest";

import { CSS } from "@/css";
import { Box } from "@/schematic/node/general/box";

/** cornerRadii returns the x and y radii of each corner on the box's outline. */
const cornerRadii = (config: schematic.BoxNodeConfig): string[] => {
  const { container } = render(
    <ReactFlowProvider>
      <Box.spec.Preview {...config} />
    </ReactFlowProvider>,
  );
  const outline = container.querySelector(`.${CSS.BE("tank", "tint")}`);
  assert(outline != null);
  const arcs = (outline.getAttribute("d") ?? "").matchAll(/A([\d.]+),([\d.]+)/g);
  return [...arcs].map(([, x, y]) => `${x},${y}`);
};

describe("Box.spec.Preview", () => {
  it("should draw 3 px corners when the border radius is absent", () => {
    expect(cornerRadii(schematic.boxNodeConfigZ.parse({ variant: "box" }))).toEqual(
      Array(4).fill("3,3"),
    );
  });

  it("should draw the border radius the config sets", () => {
    expect(
      cornerRadii(schematic.boxNodeConfigZ.parse({ variant: "box", borderRadius: 8 })),
    ).toEqual(Array(4).fill("8,8"));
  });
});
