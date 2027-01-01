// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Frozen } from "@/table/frozen";

const INSET = 27;
const SIZES = { x: [100, 50, 200], y: [36, 30, 30, 30] };
const VIEW = { width: 600, height: 400 };

const construct = (overrides: Partial<Frozen.ConstructArgs> = {}): Frozen.Frozen =>
  Frozen.construct({
    sizes: SIZES,
    count: { x: 1, y: 2 },
    view: VIEW,
    inset: INSET,
    ...overrides,
  });

describe("Frozen", () => {
  describe("construct", () => {
    it("should add up the size of the first columns and rows", () => {
      expect(construct()).toEqual({ count: { x: 1, y: 2 }, size: { x: 100, y: 66 } });
    });

    it("should keep them before the view has a size", () => {
      expect(construct({ view: { width: 0, height: 0 } }).count).toEqual({
        x: 1,
        y: 2,
      });
    });

    // The first two rows are 66 px, and 78 px beside them can scroll.
    it.each([
      ["give up the rows when less can scroll beside them", 170, 0],
      ["keep the rows when enough can scroll beside them", 171, 2],
    ])("should %s", (_, height, y) => {
      const { count } = construct({ view: { ...VIEW, height } });
      expect(count).toEqual({ x: 1, y });
    });

    it("should freeze nothing on an axis where all of the table is frozen", () => {
      const { count, size } = construct({ count: { x: 3, y: 1 } });
      expect(count).toEqual({ x: 0, y: 1 });
      expect(size).toEqual({ x: 0, y: 36 });
    });
  });

  describe("use", () => {
    it("should keep its object until what stays in view changes", () => {
      const props = { sizes: SIZES, count: { x: 1, y: 2 }, view: VIEW, inset: INSET };
      const { result, rerender } = renderHook((p) => Frozen.use(p), {
        initialProps: props,
      });
      const before = result.current;
      rerender({ ...props, view: { ...VIEW, width: 500 } });
      expect(result.current).toBe(before);
      rerender({ ...props, sizes: { ...SIZES, y: [36, 30, 90, 30] } });
      expect(result.current).toBe(before);
      rerender({ ...props, sizes: { ...SIZES, y: [50, 30, 30, 30] } });
      expect(result.current.size).toEqual({ x: 100, y: 80 });
    });
  });

  describe("partsOf", () => {
    const body = { x: false, y: false };

    it.each([
      ["one part with nothing frozen", { x: 0, y: 0 }, [body]],
      ["two parts with frozen rows", { x: 0, y: 1 }, [body, { x: false, y: true }]],
      ["two parts with frozen columns", { x: 1, y: 0 }, [body, { x: true, y: false }]],
      [
        "four parts with both, and the corner in front",
        { x: 1, y: 1 },
        [body, { x: true, y: false }, { x: false, y: true }, { x: true, y: true }],
      ],
    ])("should give %s", (_, count, parts) => {
      expect(Frozen.partsOf(construct({ count }))).toEqual(parts);
    });

    it("should hold each cell in just one part", () => {
      const frozen = construct();
      const parts = Frozen.partsOf(frozen);
      for (const y of SIZES.y.keys())
        for (const x of SIZES.x.keys()) {
          const stays = Frozen.staysOf(frozen, { x, y });
          expect(parts.filter((p) => p.x === stays.x && p.y === stays.y)).toHaveLength(
            1,
          );
        }
    });
  });

  describe("countAfter", () => {
    it.each([
      ["keep the count when one moves among the frozen ones", { from: 0, to: 1 }, 2],
      ["keep the count when one moves among the others", { from: 3, to: 2 }, 2],
      ["add one that moves in", { from: 3, to: 1 }, 3],
      ["take off one that moves out", { from: 0, to: 2 }, 1],
    ])("should %s", (_, move, count) => {
      expect(Frozen.countAfter(2, [move])).toBe(count);
    });

    const INDICES = [0, 1, 2, 3];
    it.each([0, ...INDICES.map((i) => i + 1)])(
      "should agree with a table that has %i frozen rows, for each move",
      (count) => {
        const t = table.tableZ.parse({
          key: "00000000-0000-4000-8000-000000000001",
          name: "t",
          rows: INDICES.map((i) => ({ key: `r${i}` })),
          frozenRow: count === 0 ? undefined : `r${count - 1}`,
        });
        const moves = INDICES.flatMap((from) => INDICES.map((to) => ({ from, to })));
        const counts = moves.map(({ from, to }) => {
          const move = table.moveRow({ key: `r${from}`, to });
          const { rows, frozenRow } = table.reduceAll(t, [move]).next;
          return rows.findIndex(({ key }) => key === frozenRow) + 1;
        });
        expect(moves.map((move) => Frozen.countAfter(count, [move]))).toEqual(counts);
      },
    );

    it("should count each move after the one before it", () => {
      const moves = [
        { from: 3, to: 0 },
        { from: 3, to: 2 },
      ];
      expect(Frozen.countAfter(1, moves)).toBe(2);
    });
  });

  describe("placesOf", () => {
    it("should put each one after the strip and the ones before it", () => {
      expect(Frozen.placesOf(SIZES.x, [0, 1], INSET)).toEqual([27, 127, undefined]);
    });

    it("should give a stable value when none stays in view", () => {
      expect(Frozen.placesOf(SIZES.x, [], INSET)).toBeUndefined();
    });
  });
});
