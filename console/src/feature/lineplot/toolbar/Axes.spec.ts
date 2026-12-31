// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { lineplot } from "@synnaxlabs/client";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import {
  client,
  createChannelIn,
  createPreloadedState,
  renderLinePlot,
} from "@/feature/lineplot/testutil";
import { Toolbar } from "@/feature/lineplot/toolbar";
import {
  findIconButton,
  getInputItem,
  getLabeledInput,
  queryIconButton,
} from "@/testutil";

const renderAxesTab = async (linePlot: Partial<lineplot.New> = {}) => {
  const name = uniqueName("plot");
  const handle = await renderLinePlot(Toolbar, {
    linePlot: { name, ...linePlot },
    preloadedState: (key) => createPreloadedState(key),
  });
  fireEvent.click(await screen.findByText("Axes"));
  await screen.findByText("Lower bound");
  return handle;
};

describe("lineplot/toolbar/Axes", () => {
  it("only renders tabs for axes with channels or defaults", async () => {
    await renderAxesTab();
    expect(screen.getByText("X1")).toBeDefined();
    expect(screen.getByText("Y1")).toBeDefined();
    expect(screen.queryByText("X2")).toBeNull();
    expect(screen.queryByText("Y2")).toBeNull();
  });

  it("shows the side of the plot each axis sits on", async () => {
    await renderAxesTab();
    const x1 = screen.getByRole("tab", { name: "X1" });
    const y1 = screen.getByRole("tab", { name: "Y1" });
    expect(x1.querySelector(".lyra-icon--axis-bottom")).not.toBeNull();
    expect(y1.querySelector(".lyra-icon--axis-left")).not.toBeNull();
  });

  it("persists an axis label edit to the server", async () => {
    const { key } = await renderAxesTab();
    const input = getLabeledInput("Label");
    fireEvent.change(input, { target: { value: "Time" } });
    await waitFor(async () => {
      const plot = await client.linePlots.retrieve(key);
      expect(plot.axes.x1.label).toBe("Time");
    });
  });

  it("marks the lower bound as manual when edited", async () => {
    const { key } = await renderAxesTab();
    const input = getLabeledInput("Lower bound");
    fireEvent.change(input, { target: { value: "-5" } });
    fireEvent.blur(input);
    await waitFor(async () => {
      const plot = await client.linePlots.retrieve(key);
      expect(plot.axes.x1.bounds?.lower).toBe(-5);
      expect(plot.axes.x1.manualBounds.lower).toBe(true);
    });
  });

  it("shows an auto bound as an empty field with an auto chip", async () => {
    await renderAxesTab();
    const input = getLabeledInput("Lower bound");
    expect(input.value).toBe("");
    expect(input.placeholder).toBe("Enter a value to override");
    const item = getInputItem("Lower bound");
    expect(within(item).getByText("Auto")).toBeDefined();
    expect(queryIconButton(item, "auto")).toBeNull();
  });

  it("returns the lower bound to auto with the auto button", async () => {
    const { key } = await renderAxesTab();
    const input = getLabeledInput("Lower bound");
    fireEvent.change(input, { target: { value: "-5" } });
    fireEvent.blur(input);
    fireEvent.click(await findIconButton(getInputItem("Lower bound"), "auto"));
    await waitFor(async () => {
      const plot = await client.linePlots.retrieve(key);
      expect(plot.axes.x1.manualBounds.lower).toBe(false);
    });
    expect(getLabeledInput("Lower bound").value).toBe("");
  });

  it("returns the lower bound to auto when its field is cleared", async () => {
    const { key } = await renderAxesTab();
    const input = getLabeledInput("Lower bound");
    fireEvent.change(input, { target: { value: "-5" } });
    fireEvent.blur(input);
    await findIconButton(getInputItem("Lower bound"), "auto");
    fireEvent.change(input, { target: { value: "" } });
    fireEvent.blur(input);
    await waitFor(async () => {
      const plot = await client.linePlots.retrieve(key);
      expect(plot.axes.x1.manualBounds.lower).toBe(false);
    });
  });

  const setBound = async (label: string, value: string): Promise<void> => {
    const input = getLabeledInput(label);
    fireEvent.change(input, { target: { value } });
    fireEvent.blur(input);
    await findIconButton(getInputItem(label), "auto");
  };

  it("moves the auto upper bound above a manual lower bound", async () => {
    const { key } = await renderAxesTab();
    await setBound("Lower bound", "500");
    await waitFor(async () => {
      const { bounds } = (await client.linePlots.retrieve(key)).axes.x1;
      expect(bounds?.lower).toBe(500);
      expect(bounds?.upper).toBeGreaterThan(500);
    });
  });

  it("refuses a manual lower bound at or above the manual upper bound", async () => {
    const { key } = await renderAxesTab();
    await setBound("Upper bound", "10");
    await setBound("Lower bound", "0");
    const input = getLabeledInput("Lower bound");
    fireEvent.change(input, { target: { value: "10" } });
    fireEvent.blur(input);
    expect(getLabeledInput("Lower bound").value).toBe("0");
    await waitFor(async () => {
      const { bounds } = (await client.linePlots.retrieve(key)).axes.x1;
      expect(bounds).toEqual({ lower: 0, upper: 10 });
    });
  });

  it("marks a refused bound until the next accepted one", async () => {
    await renderAxesTab();
    await setBound("Lower bound", "100");
    const commit = (value: string): void => {
      const input = getLabeledInput("Upper bound");
      fireEvent.change(input, { target: { value } });
      fireEvent.blur(input);
    };
    const invalid = () => getLabeledInput("Upper bound").getAttribute("aria-invalid");
    expect(invalid()).toBeNull();
    commit("0");
    expect(getLabeledInput("Upper bound").value).toBe("");
    expect(invalid()).toBe("true");
    const reason = "Upper bound must be above the lower bound";
    expect(within(getInputItem("Upper bound")).getByText(reason)).toBeDefined();
    commit("200");
    await waitFor(() => expect(invalid()).toBeNull());
    expect(screen.queryByText(reason)).toBeNull();
    expect(getLabeledInput("Upper bound").value).toBe("200");
  });

  it("clears the bounds when both edges return to auto", async () => {
    const { key } = await renderAxesTab();
    await setBound("Lower bound", "0");
    await setBound("Upper bound", "10");
    fireEvent.click(await findIconButton(getInputItem("Lower bound"), "auto"));
    fireEvent.click(await findIconButton(getInputItem("Upper bound"), "auto"));
    await waitFor(async () => {
      const axis = (await client.linePlots.retrieve(key)).axes.x1;
      expect(axis.manualBounds).toEqual({ lower: false, upper: false });
      expect(axis.bounds).toBeUndefined();
    });
  });

  it("persists a tick spacing change to the server", async () => {
    const { key } = await renderAxesTab();
    const input = getLabeledInput("Tick spacing");
    fireEvent.change(input, { target: { value: "100" } });
    fireEvent.blur(input);
    await waitFor(async () => {
      const plot = await client.linePlots.retrieve(key);
      expect(plot.axes.x1.tickSpacing).toBe(100);
    });
  });

  it("raises a tick spacing too small to read to the least of the axis", async () => {
    const { key } = await renderAxesTab();
    const commit = (value: string): void => {
      const input = getLabeledInput("Tick spacing");
      fireEvent.change(input, { target: { value } });
      fireEvent.blur(input);
    };
    commit("0");
    await waitFor(async () => {
      const { axes } = await client.linePlots.retrieve(key);
      expect(axes.x1.tickSpacing).toBe(50);
    });
    fireEvent.click(screen.getByText("Y1"));
    await screen.findByText("Label direction");
    commit("-5");
    await waitFor(async () => {
      const { axes } = await client.linePlots.retrieve(key);
      expect(axes.y1.tickSpacing).toBe(15);
    });
  });

  it("marks the upper bound as manual when edited", async () => {
    const { key } = await renderAxesTab();
    const input = getLabeledInput("Upper bound");
    fireEvent.change(input, { target: { value: "50" } });
    fireEvent.blur(input);
    await waitFor(async () => {
      const plot = await client.linePlots.retrieve(key);
      expect(plot.axes.x1.bounds?.upper).toBe(50);
      expect(plot.axes.x1.manualBounds.upper).toBe(true);
    });
  });

  it("saves the unit of the axis with a typed bound", async () => {
    const { key: psi } = await createChannelIn("psi");
    const { key } = await renderAxesTab({ channels: { y1: [psi] } });
    fireEvent.click(screen.getByText("Y1"));
    await screen.findByText("Units");
    const input = getLabeledInput("Upper bound");
    fireEvent.change(input, { target: { value: "800" } });
    fireEvent.blur(input);
    await waitFor(async () => {
      const { y1 } = (await client.linePlots.retrieve(key)).axes;
      expect(y1).toMatchObject({ units: "psi", bounds: { upper: 800 } });
    });
  });

  it("shows the label direction control only for y axes", async () => {
    await renderAxesTab();
    expect(screen.queryByText("Label direction")).toBeNull();
    fireEvent.click(screen.getByText("Y1"));
    expect(await screen.findByText("Label direction")).toBeDefined();
  });
});
