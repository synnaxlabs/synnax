// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { xy } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { connector } from "@/schematic/edge/common/segmented/connector";

describe("connector", () => {
  const edge = (key: string, segments: connector.Segment[]) => ({
    key,
    source: { node: "s" },
    target: { node: "t" },
    config: { segments },
  });

  describe("moving nodes", () => {
    interface Spec {
      name: string;
      props: { delta: xy.XY; segments: connector.Segment[] };
      expected: connector.Segment[];
    }

    // Props:
    // S---T
    //
    // Expected:
    //
    // S-|
    //   |-T
    const SINGLE_MOVE_UP: Spec = {
      name: "single move up",
      props: { delta: { x: 0, y: -10 }, segments: [{ direction: "x", length: 30 }] },
      expected: [
        { direction: "x", length: 15 },
        { direction: "y", length: 10 },
        { direction: "x", length: 15 },
      ],
    };

    // Props:
    // S-|
    //   |-T
    //
    // Expected:
    // S---T
    const SINGLE_COMPRESS_DOWN: Spec = {
      name: "single compress down",
      props: {
        delta: { x: 0, y: 10 },
        segments: [
          { direction: "x", length: 15 },
          { direction: "y", length: 10 },
          { direction: "x", length: 15 },
        ],
      },
      expected: [{ direction: "x", length: 30 }],
    };

    const SIMPLE_MOVE_LEFT: Spec = {
      name: "simple move left",
      props: { delta: { x: -10, y: 0 }, segments: [{ direction: "x", length: 30 }] },
      expected: [{ direction: "x", length: 40 }],
    };

    // Props:
    // S
    // |
    // T
    //
    // Expected:
    // S
    // |
    // |
    // T
    const SIMPLE_MOVE_UP: Spec = {
      name: "simple move up",
      props: { delta: { x: 0, y: -10 }, segments: [{ direction: "y", length: 30 }] },
      expected: [{ direction: "y", length: 40 }],
    };

    // Props:
    // |--S
    // |-----T
    //
    // Expected:
    // -S---T
    const OPPOSITE_ORIENTATION_COMPRESSION: Spec = {
      name: "opposite orientation compression",
      props: {
        delta: { x: 0, y: 20 },
        segments: [
          { direction: "x", length: -20 },
          { direction: "y", length: 20 },
          { direction: "x", length: 30 },
        ],
      },
      expected: [
        { direction: "x", length: -10 },
        { direction: "x", length: 20 },
      ],
    };

    // Props:
    // -S---T
    //
    // Expected:
    // |-----T
    // |-S
    const OPPOSITE_ORIENTATION_COMPRESSED_DISCONNECT: Spec = {
      name: "opposite orientation compressed disconnect",
      props: {
        delta: { x: 0, y: 20 },
        segments: [
          { direction: "x", length: -20 },
          { direction: "x", length: 30 },
        ],
      },
      expected: [
        { direction: "x", length: -20 },
        { direction: "y", length: -20 },
        { direction: "x", length: 30 },
      ],
    };

    // Props:
    // |-S
    // |---T-
    //
    // Expected:
    // -S--T-
    const DOUBLE_OPPOSITE_ORIENTATION_COMPRESSION: Spec = {
      name: "double opposite orientation compression",
      props: {
        delta: { x: 0, y: 20 },
        segments: [
          { direction: "x", length: -10 },
          { direction: "y", length: 20 },
          { direction: "x", length: 30 },
          { direction: "x", length: -10 },
        ],
      },
      expected: [
        { direction: "x", length: -10 },
        { direction: "x", length: 30 },
        { direction: "x", length: -10 },
      ],
    };

    // Props:
    // -S--T-
    //
    // Expected:
    // |-S
    // |---T-
    const DOUBLE_OPPOSITE_ORIENTATION_COMPRESSION_DISCONNECT: Spec = {
      name: "double opposite orientation compression disconnect",
      props: {
        delta: { x: 0, y: -20 },
        segments: [
          { direction: "x", length: -10 },
          { direction: "x", length: 30 },
          { direction: "x", length: -10 },
        ],
      },
      expected: [
        { direction: "x", length: -10 },
        { direction: "y", length: 20 },
        { direction: "x", length: 30 },
        { direction: "x", length: -10 },
      ],
    };

    const PARALLEL_ORIENTATION_COMPRESSION: Spec = {
      name: "parallel orientation compression",
      props: {
        delta: { x: 1, y: 0 },
        segments: [
          { direction: "x", length: -10 },
          { direction: "y", length: 20 },
          { direction: "x", length: -10 },
        ],
      },
      expected: [
        { direction: "x", length: -11 },
        { direction: "y", length: 20 },
        { direction: "x", length: -10 },
      ],
    };

    const TIGHT_SINGLE_COMPRESSION: Spec = {
      name: "tight single compression",
      props: { delta: { x: 1, y: 0 }, segments: [{ direction: "x", length: 6 }] },
      expected: [{ direction: "x", length: 5 }],
    };

    const ORTHOGONAL_DOWN: Spec = {
      name: "orthogonal down",
      props: {
        delta: { x: 0, y: 4 },
        segments: [
          { direction: "x", length: 30 },
          { direction: "y", length: 10 },
        ],
      },
      expected: [
        { direction: "x", length: 30 },
        { direction: "y", length: 6 },
      ],
    };

    const TIGHT_COMPRESSION: Spec = {
      name: "orthogonal reverse stump -2 ",
      props: {
        delta: { x: 5, y: 0 },
        segments: [
          { direction: "x", length: 2 },
          { direction: "y", length: -133 },
          { direction: "x", length: 9 },
        ],
      },
      expected: [
        { direction: "x", length: 2 },
        { direction: "y", length: -133 },
        { direction: "x", length: 4 },
      ],
    };

    const SPECS: Spec[] = [
      SINGLE_MOVE_UP,
      SINGLE_COMPRESS_DOWN,
      SIMPLE_MOVE_LEFT,
      SIMPLE_MOVE_UP,
      OPPOSITE_ORIENTATION_COMPRESSION,
      DOUBLE_OPPOSITE_ORIENTATION_COMPRESSION,
      DOUBLE_OPPOSITE_ORIENTATION_COMPRESSION_DISCONNECT,
      OPPOSITE_ORIENTATION_COMPRESSED_DISCONNECT,
      PARALLEL_ORIENTATION_COMPRESSION,
      TIGHT_SINGLE_COMPRESSION,
      ORTHOGONAL_DOWN,
      TIGHT_COMPRESSION,
    ];
    for (const spec of SPECS)
      it(spec.name, () => {
        const { delta, segments } = spec.props;
        const [{ segments: actual }] = connector.carry(
          [edge("e", segments)],
          new Map([["s", delta]]),
        );
        expect(actual).toEqual(spec.expected);
        const endOf = (path: connector.Segment[]) =>
          connector.segmentsToPoints(xy.ZERO, path).at(-1);
        expect(endOf(actual)).toEqual(xy.sub(endOf(segments) ?? xy.ZERO, delta));
      });
  });

  describe("carry", () => {
    const PATH: connector.Segment[] = [
      { direction: "x", length: 40 },
      { direction: "y", length: 100 },
      { direction: "x", length: 40 },
    ];
    const DELTA = { x: 20, y: 10 };

    it("should stretch the path when its target moves", () => {
      expect(connector.carry([edge("e", PATH)], new Map([["t", DELTA]]))).toEqual([
        {
          key: "e",
          segments: [
            { direction: "x", length: 40 },
            { direction: "y", length: 110 },
            { direction: "x", length: 60 },
          ],
        },
      ]);
    });

    it("should leave out a path that no move changes", () => {
      const moves: [string, xy.XY][][] = [
        [],
        [["other", DELTA]],
        [["s", xy.ZERO]],
        [
          ["s", DELTA],
          ["t", DELTA],
        ],
      ];
      for (const move of moves)
        expect(connector.carry([edge("e", PATH)], new Map(move))).toEqual([]);
      expect(connector.carry([edge("e", [])], new Map([["s", DELTA]]))).toEqual([]);
    });
  });

  describe("stitchEdge", () => {
    const source = { position: { x: 0, y: 0 }, orientation: "right" as const };
    const left = (x: number, y: number) => ({
      position: { x, y },
      orientation: "left" as const,
    });

    it("should stretch the last run on each axis to meet a moved target", () => {
      const middleSegments: connector.Segment[] = [
        { direction: "x", length: 40 },
        { direction: "y", length: 100 },
        { direction: "x", length: 40 },
      ];
      expect(
        connector.stitchEdge({ source, target: left(200, 120), middleSegments }),
      ).toEqual([
        { direction: "x", length: 50 },
        { direction: "y", length: 120 },
        { direction: "x", length: 150 },
      ]);
    });

    it("should add a run instead of turning the source's exit run back", () => {
      const middleSegments: connector.Segment[] = [
        { direction: "x", length: 40 },
        { direction: "y", length: 100 },
      ];
      expect(
        connector.stitchEdge({ source, target: left(-100, 100), middleSegments }),
      ).toEqual([
        { direction: "x", length: 50 },
        { direction: "y", length: 100 },
        { direction: "x", length: -160 },
        { direction: "x", length: 10 },
      ]);
    });
  });
});
