// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { border } from "@synnaxlabs/x";
import { render } from "@testing-library/react";
import { ReactFlowProvider } from "@xyflow/react";
import { describe, expect, it } from "vitest";

import { Tank } from "@/schematic/node/vessels/tank";

const SIZE = { width: 40, height: 80 };

const renderTank = (props: Parameters<typeof Tank.Primitive>[0]): HTMLElement => {
  const { container } = render(
    <ReactFlowProvider>
      <div data-id="t1">
        <Tank.Primitive dimensions={SIZE} {...props} />
      </div>
    </ReactFlowProvider>,
  );
  const tank = container.querySelector<HTMLElement>(".pluto-tank");
  if (tank == null) throw new Error("expected a tank");
  return tank;
};

/** ring returns the path of the wall's ring: its outer edge, then its inner edge. */
const ring = (props: Parameters<typeof Tank.Primitive>[0]): string => {
  const path = renderTank(props).querySelector(".pluto-tank__wall path");
  if (path == null) throw new Error("expected a wall path");
  expect(path.getAttribute("fill-rule")).toBe("evenodd");
  return path.getAttribute("d") ?? "";
};

describe("Tank.Primitive", () => {
  describe("wall", () => {
    it("should draw the wall as a ring from its outer edge to a stroke inside it", () => {
      expect(ring({})).toBe(
        "M20,0H20A20,8 0 0 1 40,8V72A20,8 0 0 1 20,80H20A20,8 0 0 1 0,72V8A20,8 0 0 1 20,0Z" +
          "M20,2H20A18,6 0 0 1 38,8V72A18,6 0 0 1 20,78H20A18,6 0 0 1 2,72V8A18,6 0 0 1 20,2Z",
      );
    });

    it("should draw square corners for a zero radius", () => {
      expect(ring({ borderRadius: border.constructRadius(0) })).toBe(
        "M0,0H40V80H0V0ZM2,2H38V78H2V2Z",
      );
    });

    it("should scale corners down where they overlap, as CSS does", () => {
      const d = ring({ borderRadius: border.constructRadius({ x: 80, y: 40 }) });
      expect(d).toContain("A20,20 0 0 1 40,20");
      expect(d).toContain("A18,18 0 0 1 38,20");
    });

    it("should run the wall along a straight side when only one radius is set", () => {
      expect(ring({ borderRadius: border.constructRadius({ x: 50, y: 0 }) })).toBe(
        "M20,0H20L40,0V80L20,80H20L0,80V0L20,0Z" +
          "M20,2H20L38,2V78L20,78H20L2,78V2L20,2Z",
      );
    });

    it("should thicken the ring inward for a wider stroke", () => {
      expect(ring({ borderRadius: border.constructRadius(0), strokeWidth: 4 })).toBe(
        "M0,0H40V80H0V0ZM4,4H36V76H4V4Z",
      );
    });

    it("should round a box by its radius in pixels", () => {
      expect(ring({ boxBorderRadius: 3 })).toBe(
        "M3,0H37A3,3 0 0 1 40,3V77A3,3 0 0 1 37,80H3A3,3 0 0 1 0,77V3A3,3 0 0 1 3,0Z" +
          "M3,2H37A1,1 0 0 1 38,3V77A1,1 0 0 1 37,78H3A1,1 0 0 1 2,77V3A1,1 0 0 1 3,2Z",
      );
    });

    it("should keep the outer corners of a box round under a stroke wider than them", () => {
      expect(ring({ boxBorderRadius: 3, strokeWidth: 10 })).toBe(
        "M3,0H37A3,3 0 0 1 40,3V77A3,3 0 0 1 37,80H3A3,3 0 0 1 0,77V3A3,3 0 0 1 3,0Z" +
          "M10,10H30V70H10V10Z",
      );
    });

    it("should fill the tank with the fill color, and leave it empty without one", () => {
      expect(renderTank({ fillColor: "#ff0000" }).style.backgroundColor).toBe(
        "rgb(255, 0, 0)",
      );
      expect(renderTank({}).style.backgroundColor).toBe("");
    });
  });
});
