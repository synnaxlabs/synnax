// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, lineplot, query } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { assert, beforeAll, describe, expect, it } from "vitest";

import { LinePlot } from "@/lineplot";
import { createAsyncSynnaxWrapper, renderHookSuspended } from "@/testutil";

const client = createTestClient();

const RULE = lineplot.ruleZ.parse({
  key: "rule",
  label: "Limit",
  axis: "y1",
  position: 800,
});

const LIMIT = lineplot.setAxisBounds({
  key: "y1",
  bounds: { lower: 0, upper: 1000 },
  manualBounds: { lower: false, upper: true },
});

describe("line plot units", () => {
  let wrapper: FC<PropsWithChildren>;
  let project: string;
  beforeAll(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
    ({ key: project } = await client.projects.create({
      name: `lineplot_units_${uuid.create()}`,
    }));
  });

  const createChannel = async (
    unit: string,
    dataType: string = "float64",
  ): Promise<channel.Key> => {
    const ch = await client.channels.create({
      name: `units_${uuid.create().replaceAll("-", "_")}`,
      dataType,
      virtual: true,
      unit,
    });
    return ch.key;
  };

  const createPlot = async (
    channels: channel.Key[],
    actions: lineplot.Action[] = [],
  ): Promise<lineplot.Key> => {
    const { key } = await client.linePlots.create({ project, name: uuid.create() });
    await client.linePlots.dispatch(key, [
      lineplot.setChannels({ axisKey: "y1", channels }),
      ...actions,
    ]);
    await renderHookSuspended(() => LinePlot.use({ key }), { wrapper });
    return key;
  };

  const stored = (key: lineplot.Key): lineplot.LinePlot => {
    const plot = client.linePlots.watch(key).getCached();
    assert(query.isLive(plot));
    return plot;
  };

  describe("useAxisUnits", () => {
    const renderUnits = async (
      channels: channel.Key[],
      actions?: lineplot.Action[],
      axisKey: lineplot.AxisKey = "y1",
    ) => {
      const key = await createPlot(channels, actions);
      return renderHook(() => LinePlot.useAxisUnits({ key, axisKey }), { wrapper });
    };

    it("should take the unit of the first channel that has one", async () => {
      const channels = await Promise.all(
        ["", "bar", "psi"].map((u) => createChannel(u)),
      );
      const { result } = await renderUnits(channels);
      await waitFor(() =>
        expect(result.current).toMatchObject({ units: "bar", others: [""] }),
      );
    });

    it("should name the units of the lines that do not convert", async () => {
      const channels = await Promise.all(
        ["psi", "°C", "V"].map((u) => createChannel(u)),
      );
      const { result } = await renderUnits(channels);
      await waitFor(() =>
        expect(result.current).toMatchObject({ units: "psi", others: ["°C", "V"] }),
      );
    });

    it("should keep a picked unit over that of its channels", async () => {
      const { result } = await renderUnits(
        [await createChannel("psi")],
        [lineplot.setAxisUnits({ key: "y1", units: "kPa" })],
      );
      await waitFor(() =>
        expect(result.current).toMatchObject({ units: "kPa", others: [] }),
      );
    });

    it("should give no unit when no channel has one", async () => {
      const { result } = await renderUnits([await createChannel("")]);
      await waitFor(() =>
        expect(result.current).toMatchObject({ units: "", others: [] }),
      );
    });

    it("should give no unit to an axis of time", async () => {
      const { result } = await renderUnits([await createChannel("psi")], [], "x1");
      expect(result.current).toMatchObject({ units: "", others: [] });
    });
  });

  describe("useAxesUnits", () => {
    it("should give the unit of each axis", async () => {
      const [psi, volts] = await Promise.all([
        createChannel("psi"),
        createChannel("V"),
      ]);
      const key = await createPlot(
        [psi],
        [
          lineplot.setChannels({ axisKey: "y2", channels: [volts] }),
          lineplot.setAxisUnits({ key: "y2", units: "mV" }),
        ],
      );
      const { result } = renderHook(() => LinePlot.useAxesUnits({ key }), { wrapper });
      await waitFor(() =>
        expect(result.current).toEqual({ x1: "", y1: "psi", y2: "mV", y3: "", y4: "" }),
      );
    });
  });

  describe("useAxisUnits select", () => {
    const renderSelect = async (actions: lineplot.Action[] = []) => {
      const key = await createPlot([await createChannel("psi")], actions);
      const { result } = renderHook(
        () => LinePlot.useAxisUnits({ key, axisKey: "y1" }).select,
        { wrapper },
      );
      await waitFor(() => expect(result.current.sources).not.toEqual([""]));
      const pick = async (units: string): Promise<void> => {
        act(() => result.current.onChange(units));
        await waitFor(() => expect(stored(key).axes.y1.units).toBe(units));
      };
      return { key, result, pick };
    };

    it("should start on Auto in the unit of the channel", async () => {
      const { result } = await renderSelect();
      expect(result.current).toMatchObject({
        value: "",
        auto: "psi",
        sources: ["psi"],
      });
    });

    it("should convert the limits and the rules with a picked unit", async () => {
      const { key, pick } = await renderSelect([
        LIMIT,
        lineplot.setRule({ rule: RULE }),
      ]);
      await pick("bar");
      const { axes, rules } = stored(key);
      expect(axes.y1.bounds?.upper).toBeCloseTo(68.94757, 4);
      expect(axes.y1.manualBounds).toEqual({ lower: false, upper: true });
      expect(rules[0].position).toBeCloseTo(55.15806, 4);
    });

    it("should bring back each number when the unit is picked back", async () => {
      const { key, pick } = await renderSelect([
        LIMIT,
        lineplot.setRule({ rule: RULE }),
      ]);
      await pick("bar");
      await pick("psi");
      const { axes, rules } = stored(key);
      expect(axes.y1.bounds).toEqual({ lower: 0, upper: 1000 });
      expect(rules[0].position).toBe(800);
    });

    it("should leave the rules of another axis alone", async () => {
      const { key, pick } = await renderSelect([
        lineplot.setRule({ rule: { ...RULE, axis: "y2" } }),
      ]);
      await pick("bar");
      expect(stored(key).rules[0].position).toBe(800);
    });

    it("should undo a pick in one step", async () => {
      const { key, pick } = await renderSelect([
        LIMIT,
        lineplot.setRule({ rule: RULE }),
      ]);
      const before = stored(key);
      await pick("bar");
      const { result: undo } = renderHook(() => LinePlot.useUndo({ key }), { wrapper });
      act(() => undo.current.undo());
      await waitFor(() => expect(stored(key).axes.y1).toEqual(before.axes.y1));
      expect(stored(key).rules).toEqual(before.rules);
    });

    it("should follow the channel again with Auto", async () => {
      const { result, pick } = await renderSelect([
        lineplot.setAxisUnits({ key: "y1", units: "bar" }),
      ]);
      expect(result.current.value).toBe("bar");
      await pick("");
      expect(result.current).toMatchObject({ value: "", auto: "psi" });
    });

    it.each([
      ["a limit", LIMIT],
      ["a rule", lineplot.setRule({ rule: RULE })],
    ])("should not offer Auto while the axis has %s", async (_, action) => {
      const { result } = await renderSelect([action]);
      expect(result.current).toMatchObject({ value: "psi", auto: undefined });
    });
  });

  describe("pinAxisUnits", () => {
    it("should store the unit that the axis draws in", () => {
      expect(LinePlot.pinAxisUnits("y1", "psi")).toEqual([
        lineplot.setAxisUnits({ key: "y1", units: "psi" }),
      ]);
    });

    it("should store nothing for an axis with no unit", () => {
      expect(LinePlot.pinAxisUnits("y1", "")).toEqual([]);
    });
  });
});
