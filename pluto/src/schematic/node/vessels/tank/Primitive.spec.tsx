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
  const path = renderTank(props).querySelector(".pluto-tank__ring");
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

    it("should fill the tank's outline with the fill color, and leave it empty without one", () => {
      const filled = renderTank({ fillColor: "#ff0000" });
      const body = filled.querySelector(".pluto-tank__body");
      expect(body?.getAttribute("fill")).toBe("#ff0000");
      expect(body?.getAttribute("d")).toBe(
        "M20,0H20A20,8 0 0 1 40,8V72A20,8 0 0 1 20,80H20A20,8 0 0 1 0,72V8A20,8 0 0 1 20,0Z",
      );
      expect(filled.style.backgroundColor).toBe("");
      expect(renderTank({}).querySelector(".pluto-tank__body")).toBeNull();
    });

    it("should lay its tint on its outline, under its wall", () => {
      const tank = renderTank({ heads: "cone" });
      const paths = [...tank.querySelectorAll(".pluto-tank__wall > path")];
      const tint = tank.querySelector(".pluto-tank__tint");
      const ring = tank.querySelector(".pluto-tank__ring");
      if (tint == null || ring == null) throw new Error("expected a tint and a ring");
      expect(paths.indexOf(tint)).toBeLessThan(paths.indexOf(ring));
      expect(ring.getAttribute("d")).toContain(tint.getAttribute("d"));
    });
  });

  describe("shape and heads", () => {
    const WIDE = { width: 80, height: 40 };

    it("should draw a tank with neither field exactly as before", () => {
      const before =
        "M20,0H20A20,8 0 0 1 40,8V72A20,8 0 0 1 20,80H20A20,8 0 0 1 0,72V8A20,8 0 0 1 20,0Z" +
        "M20,2H20A18,6 0 0 1 38,8V72A18,6 0 0 1 20,78H20A18,6 0 0 1 2,72V8A18,6 0 0 1 20,2Z";
      expect(ring({})).toBe(before);
      expect(ring({ shape: "vertical" })).toBe(before);
      // 50% by 10% of the 40 by 80 px tank.
      expect(renderTank({}).style.borderRadius).toBe("20px / 8px");
    });

    it("should draw a sphere as the ellipse its box holds", () => {
      expect(ring({ shape: "sphere", heads: "flat" })).toBe(
        "M20,0H20A20,40 0 0 1 40,40V40A20,40 0 0 1 20,80H20A20,40 0 0 1 0,40V40A20,40 0 0 1 20,0Z" +
          "M20,2H20A18,38 0 0 1 38,40V40A18,38 0 0 1 20,78H20A18,38 0 0 1 2,40V40A18,38 0 0 1 20,2Z",
      );
    });

    it("should draw flat heads with small corners", () => {
      expect(ring({ heads: "flat" })).toBe(
        "M8,0H32A8,8 0 0 1 40,8V72A8,8 0 0 1 32,80H8A8,8 0 0 1 0,72V8A8,8 0 0 1 8,0Z" +
          "M8,2H32A6,6 0 0 1 38,8V72A6,6 0 0 1 32,78H8A6,6 0 0 1 2,72V8A6,6 0 0 1 8,2Z",
      );
    });

    it("should draw dished heads a quarter of the width deep", () => {
      expect(ring({ heads: "dished" })).toBe(
        "M20,0H20A20,10 0 0 1 40,10V70A20,10 0 0 1 20,80H20A20,10 0 0 1 0,70V10A20,10 0 0 1 20,0Z" +
          "M20,2H20A18,8 0 0 1 38,10V70A18,8 0 0 1 20,78H20A18,8 0 0 1 2,70V10A18,8 0 0 1 20,2Z",
      );
    });

    it("should draw round heads half the width deep", () => {
      expect(ring({ heads: "round" })).toBe(
        "M20,0H20A20,20 0 0 1 40,20V60A20,20 0 0 1 20,80H20A20,20 0 0 1 0,60V20A20,20 0 0 1 20,0Z" +
          "M20,2H20A18,18 0 0 1 38,20V60A18,18 0 0 1 20,78H20A18,18 0 0 1 2,60V20A18,18 0 0 1 20,2Z",
      );
    });

    it("should draw a cone at the bottom and a dished head at the top", () => {
      expect(ring({ heads: "cone" })).toBe(
        "M20,0H20A20,10 0 0 1 40,10V62L26,80H14L0,62V10A20,10 0 0 1 20,0Z" +
          "M20,2H20A18,8 0 0 1 38,10V61.31L25.02,78H14.98L2,61.31V10A18,8 0 0 1 20,2Z",
      );
    });

    it("should keep the wall's width along a cone", () => {
      const d = ring({ heads: "cone", strokeWidth: 4 });
      const points = [...d.matchAll(/L(-?[\d.]+),(-?[\d.]+)/g)].map(([, x, y]) => ({
        x: Number(x),
        y: Number(y),
      }));
      // The outer edge's right side of the cone runs from its knee to its tip, and the
      // inner edge's right side is the first line of the second outline.
      const outerKnee = { x: 40, y: 62 };
      const [outerTip, , innerTip] = points;
      const along = { x: outerTip.x - outerKnee.x, y: outerTip.y - outerKnee.y };
      const across = (p: { x: number; y: number }): number =>
        ((p.x - outerKnee.x) * along.y - (p.y - outerKnee.y) * along.x) /
        Math.hypot(along.x, along.y);
      expect(Math.abs(across(innerTip))).toBeCloseTo(4, 1);
    });

    it("should fit heads that are too deep for the height", () => {
      const d = renderTank({ heads: "round", dimensions: { width: 40, height: 30 } })
        .querySelector(".pluto-tank__ring")
        ?.getAttribute("d");
      expect(d).toContain("A20,15 0 0 1 40,15");
    });

    it.each([
      [
        "dished",
        "M10,0H70A10,20 0 0 1 80,20V20A10,20 0 0 1 70,40H10A10,20 0 0 1 0,20V20A10,20 0 0 1 10,0Z",
      ],
      [
        "round",
        "M20,0H60A20,20 0 0 1 80,20V20A20,20 0 0 1 60,40H20A20,20 0 0 1 0,20V20A20,20 0 0 1 20,0Z",
      ],
      [
        "flat",
        "M8,0H72A8,8 0 0 1 80,8V32A8,8 0 0 1 72,40H8A8,8 0 0 1 0,32V8A8,8 0 0 1 8,0Z",
      ],
      [
        "cone",
        "M10,0H70A10,20 0 0 1 80,20V20A10,20 0 0 1 70,40H10A10,20 0 0 1 0,20V20A10,20 0 0 1 10,0Z",
      ],
    ] as const)(
      "should draw %s heads at the ends of a tank that lies down",
      (heads, outer) => {
        const d = renderTank({ shape: "horizontal", heads, dimensions: WIDE })
          .querySelector(".pluto-tank__ring")
          ?.getAttribute("d");
        expect(d?.startsWith(`${outer}M`)).toBe(true);
      },
    );

    it("should draw the border radius of a tank with a shape and no heads", () => {
      const radius = border.constructRadius({ x: 10, y: 50 });
      expect(ring({ shape: "horizontal", borderRadius: radius })).toBe(
        ring({ borderRadius: radius }),
      );
    });

    it("should draw heads in place of the border radius", () => {
      expect(
        ring({ heads: "dished", borderRadius: border.constructRadius({ x: 5, y: 5 }) }),
      ).toBe(ring({ heads: "dished" }));
    });
  });
});
