// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, color, DataType, schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { theme } from "@synnaxlabs/lyra/theme";
import { border, color as xcolor, id, uuid } from "@synnaxlabs/x";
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
import { Flow } from "@/schematic/flow";
import { Border } from "@/schematic/node/common/border";
import { Tank } from "@/schematic/node/vessels/tank";
import { telem } from "@/telem/aether";
import { createAsyncSynnaxWrapper, createSynnaxWrapper } from "@/testutil";

const state = z.object({ outline: z.unknown(), showSurface: z.unknown() }).loose();

const updated = vi.fn();
const surfaced = vi.fn();
const colored = vi.fn();
const sourced = vi.fn();

interface RenderResult extends Omit<RTLRenderResult, "rerender"> {
  rerender: (channel: channel.Key) => void;
}

// Stands in for the scale worker component that draws the tank's fill.
class StubScale extends aether.Leaf<typeof state> {
  static readonly TYPE = "scale";
  override schema = state;

  override afterUpdate(): void {
    updated(this.state.outline);
    surfaced(this.state.showSurface);
    const { color, surfaceColor, backgroundColor } = this.state;
    colored({ color, surfaceColor, backgroundColor });
    sourced(this.state.telem);
  }
}

const renderTank = async (
  channel: channel.Key,
  borderRadius?: schematic.TankNodeConfig["borderRadius"],
  outline: Pick<
    Partial<schematic.TankNodeConfig>,
    "shape" | "heads" | "dimensions" | "fillColor" | "levelColor" | "rollingAverage"
  > = {},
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
              name=""
              onNameChange={vi.fn()}
              onConfigChange={vi.fn()}
              config={schematic.tankNodeConfigZ.parse({
                variant: "tank",
                channel,
                borderRadius,
                ...outline,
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
    colored.mockClear();
    sourced.mockClear();
  });

  it("should fill an Auto level and the empty part in the color of the wall", async () => {
    await renderTank(7);
    // The default theme is light, and the stroke is not set.
    const t = theme.themeZ.parse(theme.SYNNAX_LIGHT);
    const wall = theme.symbolColor(t);
    await waitFor(() =>
      expect(colored).toHaveBeenLastCalledWith({
        color: xcolor.over(wall, t.colors.gray.l0, Flow.TINT.level),
        surfaceColor: xcolor.setOpacity(wall, 1),
        backgroundColor: xcolor.over(wall, t.colors.gray.l0, Flow.TINT.rest),
      }),
    );
  });

  it("should paint a picked fill on the canvas under a live level, as picked", async () => {
    const fill = xcolor.construct("#336699");
    const level = xcolor.construct("#ff0000");
    const { container } = await renderTank(7, undefined, {
      fillColor: { type: "fixed", value: fill },
      levelColor: { type: "fixed", value: level },
    });
    await waitFor(() =>
      expect(colored).toHaveBeenLastCalledWith({
        color: level,
        surfaceColor: undefined,
        backgroundColor: fill,
      }),
    );
    expect(container.querySelector(".pluto-tank__body")).toBeNull();
  });

  it("should read its channel at the average that it stores", async () => {
    await renderTank(7, undefined, { rollingAverage: 3 });
    const source = telem.streamChannelValue({
      channel: 7,
      rollingAverage: 3,
      units: "",
    });
    await waitFor(() => expect(sourced).toHaveBeenLastCalledWith(source));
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
    // the clip follows the middle of the 1.5 px wall, from the box the level fills.
    const { container } = await renderTank(7, border.constructRadius({ x: 80, y: 40 }));
    await waitFor(() => expect(updated).toHaveBeenCalled());
    expect(updated.mock.lastCall?.[0]).toBe(
      "M61.75,0H61.75A61.75,49.25 0 0 1 123.5,49.25V149.25A61.75,49.25 0 0 1 61.75,198.5H61.75" +
        "A61.75,49.25 0 0 1 0,149.25V49.25A61.75,49.25 0 0 1 61.75,0Z",
    );
    // The wall's outer and inner edges sit half the stroke either side of the clip.
    const wall = container.querySelector(".pluto-tank__ring")?.getAttribute("d");
    expect(wall).toContain("A62.5,50 ");
    expect(wall).toContain("A61,48.5 ");
  });

  it.each([
    [
      "a sphere's ellipse",
      { shape: "sphere" },
      "M61.75,0H61.75A61.75,99.25 0 0 1 123.5,99.25V99.25A61.75,99.25 0 0 1 61.75,198.5H61.75" +
        "A61.75,99.25 0 0 1 0,99.25V99.25A61.75,99.25 0 0 1 61.75,0Z",
    ],
    [
      "the cone of a cone head",
      { heads: "cone" },
      "M61.75,0H61.75A61.75,30.5 0 0 1 123.5,30.5V142.69L67.44,198.5H56.06" +
        "L0,142.69V30.5A61.75,30.5 0 0 1 61.75,0Z",
    ],
    [
      "the heads at the ends of a tank that lies down",
      { shape: "horizontal", heads: "round", dimensions: { width: 200, height: 125 } },
      "M61.75,0H136.75A61.75,61.75 0 0 1 198.5,61.75V61.75A61.75,61.75 0 0 1 136.75,123.5H61.75" +
        "A61.75,61.75 0 0 1 0,61.75V61.75A61.75,61.75 0 0 1 61.75,0Z",
    ],
  ] as const)("should clip the fill to %s", async (_, outline, d) => {
    await renderTank(7, undefined, outline);
    await waitFor(() => expect(updated).toHaveBeenCalled());
    expect(updated.mock.lastCall?.[0]).toBe(d);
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
              name=""
              onNameChange={vi.fn()}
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
  const fill = (tank: HTMLElement): string | null | undefined =>
    tank.querySelector(".pluto-tank__body")?.getAttribute("fill");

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
    expect(fill(tank)).toBe("#654321");
    await client.colors.dispatch(
      s.key,
      color.set({ path: ["light"], value: xcolor.construct("#abcdef") }),
    );
    await client.colors.dispatch(
      f.key,
      color.set({ path: ["light"], value: xcolor.construct("#fedcba") }),
    );
    await waitFor(() => expect(stroke(tank)).toBe("171, 205, 239, 1"));
    await waitFor(() => expect(fill(tank)).toBe("#fedcba"));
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
    expect(fill(tank)).toBeUndefined();
  });
});

