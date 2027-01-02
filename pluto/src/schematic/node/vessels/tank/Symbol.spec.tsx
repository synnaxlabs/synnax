// Copyright 2027 Synnax Labs, Inc.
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
import { border, box, color as xcolor, id, uuid } from "@synnaxlabs/x";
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
import { Keepout } from "@/schematic/keepout";
import type { Node } from "@/schematic/node";
import { Border } from "@/schematic/node/common/border";
import { Accessories } from "@/schematic/node/vessels/accessories";
import { Tank } from "@/schematic/node/vessels/tank";
import { telem } from "@/telem/aether";
import { createAsyncSynnaxWrapper, createSynnaxWrapper } from "@/testutil";
import { bandStrip } from "@/vis/bandStrip/aether";
import { gauge } from "@/vis/gauge/aether";
import { level } from "@/vis/level/aether";
import { readout } from "@/vis/readout/aether";
import { stalenessTest } from "@/vis/staleness/aether/testutil";

const state = z.object({ outline: z.unknown() }).loose();

type LevelState = z.output<typeof level.Level.z>;
type GaugeState = z.output<typeof gauge.Gauge.z>;

const updated = vi.fn();
const colored = vi.fn();
const sourced = vi.fn();
const leveled = vi.fn<(state: LevelState) => void>();
const gauged = vi.fn<(state: GaugeState) => void>();
const stripped = vi.fn();

interface RenderResult extends Omit<RTLRenderResult, "rerender"> {
  rerender: (channel: channel.Key) => void;
}

// Stands in for the worker component that draws the tank's level.
class StubLevel extends aether.Leaf<typeof state> {
  static readonly TYPE = level.Level.TYPE;
  override schema = state;

  override afterUpdate(): void {
    updated(this.state.outline);
    const { color, surfaceColor, backgroundColor } = this.state;
    colored({ color, surfaceColor, backgroundColor });
    sourced(this.state.telem);
    leveled(level.Level.z.parse(this.state));
  }
}

const REGISTRY: aether.ComponentRegistry = {
  [StubLevel.TYPE]: StubLevel,
  ...stalenessTest.createRegistry(gauge.Gauge.TYPE, gauge.Gauge.z, gauged),
  ...stalenessTest.createRegistry(readout.Numeric.TYPE, readout.Numeric.z),
  ...stalenessTest.createRegistry(
    bandStrip.BandStrip.TYPE,
    bandStrip.BandStrip.z,
    stripped,
  ),
};

