// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, xy } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Diagram } from "@/vis/diagram";

describe("align", () => {
  interface Spec {
    name: string;
    inputs: Diagram.NodeLayout[];
    outputs: xy.XY[];
  }

  const TWO_NODES_SAME_DIMS_SAME_HANDLES: Spec = {
    name: "nodes have same dimensions and handle positions",
    inputs: [
      new Diagram.NodeLayout(
        "n1",
        box.construct(xy.ZERO, { width: 100, height: 100 }),
        [
          new Diagram.HandleLayout({ x: 0, y: 50 }, "left"),
          new Diagram.HandleLayout({ x: 100, y: 50 }, "right"),
        ],
      ),
      new Diagram.NodeLayout(
        "n2",
        box.construct({ x: 10, y: 10 }, { width: 100, height: 100 }),
        [
          new Diagram.HandleLayout({ x: 0, y: 50 }, "left"),
          new Diagram.HandleLayout({ x: 100, y: 50 }, "right"),
        ],
      ),
    ],
    outputs: [
      { x: 0, y: 0 },
      { x: 10, y: 0 },
    ],
  };

  const TWO_NODES_SAME_DIMS_DIFF_HANDLES: Spec = {
    name: "nodes have same dimensions but different handle positions",
    inputs: [
      new Diagram.NodeLayout(
        "n1",
        box.construct(xy.ZERO, { width: 100, height: 100 }),
        [
          new Diagram.HandleLayout({ x: 0, y: 50 }, "left"),
          new Diagram.HandleLayout({ x: 100, y: 50 }, "right"),
        ],
      ),
      new Diagram.NodeLayout(
        "n2",
        box.construct({ x: 10, y: 10 }, { width: 100, height: 100 }),
        [
          new Diagram.HandleLayout({ x: 0, y: 60 }, "left"),
          new Diagram.HandleLayout({ x: 100, y: 50 }, "right"),
        ],
      ),
    ],
    outputs: [
      { x: 0, y: 0 },
      { x: 10, y: -10 },
    ],
  };

  const TWO_NODES_DIFF_DIMS_SAME_HANDLES: Spec = {
    name: "nodes have different dimensions but same handle positions",
    inputs: [
      new Diagram.NodeLayout(
        "n1",
        box.construct(xy.ZERO, { width: 100, height: 100 }),
        [
          new Diagram.HandleLayout({ x: 0, y: 50 }, "left"),
          new Diagram.HandleLayout({ x: 100, y: 50 }, "right"),
        ],
      ),
      new Diagram.NodeLayout(
        "n2",
        box.construct({ x: 10, y: 10 }, { width: 120, height: 120 }),
        [
          new Diagram.HandleLayout({ x: 0, y: 50 }, "left"),
          new Diagram.HandleLayout({ x: 100, y: 50 }, "right"),
        ],
      ),
    ],
    outputs: [
      { x: 0, y: 0 },
      { x: 10, y: 0 },
    ],
  };

  const THREE_NODES_SAME_DIMS_SAME_HANDLES: Spec = {
    name: "nodes have same dimensions and handle positions",
    inputs: [
      new Diagram.NodeLayout(
        "n1",
        box.construct(xy.ZERO, { width: 100, height: 100 }),
        [
          new Diagram.HandleLayout({ x: 0, y: 50 }, "left"),
          new Diagram.HandleLayout({ x: 100, y: 50 }, "right"),
        ],
      ),
      new Diagram.NodeLayout(
        "n2",
        box.construct({ x: 10, y: 10 }, { width: 100, height: 100 }),
        [
          new Diagram.HandleLayout({ x: 0, y: 50 }, "left"),
          new Diagram.HandleLayout({ x: 100, y: 50 }, "right"),
        ],
      ),
      new Diagram.NodeLayout(
        "n3",
        box.construct({ x: 20, y: 20 }, { width: 100, height: 100 }),
        [
          new Diagram.HandleLayout({ x: 0, y: 50 }, "left"),
          new Diagram.HandleLayout({ x: 100, y: 50 }, "right"),
        ],
      ),
    ],
    outputs: [
      { x: 0, y: 0 },
      { x: 10, y: 0 },
      { x: 20, y: 0 },
    ],
  };

  const THREE_NODES_SAME_DIMS_DIFF_HANDLES: Spec = {
    name: "nodes have same dimensions but different handle positions",
    inputs: [
      new Diagram.NodeLayout(
        "n1",
        box.construct(xy.ZERO, { width: 100, height: 100 }),
        [
          new Diagram.HandleLayout({ x: 0, y: 50 }, "left"),
          new Diagram.HandleLayout({ x: 100, y: 50 }, "right"),
        ],
      ),
      new Diagram.NodeLayout(
        "n2",
        box.construct({ x: 10, y: 10 }, { width: 100, height: 100 }),
        [
          new Diagram.HandleLayout({ x: 0, y: 60 }, "left"),
          new Diagram.HandleLayout({ x: 100, y: 50 }, "right"),
        ],
      ),
      new Diagram.NodeLayout(
        "n3",
        box.construct({ x: 20, y: 20 }, { width: 100, height: 100 }),
        [
          new Diagram.HandleLayout({ x: 0, y: 40 }, "left"),
          new Diagram.HandleLayout({ x: 100, y: 50 }, "right"),
        ],
      ),
    ],
    outputs: [
      { x: 0, y: 0 },
      { x: 10, y: -10 },
      { x: 20, y: 0 },
    ],
  };

  const SPECS = [
    TWO_NODES_SAME_DIMS_SAME_HANDLES,
    TWO_NODES_SAME_DIMS_DIFF_HANDLES,
    TWO_NODES_DIFF_DIMS_SAME_HANDLES,
    THREE_NODES_SAME_DIMS_SAME_HANDLES,
    THREE_NODES_SAME_DIMS_DIFF_HANDLES,
  ];

  for (const spec of SPECS)
    it(spec.name, () => {
      const outputs = Diagram.alignNodesAlongDirection(spec.inputs);
      expect(outputs.map((o) => box.topLeft(o.box))).toEqual(spec.outputs);
    });

  describe("align left", () => {
    it("should align all nodes to the leftmost node's left edge", () => {
      const inputs = [
        new Diagram.NodeLayout(
          "n1",
          box.construct({ x: 10, y: 0 }, { width: 100, height: 100 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n2",
          box.construct({ x: 50, y: 50 }, { width: 100, height: 100 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n3",
          box.construct({ x: 0, y: 100 }, { width: 100, height: 100 }),
          [],
        ),
      ];
      const outputs = Diagram.alignNodesToLocation(inputs, "left");
      expect(outputs.map((o) => box.topLeft(o.box))).toEqual([
        { x: 0, y: 0 },
        { x: 0, y: 50 },
        { x: 0, y: 100 },
      ]);
    });

    it("should handle nodes with different widths", () => {
      const inputs = [
        new Diagram.NodeLayout(
          "n1",
          box.construct({ x: 20, y: 0 }, { width: 80, height: 100 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n2",
          box.construct({ x: 10, y: 50 }, { width: 120, height: 100 }),
          [],
        ),
      ];
      const outputs = Diagram.alignNodesToLocation(inputs, "left");
      expect(outputs.map((o) => box.topLeft(o.box))).toEqual([
        { x: 10, y: 0 },
        { x: 10, y: 50 },
      ]);
    });
  });

  describe("align right", () => {
    it("should align all nodes to the rightmost node's right edge", () => {
      const inputs = [
        new Diagram.NodeLayout(
          "n1",
          box.construct({ x: 10, y: 0 }, { width: 100, height: 100 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n2",
          box.construct({ x: 50, y: 50 }, { width: 100, height: 100 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n3",
          box.construct({ x: 0, y: 100 }, { width: 100, height: 100 }),
          [],
        ),
      ];
      const outputs = Diagram.alignNodesToLocation(inputs, "right");
      expect(outputs.map((o) => box.topLeft(o.box))).toEqual([
        { x: 50, y: 0 },
        { x: 50, y: 50 },
        { x: 50, y: 100 },
      ]);
    });

    it("should handle nodes with different widths", () => {
      const inputs = [
        new Diagram.NodeLayout(
          "n1",
          box.construct({ x: 20, y: 0 }, { width: 80, height: 100 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n2",
          box.construct({ x: 10, y: 50 }, { width: 120, height: 100 }),
          [],
        ),
      ];
      const outputs = Diagram.alignNodesToLocation(inputs, "right");
      expect(outputs.map((o) => box.topLeft(o.box))).toEqual([
        { x: 50, y: 0 },
        { x: 10, y: 50 },
      ]);
    });
  });

  describe("align top", () => {
    it("should align all nodes to the topmost node's top edge", () => {
      const inputs = [
        new Diagram.NodeLayout(
          "n1",
          box.construct({ x: 0, y: 10 }, { width: 100, height: 100 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n2",
          box.construct({ x: 50, y: 50 }, { width: 100, height: 100 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n3",
          box.construct({ x: 100, y: 0 }, { width: 100, height: 100 }),
          [],
        ),
      ];
      const outputs = Diagram.alignNodesToLocation(inputs, "top");
      expect(outputs.map((o) => box.topLeft(o.box))).toEqual([
        { x: 0, y: 0 },
        { x: 50, y: 0 },
        { x: 100, y: 0 },
      ]);
    });

    it("should handle nodes with different heights", () => {
      const inputs = [
        new Diagram.NodeLayout(
          "n1",
          box.construct({ x: 0, y: 20 }, { width: 100, height: 80 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n2",
          box.construct({ x: 50, y: 10 }, { width: 100, height: 120 }),
          [],
        ),
      ];
      const outputs = Diagram.alignNodesToLocation(inputs, "top");
      expect(outputs.map((o) => box.topLeft(o.box))).toEqual([
        { x: 0, y: 10 },
        { x: 50, y: 10 },
      ]);
    });
  });

  describe("align bottom", () => {
    it("should align all nodes to the bottommost node's bottom edge", () => {
      const inputs = [
        new Diagram.NodeLayout(
          "n1",
          box.construct({ x: 0, y: 10 }, { width: 100, height: 100 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n2",
          box.construct({ x: 50, y: 50 }, { width: 100, height: 100 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n3",
          box.construct({ x: 100, y: 0 }, { width: 100, height: 100 }),
          [],
        ),
      ];
      const outputs = Diagram.alignNodesToLocation(inputs, "bottom");
      expect(outputs.map((o) => box.topLeft(o.box))).toEqual([
        { x: 0, y: 50 },
        { x: 50, y: 50 },
        { x: 100, y: 50 },
      ]);
    });

    it("should handle nodes with different heights", () => {
      const inputs = [
        new Diagram.NodeLayout(
          "n1",
          box.construct({ x: 0, y: 20 }, { width: 100, height: 80 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n2",
          box.construct({ x: 50, y: 10 }, { width: 100, height: 120 }),
          [],
        ),
      ];
      const outputs = Diagram.alignNodesToLocation(inputs, "bottom");
      expect(outputs.map((o) => box.topLeft(o.box))).toEqual([
        { x: 0, y: 50 },
        { x: 50, y: 10 },
      ]);
    });
  });
});

describe("distribute", () => {
  describe("distribute horizontal", () => {
    it("should distribute three nodes with equal spacing", () => {
      const inputs = [
        new Diagram.NodeLayout(
          "n1",
          box.construct({ x: 0, y: 0 }, { width: 100, height: 100 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n2",
          box.construct({ x: 150, y: 0 }, { width: 100, height: 100 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n3",
          box.construct({ x: 400, y: 0 }, { width: 100, height: 100 }),
          [],
        ),
      ];
      const outputs = Diagram.distributeNodes(inputs, "x");
      // Total space: 400 - 100 = 300 Middle width: 100 Gap size: (300 - 100) / 2 = 100
      expect(outputs.map((o) => box.topLeft(o.box))).toEqual([
        { x: 0, y: 0 }, // First stays at 0
        { x: 200, y: 0 }, // Middle: 100 (first right) + 100 (gap) = 200
        { x: 400, y: 0 }, // Last stays at 400
      ]);
    });

    it("should distribute nodes with different widths", () => {
      const inputs = [
        new Diagram.NodeLayout(
          "n1",
          box.construct({ x: 0, y: 0 }, { width: 50, height: 100 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n2",
          box.construct({ x: 100, y: 0 }, { width: 100, height: 100 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n3",
          box.construct({ x: 300, y: 0 }, { width: 50, height: 100 }),
          [],
        ),
      ];
      const outputs = Diagram.distributeNodes(inputs, "x");
      // Total space: 300 - 50 = 250 Middle width: 100 Gap size: (250 - 100) / 2 = 75
      expect(outputs.map((o) => box.topLeft(o.box))).toEqual([
        { x: 0, y: 0 }, // First stays
        { x: 125, y: 0 }, // 50 (first right) + 75 (gap) = 125
        { x: 300, y: 0 }, // Last stays
      ]);
    });

    it("should handle four nodes", () => {
      const inputs = [
        new Diagram.NodeLayout(
          "n1",
          box.construct({ x: 0, y: 0 }, { width: 100, height: 100 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n2",
          box.construct({ x: 150, y: 0 }, { width: 100, height: 100 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n3",
          box.construct({ x: 250, y: 0 }, { width: 100, height: 100 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n4",
          box.construct({ x: 600, y: 0 }, { width: 100, height: 100 }),
          [],
        ),
      ];
      const outputs = Diagram.distributeNodes(inputs, "x");
      // Total space: 600 - 100 = 500 Middle widths: 100 + 100 = 200 Gap size: (500 -
      // 200) / 3 = 100
      expect(outputs.map((o) => box.topLeft(o.box))).toEqual([
        { x: 0, y: 0 }, // First stays
        { x: 200, y: 0 }, // 100 + 100 = 200
        { x: 400, y: 0 }, // 200 + 100 + 100 = 400
        { x: 600, y: 0 }, // Last stays
      ]);
    });

    it("should preserve y positions", () => {
      const inputs = [
        new Diagram.NodeLayout(
          "n1",
          box.construct({ x: 0, y: 50 }, { width: 100, height: 100 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n2",
          box.construct({ x: 150, y: 100 }, { width: 100, height: 100 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n3",
          box.construct({ x: 400, y: 25 }, { width: 100, height: 100 }),
          [],
        ),
      ];
      const outputs = Diagram.distributeNodes(inputs, "x");
      expect(outputs.map((o) => box.top(o.box))).toEqual([50, 100, 25]);
    });

    it("should distribute evenly even when nodes would overlap", () => {
      // Nodes are bunched together - distribution results in overlapping
      const inputs = [
        new Diagram.NodeLayout(
          "n1",
          box.construct({ x: 0, y: 0 }, { width: 100, height: 100 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n2",
          box.construct({ x: 50, y: 0 }, { width: 100, height: 100 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n3",
          box.construct({ x: 100, y: 0 }, { width: 100, height: 100 }),
          [],
        ),
      ];
      const outputs = Diagram.distributeNodes(inputs, "x");
      // Total space: 100 - 100 = 0 Middle width: 100 Gap: (0 - 100) / 2 = -50 Middle
      // node: 100 (first right) + (-50) = 50
      expect(outputs.map((o) => box.topLeft(o.box))).toEqual([
        { x: 0, y: 0 }, // First stays at 0
        { x: 50, y: 0 }, // 100 (first right) + (-50 gap) = 50
        { x: 100, y: 0 }, // Last stays at 100
      ]);
    });

    it("should maintain original x-sorted order when distributing", () => {
      // Nodes in different positions - sorted by x, then distributed evenly
      const inputs = [
        new Diagram.NodeLayout(
          "n1",
          box.construct({ x: 50, y: 100 }, { width: 100, height: 100 }),
          [],
        ), // Middle horizontally
        new Diagram.NodeLayout(
          "n2",
          box.construct({ x: 0, y: 200 }, { width: 100, height: 100 }),
          [],
        ), // Leftmost
        new Diagram.NodeLayout(
          "n3",
          box.construct({ x: 100, y: 0 }, { width: 100, height: 100 }),
          [],
        ), // Rightmost
      ];
      const outputs = Diagram.distributeNodes(inputs, "x");
      // Sorted by x: n2 (x=0), n1 (x=50), n3 (x=100) Total space: 100 - 100 = 0, Gap:
      // (0 - 100) / 2 = -50 Middle (n1) at: 100 + (-50) = 50
      const n1 = outputs.find((o) => o.key === "n1")!;
      const n2 = outputs.find((o) => o.key === "n2")!;
      const n3 = outputs.find((o) => o.key === "n3")!;

      expect(box.topLeft(n2.box)).toEqual({ x: 0, y: 200 }); // n2: first, stays at x=0
      expect(box.topLeft(n1.box)).toEqual({ x: 50, y: 100 }); // n1: middle, distributed to x=50
      expect(box.topLeft(n3.box)).toEqual({ x: 100, y: 0 }); // n3: last, stays at x=100
    });
  });

  describe("distribute vertical", () => {
    it("should distribute three nodes with equal spacing", () => {
      const inputs = [
        new Diagram.NodeLayout(
          "n1",
          box.construct({ x: 0, y: 0 }, { width: 100, height: 100 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n2",
          box.construct({ x: 0, y: 150 }, { width: 100, height: 100 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n3",
          box.construct({ x: 0, y: 400 }, { width: 100, height: 100 }),
          [],
        ),
      ];
      const outputs = Diagram.distributeNodes(inputs, "y");
      // Total space: 400 - 100 = 300 Middle height: 100 Gap size: (300 - 100) / 2 = 100
      expect(outputs.map((o) => box.topLeft(o.box))).toEqual([
        { x: 0, y: 0 }, // First stays at 0
        { x: 0, y: 200 }, // Middle: 100 (first bottom) + 100 (gap) = 200
        { x: 0, y: 400 }, // Last stays at 400
      ]);
    });

    it("should distribute nodes with different heights", () => {
      const inputs = [
        new Diagram.NodeLayout(
          "n1",
          box.construct({ x: 0, y: 0 }, { width: 100, height: 50 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n2",
          box.construct({ x: 0, y: 100 }, { width: 100, height: 100 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n3",
          box.construct({ x: 0, y: 300 }, { width: 100, height: 50 }),
          [],
        ),
      ];
      const outputs = Diagram.distributeNodes(inputs, "y");
      // Total space: 300 - 50 = 250 Middle height: 100 Gap size: (250 - 100) / 2 = 75
      expect(outputs.map((o) => box.topLeft(o.box))).toEqual([
        { x: 0, y: 0 }, // First stays
        { x: 0, y: 125 }, // 50 (first bottom) + 75 (gap) = 125
        { x: 0, y: 300 }, // Last stays
      ]);
    });

    it("should preserve x positions", () => {
      const inputs = [
        new Diagram.NodeLayout(
          "n1",
          box.construct({ x: 50, y: 0 }, { width: 100, height: 100 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n2",
          box.construct({ x: 100, y: 150 }, { width: 100, height: 100 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n3",
          box.construct({ x: 25, y: 400 }, { width: 100, height: 100 }),
          [],
        ),
      ];
      const outputs = Diagram.distributeNodes(inputs, "y");
      expect(outputs.map((o) => box.left(o.box))).toEqual([50, 100, 25]);
    });

    it("should distribute evenly even when nodes would overlap", () => {
      // Nodes are bunched together - distribution results in overlapping
      const inputs = [
        new Diagram.NodeLayout(
          "n1",
          box.construct({ x: 0, y: 0 }, { width: 100, height: 100 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n2",
          box.construct({ x: 0, y: 50 }, { width: 100, height: 100 }),
          [],
        ),
        new Diagram.NodeLayout(
          "n3",
          box.construct({ x: 0, y: 100 }, { width: 100, height: 100 }),
          [],
        ),
      ];
      const outputs = Diagram.distributeNodes(inputs, "y");
      // Total space: 100 - 100 = 0 Middle height: 100 Gap: (0 - 100) / 2 = -50 Middle
      // node: 100 (first bottom) + (-50) = 50
      expect(outputs.map((o) => box.topLeft(o.box))).toEqual([
        { x: 0, y: 0 }, // First stays at 0
        { x: 0, y: 50 }, // 100 (first bottom) + (-50 gap) = 50
        { x: 0, y: 100 }, // Last stays at 100
      ]);
    });
  });
});

describe("edge cases", () => {
  it("should return empty array for all operations with empty input", () => {
    const layouts: Diagram.NodeLayout[] = [];

    expect(Diagram.alignNodesAlongDirection(layouts)).toEqual([]);
    expect(Diagram.alignNodesToLocation(layouts, "left")).toEqual([]);
    expect(Diagram.distributeNodes(layouts, "x")).toEqual([]);
    expect(Diagram.rotateNodesAroundCenter(layouts, "clockwise")).toEqual([]);
  });

  it("should keep single element in place for alignment operations", () => {
    const layouts = [
      new Diagram.NodeLayout(
        "n1",
        box.construct({ x: 50, y: 50 }, { width: 100, height: 100 }),
        [],
      ),
    ];

    const alignedLeft = Diagram.alignNodesToLocation(layouts, "left");
    expect(box.topLeft(alignedLeft[0].box)).toEqual({ x: 50, y: 50 });

    const alignedRight = Diagram.alignNodesToLocation(layouts, "right");
    expect(box.topLeft(alignedRight[0].box)).toEqual({ x: 50, y: 50 });

    const alignedTop = Diagram.alignNodesToLocation(layouts, "top");
    expect(box.topLeft(alignedTop[0].box)).toEqual({ x: 50, y: 50 });

    const alignedBottom = Diagram.alignNodesToLocation(layouts, "bottom");
    expect(box.topLeft(alignedBottom[0].box)).toEqual({ x: 50, y: 50 });
  });

  it("should keep two elements at start and end for distribution", () => {
    const layouts = [
      new Diagram.NodeLayout(
        "n1",
        box.construct({ x: 0, y: 0 }, { width: 100, height: 100 }),
        [],
      ),
      new Diagram.NodeLayout(
        "n2",
        box.construct({ x: 500, y: 0 }, { width: 100, height: 100 }),
        [],
      ),
    ];

    const distributed = Diagram.distributeNodes(layouts, "x");

    expect(box.left(distributed[0].box)).toBe(0);
    expect(box.left(distributed[1].box)).toBe(500);
  });
});

describe("rotateNodesAroundCenter", () => {
  it("should return empty array for empty input", () => {
    const result = Diagram.rotateNodesAroundCenter([], "clockwise");
    expect(result).toEqual([]);
  });

  it("should rotate a single node around itself (stays in place)", () => {
    const inputs = [
      new Diagram.NodeLayout(
        "n1",
        box.construct({ x: 100, y: 100 }, { width: 50, height: 50 }),
        [],
      ),
    ];
    const outputs = Diagram.rotateNodesAroundCenter(inputs, "clockwise");

    // Single node's center is the group center, so it stays at same position
    expect(box.topLeft(outputs[0].box)).toEqual({ x: 100, y: 100 });
  });

  it("should rotate two nodes 90 degrees clockwise around their center", () => {
    const inputs = [
      new Diagram.NodeLayout(
        "n1",
        box.construct({ x: 0, y: 0 }, { width: 100, height: 100 }),
        [],
      ),
      new Diagram.NodeLayout(
        "n2",
        box.construct({ x: 200, y: 0 }, { width: 100, height: 100 }),
        [],
      ),
    ];
    const outputs = Diagram.rotateNodesAroundCenter(inputs, "clockwise");

    // Group center: x=(0+300)/2=150, y=(0+100)/2=50
    // n1 center (50,50) relative to group center: (-100, 0)
    // After 90° CW: (0, -100) absolute: (150, -50), top-left: (100, -100)
    expect(box.topLeft(outputs[0].box)).toEqual({ x: 100, y: -100 });

    // n2 center (250,50) relative to group center: (100, 0)
    // After 90° CW: (0, 100) absolute: (150, 150), top-left: (100, 100)
    expect(box.topLeft(outputs[1].box)).toEqual({ x: 100, y: 100 });
  });

  it("should rotate two nodes 90 degrees counterclockwise around their center", () => {
    const inputs = [
      new Diagram.NodeLayout(
        "n1",
        box.construct({ x: 0, y: 0 }, { width: 100, height: 100 }),
        [],
      ),
      new Diagram.NodeLayout(
        "n2",
        box.construct({ x: 200, y: 0 }, { width: 100, height: 100 }),
        [],
      ),
    ];
    const outputs = Diagram.rotateNodesAroundCenter(inputs, "counterclockwise");

    // Group center: x=150, y=50 n1 center (50,50) relative to group center: (-100, 0)
    // After 90° CCW: (0, 100) absolute: (150, 150), top-left: (100, 100)
    expect(box.topLeft(outputs[0].box)).toEqual({ x: 100, y: 100 });

    // n2 center (250,50) relative to group center: (100, 0)
    // After 90° CCW: (0, -100) absolute: (150, -50), top-left: (100, -100)
    expect(box.topLeft(outputs[1].box)).toEqual({ x: 100, y: -100 });
  });

  it("should preserve node dimensions after rotation", () => {
    const inputs = [
      new Diagram.NodeLayout(
        "n1",
        box.construct({ x: 0, y: 0 }, { width: 150, height: 80 }),
        [],
      ),
      new Diagram.NodeLayout(
        "n2",
        box.construct({ x: 200, y: 0 }, { width: 100, height: 120 }),
        [],
      ),
    ];
    const outputs = Diagram.rotateNodesAroundCenter(inputs, "clockwise");

    expect(box.dims(outputs[0].box)).toEqual({ width: 150, height: 80 });
    expect(box.dims(outputs[1].box)).toEqual({ width: 100, height: 120 });
  });

  it("should handle three nodes in L-shape", () => {
    const inputs = [
      new Diagram.NodeLayout(
        "n1",
        box.construct({ x: 0, y: 0 }, { width: 100, height: 100 }),
        [],
      ),
      new Diagram.NodeLayout(
        "n2",
        box.construct({ x: 100, y: 0 }, { width: 100, height: 100 }),
        [],
      ),
      new Diagram.NodeLayout(
        "n3",
        box.construct({ x: 0, y: 100 }, { width: 100, height: 100 }),
        [],
      ),
    ];
    const outputs = Diagram.rotateNodesAroundCenter(inputs, "clockwise");

    expect(outputs).toHaveLength(3);
    const positions = outputs.map((r) => box.topLeft(r.box));

    expect(positions[0]).not.toEqual({ x: 0, y: 0 });
    expect(positions[1]).not.toEqual({ x: 100, y: 0 });
    expect(positions[2]).not.toEqual({ x: 0, y: 100 });
  });
});

const createLayout = (
  key: string,
  position: xy.XY,
  dims: { width: number; height: number } = { width: 20, height: 20 },
  handles: Diagram.HandleLayout[] = [],
): Diagram.NodeLayout =>
  new Diagram.NodeLayout(key, box.construct(position, dims), handles);

const topLefts = (layouts: Diagram.NodeLayout[]): Record<string, xy.XY> =>
  Object.fromEntries(layouts.map((l) => [l.key, box.topLeft(l.box)]));

describe("keepStill", () => {
  it("should move every layout so that the anchor returns to where it was", () => {
    const layouts = [
      createLayout("a", { x: 10, y: 0 }),
      createLayout("b", { x: 40, y: 5 }),
    ];
    Diagram.alignNodesToLocation(layouts, "left");
    Diagram.keepStill(layouts, "b", { x: 40, y: 5 });
    expect(topLefts(layouts)).toEqual({ a: { x: 40, y: 0 }, b: { x: 40, y: 5 } });
  });

  it("should leave the layouts in place when no layout has the anchor's key", () => {
    const layouts = [createLayout("a", { x: 10, y: 0 })];
    Diagram.keepStill(layouts, "missing", { x: 0, y: 0 });
    expect(topLefts(layouts)).toEqual({ a: { x: 10, y: 0 } });
  });
});

describe("gapsOf", () => {
  it("should return the gaps between neighbors in position order", () => {
    const layouts = [
      createLayout("c", { x: 100, y: 0 }),
      createLayout("a", { x: 0, y: 0 }),
      createLayout("b", { x: 30, y: 0 }),
    ];
    expect(Diagram.gapsOf(layouts, "x")).toEqual([10, 50]);
  });

  it("should return a gap below zero for layouts that overlap", () => {
    const layouts = [
      createLayout("a", { x: 0, y: 0 }),
      createLayout("b", { x: 0, y: 15 }),
    ];
    expect(Diagram.gapsOf(layouts, "y")).toEqual([-5]);
  });
});

describe("sharedGap", () => {
  it("should return the most common gap when the gaps differ by one grid step", () => {
    const layouts = [
      createLayout("a", { x: 0, y: 0 }),
      createLayout("b", { x: 32, y: 0 }),
      createLayout("c", { x: 64, y: 0 }),
      createLayout("d", { x: 102, y: 0 }),
    ];
    expect(Diagram.sharedGap(layouts, "x")).toBe(12);
  });

  it("should return null when the gaps differ by more than one grid step", () => {
    const layouts = [
      createLayout("a", { x: 0, y: 0 }),
      createLayout("b", { x: 30, y: 0 }),
      createLayout("c", { x: 80, y: 0 }),
    ];
    expect(Diagram.sharedGap(layouts, "x")).toBeNull();
  });

  it("should return null for a single layout", () => {
    expect(Diagram.sharedGap([createLayout("a", { x: 0, y: 0 })], "x")).toBeNull();
  });
});

describe("stackNodes", () => {
  it("should place the layouts with one gap from the first layout", () => {
    const layouts = [
      createLayout("a", { x: 0, y: 0 }),
      createLayout("b", { x: 25, y: 4 }),
      createLayout("c", { x: 90, y: 0 }),
    ];
    Diagram.stackNodes(layouts, "x", 6);
    expect(topLefts(layouts)).toEqual({
      a: { x: 0, y: 0 },
      b: { x: 26, y: 4 },
      c: { x: 52, y: 0 },
    });
  });

  it("should keep the anchor still and place the layouts on both sides of it", () => {
    const layouts = [
      createLayout("a", { x: 0, y: 0 }),
      createLayout("b", { x: 50, y: 0 }),
      createLayout("c", { x: 90, y: 0 }),
    ];
    Diagram.stackNodes(layouts, "x", 10, "b");
    expect(topLefts(layouts)).toEqual({
      a: { x: 20, y: 0 },
      b: { x: 50, y: 0 },
      c: { x: 80, y: 0 },
    });
  });

  it("should place each gap in position order", () => {
    const layouts = [
      createLayout("a", { x: 0, y: 0 }),
      createLayout("b", { x: 0, y: 30 }),
      createLayout("c", { x: 0, y: 60 }),
    ];
    Diagram.stackNodes(layouts, "y", [0, -5]);
    expect(topLefts(layouts)).toEqual({
      a: { x: 0, y: 0 },
      b: { x: 0, y: 20 },
      c: { x: 0, y: 35 },
    });
  });
});

describe("spreadGaps", () => {
  it("should keep the gaps as they are when the drag has not moved", () => {
    expect(Diagram.spreadGaps([4, 10], 7, 0)).toEqual([4, 10]);
  });

  it("should ease each gap to the shared gap over the first steps of the drag", () => {
    const [low, high] = Diagram.spreadGaps([4, 10], 7, 1.5);
    expect(low).toBeCloseTo(7);
    expect(high).toBeCloseTo(10);
  });

  it("should set every gap to the base plus the change after three grid steps", () => {
    expect(Diagram.spreadGaps([0, 40], 20, 18)).toEqual([38, 38]);
  });
});

describe("distributeNodes on a grid", () => {
  it("should land the first handle of each middle layout on the grid", () => {
    const layouts = [
      createLayout("a", { x: 0, y: 0 }),
      createLayout("b", { x: 50, y: 0 }, undefined, [
        new Diagram.HandleLayout({ x: 10, y: 0 }, "left"),
      ]),
      createLayout("c", { x: 101, y: 0 }),
    ];
    Diagram.distributeNodes(layouts, "x", 6);
    expect(topLefts(layouts)).toEqual({
      a: { x: 0, y: 0 },
      b: { x: 50, y: 0 },
      c: { x: 101, y: 0 },
    });
  });

  it("should land the top left corner of a middle layout with no handles", () => {
    const layouts = [
      createLayout("a", { x: 0, y: 0 }),
      createLayout("b", { x: 50, y: 0 }),
      createLayout("c", { x: 101, y: 0 }),
    ];
    Diagram.distributeNodes(layouts, "x", 6);
    expect(topLefts(layouts).b).toEqual({ x: 48, y: 0 });
  });

  it("should keep the gaps within one grid step of each other", () => {
    const layouts = [
      createLayout("a", { x: 0, y: 0 }),
      createLayout("b", { x: 30, y: 0 }, { width: 19, height: 20 }),
      createLayout("c", { x: 80, y: 0 }),
      createLayout("d", { x: 149, y: 0 }),
    ];
    Diagram.distributeNodes(layouts, "x", 6);
    expect(topLefts(layouts).b).toEqual({ x: 48, y: 0 });
    expect(topLefts(layouts).c).toEqual({ x: 96, y: 0 });
    expect(Diagram.gapsOf(layouts, "x")).toEqual([28, 29, 33]);
  });
});

describe("NodeLayout.clone", () => {
  it("should return a copy that moves apart from the layout", () => {
    const layout = createLayout("a", { x: 0, y: 0 }, undefined, [
      new Diagram.HandleLayout({ x: 0, y: 10 }, "left"),
    ]);
    const copy = layout.clone();
    copy.box = box.construct({ x: 50, y: 0 }, box.dims(copy.box));
    expect(layout.handles[0].absolutePosition).toEqual({ x: 0, y: 10 });
    expect(copy.handles[0].absolutePosition).toEqual({ x: 50, y: 10 });
  });
});

describe("straightenLines", () => {
  const createEnd = (
    mover: string,
    position: xy.XY,
    side: Diagram.LineEnd["side"],
    top: number = position.y - 10,
  ): Diagram.LineEnd => ({
    mover,
    position,
    side,
    box: box.construct({ x: position.x - 10, y: top }, { width: 20, height: 20 }),
  });

  it("should move the end with fewer lines across the line", () => {
    const moves = Diagram.straightenLines({
      lines: [
        {
          source: createEnd("a", { x: 10, y: 10 }, "right"),
          target: createEnd("b", { x: 50, y: 13 }, "left"),
        },
      ],
      selected: new Set(),
      fixed: new Set(),
      degree: new Map([
        ["a", 1],
        ["b", 2],
      ]),
    });
    expect(Object.fromEntries(moves)).toEqual({ a: { x: 0, y: 3 } });
  });

  it("should move a selected end to its partner outside the selection", () => {
    const moves = Diagram.straightenLines({
      lines: [
        {
          source: createEnd("a", { x: 10, y: 10 }, "right"),
          target: createEnd("b", { x: 50, y: 13 }, "left"),
        },
      ],
      selected: new Set(["b"]),
      fixed: new Set(),
      degree: new Map([["b", 1]]),
    });
    expect(Object.fromEntries(moves)).toEqual({ b: { x: 0, y: -3 } });
  });

  it("should move the other end of a line with a fixed end", () => {
    const moves = Diagram.straightenLines({
      lines: [
        {
          source: createEnd("a", { x: 10, y: 10 }, "right"),
          target: createEnd("b", { x: 50, y: 13 }, "left"),
        },
      ],
      selected: new Set(["a"]),
      fixed: new Set(["a"]),
      degree: new Map(),
    });
    expect(Object.fromEntries(moves)).toEqual({ b: { x: 0, y: -3 } });
  });

  it("should move nothing between two fixed ends", () => {
    const moves = Diagram.straightenLines({
      lines: [
        {
          source: createEnd("a", { x: 10, y: 10 }, "right"),
          target: createEnd("b", { x: 50, y: 13 }, "left"),
        },
      ],
      selected: new Set(["a", "b"]),
      fixed: new Set(["a", "b"]),
      degree: new Map(),
    });
    expect(moves.size).toBe(0);
  });

  it("should skip a line whose offset is wider than the smaller symbol", () => {
    const tall = createEnd("tall", { x: 200, y: 300 }, "left");
    tall.box = box.construct({ x: 200, y: 0 }, { width: 20, height: 310 });
    const moves = Diagram.straightenLines({
      lines: [{ source: createEnd("a", { x: 10, y: 10 }, "right"), target: tall }],
      selected: new Set(),
      fixed: new Set(),
      degree: new Map(),
    });
    expect(moves.size).toBe(0);
  });

  it("should skip a line whose symbols do not overlap across it", () => {
    const moves = Diagram.straightenLines({
      lines: [
        {
          source: createEnd("a", { x: 10, y: 10 }, "right"),
          target: createEnd("b", { x: 50, y: 40 }, "left"),
        },
      ],
      selected: new Set(),
      fixed: new Set(),
      degree: new Map(),
    });
    expect(moves.size).toBe(0);
  });

  it("should straighten each line of a run from where earlier moves put its ends", () => {
    const moves = Diagram.straightenLines({
      lines: [
        {
          source: createEnd("a", { x: 10, y: 10 }, "right"),
          target: createEnd("b", { x: 50, y: 13 }, "left"),
        },
        {
          source: createEnd("b", { x: 70, y: 13 }, "right"),
          target: createEnd("c", { x: 110, y: 16 }, "left"),
        },
        {
          source: createEnd("c", { x: 130, y: 16 }, "right"),
          target: createEnd("d", { x: 170, y: 19 }, "left"),
        },
      ],
      selected: new Set(),
      fixed: new Set(),
      degree: new Map([
        ["a", 1],
        ["b", 2],
        ["c", 2],
        ["d", 1],
      ]),
    });
    expect(Object.fromEntries(moves)).toEqual({
      a: { x: 0, y: 3 },
      c: { x: 0, y: -3 },
      d: { x: 0, y: -6 },
    });
  });

  it("should line up two small symbols over two grid steps, and no further", () => {
    const small = (mover: string, position: xy.XY, side: Diagram.LineEnd["side"]) => ({
      ...createEnd(mover, position, side),
      box: box.construct(position, { width: 8, height: 8 }),
    });
    const move = (y: number) =>
      Object.fromEntries(
        Diagram.straightenLines({
          lines: [
            {
              source: small("a", { x: 0, y: 0 }, "right"),
              target: small("b", { x: 50, y }, "left"),
            },
          ],
          selected: new Set(["b"]),
          fixed: new Set(),
          degree: new Map(),
        }),
      );
    expect(move(12)).toEqual({ b: { x: 0, y: -12 } });
    expect(move(13)).toEqual({});
  });

  it("should straighten the line with the smallest offset first", () => {
    const moves = Diagram.straightenLines({
      lines: [
        {
          source: createEnd("b", { x: 70, y: 10 }, "right"),
          target: createEnd("c", { x: 110, y: 15 }, "left"),
        },
        {
          source: createEnd("a", { x: 10, y: 13 }, "right"),
          target: createEnd("b", { x: 50, y: 10 }, "left"),
        },
      ],
      selected: new Set(["b"]),
      fixed: new Set(["a", "c"]),
      degree: new Map(),
    });
    expect(Object.fromEntries(moves)).toEqual({ b: { x: 0, y: 3 } });
  });

  it("should move movers that a straight line joins as one", () => {
    const moves = Diagram.straightenLines({
      lines: [
        {
          source: createEnd("a", { x: 10, y: 10 }, "right"),
          target: createEnd("b", { x: 50, y: 13 }, "left"),
        },
      ],
      others: [
        {
          source: createEnd("z", { x: -40, y: 10 }, "right"),
          target: createEnd("a", { x: -10, y: 10 }, "left"),
        },
        {
          source: createEnd("b", { x: 70, y: 13 }, "right"),
          target: createEnd("c", { x: 110, y: 13 }, "left"),
        },
        {
          source: createEnd("c", { x: 130, y: 13 }, "right"),
          target: createEnd("d", { x: 170, y: 13 }, "left"),
        },
      ],
      selected: new Set(),
      fixed: new Set(),
      degree: new Map(),
    });
    expect(Object.fromEntries(moves)).toEqual({
      a: { x: 0, y: 3 },
      z: { x: 0, y: 3 },
    });
  });

  it("should not carry movers outside the selection over a wide offset", () => {
    const wide = (mover: string, position: xy.XY, side: Diagram.LineEnd["side"]) => {
      const end = createEnd(mover, position, side);
      return { ...end, box: box.construct(position, { width: 40, height: 40 }) };
    };
    const lines = [
      {
        source: wide("a", { x: 0, y: 0 }, "right"),
        target: wide("b", { x: 100, y: 30 }, "left"),
      },
    ];
    const others = [
      {
        source: wide("b", { x: 140, y: 30 }, "right"),
        target: wide("c", { x: 200, y: 30 }, "left"),
      },
      {
        source: wide("z", { x: -100, y: 0 }, "right"),
        target: wide("a", { x: -40, y: 0 }, "left"),
      },
    ];
    const params = { lines, others, fixed: new Set<string>(), degree: new Map() };
    expect(Diagram.straightenLines({ ...params, selected: new Set() }).size).toBe(0);
    expect(
      Object.fromEntries(
        Diagram.straightenLines({ ...params, selected: new Set(["b", "c"]) }),
      ),
    ).toEqual({ b: { x: 0, y: -30 }, c: { x: 0, y: -30 } });
  });

  it("should move a selected group far only toward a mover outside the selection", () => {
    const wide = (mover: string, y: number, side: Diagram.LineEnd["side"]) => ({
      mover,
      position: { x: side === "right" ? 0 : 100, y },
      side,
      box: box.construct({ x: 0, y }, { width: 40, height: 40 }),
      grouped: true,
    });
    const move = (selected: string[]) =>
      Object.fromEntries(
        Diagram.straightenLines({
          lines: [{ source: wide("a", 0, "right"), target: wide("b", 30, "left") }],
          selected: new Set(selected),
          fixed: new Set(),
          degree: new Map(),
        }),
      );
    expect(move(["b"])).toEqual({ b: { x: 0, y: -30 } });
    expect(move(["a", "b"])).toEqual({});
    expect(move([])).toEqual({});
  });

  it("should not move a symbol outside the selection far toward a selected one", () => {
    const wide = (mover: string, y: number, side: Diagram.LineEnd["side"]) => ({
      ...createEnd(mover, { x: side === "right" ? 0 : 100, y }, side),
      box: box.construct({ x: 0, y }, { width: 40, height: 40 }),
    });
    const moves = Diagram.straightenLines({
      lines: [{ source: wide("a", 0, "right"), target: wide("b", 30, "left") }],
      selected: new Set(["a"]),
      fixed: new Set(["a"]),
      degree: new Map(),
    });
    expect(moves.size).toBe(0);
  });

  it("should straighten the lines of one mover in both directions", () => {
    const moves = Diagram.straightenLines({
      lines: [
        {
          source: createEnd("a", { x: 10, y: 10 }, "right"),
          target: createEnd("b", { x: 50, y: 13 }, "left"),
        },
        {
          source: createEnd("b", { x: 60, y: 23 }, "bottom"),
          target: createEnd("c", { x: 64, y: 80 }, "top"),
        },
      ],
      selected: new Set(["b"]),
      fixed: new Set(["a", "c"]),
      degree: new Map(),
    });
    expect(Object.fromEntries(moves)).toEqual({ b: { x: 4, y: -3 } });
  });

  it("should never bend a line it already straightened", () => {
    const moves = Diagram.straightenLines({
      lines: [
        {
          source: createEnd("a", { x: 10, y: 10 }, "right"),
          target: createEnd("b", { x: 50, y: 13 }, "left"),
        },
        {
          source: createEnd("a", { x: 10, y: 30 }, "right"),
          target: createEnd("b", { x: 50, y: 36 }, "left"),
        },
      ],
      selected: new Set(),
      fixed: new Set(),
      degree: new Map([
        ["a", 2],
        ["b", 2],
      ]),
    });
    expect(Object.fromEntries(moves)).toEqual({ b: { x: 0, y: -3 } });
  });

  it("should keep two symbols that sit on each other in line", () => {
    const moves = Diagram.straightenLines({
      lines: [
        {
          source: createEnd("a", { x: 10, y: 10 }, "right"),
          target: createEnd("b", { x: 50, y: 13 }, "left"),
        },
      ],
      others: [
        {
          source: createEnd("b", { x: 70, y: 13 }, "right"),
          target: createEnd("c", { x: 60, y: 13 }, "left"),
        },
      ],
      selected: new Set(["b"]),
      fixed: new Set(),
      degree: new Map(),
    });
    expect(Object.fromEntries(moves)).toEqual({ a: { x: 0, y: 3 } });
  });

  it("should skip a line whose handles do not face each other", () => {
    const moves = Diagram.straightenLines({
      lines: [
        {
          source: createEnd("a", { x: 10, y: 10 }, "left"),
          target: createEnd("b", { x: 50, y: 13 }, "right"),
        },
      ],
      selected: new Set(),
      fixed: new Set(),
      degree: new Map(),
    });
    expect(moves.size).toBe(0);
  });
});

describe("flipNodesAcrossCenter", () => {
  const createLayouts = (): Diagram.NodeLayout[] => [
    new Diagram.NodeLayout(
      "n1",
      box.construct({ x: 0, y: 0 }, { width: 100, height: 40 }),
      [],
    ),
    new Diagram.NodeLayout(
      "n2",
      box.construct({ x: 300, y: 100 }, { width: 50, height: 60 }),
      [],
    ),
  ];

  it("should return an empty array for empty input", () => {
    expect(Diagram.flipNodesAcrossCenter([], "x")).toEqual([]);
  });

  it("should trade the left and right ends across a horizontal flip", () => {
    const outputs = Diagram.flipNodesAcrossCenter(createLayouts(), "x");
    expect(box.topLeft(outputs[0].box)).toEqual({ x: 250, y: 0 });
    expect(box.topLeft(outputs[1].box)).toEqual({ x: 0, y: 100 });
  });

  it("should trade the top and bottom ends across a vertical flip", () => {
    const outputs = Diagram.flipNodesAcrossCenter(createLayouts(), "y");
    expect(box.topLeft(outputs[0].box)).toEqual({ x: 0, y: 120 });
    expect(box.topLeft(outputs[1].box)).toEqual({ x: 300, y: 0 });
  });

  it("should keep the sizes and the bounds of the layouts", () => {
    const before = box.bound(createLayouts().map((l) => l.box));
    const outputs = Diagram.flipNodesAcrossCenter(createLayouts(), "x");
    expect(box.dims(outputs[0].box)).toEqual({ width: 100, height: 40 });
    expect(box.bound(outputs.map((l) => l.box))).toEqual(before);
  });
});
