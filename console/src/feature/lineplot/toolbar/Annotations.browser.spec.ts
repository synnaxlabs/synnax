// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color, lineplot } from "@synnaxlabs/client";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import {
  client,
  createChannelIn,
  createPreloadedState,
  pickNamedColor,
  renderLinePlot,
} from "@/feature/lineplot/testutil";
import { Toolbar } from "@/feature/lineplot/toolbar";
import { Session } from "@/session";
import { documentIn } from "@/session/window/testutil";
import { dragHandle, getIconButton, getInputItem, getLabeledInput } from "@/testutil";

const renderRulesTab = async (linePlot: Partial<lineplot.New> = {}) => {
  const name = uniqueName("plot");
  const handle = await renderLinePlot(Toolbar, {
    linePlot: { name, ...linePlot },
    preloadedState: (key) => createPreloadedState(key),
  });
  fireEvent.click(await screen.findByText("Rules"));
  await screen.findByText("No rules");
  return handle;
};

const createRule = async (linePlot?: Partial<lineplot.New>) => {
  const handle = await renderRulesTab(linePlot);
  fireEvent.click(screen.getByText("Create rule"));
  await screen.findByText("Rule 1");
  await waitFor(async () => {
    const plot = await client.linePlots.retrieve(handle.key);
    expect(plot.rules).toHaveLength(1);
  });
  return handle;
};