const renderTank = async (
  channel: channel.Key,
  borderRadius?: schematic.TankNodeConfig["borderRadius"],
  outline: Omit<Node.Input<"tank">, "variant"> = {},
  jacketed: string[] = [],
): Promise<RenderResult> => {
  const hosts: Accessories.Hosts = {
    coiled: new Set(),
    jacketed: new Set(jacketed),
    fitted: new Set(),
  };
  const [workerSide, mainSide] = aether.createMockPair();
  aether.render({ worker: workerSide, registry: REGISTRY });
  const ui = (channel: channel.Key): ReactElement => (
    <Aether.Provider worker={mainSide} strictWriters>
      <ReactFlowProvider>
        <Haul.Provider>
          <Accessories.HostsProvider value={hosts}>
            <div className="react-flow__node" data-id="t1">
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
          </Accessories.HostsProvider>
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

describe("Tank scale and readout", () => {
  const LIMITS: xcolor.Scale = {
    bands: [
      {
        key: "high",
        threshold: 80,
        color: xcolor.construct("#ff0000"),
        flashing: false,
        normal: false,
      },
    ],
    smooth: false,
  };
  const readout = (container: HTMLElement, side: string): Element | null =>
    container.querySelector(`.pluto-grid__item.lyra--location-${side} .pluto-readout`);
  const room = (container: HTMLElement): Element | null =>
    container.querySelector(`.${Keepout.SCALE_CLASS}`);

  beforeEach(() => {
    leveled.mockClear();
    gauged.mockClear();
    stripped.mockClear();
  });

  it("should draw no scale and no readout until a person turns one on", async () => {
    const { container } = await renderTank(7);
    await waitFor(() => expect(leveled).toHaveBeenCalled());
    expect(gauged).not.toHaveBeenCalled();
    expect(room(container)).toBeNull();
    expect(container.querySelector(".pluto-readout")).toBeNull();
  });

  it("should draw a scale as tall as the liquid, on the side that it stores", async () => {
    const { container } = await renderTank(7, undefined, {
      dimensions: { width: 120, height: 200 },
      scaleVisible: true,
      scaleSide: "left",
      bounds: { lower: 20, upper: 60 },
      redline: LIMITS,
    });
    await waitFor(() => expect(gauged).toHaveBeenCalled());
    const [{ track, numbered, bounds, scale, position }] = gauged.mock.lastCall!;
    const liquid = leveled.mock.lastCall![0].box;
    expect(track).toMatchObject({ variant: "attached", side: "left", covered: [] });
    expect(track).toMatchObject({ length: box.height(liquid) });
    expect(position.y).toBe(box.top(liquid));
    expect(position.x).toBeLessThan(0);
    expect(numbered).toBe(true);
    expect(bounds).toEqual({ lower: 20, upper: 60 });
    expect(scale.bands).toHaveLength(1);
    expect(room(container)?.classList).toContain("lyra--location-left");
  });

  it.each([0, 1])(
    "should give the scale of a %d px tall tank no length",
    async (height) => {
      await renderTank(7, undefined, {
        dimensions: { width: 120, height },
        scaleVisible: true,
      });
      await waitFor(() => expect(gauged).toHaveBeenCalled());
      expect(gauged.mock.lastCall![0].track).toMatchObject({ length: 0 });
    },
  );

  it.each([
    ["right", 1],
    ["left", 0],
  ] as const)("should cover %s numbers where a right pipe leaves", async (side, n) => {
    await renderTank(7, undefined, {
      scaleVisible: true,
      scaleSide: side,
      nozzles: { n: { edge: "right", at: 0.5, blind: true } },
    });
    await waitFor(() => expect(gauged).toHaveBeenCalled());
    const { track } = gauged.mock.lastCall![0];
    if (track.variant !== "attached") throw new Error("expected an attached track");
    expect(track.covered).toHaveLength(n);
    for (const { lower, upper } of track.covered)
      expect((lower + upper) / 2).toBeCloseTo(track.length / 2);
  });

  it("should stand a scale clear of a jacket around its tank", async () => {
    const edge = async (jacketed: string[]): Promise<number> => {
      gauged.mockClear();
      const { unmount } = await renderTank(
        7,
        undefined,
        { scaleVisible: true },
        jacketed,
      );
      await waitFor(() => expect(gauged).toHaveBeenCalled());
      const { x } = gauged.mock.lastCall![0].position;
      unmount();
      return x;
    };
    expect((await edge(["t1"])) - (await edge([]))).toBe(Tank.JACKET_GAP);
  });

  it("should hide the ticks and the numbers of a scale", async () => {
    await renderTank(7, undefined, { scaleVisible: true, ticksHidden: true });
    await waitFor(() => expect(gauged).toHaveBeenCalled());
    expect(gauged.mock.lastCall![0].numbered).toBe(false);
  });

  it.each([
    ["a target", 9, telem.streamChannelValue({ channel: 9, units: "bar" })],
    ["no target", 0, telem.noopNumericSourceSpec],
  ])("should draw %s", async (_, targetChannel, want) => {
    await renderTank(7, undefined, { scaleVisible: true, targetChannel, units: "bar" });
    await waitFor(() => expect(gauged).toHaveBeenCalled());
    expect(gauged.mock.lastCall![0].target).toEqual(want);
  });

  it.each([
    ["inside a tank", 120, "center"],
    ["over a slim tank", 80, "top"],
  ])("should start the readout %s", async (_, width, side) => {
    const { container } = await renderTank(7, undefined, {
      dimensions: { width, height: 200 },
      readoutVisible: true,
    });
    expect(readout(container, side)).not.toBeNull();
    expect(gauged).not.toHaveBeenCalled();
  });

  it("should show the limits under the readout only while the scale is off", async () => {
    const config = { readoutVisible: true, redline: LIMITS };
    const { unmount } = await renderTank(7, undefined, config);
    await waitFor(() => expect(stripped).toHaveBeenCalled());
    unmount();
    stripped.mockClear();
    const { container } = await renderTank(7, undefined, {
      ...config,
      scaleVisible: true,
    });
    await waitFor(() => expect(gauged).toHaveBeenCalled());
    expect(readout(container, "center")).not.toBeNull();
    expect(stripped).not.toHaveBeenCalled();
  });

  it("should draw no readout and no scale on a jacket", async () => {
    const { container } = await renderTank(7, undefined, {
      jacketCoverage: 60,
      readoutVisible: true,
      scaleVisible: true,
    });
    await waitFor(() => expect(leveled).toHaveBeenCalled());
    expect(container.querySelector(".pluto-readout")).toBeNull();
    expect(gauged).not.toHaveBeenCalled();
    expect(room(container)).toBeNull();
  });

  it("should fill the tank in the page while its level is hidden", async () => {
    const { container } = await renderTank(7, undefined, { levelHidden: true });
    await waitFor(() => expect(leveled).toHaveBeenCalled());
    expect(leveled.mock.lastCall![0].hidden).toBe(true);
    expect(container.querySelector(".pluto-tank__body")).not.toBeNull();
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
          <div className="react-flow__node" data-id="t1">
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
  ])("should draw its scale in %s", async (_, units, shown) => {
    const { key: channel } = await client.channels.create({
      name: `tank_${id.create()}`,
      dataType: DataType.FLOAT64,
      virtual: true,
      unit: "psi",
    });
    gauged.mockClear();
    const wrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: REGISTRY,
    });
    render(
      <ReactFlowProvider>
        <Haul.Provider>
          <div className="react-flow__node" data-id="t1">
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
                scaleVisible: true,
                bounds: { lower: 0, upper: 5 },
              })}
            />
          </div>
        </Haul.Provider>
      </ReactFlowProvider>,
      { wrapper },
    );
    await waitFor(() => expect(gauged.mock.lastCall?.[0].units).toBe(shown));
    expect(gauged.mock.lastCall![0]).toMatchObject({
      bounds: { lower: 0, upper: 5 },
      telem: telem.streamChannelValue({ channel, rollingAverage: 1, units: shown }),
    });
  });
});

