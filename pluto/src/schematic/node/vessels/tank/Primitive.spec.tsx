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

const wall = (props: Parameters<typeof Tank.Primitive>[0]): SVGPathElement => {
  const { container } = render(
    <ReactFlowProvider>
      <div data-id="t1">
        <Tank.Primitive dimensions={SIZE} {...props} />
      </div>
    </ReactFlowProvider>,
  );
  const path = container.querySelector<SVGPathElement>(".pluto-tank__wall path");
  if (path == null) throw new Error("expected a wall path");
  return path;
};

describe("Tank.Primitive", () => {
  describe("wall", () => {
    it("should draw the wall through the middle of its stroke", () => {
      expect(wall({}).getAttribute("d")).toBe(
        "M20,1H20A19,7 0 0 1 39,8V72A19,7 0 0 1 20,79H20A19,7 0 0 1 1,72V8A19,7 0 0 1 20,1Z",
      );
    });

    it("should draw square corners for a zero radius", () => {
      const d = wall({ borderRadius: border.constructRadius(0) }).getAttribute("d");
      expect(d).toBe("M1,1H39V79H1V1Z");
    });

    it("should scale corners down where they overlap, as CSS does", () => {
      const radius = border.constructRadius({ x: 80, y: 40 });
      expect(wall({ borderRadius: radius }).getAttribute("d")).toBe(
        "M20,1H20A19,19 0 0 1 39,20V60A19,19 0 0 1 20,79H20A19,19 0 0 1 1,60V20A19,19 0 0 1 20,1Z",
      );
    });

    it("should run the wall along a straight side when only one radius is set", () => {
      const radius = border.constructRadius({ x: 50, y: 0 });
      expect(wall({ borderRadius: radius }).getAttribute("d")).toBe(
        "M20,1H20L39,1V79L20,79H20L1,79V1L20,1Z",
      );
    });

    it("should inset the wall by half of a wider stroke", () => {
      const d = wall({ borderRadius: border.constructRadius(0), strokeWidth: 4 });
      expect(d.getAttribute("d")).toBe("M2,2H38V78H2V2Z");
      expect(d.getAttribute("stroke-width")).toBe("4");
    });

    it("should round a box by its radius in pixels", () => {
      expect(wall({ boxBorderRadius: 3 }).getAttribute("d")).toBe(
        "M3,1H37A2,2 0 0 1 39,3V77A2,2 0 0 1 37,79H3A2,2 0 0 1 1,77V3A2,2 0 0 1 3,1Z",
      );
    });

    it("should fill the wall with the fill color, and leave it empty without one", () => {
      expect(wall({ fillColor: "#ff0000" }).getAttribute("fill")).toBe("#ff0000");
      expect(wall({}).getAttribute("fill")).toBe("none");
    });
  });
});
