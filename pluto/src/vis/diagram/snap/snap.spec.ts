// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { snap } from "@/vis/diagram/snap";

// A valve at scale 0.8: its side handles sit 16.8 px below its top, off the grid.
const LEFT: snap.Handle = { id: "left", offset: { x: 0, y: 16.8 }, side: "left" };
const RIGHT: snap.Handle = { id: "right", offset: { x: 48, y: 16.8 }, side: "right" };
const TOP: snap.Handle = { id: "top", offset: { x: 20.5, y: 0 }, side: "top" };
// A second side handle, as on an exchanger, that is off the grid from the first.
const LOW: snap.Handle = { id: "low", offset: { x: 0, y: 28 }, side: "left" };

const NO_EDGES: snap.Anchor = { connected: new Set(), grab: { x: 0, y: 0 } };

const dragOne = (
  params: Partial<snap.DragParams> & Pick<snap.DragParams, "position">,
): snap.DragResult =>
  snap.drag({
    mode: "handles",
    handles: [LEFT, RIGHT, TOP],
    anchor: NO_EDGES,
    positions: new Map([["valve", params.position]]),
    partners: [],
    ...params,
  });

const snapped = (
  position: { x: number; y: number },
  delta: { x: number; y: number },
) => ({
  x: position.x + delta.x,
  y: position.y + delta.y,
});

const expectOnGrid = (v: number): void =>
  expect(v / snap.GRID).toBeCloseTo(Math.round(v / snap.GRID));

describe("toGrid", () => {
  it("should round to the nearest grid line", () => {
    expect(snap.toGrid(8)).toBe(6);
    expect(snap.toGrid(10)).toBe(12);
    expect(snap.toGrid(-4)).toBe(-6);
  });

  it("should round to the nearest line of a given grid", () => {
    expect(snap.toGrid(14, 10)).toBe(10);
  });
});