describe("Tank target", () => {
  const client = createTestClient();

  it.each([
    ["say that its target is deleted while its scale shows", true, 1],
    ["say nothing of a deleted target with its scale off", false, 0],
  ])("should %s", async (_, scaleVisible, badges) => {
    const [gone, kept] = await client.channels.create(
      ["gone", "kept"].map((name) => ({
        name: `${name}_${id.create()}`,
        dataType: DataType.FLOAT64,
        virtual: true,
      })),
    );
    await client.channels.delete(gone.key);
    const wrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: REGISTRY,
    });
    const tank = (channel: channel.Key, scaleVisible: boolean): ReactElement => (
      <ReactFlowProvider>
        <Haul.Provider>
          <div className="react-flow__node" data-id="t1">
            <Tank.spec.Node
              nodeKey="t1"
              selected={false}
              name=""
              onNameChange={vi.fn()}
              onConfigChange={vi.fn()}
              config={schematic.tankNodeConfigZ.parse({
                variant: "tank",
                channel,
                targetChannel: gone.key,
                scaleVisible,
              })}
            />
          </div>
        </Haul.Provider>
      </ReactFlowProvider>
    );
    const badge = { name: "Deleted channel" };
    const { findByRole, queryAllByRole, rerender } = render(tank(gone.key, false), {
      wrapper,
    });
    // The badge of its own deleted channel shows that the tank knows what is deleted.
    await findByRole("img", badge);
    rerender(tank(kept.key, scaleVisible));
    await waitFor(() => expect(queryAllByRole("img", badge)).toHaveLength(badges));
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
