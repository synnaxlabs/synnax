// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { test } from "vitest";

import { box } from "@/spatial/box";

test("box read benchmarks", async ({ bench }) => {
  const a = box.construct(10, 20, 120, 24);
  const b = box.construct(60, 30, 120, 24);
  const rect = { left: 10, top: 20, right: 130, bottom: 44 };
  const boxes = Array.from({ length: 100 }, (_, i) =>
    box.construct((i % 10) * 120, Math.floor(i / 10) * 24, 120, 24),
  );

  await bench.compare(
    bench("sides of a box", () => {
      box.left(a);
      box.top(a);
      box.right(a);
      box.bottom(a);
    }),

    bench("sides of a DOM rect", () => {
      box.left(rect);
      box.top(rect);
      box.right(rect);
      box.bottom(rect);
    }),

    bench("size and corner of a box", () => {
      box.width(a);
      box.height(a);
      box.topLeft(a);
    }),

    bench("intersection and area of two boxes", () => {
      box.areaIsZero(box.intersection(a, b));
    }),

    bench("bound of 100 boxes", () => {
      box.bound(boxes);
    }),
  );
});