describe("snap", () => {
  describe("drag", () => {
    it("should put the top left corner on the grid in box mode", () => {
      const position = { x: 13, y: 40 };
      const { delta, guides } = dragOne({ mode: "box", position });
      expect(snapped(position, delta)).toEqual({ x: 12, y: 42 });
      expect(guides).toEqual([]);
    });

    it("should put a side handle on the grid on y and a top handle on x", () => {
      const position = { x: 100, y: 100 };
      const { delta } = dragOne({ position });
      const at = snapped(position, delta);
      expectOnGrid(at.y + LEFT.offset.y);
      expectOnGrid(at.x + TOP.offset.x);
    });

    it("should use the box corner on an axis with no handle", () => {
      const position = { x: 13, y: 100 };
      const { delta } = dragOne({ position, handles: [LEFT] });
      expect(snapped(position, delta).x).toBe(12);
    });

    it("should snap the handle nearest the grab point", () => {
      const position = { x: 0, y: 100 };
      const anchor = { connected: new Set<string>(), grab: { x: 0, y: 30 } };
      const { delta } = dragOne({ position, handles: [LEFT, LOW], anchor });
      expectOnGrid(snapped(position, delta).y + LOW.offset.y);
    });

    it("should snap a handle with an edge before the one nearest the grab point", () => {
      const position = { x: 0, y: 100 };
      const anchor = { connected: new Set(["left"]), grab: { x: 0, y: 30 } };
      const { delta } = dragOne({ position, handles: [LEFT, LOW], anchor });
      expectOnGrid(snapped(position, delta).y + LEFT.offset.y);
    });

    describe("partner mode", () => {
      const partnerAt = (y: number, side: snap.Partner["side"] = "left") => ({
        handle: RIGHT,
        node: "valve",
        position: { x: 200, y },
        side,
      });

      it("should line a handle up with its partner within one grid step", () => {
        const position = { x: 0, y: 100 };
        const partner = partnerAt(119);
        const { delta, guides } = dragOne({
          mode: "partner",
          position,
          partners: [partner],
        });
        expect(snapped(position, delta).y + RIGHT.offset.y).toBeCloseTo(119);
        expect(guides).toHaveLength(1);
        expect(guides[0].to).toEqual(partner.position);
        expect(guides[0].from.y).toBeCloseTo(119);
        expect(guides[0].direction).toBe("x");
      });

      it("should use the grid when the partner is more than one grid step away", () => {
        const position = { x: 0, y: 100 };
        const { delta, guides } = dragOne({
          mode: "partner",
          position,
          partners: [partnerAt(130)],
        });
        expectOnGrid(snapped(position, delta).y + LEFT.offset.y);
        expect(guides).toEqual([]);
      });

      it("should line up with the nearest of two partners", () => {
        const position = { x: 0, y: 100 };
        const { delta } = dragOne({
          mode: "partner",
          position,
          partners: [partnerAt(121), partnerAt(118)],
        });
        expect(snapped(position, delta).y + RIGHT.offset.y).toBeCloseTo(118);
      });

      it("should skip a partner on a side that does not face the same axis", () => {
        const position = { x: 0, y: 100 };
        const { guides } = dragOne({
          mode: "partner",
          position,
          partners: [partnerAt(119, "top")],
        });
        expect(guides).toEqual([]);
      });

      it("should line up a partner of another moving node", () => {
        const position = { x: 0, y: 100 };
        const other = { x: 0, y: 200 };
        const partner = { ...partnerAt(219), node: "other" };
        const { delta } = snap.drag({
          mode: "partner",
          position,
          handles: [LEFT, RIGHT],
          anchor: NO_EDGES,
          positions: new Map([
            ["valve", position],
            ["other", other],
          ]),
          partners: [partner],
        });
        expect(snapped(other, delta).y + RIGHT.offset.y).toBeCloseTo(219);
      });

      it("should ignore partners outside partner mode", () => {
        const position = { x: 0, y: 100 };
        const { guides } = dragOne({ position, partners: [partnerAt(119)] });
        expect(guides).toEqual([]);
      });
    });
  });

  describe("nudge", () => {
    const nudge = (
      position: { x: number; y: number },
      direction: { x: number; y: number },
      { disabled = false, shift = false } = {},
    ) =>
      snap.nudge({
        disabled,
        mode: "box",
        position,
        handles: [],
        anchor: NO_EDGES,
        direction,
        shift,
      });

    it("should move a point on the grid by one grid step", () => {
      expect(nudge({ x: 12, y: 12 }, { x: 1, y: 0 })).toEqual({ x: 6, y: 0 });
    });

    it("should move a point off the grid to the next grid line", () => {
      expect(nudge({ x: 13, y: 12 }, { x: 1, y: 0 })).toEqual({ x: 5, y: 0 });
      expect(nudge({ x: 13, y: 12 }, { x: -1, y: 0 }).x).toBe(-1);
    });

    it("should move on y", () => {
      expect(nudge({ x: 12, y: 14 }, { x: 0, y: -1 })).toEqual({ x: 0, y: -2 });
    });

    it("should move 1 px with Shift", () => {
      expect(nudge({ x: 13, y: 12 }, { x: 1, y: 0 }, { shift: true })).toEqual({
        x: 1,
        y: 0,
      });
    });

    it("should move 1 px with snapping off, and one grid step with Shift", () => {
      const off = { disabled: true };
      const up = { x: 0, y: -1 };
      expect(nudge({ x: 13, y: 13 }, up, off).y).toBe(-1);
      expect(nudge({ x: 13, y: 13 }, up, { ...off, shift: true }).y).toBe(-snap.GRID);
    });

    it("should move the handle, not the box corner, to the next grid line", () => {
      const d = snap.nudge({
        disabled: false,
        shift: false,
        mode: "handles",
        position: { x: 0, y: 1.2 },
        handles: [LEFT],
        anchor: NO_EDGES,
        direction: { x: 0, y: 1 },
      });
      expect(d.y).toBeCloseTo(6);
    });
  });
});
