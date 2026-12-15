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
import * as z from "zod";

import { aether } from "@/aether/aether";
import { aetherTest } from "@/aether/testutil";
import { canvas } from "@/vis/canvas/aether";
import { render } from "@/vis/render";

const readerStateZ = z.object({});

/** Keeps the pointer context it reads, so a spec can check what the leaf wrote. */
class Reader extends aether.Leaf<typeof readerStateZ> {
  static readonly TYPE = "test.PointerReader";
  override schema = readerStateZ;
  pointer: render.PointerContext | null = null;

  override afterUpdate(ctx: aether.Context): void {
    this.pointer = render.PointerContext.use(ctx);
  }
}

const CANVAS_PATH = [aetherTest.ROOT_KEY, "canvas"];

describe("Canvas", () => {
  it("should publish the pointer to a canvas built again with bootstrapped set", () => {
    const driver = aetherTest.createDriver({
      ...canvas.REGISTRY,
      [Reader.TYPE]: Reader,
    });
    // A store that attaches again sends each component its last state, so the canvas
    // gets no bootstrap.
    driver.update(CANVAS_PATH, canvas.Canvas.TYPE, {
      bootstrapped: true,
      dpr: 1,
      region: box.ZERO,
      os: "macOS",
    });
    driver.update([...CANVAS_PATH, "reader"], Reader.TYPE, {});
    const state = { position: { x: 1, y: 2 }, target: ["plot"] };
    driver.update([...CANVAS_PATH, "pointer"], canvas.Pointer.TYPE, state);
    const reader = driver.find<Reader>([...CANVAS_PATH, "reader"]);
    expect(reader.pointer?.value).toEqual(state);
  });
});
