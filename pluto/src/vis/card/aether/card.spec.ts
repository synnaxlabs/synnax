// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { theme } from "@synnaxlabs/lyra/theme";
import { box, color, location, xy } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import { card } from "@/vis/card/aether";
import { canvasTest } from "@/vis/render/testutil";

const THEME = theme.themeZ.parse(theme.SYNNAX_LIGHT);

describe("card", () => {
  describe("draw", () => {
    it("should fill the region and outline it with rounded corners", () => {
      const { upper2d } = canvasTest.record();
      const region = box.construct(1, 2, 30, 40);
      card.draw(upper2d, THEME, region);
      const radius = Math.round(THEME.sizes.border.radius.small * THEME.sizes.base);
      expect(upper2d.calls).toContainEqual({
        op: "set:fillStyle",
        args: [color.hex(THEME.colors.gray.l1)],
      });
      expect(upper2d.calls).toContainEqual({
        op: "set:strokeStyle",
        args: [color.hex(THEME.colors.border)],
      });
      expect(upper2d.calls).toContainEqual({
        op: "roundRect",
        args: [1, 2, 30, 40, radius],
      });
    });
  });

  describe("list", () => {
    const list = (props: Omit<card.ListProps, "draw">): box.Box[] => {
      const boxes: box.Box[] = [];
      card.list(canvasTest.record().upper2d, THEME, {
        ...props,
        draw: (_, b) => boxes.push(b),
      });
      return boxes;
    };

    it("should call draw once per item", () => {
      const draw = vi.fn();
      card.list(canvasTest.record().upper2d, THEME, {
        length: 3,
        position: xy.ZERO,
        itemHeight: 10,
        width: 100,
        draw,
      });
      expect(draw).toHaveBeenCalledTimes(3);
    });

    it("should step each item down by the item height and spacing", () => {
      const boxes = list({
        length: 3,
        position: xy.ZERO,
        itemHeight: 10,
        spacing: 2,
        width: 100,
      });
      const tops = boxes.map((b) => box.top(b));
      expect([tops[1] - tops[0], tops[2] - tops[1]]).toEqual([12, 12]);
    });

    it("should keep every item inside its bound", () => {
      const bound = box.construct(0, 0, 200, 100);
      const boxes = list({
        length: 3,
        position: xy.construct(190, 95),
        root: location.BOTTOM_LEFT,
        itemHeight: 10,
        width: 50,
        bound,
      });
      boxes.forEach((b) => {
        expect(box.right(b)).toBeLessThanOrEqual(box.right(bound));
        expect(box.bottom(b)).toBeLessThanOrEqual(box.bottom(bound));
      });
    });

    it("should start a list taller than its bound at the bound's top", () => {
      const bound = box.construct(0, 20, 200, 30);
      const boxes = list({
        length: 5,
        position: xy.construct(10, 40),
        itemHeight: 10,
        width: 50,
        bound,
      });
      expect(box.top(boxes[0])).toEqual(box.top(bound));
    });

    it("should leave the offset between the position and a card to its left", () => {
      const boxes = list({
        length: 1,
        position: xy.construct(200, 100),
        root: location.TOP_RIGHT,
        itemHeight: 10,
        width: 50,
        offset: xy.construct(4),
        padding: xy.construct(3),
      });
      expect(box.right(boxes[0]) + 3).toEqual(200 - 4);
    });

    it("should leave the offset between the position and a card above it", () => {
      const boxes = list({
        length: 2,
        position: xy.construct(200, 100),
        root: location.TOP_LEFT,
        itemHeight: 10,
        width: 50,
        offset: xy.construct(4),
        padding: xy.construct(3),
      });
      expect(box.bottom(boxes[1]) + 3).toEqual(100 - 4);
    });

    it("should leave the offset between the position and a card below it", () => {
      const boxes = list({
        length: 1,
        position: xy.construct(200, 100),
        root: location.BOTTOM_RIGHT,
        itemHeight: 10,
        width: 50,
        offset: xy.construct(4),
        padding: xy.construct(3),
      });
      expect(box.top(boxes[0]) - 3).toEqual(100 + 4);
    });

    it("should not draw any item for an empty list", () => {
      expect(
        list({ length: 0, position: xy.ZERO, itemHeight: 10, width: 100 }),
      ).toEqual([]);
    });
  });
});