describe("lineplot/toolbar/Annotations", () => {
  it("creates a rule on the server and selects it", async () => {
    const { key, store } = await createRule();
    expect(screen.getByText("Units")).toBeDefined();
    expect(screen.getByText("Position")).toBeDefined();
    await waitFor(async () => {
      const plot = await client.linePlots.retrieve(key);
      expect(plot.rules).toHaveLength(1);
      expect(plot.rules[0].label).toBe("Rule 1");
      expect(
        documentIn(store.getState()[Session.LinePlot.SLICE_NAME], key)?.selectedRules,
      ).toEqual([plot.rules[0].key]);
    });
  });

  it("creates additional rules from the add button", async () => {
    const { key, result } = await createRule();
    fireEvent.click(getIconButton(result.container, "add"));
    expect(await screen.findByText("Rule 2")).toBeDefined();
    await waitFor(async () => {
      const plot = await client.linePlots.retrieve(key);
      expect(plot.rules).toHaveLength(2);
    });
  });

  it("persists a rule label edit to the server", async () => {
    const { key } = await createRule();
    const input = getLabeledInput("Label");
    fireEvent.change(input, { target: { value: "Max Pressure" } });
    await waitFor(async () => {
      const plot = await client.linePlots.retrieve(key);
      expect(plot.rules[0].label).toBe("Max Pressure");
    });
  });

  it("persists a series color picked from a palette as a named color", async () => {
    const series = (
      await client.colors.retrieve({ groups: [color.SERIES_PALETTE] })
    ).sort(color.compare);
    const { key, result } = await createRule();
    await pickNamedColor(result.container, series[2].name);
    await waitFor(async () => {
      const plot = await client.linePlots.retrieve(key);
      expect(plot.rules[0].color).toEqual({ type: "named", key: series[2].key });
    });
  });

  it("persists a rule units edit to the server", async () => {
    const { key } = await createRule();
    const input = getLabeledInput("Units");
    fireEvent.change(input, { target: { value: "psi" } });
    await waitFor(async () => {
      const plot = await client.linePlots.retrieve(key);
      expect(plot.rules[0].units).toBe("psi");
    });
  });

  it("moves the rule to another axis and recenters its position", async () => {
    const { key } = await createRule();
    fireEvent.click(screen.getByText("Y2"));
    await waitFor(async () => {
      const plot = await client.linePlots.retrieve(key);
      expect(plot.rules[0].axis).toBe("y2");
    });
  });

  it("saves the unit of each axis that a rule is on, and shows it", async () => {
    const [psi, celsius] = [await createChannelIn("psi"), await createChannelIn("°C")];
    const { key } = await createRule({
      channels: { y1: [psi.key], y2: [celsius.key] },
    });
    const unitsOf = async () => {
      const { y1, y2 } = (await client.linePlots.retrieve(key)).axes;
      return [y1.units, y2.units];
    };
    await expect.poll(unitsOf).toEqual(["psi", ""]);
    expect(getInputItem("Position").textContent).toContain("psi");
    expect(screen.queryByText("Units")).toBeNull();
    fireEvent.click(screen.getByText("Y2"));
    await expect.poll(unitsOf).toEqual(["psi", "°C"]);
    expect(getInputItem("Position").textContent).toContain("°C");
  });

  it("persists a line width change to the server", async () => {
    const { key } = await createRule();
    const input = getLabeledInput("Line width");
    fireEvent.change(input, { target: { value: "5" } });
    fireEvent.blur(input);
    await waitFor(async () => {
      const plot = await client.linePlots.retrieve(key);
      expect(plot.rules[0].lineWidth).toBe(5);
    });
  });

  it("rounds a line width drag to a whole number of pixels", async () => {
    const { key } = await createRule();
    const input = getLabeledInput("Line width");
    // Past the 15 px threshold, the width changes by 0.09 per pixel.
    const { release } = dragHandle(input, 15 + 10);
    await waitFor(() => expect(input.value).toBe("2"));
    release();
    await waitFor(async () => {
      const plot = await client.linePlots.retrieve(key);
      expect(plot.rules[0].lineWidth).toBe(2);
    });
  });

  it("persists a rule position change to the server", async () => {
    const { key } = await createRule();
    const input = getLabeledInput("Position");
    fireEvent.change(input, { target: { value: "42" } });
    fireEvent.blur(input);
    await waitFor(async () => {
      const plot = await client.linePlots.retrieve(key);
      expect(plot.rules[0].position).toBe(42);
    });
  });

  it("shows three digits of a position under one", async () => {
    await createRule();
    const input = getLabeledInput("Position");
    fireEvent.change(input, { target: { value: "0.0344738" } });
    fireEvent.blur(input);
    await waitFor(() => expect(input.value).toBe("0.0345"));
  });

  it("persists a line dash change to the server", async () => {
    const { key } = await createRule();
    const input = getLabeledInput("Line dash");
    fireEvent.change(input, { target: { value: "8" } });
    fireEvent.blur(input);
    await waitFor(async () => {
      const plot = await client.linePlots.retrieve(key);
      expect(plot.rules[0].lineDash).toBe(8);
    });
  });

  it("rounds a line dash drag to a whole number of pixels", async () => {
    const { key } = await createRule();
    const input = getLabeledInput("Line dash");
    // Past the 15 px threshold, the dash changes by half of each pixel.
    const { release } = dragHandle(input, 15 + 5);
    await waitFor(() => expect(input.value).toBe("3"));
    release();
    await waitFor(async () => {
      const plot = await client.linePlots.retrieve(key);
      expect(plot.rules[0].lineDash).toBe(3);
    });
  });

  it("offers Reload Console from the list context menu", async () => {
    await createRule();
    fireEvent.contextMenu(screen.getByText("Rule 1"));
    expect(await screen.findByText("Reload Console")).toBeTruthy();
  });

  it("should show the rules of a plot when no rule is selected", async () => {
    const rule = lineplot.ruleZ.parse({
      key: "r1",
      label: "Stored rule",
      axis: "y1",
      position: 0,
    });
    await renderLinePlot(Toolbar, {
      linePlot: { name: uniqueName("plot"), rules: [rule] },
      preloadedState: (key) => createPreloadedState(key),
    });
    fireEvent.click(await screen.findByText("Rules"));
    expect(await screen.findByDisplayValue("Stored rule")).toBeDefined();
    expect(screen.queryByText("No rules")).toBeNull();
  });

  it("removes rules through the list context menu", async () => {
    const { key, store } = await createRule();
    fireEvent.contextMenu(screen.getByText("Rule 1"));
    fireEvent.click(await screen.findByText("Delete"));
    expect(await screen.findByText("No rules")).toBeDefined();
    await waitFor(async () => {
      const plot = await client.linePlots.retrieve(key);
      expect(plot.rules).toHaveLength(0);
    });
    expect(
      documentIn(store.getState()[Session.LinePlot.SLICE_NAME], key)?.selectedRules,
    ).toEqual([]);
  });
});
