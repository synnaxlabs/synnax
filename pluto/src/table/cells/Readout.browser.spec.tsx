// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/table/Table.css";

import { table } from "@synnaxlabs/client";
import { renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import { box, color, xy } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";
import type { z } from "zod";

import { aether } from "@/aether/aether";
import { Cell } from "@/table/cells";
import { createSynnaxWrapper } from "@/testutil";
import { bandStrip } from "@/vis/bandStrip/aether";
import { canvasTest } from "@/vis/render/testutil";
import { value } from "@/vis/value/aether";

// Stands in for the strip worker component, so the spec reads where the fill draws.
class CapturingBandStrip extends aether.Leaf<typeof bandStrip.stateZ> {
  static readonly TYPE = bandStrip.BandStrip.TYPE;
  static readonly states: Array<z.infer<typeof bandStrip.stateZ>> = [];
  override schema = bandStrip.stateZ;

  override afterUpdate(): void {
    CapturingBandStrip.states.push(this.state);
  }
}

const REDLINE: color.Scale = {
  bands: [
    {
      key: "high",
      threshold: 5,
      color: color.construct("#ff0000"),
      flashing: false,
      normal: false,
    },
  ],
  smooth: false,
};

describe("Cell.Readout redline", () => {
  const renderBar = async (width: number, selected: boolean) => {
    CapturingBandStrip.states.length = 0;
    const Wrapper = createSynnaxWrapper({
      client: null,
      additionalRegistry: {
        ...value.REGISTRY,
        [CapturingBandStrip.TYPE]: CapturingBandStrip,
      },
      telemFactories: [],
      renderContext: canvasTest.record(),
    });
    const { container } = await renderThemed(
      <Wrapper>
        <table className="pluto-table">
          <tbody>
            <tr className="pluto-table__row">
              <Cell.Readout
                {...table.readoutCellConfigZ.parse({
                  variant: "readout",
                  redline: REDLINE,
                })}
                cellKey="c1"
                box={box.construct(xy.ZERO, width, 36)}
                selected={selected}
                editable={false}
                onSelect={vi.fn()}
                onChange={vi.fn()}
              />
            </tr>
          </tbody>
        </table>
      </Wrapper>,
    );
    const cell = container.querySelector("td");
    const bar = container.querySelector(".pluto-table__bar");
    if (cell == null || bar == null) throw new Error("expected a cell with a bar");
    await expect.poll(() => CapturingBandStrip.states.length).toBeGreaterThan(0);
    return {
      page: box.translate(box.construct(bar), xy.scale(box.topLeft(cell), -1)),
      canvas: CapturingBandStrip.states.at(-1)?.box,
      bar,
    };
  };

  it.each([
    [200, false],
    [200, true],
    [32, false],
    [32, true],
  ])(
    "should draw the fill over the zones in a cell %d px wide, selected %s",
    async (width, selected) => {
      const { page, canvas } = await renderBar(width, selected);
      expect(page).toEqual(canvas);
      expect(box.width(page)).toBeGreaterThan(0);
      expect(box.bottom(page)).toBeLessThan(36);
    },
  );

  it("should show a gray track under the zones", async () => {
    const { bar } = await renderBar(200, false);
    expect(getComputedStyle(bar).backgroundColor).toBe(
      resolve("var(--pluto-gray-l3)", "background-color"),
    );
  });
});