describe("Tank units", () => {
  const client = createTestClient();

  it.each([
    ["the unit that it names", "bar", "bar"],
    ["the unit of its channel when it names none", "", "psi"],
  ])("should draw its level in %s", async (_, units, shown) => {
    const { key: channel } = await client.channels.create({
      name: `tank_${id.create()}`,
      dataType: DataType.FLOAT64,
      virtual: true,
      unit: "psi",
    });
    const drawn = vi.fn();
    class UnitProbe extends aether.Leaf<typeof state> {
      static readonly TYPE = StubScale.TYPE;
      override schema = state;

      override afterUpdate(): void {
        const { bounds, telem, units } = this.state;
        drawn({ bounds, telem, units });
      }
    }
    const wrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: { [UnitProbe.TYPE]: UnitProbe },
    });
    render(
      <ReactFlowProvider>
        <Haul.Provider>
          <div data-id="t1">
            <Tank.spec.Node
              nodeKey="t1"
              selected={false}
              name=""
              onNameChange={vi.fn()}
              onConfigChange={vi.fn()}
              config={schematic.tankNodeConfigZ.parse({
                variant: "tank",
                channel,
                units,
                bounds: { lower: 0, upper: 5 },
              })}
            />
          </div>
        </Haul.Provider>
      </ReactFlowProvider>,
      { wrapper },
    );
    await waitFor(() =>
      expect(drawn).toHaveBeenLastCalledWith({
        bounds: { lower: 0, upper: 5 },
        telem: telem.streamChannelValue({ channel, rollingAverage: 1, units }),
        units: shown,
      }),
    );
  });
});

describe("Tank.Preview", () => {
  const SynnaxWrapper = createSynnaxWrapper({ client: null });

  /** tints returns the opacity of each medium tint that the preview draws. */
  const tints = (
    fillColor?: schematic.TankNodeConfig["fillColor"],
  ): Array<string | null> => {
    const { container } = render(
      <SynnaxWrapper>
        <Tank.spec.Preview
          {...schematic.tankNodeConfigZ.parse({ variant: "tank", fillColor })}
        />
      </SynnaxWrapper>,
    );
    return Array.from(
      container.querySelectorAll('path[fill="var(--pluto-symbol-display)"]'),
      (p) => p.getAttribute("fill-opacity"),
    );
  };

  it("should tint a tank with no fill color as the tank on the schematic", () => {
    expect(tints()).toEqual([String(Flow.TINT.rest)]);
  });

  it("should draw a picked fill with no tint", () => {
    const fill = xcolor.construct("#336699");
    expect(tints({ type: "fixed", value: fill })).toEqual([]);
  });
});
