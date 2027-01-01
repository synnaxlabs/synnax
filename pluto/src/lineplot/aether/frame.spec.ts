// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { lineplot } from "@/lineplot/aether";

const { frame } = lineplot;

const CONTAINER = box.construct({ x: 10, y: 20 }, 400, 300);

describe("lineplot.frame", () => {
  describe("labelSize", () => {
    const dims = { width: 40, height: 10 };

    it("should size a y axis label by its width when it runs across the axis", () => {
      expect(frame.labelSize("y", dims, "x")).toBe(49);
    });

    it("should size a y axis label by its height when it runs along the axis", () => {
      expect(frame.labelSize("y", dims, "y")).toBe(19);
    });

    it("should size an x axis label by its height with line spacing", () => {
      expect(frame.labelSize("x", dims, "x")).toBe(25);
    });

    it("should give an empty label no size", () => {
      const empty = { width: 0, height: 0 };
      expect(frame.labelSize("y", empty, "x")).toBe(0);
      expect(frame.labelSize("x", empty, "x")).toBe(0);
    });
  });

  describe("settle", () => {
    it("should take the first size", () => {
      expect(frame.settle(undefined, 30)).toBe(30);
    });

    it("should grow at once", () => {
      expect(frame.settle(30, 31)).toBe(31);
    });

    it("should keep the size through a shrink of 7 pixels or fewer", () => {
      expect(frame.settle(30, 23)).toBe(30);
      expect(frame.settle(30, 29)).toBe(30);
    });

    it("should shrink past 7 pixels", () => {
      expect(frame.settle(30, 22)).toBe(22);
    });
  });

  describe("place", () => {
    const y1: lineplot.frame.Axis = { key: "y-1", loc: "left", ticks: 30, label: 19 };
    const x1: lineplot.frame.Axis = { key: "x-1", loc: "bottom", ticks: 20, label: 25 };

    it("should give each axis a track of its tick and label sizes", () => {
      const { tracks } = frame.place({
        axes: [y1, x1],
        container: CONTAINER,
        prev: {},
      });
      expect(tracks["y-1"]).toEqual({
        key: "y-1",
        loc: "left",
        order: 1,
        size: 49,
        ticks: 30,
        label: 19,
      });
      expect(tracks["x-1"].size).toBe(45);
    });

    it("should place the plot inside the tracks", () => {
      const { plot } = frame.place({ axes: [y1, x1], container: CONTAINER, prev: {} });
      expect(plot).toEqual(box.construct({ x: 59, y: 20 }, 351, 255));
    });

    const resize = (
      from: lineplot.frame.Axis,
      ticks: number,
    ): lineplot.frame.Tracks[string] => {
      const { tracks: prev } = frame.place({
        axes: [from],
        container: CONTAINER,
        prev: {},
      });
      const axes = [{ ...from, ticks }];
      return frame.place({ axes, container: CONTAINER, prev }).tracks[from.key];
    };

    it("should keep a y tick size that shrinks by three characters or fewer", () => {
      const { ticks, size } = resize({ ...y1, ticks: 60 }, 60 - 3 * 7.2);
      expect(ticks).toBe(60);
      expect(size).toBe(79);
    });

    it("should shrink a y tick size past three characters", () => {
      expect(resize({ ...y1, ticks: 60 }, 60 - 4 * 7.2).ticks).toBeCloseTo(31.2);
    });

    it("should shrink an x tick size past 7 pixels", () => {
      expect(resize({ ...x1, ticks: 30 }, 23).ticks).toBe(30);
      expect(resize({ ...x1, ticks: 30 }, 22).ticks).toBe(22);
    });

    it("should keep an x axis label size that shrinks by 7 pixels or fewer", () => {
      const { tracks: prev } = frame.place({
        axes: [x1],
        container: CONTAINER,
        prev: {},
      });
      const { tracks } = frame.place({
        axes: [{ ...x1, label: 20 }],
        container: CONTAINER,
        prev,
      });
      expect(tracks["x-1"].label).toBe(25);
    });

    it("should shrink a y axis label at once", () => {
      const { tracks: prev } = frame.place({
        axes: [y1],
        container: CONTAINER,
        prev: {},
      });
      const { tracks } = frame.place({
        axes: [{ ...y1, label: 15 }],
        container: CONTAINER,
        prev,
      });
      expect(tracks["y-1"].label).toBe(15);
      expect(tracks["y-1"].size).toBe(45);
    });

    it("should place each strip outside the top axes", () => {
      const x2: lineplot.frame.Axis = { key: "x-2", loc: "top", ticks: 20, label: 0 };
      const { tracks, plot } = frame.place({
        axes: [x2],
        strips: [{ key: "strip-1", size: 26 }],
        container: CONTAINER,
        prev: {},
      });
      expect(tracks["strip-1"]).toMatchObject({ loc: "top", size: 26 });
      expect(tracks["strip-1"].order).toBeGreaterThan(tracks["x-2"].order);
      expect(box.top(plot)).toBe(box.top(CONTAINER) + 46);
    });

    it("should give a strip with no lanes a track of no size", () => {
      const { tracks } = frame.place({
        axes: [],
        strips: [{ key: "strip-1", size: 0 }],
        container: CONTAINER,
        prev: {},
      });
      expect(tracks["strip-1"].size).toBe(0);
    });

    it("should give each strip a track of its own", () => {
      const { tracks, plot } = frame.place({
        axes: [],
        strips: [
          { key: "strip-1", size: 26 },
          { key: "strip-2", size: 10 },
        ],
        container: CONTAINER,
        prev: {},
      });
      expect(Object.keys(tracks)).toEqual(["strip-1", "strip-2"]);
      expect(box.top(plot)).toBe(box.top(CONTAINER) + 36);
    });

    it("should keep the order of axes that share a side", () => {
      const y2: lineplot.frame.Axis = { key: "y-2", loc: "left", ticks: 20, label: 0 };
      const { tracks } = frame.place({
        axes: [y1, y2],
        container: CONTAINER,
        prev: {},
      });
      expect(Object.keys(tracks)).toEqual(["y-1", "y-2"]);
    });

    it("should drop the track of an axis that is gone", () => {
      const { tracks: prev } = frame.place({
        axes: [y1, x1],
        container: CONTAINER,
        prev: {},
      });
      const { tracks } = frame.place({ axes: [x1], container: CONTAINER, prev });
      expect(tracks["y-1"]).toBeUndefined();
    });
  });
});
