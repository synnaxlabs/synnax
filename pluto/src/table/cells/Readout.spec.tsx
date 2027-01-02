// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color, DataType, table } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { color as xcolor, id, location, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { render, type RenderResult, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { Aether } from "@/aether";
import { aether } from "@/aether/aether";
import { TestCell } from "@/table/cells/testutil";
import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { bandStrip } from "@/vis/bandStrip/aether";
import { readout } from "@/vis/readout/aether";
import { canvasTest } from "@/vis/render/testutil";

const readoutStateZ = z.object({ stalenessTimeout: z.number().optional() }).loose();

// Stands in for the value worker component, so the spec reads the state that the cell
// sends to it.
class CapturingReadout extends aether.Leaf<typeof readoutStateZ> {
  static readonly TYPE = readout.Numeric.TYPE;
  static readonly states: Array<z.infer<typeof readoutStateZ>> = [];
  override schema = readoutStateZ;

  override afterUpdate(): void {
    CapturingReadout.states.push(this.state);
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

const renderReadout = (
  config: Partial<table.ReadoutCellConfig>,
  place?: location.XY,
): RenderResult => {
  const [workerSide, mainSide] = aether.createMockPair();
  aether.render({
    worker: workerSide,
    registry: {
      [CapturingReadout.TYPE]: CapturingReadout,
      [CapturingBandStrip.TYPE]: CapturingBandStrip,
    },
  });
  return render(
    <Aether.Provider worker={mainSide} strictWriters>
      <table>
        <tbody>
          <tr>
            <TestCell config={{ variant: "readout", ...config }} align={place} />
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
    for (const s of this.sources) s.setValue(s.value().data + 1);
  }
}

// Reads if the number of the cell is stale, which the page does not show while its
// channel is deleted.
class ProbedReadout extends readout.Numeric {
  static stale: () => boolean = () => false;

  override afterUpdate(ctx: aether.Context): void {
    super.afterUpdate(ctx);
    ProbedReadout.stale = () => this.state.stale;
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
      [readout.Numeric.TYPE]: ProbedReadout,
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
            <TestCell
              config={{ variant: "readout", channel, ...config }}
              cellKey={id.create()}
            />
          </tr>
        </tbody>
      </table>
    </Providers>,
  );
};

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

describe("Cell.Readout deleted channel", () => {
  it("should show no stale badge beside the text of a deleted channel", async () => {
    const ch = await client.channels.create({
      name: `cell_${id.create()}`,
      dataType: DataType.FLOAT32,
      virtual: true,
    });
    await client.channels.delete(ch.key);
    const samples = new OldSampleFactory();
    const { findByText, queryByRole } = await renderLiveReadout(
      ch.key,
      { stalenessTimeout: TimeSpan.seconds(1).nanoseconds },
      [samples],
    );
    await findByText("Deleted channel");
    await expect
      .poll(
        () => {
          samples.send();
          return ProbedReadout.stale();
        },
        { timeout: 5000 },
      )
      .toBe(true);
    expect(queryByRole("img", { name: "Stale" })).toBeNull();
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
      expect(CapturingReadout.states.at(-1)?.stalenessTimeout).toBe(
        Number(TimeSpan.seconds(2).valueOf()),
      ),
    );
  });

  describe("sparkline", () => {
    const stateOf = async (
      sparkline: Partial<table.Sparkline>,
      config: Partial<table.ReadoutCellConfig> = {},
      place?: location.XY,
    ): Promise<z.infer<typeof readout.Numeric.z>> => {
      CapturingReadout.states.length = 0;
      const defaults = table.readoutCellConfigZ.parse({ variant: "readout" }).sparkline;
      renderReadout(
        { channel: 7, ...config, sparkline: { ...defaults, ...sparkline } },
        place,
      );
      await waitFor(() => expect(CapturingReadout.states.length).toBeGreaterThan(0));
      return readout.Numeric.z.parse(CapturingReadout.states.at(-1));
    };

    it("should send none, and center its value, by default", async () => {
      const state = await stateOf({});
      expect(state.sparkline).toBeUndefined();
      expect(state.location).toEqual(location.CENTER);
    });

    it.each([false, true])(
      "should place its value where the cell aligns it, visible %s",
      async (visible) => {
        const { location: place } = await stateOf({ visible }, {}, location.TOP_RIGHT);
        expect(place).toEqual(location.TOP_RIGHT);
      },
    );

    it("should show its units beside a sparkline only when they are required", async () => {
      const alone = await stateOf({}, { units: "psi" });
      expect(alone.group).toMatchObject({ units: "psi", optional: false });
      const beside = await stateOf({ visible: true }, { units: "psi" });
      expect(beside.group).toMatchObject({ units: "psi", optional: true });
    });

    it("should read its points in the units of the cell", async () => {
      const line = (await stateOf({ visible: true }, { units: "psi" })).sparkline;
      expect(line?.average.props).toMatchObject({ channel: 7, units: "psi" });
      expect(line?.extremes.props).toMatchObject({ channel: 7, units: "psi" });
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

  describe("redline", () => {
    const renderRedline = async (config: Partial<table.ReadoutCellConfig>) => {
      CapturingReadout.states.length = 0;
      CapturingBandStrip.states.length = 0;
      const { container } = renderReadout({ channel: 7, ...config });
      await waitFor(() => expect(CapturingReadout.states.length).toBeGreaterThan(0));
      return {
        cell: container.querySelector<HTMLElement>("td"),
        bar: container.querySelector<HTMLElement>(".pluto-table__bar"),
        footer: readout.Numeric.z.parse(CapturingReadout.states.at(-1)).footer,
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
        stalenessTimeout: TimeSpan.seconds(2).nanoseconds,
      });
      expect(bar).not.toBeNull();
      expect(footer).toBeGreaterThan(0);
      expect(strip?.scale).toEqual(REDLINE);
      expect(strip?.stalenessTimeout).toBe(TimeSpan.seconds(2).nanoseconds);
      expect(strip?.source).toEqual(
        telem.streamChannelValue({ channel: 7, rollingAverage: 4, units: "" }),
      );
      expect(cell?.style.backgroundColor).toBe("");
    });
  });

  it("should send and repaint its named text color", async () => {
    const client = createTestClient();
    const wrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: { [CapturingReadout.TYPE]: CapturingReadout },
    });
    const named = await client.colors.create({
      name: `value-${id.create()}`,
      light: "#111111",
    });
    const { container } = render(
      <table>
        <tbody>
          <tr>
            <TestCell
              config={{
                variant: "readout",
                textColor: { type: "named", key: named.key },
              }}
              fill={xcolor.construct("#222222")}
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
    const sent = (): Array<string | undefined> => {
      const { fill, look } = readout.Numeric.z.parse(CapturingReadout.states.at(-1));
      const background = container.querySelector("td")?.style.backgroundColor;
      expect(hex(fill)).toBe(hex(background));
      return [hex(look.color), hex(background)];
    };
    await waitFor(() => expect(sent()).toEqual(["#111111", "#222222"]));
    await client.colors.dispatch(
      named.key,
      color.set({ path: ["light"], value: xcolor.construct("#444444") }),
    );
    await waitFor(() => expect(sent()).toEqual(["#444444", "#222222"]));
  });
});
