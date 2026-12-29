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

import type { Node } from "@/schematic/node";
import { Box } from "@/schematic/node/general/box";

const NODE_KEY = "b1";

const CONFIG = schematic.boxNodeConfigZ.parse({ variant: "box" });

const renderSymbol = (
  props: Partial<Node.NodeProps<schematic.BoxNodeConfig>> = {},
): ReturnType<typeof render> =>
  render(
    <ReactFlowProvider>
      <Haul.Provider>
        <div data-id={NODE_KEY}>
          <Box.spec.Node
            nodeKey={NODE_KEY}
            selected={false}
            name=""
            onNameChange={vi.fn()}
            onConfigChange={vi.fn()}
            config={CONFIG}
            {...props}
          />
        </div>
      </Haul.Provider>
    </ReactFlowProvider>,
  );

const frame = (container: HTMLElement): SVGRectElement | null =>
  container.querySelector<SVGRectElement>(".pluto-box-frame rect");

// Which element takes the pointer is decided by pointer-events rules in box.css, which
// jsdom cannot exercise. These cover the structure those rules key on.
describe("Box.spec.Node", () => {
  it("should render the frame while unselected so the border can select it", () => {
    const { container } = renderSymbol();
    expect(frame(container)).not.toBeNull();
  });

  it("should stretch the frame over the whole box", () => {
    const { container } = renderSymbol();
    expect(frame(container)?.getAttribute("width")).toBe("100%");
    expect(frame(container)?.getAttribute("height")).toBe("100%");
  });

  it("should round the frame by 3 px when the border radius is absent", () => {
    const { container } = renderSymbol();
    expect(frame(container)?.getAttribute("rx")).toBe("3");
  });

  it("should round the frame so the band follows the corners", () => {
    const { container } = renderSymbol({ config: { ...CONFIG, borderRadius: 12 } });
    expect(frame(container)?.getAttribute("rx")).toBe("12");
  });

  it("should put the frame inside the drag handle so the border drags the node", () => {
    const { container } = renderSymbol();
    expect(
      container.querySelector(".pluto-drag-handle .pluto-box-frame"),
    ).not.toBeNull();
  });

  it("should mark the primitive as a box for the hollow node rule", () => {
    const { container } = renderSymbol();
    expect(container.querySelector(".pluto-box")).not.toBeNull();
  });

  it.each([
    [
      "round a box by 3 px and draw a 2 px border when it sets neither",
      {},
      "M3 0H37A3 3 0 0 1 40 3V77A3 3 0 0 1 37 80H3A3 3 0 0 1 0 77V3A3 3 0 0 1 3 0Z" +
        "M3 2H37A1 1 0 0 1 38 3V77A1 1 0 0 1 37 78H3A1 1 0 0 1 2 77V3A1 1 0 0 1 3 2Z",
    ],
    [
      "keep the outer corners round under a border wider than them",
      { borderRadius: 3, strokeWidth: 10 },
      "M3 0H37A3 3 0 0 1 40 3V77A3 3 0 0 1 37 80H3A3 3 0 0 1 0 77V3A3 3 0 0 1 3 0Z" +
        "M10 10H30V70H10Z",
    ],
    [
      "scale corners down where they overlap, as CSS does",
      { borderRadius: 60 },
      "M20 0H20A20 20 0 0 1 40 20V60A20 20 0 0 1 20 80H20A20 20 0 0 1 0 60V20A20 20 0 0 1 20 0Z" +
        "M20 2H20A18 18 0 0 1 38 20V60A18 18 0 0 1 20 78H20A18 18 0 0 1 2 60V20A18 18 0 0 1 20 2Z",
    ],
  ])("should %s", (_, config, d) => {
    const { container } = renderSymbol({
      config: { ...CONFIG, dimensions: { width: 40, height: 80 }, ...config },
    });
    const ring = container.querySelector(".pluto-box__ring");
    expect(ring?.getAttribute("d")).toBe(d);
    expect(ring?.getAttribute("fill-rule")).toBe("evenodd");
  });

  it("should fill its outline with the fill color, and stay clear without one", () => {
    const { container } = renderSymbol({
      config: {
        ...CONFIG,
        fillColor: { type: "fixed", value: color.construct("#ff0000") },
      },
    });
    const body = container.querySelector(".pluto-box__body");
    expect(body?.getAttribute("fill")).toBe("#ff0000");
    expect(body?.getAttribute("d")).toBe(
      container.querySelector(".pluto-box__tint")?.getAttribute("d"),
    );
    expect(renderSymbol().container.querySelector(".pluto-box__body")).toBeNull();
  });

  it("should keep the resize controls when selected", () => {
    const { container } = renderSymbol({ selected: true });
    expect(container.querySelectorAll(".react-flow__resize-control")).toHaveLength(8);
  });
});
