// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, color, schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { border, color as xcolor, uuid } from "@synnaxlabs/x";
import {
  act,
  render,
  type RenderResult as RTLRenderResult,
  waitFor,
} from "@testing-library/react";
import { ReactFlowProvider } from "@xyflow/react";
import type { ReactElement } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { Aether } from "@/aether";
import { aether } from "@/aether/aether";
import { Border } from "@/schematic/node/common/border";
import { Tank } from "@/schematic/node/vessels/tank";
import { createAsyncSynnaxWrapper } from "@/testutil";

const state = z.object({ cornerRadii: z.unknown(), showSurface: z.unknown() }).loose();

const updated = vi.fn();
const surfaced = vi.fn();

interface RenderResult extends Omit<RTLRenderResult, "rerender"> {
  rerender: (channel: channel.Key) => void;
}

// Stands in for the scale worker component that draws the tank's fill.
class StubScale extends aether.Leaf<typeof state> {
  static readonly TYPE = "scale";
  override schema = state;

  override afterUpdate(): void {
    updated(this.state.cornerRadii);
    surfaced(this.state.showSurface);
  }
}

const renderTank = async (
  channel: channel.Key,
  borderRadius?: schematic.TankNodeConfig["borderRadius"],
): Promise<RenderResult> => {
  const [workerSide, mainSide] = aether.createMockPair();
  aether.render({ worker: workerSide, registry: { [StubScale.TYPE]: StubScale } });
  const ui = (channel: channel.Key): ReactElement => (
    <Aether.Provider worker={mainSide} strictWriters>
      <ReactFlowProvider>
        <Haul.Provider>
          <div data-id="t1">
            <Tank.spec.Node
              nodeKey="t1"
              selected={false}
              onConfigChange={vi.fn()}
              config={schematic.tankNodeConfigZ.parse({
                variant: "tank",
                channel,
                borderRadius,
              })}
            />
          </div>
        </Haul.Provider>
      </ReactFlowProvider>
    </Aether.Provider>
  );
  let result!: RTLRenderResult;
  await act(async () => {
    result = render(ui(channel));
  });
  return { ...result, rerender: (next) => result.rerender(ui(next)) };
};

describe("Tank.Symbol", () => {
  beforeEach(() => {
    updated.mockClear();
    surfaced.mockClear();
  });

  it("should draw no fill when the tank reads no channel", async () => {
    await renderTank(0);
    expect(updated).not.toHaveBeenCalled();
  });

  it("should draw the fill when the tank reads a channel", async () => {
    await renderTank(7);
    await waitFor(() => expect(updated).toHaveBeenCalled());
  });

  it("should draw the surface of the level", async () => {
    await renderTank(7);
    await waitFor(() => expect(surfaced).toHaveBeenLastCalledWith(true));
  });

  it("should draw the fill once a channel is set", async () => {
    const { rerender } = await renderTank(0);
    expect(updated).not.toHaveBeenCalled();
    rerender(7);
    await waitFor(() => expect(updated).toHaveBeenCalled());
  });

  it("should clip the fill to the default radius when the radius is absent", async () => {
    await renderTank(7, Border.DEFAULT_RADIUS);
    await waitFor(() => expect(updated).toHaveBeenCalled());
    const withDefault = updated.mock.lastCall?.[0];
    updated.mockClear();
    await renderTank(7);
    await waitFor(() => expect(updated).toHaveBeenCalled());
    expect(withDefault).toBeDefined();
    expect(updated.mock.lastCall?.[0]).toEqual(withDefault);
  });

  it("should clip the fill to the wall's corners, scaled down where they overlap", async () => {
    // On the default 125 by 200 px tank, 80% by 40% corners scale to 50% by 25%, and
    // the clip follows the middle of the 2 px wall.
    const { container } = await renderTank(7, border.constructRadius({ x: 80, y: 40 }));
    await waitFor(() => expect(updated).toHaveBeenCalled());
    const corner = { x: 61.5, y: 49 };
    expect(updated.mock.lastCall?.[0]).toEqual({
      topLeft: corner,
      topRight: corner,
      bottomLeft: corner,
      bottomRight: corner,
    });
    // The wall's outer and inner edges sit half the stroke either side of the clip.
    const wall = container.querySelector(".pluto-tank__wall path")?.getAttribute("d");
    expect(wall).toContain("A62.5,50 ");
    expect(wall).toContain("A60.5,48 ");
  });
});

describe("Tank.Symbol named colors", () => {
  const renderNamed = async (
    config: Partial<schematic.TankNodeConfig>,
  ): Promise<HTMLElement> => {
    const client = createTestClient();
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { container } = render(
      <ReactFlowProvider>
        <Haul.Provider>
          <div data-id="t1">
            <Tank.spec.Node
              nodeKey="t1"
              selected={false}
              onConfigChange={vi.fn()}
              config={schematic.tankNodeConfigZ.parse({ variant: "tank", ...config })}
            />
          </div>
        </Haul.Provider>
      </ReactFlowProvider>,
      { wrapper },
    );
    const tank = container.querySelector<HTMLElement>(".pluto-tank");
    if (tank == null) throw new Error("expected a tank element");
    return tank;
  };
  const stroke = (tank: HTMLElement): string =>
    tank.style.getPropertyValue("--pluto-symbol-color");

  it("should paint and repaint its named stroke and fill", async () => {
    const client = createTestClient();
    const [s, f] = await client.colors.create([
      { name: `stroke-${uuid.create()}`, light: "#123456" },
      { name: `fill-${uuid.create()}`, light: "#654321" },
    ]);
    const tank = await renderNamed({
      strokeColor: { type: "named", key: s.key },
      fillColor: { type: "named", key: f.key },
    });
    await waitFor(() => expect(stroke(tank)).toBe("18, 52, 86, 1"));
    expect(tank.style.backgroundColor).toBe("rgb(101, 67, 33)");
    await client.colors.dispatch(
      s.key,
      color.set({ path: ["light"], value: xcolor.construct("#abcdef") }),
    );
    await client.colors.dispatch(
      f.key,
      color.set({ path: ["light"], value: xcolor.construct("#fedcba") }),
    );
    await waitFor(() => expect(stroke(tank)).toBe("171, 205, 239, 1"));
    await waitFor(() => expect(tank.style.backgroundColor).toBe("rgb(254, 220, 186)"));
  });

  it("should paint no fill for a named color the Core does not hold", async () => {
    const client = createTestClient();
    const s = await client.colors.create({
      name: `stroke-${uuid.create()}`,
      light: "#123456",
    });
    const tank = await renderNamed({
      strokeColor: { type: "named", key: s.key },
      fillColor: { type: "named", key: uuid.create() },
    });
    // The stroke resolving shows that the color library has loaded.
    await waitFor(() => expect(stroke(tank)).toBe("18, 52, 86, 1"));
    expect(tank.style.backgroundColor).toBe("");
  });
});
