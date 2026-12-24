// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color, DataType, table } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { theme } from "@synnaxlabs/lyra/theme";
import { box, color as xcolor, id, location, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { render, type RenderResult, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { Aether } from "@/aether";
import { aether } from "@/aether/aether";
import { Cell } from "@/table/cells";
import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { bandStrip } from "@/vis/bandStrip/aether";
import { canvasTest } from "@/vis/render/testutil";
import { Value } from "@/vis/value";
import { value } from "@/vis/value/aether";

const valueState = z.object({ stalenessTimeout: z.number().optional() }).loose();

// Stands in for the value worker component, so the spec reads the state that the cell
// sends to it.
class CapturingValue extends aether.Leaf<typeof valueState> {
  static readonly TYPE = "value";
  static readonly states: Array<z.infer<typeof valueState>> = [];
  override schema = valueState;

  override afterUpdate(): void {
    CapturingValue.states.push(this.state);
  }
}

// Stands in for the strip worker component, for the same reason.
class CapturingBandStrip extends aether.Leaf<typeof bandStrip.stateZ> {
  static readonly TYPE = bandStrip.BandStrip.TYPE;
  static readonly states: Array<z.infer<typeof bandStrip.stateZ>> = [];
  override schema = bandStrip.stateZ;

  override afterUpdate(): void {
    CapturingBandStrip.states.push(this.state);
  }
}

const renderReadout = (config: Partial<table.ReadoutCellConfig>): RenderResult => {
  const [workerSide, mainSide] = aether.createMockPair();
  aether.render({
    worker: workerSide,
    registry: {
      [CapturingValue.TYPE]: CapturingValue,
      [CapturingBandStrip.TYPE]: CapturingBandStrip,
    },
  });
  return render(
    <Aether.Provider worker={mainSide} strictWriters>
      <table>
        <tbody>
          <tr>
            <Cell.Readout
              {...table.readoutCellConfigZ.parse({ variant: "readout", ...config })}
              cellKey="c1"
              box={box.construct(0, 0, 100, 20)}
              selected={false}
              editable={false}
              onSelect={vi.fn()}
              onChange={vi.fn()}
            />
          </tr>
        </tbody>
      </table>
    </Aether.Provider>,
  );
};

const client = createTestClient();

const STREAM_VALUE_TYPE = telem.streamChannelValue({ channel: 0 }).type;

// Serves each channel value samples a minute old, so a cell reads it as stale once
// send delivers one.
class OldSampleFactory implements telem.Factory {
  type = "remote";
  private readonly sources: telemTest.TestSource<number>[] = [];

  create(spec: telem.Spec): telem.Telem | null {
    if (spec.type !== STREAM_VALUE_TYPE) return null;
    const source = telemTest.source<number>(1);
    source.end = TimeStamp.now().sub(TimeSpan.minutes(1));
    this.sources.push(source);
    return source;
  }

  send(): void {
    this.sources.forEach((s) => s.setValue(s.value().data + 1));
  }
}

const renderLiveReadout = async (
  channel: number,
  config: Partial<table.ReadoutCellConfig> = {},
  telemFactories: telem.Factory[] = [],
) => {
  const Providers = await createAsyncSynnaxWrapper({
    client,
    additionalRegistry: {
      ...value.REGISTRY,
      [CapturingBandStrip.TYPE]: CapturingBandStrip,
    },
    telemFactories,
    renderContext: canvasTest.record(),
  });
  return render(
    <Providers>
      <table>
        <tbody>
          <tr>
            <Cell.Readout
              {...table.readoutCellConfigZ.parse({
                variant: "readout",
                channel,
                ...config,
              })}
              cellKey={id.create()}
              box={box.construct(0, 0, 100, 20)}
              selected={false}
              editable={false}
              onSelect={vi.fn()}
              onChange={vi.fn()}
            />
          </tr>
        </tbody>
      </table>
    </Providers>,
  );
};

describe("Cell.Readout deleted channel", () => {
  it("should tint Deleted channel with the stale color once its value went stale", async () => {
    const ch = await client.channels.create({
      name: `cell_${id.create()}`,
      dataType: DataType.FLOAT32,
      virtual: true,
    });
    await client.channels.delete(ch.key);
    const samples = new OldSampleFactory();
    const { findByText } = await renderLiveReadout(
      ch.key,
      {
        stalenessTimeout: TimeSpan.seconds(1).nanoseconds,
        stalenessColor: { type: "fixed", value: [255, 0, 0, 255] },
      },
      [samples],
    );
    const text = await findByText("Deleted channel");
    await expect
      .poll(
        () => {
          samples.send();
          return getComputedStyle(text).color;
        },
        { timeout: 5000 },
      )
      .toBe("rgb(255, 0, 0)");
  });

  it("should say Deleted channel for a channel the Core deleted", async () => {
    const ch = await client.channels.create({
      name: `cell_${id.create()}`,
      dataType: DataType.FLOAT32,
      virtual: true,
    });
    await client.channels.delete(ch.key);
    const { findByText } = await renderLiveReadout(ch.key);
    expect(await findByText("Deleted channel")).toBeTruthy();
  });

  it("should say nothing while its channel exists", async () => {
    const ch = await client.channels.create({
      name: `cell_${id.create()}`,
      dataType: DataType.FLOAT32,
      virtual: true,
    });
    const { container, queryByText } = await renderLiveReadout(ch.key);
    await waitFor(() => expect(container.querySelector("td")).not.toBeNull());
    expect(queryByText("Deleted channel")).toBeNull();
  });
});

describe("Cell.Readout", () => {
  it("should send its staleness timeout to the worker in nanoseconds", async () => {
    renderReadout({ stalenessTimeout: TimeSpan.seconds(2).nanoseconds });
    await waitFor(() =>
      expect(CapturingValue.states.at(-1)?.stalenessTimeout).toBe(
        Number(TimeSpan.seconds(2).valueOf()),
      ),
    );
  });

  describe("sparkline", () => {
    const stateOf = async (
      sparkline: Partial<table.Sparkline>,
      config: Partial<table.ReadoutCellConfig> = {},
    ): Promise<z.infer<typeof value.Value.z>> => {
      CapturingValue.states.length = 0;
      const defaults = table.readoutCellConfigZ.parse({ variant: "readout" }).sparkline;
      renderReadout({
        channel: 7,
        ...config,
        sparkline: { ...defaults, ...sparkline },
      });
      await waitFor(() => expect(CapturingValue.states.length).toBeGreaterThan(0));
      return value.Value.z.parse(CapturingValue.states.at(-1));
    };

    it("should send none, and center its value, by default", async () => {
      const state = await stateOf({});
      expect(state.sparkline).toBeUndefined();
      expect(state.location).toEqual(location.CENTER);
    });

    it("should place its value at its location only while visible", async () => {
      const valueLocation = location.TOP_RIGHT;
      expect((await stateOf({ valueLocation })).location).toEqual(location.CENTER);
      const visible = await stateOf({ visible: true, valueLocation });
      expect(visible.location).toEqual(valueLocation);
    });

    it("should send its look and time span", async () => {
      const state = await stateOf({
        visible: true,
        overlaid: true,
        style: "area",
        timeSpan: TimeSpan.minutes(5).nanoseconds,
      });
      expect(state.sparkline).toMatchObject({
        overlaid: true,
        filled: true,
        timeSpan: TimeSpan.minutes(5).nanoseconds,
      });
    });

    it("should read the average and the extremes of its channel", async () => {
      const line = (await stateOf({ visible: true })).sparkline;
      expect(line?.average.props).toMatchObject({ channel: 7, aggregation: "average" });
      expect(line?.extremes.props).toMatchObject({
        channel: 7,
        aggregation: "min_max",
      });
    });

    it("should read at most four extra channels", async () => {
      const channels = [11, 12, 13, 14, 15];
      const line = (await stateOf({ visible: true, channels })).sparkline;
      expect(line?.others.map(({ props }) => props.channel)).toEqual([11, 12, 13, 14]);
    });

    it("should send its redline only when the sparkline shows it", async () => {
      const redline: xcolor.Scale = {
        bands: [
          {
            key: "high",
            threshold: 5,
            color: xcolor.construct("#ff0000"),
            flashing: false,
            normal: false,
          },
        ],
        smooth: false,
      };
      const hidden = await stateOf({ visible: true }, { redline });
      expect(hidden.sparkline?.redline).toBeUndefined();
      const shown = await stateOf({ visible: true, redlineVisible: true }, { redline });
      expect(shown.sparkline?.redline?.bands[0].threshold).toBe(5);
    });
  });

  describe("units", () => {
    const UNITS = ".pluto-table__units";

    it("should show no units element without units", () => {
      const { container } = renderReadout({});
      expect(container.querySelector(UNITS)).toBeNull();
    });

    it("should hide the units while a sparkline shows", () => {
      const { container } = renderReadout({ units: "psi" });
      expect(container.querySelector(UNITS)?.textContent).toBe("psi");
      const sparkline = table.sparklineZ.parse({ visible: true });
      const { container: withSparkline } = renderReadout({ units: "psi", sparkline });
      expect(withSparkline.querySelector(UNITS)).toBeNull();
    });
  });

  describe("redline", () => {
    const REDLINE: xcolor.Scale = {
      bands: [
        {
          key: "high",
          threshold: 5,
          color: xcolor.construct("#ff0000"),
          flashing: false,
          normal: false,
        },
      ],
      smooth: false,
    };

    const renderRedline = async (config: Partial<table.ReadoutCellConfig>) => {
      CapturingValue.states.length = 0;
      CapturingBandStrip.states.length = 0;
      const { container } = renderReadout({ channel: 7, ...config });
      await waitFor(() => expect(CapturingValue.states.length).toBeGreaterThan(0));
      return {
        cell: container.querySelector<HTMLElement>("td"),
        bar: container.querySelector<HTMLElement>(".pluto-table__bar"),
        footer: value.Value.z.parse(CapturingValue.states.at(-1)).footer,
        strip: CapturingBandStrip.states.at(-1),
      };
    };

    it("should show no bar without bands", async () => {
      const { bar, footer, strip } = await renderRedline({});
      expect(bar).toBeNull();
      expect(strip).toBeUndefined();
      expect(footer).toBe(0);
    });

    it("should show the averaged value on a bar, and never fill the cell", async () => {
      const { cell, bar, footer, strip } = await renderRedline({
        redline: REDLINE,
        rollingAverage: 4,
      });
      expect(bar).not.toBeNull();
      expect(footer).toBeGreaterThan(0);
      expect(strip?.scale).toEqual(REDLINE);
      expect(strip?.source).toEqual(
        Value.numberSource({ channel: 7, rollingAverage: 4 }),
      );
      expect(cell?.style.backgroundColor).toBe("");
    });

    it("should tell the bar once its value went stale", async () => {
      CapturingBandStrip.states.length = 0;
      const samples = new OldSampleFactory();
      const stalenessTimeout = TimeSpan.seconds(1).nanoseconds;
      await renderLiveReadout(7, { redline: REDLINE, stalenessTimeout }, [samples]);
      await expect
        .poll(
          () => {
            samples.send();
            return CapturingBandStrip.states.at(-1)?.stale;
          },
          { timeout: 5000 },
        )
        .toBe(true);
    });
  });

  // A cell with no data stays blank, as a readout with no data does not.
  it("should send an empty placeholder to the worker", async () => {
    const before = CapturingValue.states.length;
    renderReadout({});
    await waitFor(() => expect(CapturingValue.states.length).toBeGreaterThan(before));
    for (const state of CapturingValue.states.slice(before))
      expect(state.placeholder ?? "").toBe("");
  });

  it("should send the theme warning color with no staleness color", async () => {
    renderReadout({});
    const { warning } = theme.themeZ.parse(theme.SYNNAX_LIGHT).colors;
    await waitFor(() =>
      expect(CapturingValue.states.at(-1)?.stalenessColor).toEqual(warning.m1),
    );
  });

  it("should send and repaint its named text, fill, and staleness colors", async () => {
    const client = createTestClient();
    const wrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: { [CapturingValue.TYPE]: CapturingValue },
    });
    const [text, fill, stale] = await Promise.all(
      ["#111111", "#222222", "#333333"].map(
        async (light) =>
          await client.colors.create({ name: `value-${id.create()}`, light }),
      ),
    );
    const { container } = render(
      <table>
        <tbody>
          <tr>
            <Cell.Readout
              {...table.readoutCellConfigZ.parse({
                variant: "readout",
                textColor: { type: "named", key: text.key },
                fillColor: { type: "named", key: fill.key },
                stalenessColor: { type: "named", key: stale.key },
              })}
              cellKey="c1"
              box={box.construct(0, 0, 100, 20)}
              selected={false}
              editable={false}
              onSelect={vi.fn()}
              onChange={vi.fn()}
            />
          </tr>
        </tbody>
      </table>,
      { wrapper },
    );
    const hex = (c: unknown): string | undefined => {
      const parsed = xcolor.crudeZ.safeParse(c);
      return parsed.success ? xcolor.hex(parsed.data) : undefined;
    };
    const hexes = (cs: string[]): string[] => cs.map((c) => xcolor.hex(c));
    const sent = (): Array<string | undefined> => {
      const state = CapturingValue.states.at(-1);
      const background = container.querySelector("td")?.style.backgroundColor;
      return [hex(state?.color), hex(background), hex(state?.stalenessColor)];
    };
    await waitFor(() =>
      expect(sent()).toEqual(hexes(["#111111", "#222222", "#333333"])),
    );
    await Promise.all(
      [text, fill, stale].map(
        async ({ key }, i) =>
          await client.colors.dispatch(
            key,
            color.set({
              path: ["light"],
              value: xcolor.construct(["#444444", "#555555", "#666666"][i]),
            }),
          ),
      ),
    );
    await waitFor(() =>
      expect(sent()).toEqual(hexes(["#444444", "#555555", "#666666"])),
    );
  });
});

describe("Cells.Text", () => {
  it("should fill with its named color and repaint when the color changes", async () => {
    const client = createTestClient();
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const named = await client.colors.create({
      name: `fill-${id.create()}`,
      light: "#123456",
    });
    const { container } = render(
      <table>
        <tbody>
          <tr>
            <Cell.Text
              {...table.textCellConfigZ.parse({
                variant: "text",
                value: "A",
                fillColor: { type: "named", key: named.key },
              })}
              cellKey="c1"
              box={box.construct(0, 0, 100, 20)}
              selected={false}
              editable={false}
              onSelect={vi.fn()}
              onChange={vi.fn()}
            />
          </tr>
        </tbody>
      </table>,
      { wrapper },
    );
    const fill = (): string | undefined =>
      container.querySelector<HTMLElement>("#c1")?.style.backgroundColor;
    await waitFor(() => expect(fill()).toBe("rgb(18, 52, 86)"));
    await client.colors.dispatch(
      named.key,
      color.set({ path: ["light"], value: xcolor.construct("#654321") }),
    );
    await waitFor(() => expect(fill()).toBe("rgb(101, 67, 33)"));
  });
});
