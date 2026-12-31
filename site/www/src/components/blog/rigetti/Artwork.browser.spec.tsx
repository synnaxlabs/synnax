// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { AstroStyle } from "@synnaxlabs/site-common/testutil/AstroStyle";
import { contrast } from "@synnaxlabs/site-common/testutil/contrast";
import { describe, expect, it } from "vitest";
import { render } from "vitest-browser-react";

import source from "@/components/blog/rigetti/Artwork.astro?raw";

describe("Artwork", () => {
  it("should keep the caption readable", async () => {
    const { container } = await render(
      <div className="partnership-art">
        <AstroStyle source={source} />
        <div className="instrument-caption">Dilution refrigerator</div>
      </div>,
    );
    const { backgroundColor } = getComputedStyle(
      container.querySelector(".partnership-art")!,
    );
    const { color } = getComputedStyle(container.querySelector(".instrument-caption")!);
    expect(contrast(color, backgroundColor)).toBeGreaterThanOrEqual(4.5);
  });

  it("should keep the active cycle readable on both ends of its tint", async () => {
    const { container } = await render(
      <>
        <AstroStyle source={source} />
        <span className="cycle-active">Running</span>
      </>,
    );
    const { color, backgroundImage } = getComputedStyle(
      container.querySelector(".cycle-active")!,
    );
    const stops = backgroundImage.match(/(color|rgb)\([^)]*\)/g);
    expect(stops).toHaveLength(2);
    stops!.forEach((stop) => {
      expect(contrast(color, stop)).toBeGreaterThanOrEqual(4.5);
    });
  });
});
