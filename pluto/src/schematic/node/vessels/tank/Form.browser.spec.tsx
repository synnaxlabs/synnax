// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { border, deep } from "@synnaxlabs/x";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Tank } from "@/schematic/node/vessels/tank";
import { createSynnaxWrapper, renderForm } from "@/testutil";

const path = deep.path<schematic.TankNodeConfig>();

/** TOP_ROUND rounds only the top of a tank that stands. */
const TOP_ROUND: border.Radius = {
  topLeft: { x: 50, y: 10 },
  topRight: { x: 50, y: 10 },
  bottomRight: { x: 0, y: 0 },
  bottomLeft: { x: 0, y: 0 },
};

describe("Tank shape and heads form", () => {
  const wrapper = createSynnaxWrapper({ client: null });

  const renderStyle = (config: Partial<schematic.TankNodeConfig> = {}) =>
    renderForm(
      <Tank.spec.Form />,
      schematic.tankNodeConfigZ.parse({ variant: "tank", ...config }),
      schematic.tankNodeConfigZ,
      wrapper,
    );

  /** pick opens the select that shows current and picks the option named next. */
  const pick = async (current: string, next: string): Promise<void> => {
    fireEvent.click(screen.getByText(current));
    fireEvent.click(await screen.findByRole("option", { name: next }));
  };

  it("should store the heads picked, and hide the border radius", async () => {
    const result = renderStyle();
    await pick("Corner radius", "Cone");
    await waitFor(() => expect(result.value(path.heads)).toBe("cone"));
    expect(result.queryByLabelText("X border radius")).toBeNull();
  });

  it("should clear the heads when the corner radius is picked", async () => {
    const result = renderStyle({ heads: "round" });
    await pick("Round", "Corner radius");
    await waitFor(() => expect(result.value(path.heads)).toBeUndefined());
    expect(result.getByLabelText("X border radius")).toBeTruthy();
  });

  it("should lay a tank down by turning its box and its corners", async () => {
    const result = renderStyle({ dimensions: { width: 125, height: 200 } });
    await pick("Vertical", "Horizontal");
    await waitFor(() => expect(result.value(path.shape)).toBe("horizontal"));
    expect(result.value(path.dimensions)).toEqual({ width: 200, height: 125 });
    expect(result.value(path.borderRadius)).toEqual(
      border.constructRadius({ x: 10, y: 50 }),
    );
  });

  it("should turn the box but keep the heads of a tank that stands up", async () => {
    const result = renderStyle({
      shape: "horizontal",
      heads: "round",
      dimensions: { width: 200, height: 125 },
    });
    await pick("Horizontal", "Vertical");
    await waitFor(() => expect(result.value(path.shape)).toBe("vertical"));
    expect(result.value(path.dimensions)).toEqual({ width: 125, height: 200 });
    expect(result.value(path.heads)).toBe("round");
    expect(result.value(path.borderRadius)).toBeUndefined();
  });

  it("should turn the corners of a tank with heads that lies down", async () => {
    const result = renderStyle({ heads: "dished" });
    await pick("Vertical", "Horizontal");
    await waitFor(() => expect(result.value(path.shape)).toBe("horizontal"));
    await pick("Dished", "Corner radius");
    await waitFor(() => expect(result.value(path.heads)).toBeUndefined());
    expect(result.value(path.borderRadius)).toEqual(
      border.constructRadius({ x: 10, y: 50 }),
    );
  });

  it("should turn the corners of a sphere that lies down", async () => {
    const result = renderStyle({
      shape: "sphere",
      dimensions: { width: 125, height: 125 },
    });
    await pick("Sphere", "Horizontal");
    await waitFor(() => expect(result.value(path.shape)).toBe("horizontal"));
    expect(result.value(path.borderRadius)).toEqual(
      border.constructRadius({ x: 10, y: 50 }),
    );
  });

  it("should keep the corners of a tank that lies down and stands up", async () => {
    const result = renderStyle({ borderRadius: TOP_ROUND });
    await pick("Vertical", "Horizontal");
    await waitFor(() => expect(result.value(path.shape)).toBe("horizontal"));
    await pick("Horizontal", "Vertical");
    await waitFor(() => expect(result.value(path.shape)).toBe("vertical"));
    expect(result.value(path.borderRadius)).toEqual(TOP_ROUND);
  });

  it("should keep the corners of a tank that goes through a sphere", async () => {
    const result = renderStyle({ borderRadius: TOP_ROUND });
    await pick("Vertical", "Horizontal");
    await waitFor(() => expect(result.value(path.shape)).toBe("horizontal"));
    await pick("Horizontal", "Sphere");
    await waitFor(() => expect(result.value(path.shape)).toBe("sphere"));
    await pick("Sphere", "Vertical");
    await waitFor(() => expect(result.value(path.shape)).toBe("vertical"));
    expect(result.value(path.borderRadius)).toEqual(TOP_ROUND);
  });

  it("should give a cone tank dished heads when it lies down", async () => {
    const result = renderStyle({ heads: "cone" });
    await pick("Vertical", "Horizontal");
    await waitFor(() => expect(result.value(path.heads)).toBe("dished"));
  });

  it("should offer no cone for a tank that lies down", async () => {
    renderStyle({ shape: "horizontal", heads: "flat" });
    fireEvent.click(screen.getByText("Flat"));
    expect(await screen.findByRole("option", { name: "Dished" })).toBeTruthy();
    expect(screen.queryByRole("option", { name: "Cone" })).toBeNull();
  });

  it("should square the box of a sphere", async () => {
    const result = renderStyle({ dimensions: { width: 125, height: 200 } });
    await pick("Vertical", "Sphere");
    await waitFor(() => expect(result.value(path.shape)).toBe("sphere"));
    expect(result.value(path.dimensions)).toEqual({ width: 125, height: 125 });
  });

  it("should store the supports picked", async () => {
    const result = renderStyle();
    await pick("No supports", "Legs");
    await waitFor(() => expect(result.value(path.supports)).toBe("legs"));
  });

  it("should clear the supports when No supports is picked", async () => {
    const result = renderStyle({ supports: "skirt" });
    await pick("Skirt", "No supports");
    await waitFor(() => expect(result.value(path.supports)).toBeUndefined());
  });

  it("should pin No supports under the list, below a divider, with the none icon", async () => {
    renderStyle({ supports: "legs" });
    fireEvent.click(screen.getByText("Legs"));
    const none = await screen.findByRole("option", { name: "No supports" });
    const list = screen.getByRole("option", { name: "Skirt" }).parentElement;
    expect(list?.contains(none)).toBe(false);
    expect(none.querySelector("svg")).not.toBeNull();
    expect(
      none.previousElementSibling?.classList.contains("lyra-select__divider"),
    ).toBe(true);
  });

  it.each([
    ["vertical", ["Legs", "Skirt", "Lugs", "No supports"]],
    ["horizontal", ["Saddles", "No supports"]],
    ["sphere", ["Legs", "Skirt", "No supports"]],
  ] as const)("should offer the supports a %s tank takes", async (shape, names) => {
    renderStyle({ shape });
    fireEvent.click(screen.getByText("No supports"));
    const options = await screen.findAllByRole("option");
    expect(options.map((o) => o.textContent)).toEqual(names);
  });

  it.each([
    ["legs", "Vertical", "Horizontal", "saddles"],
    ["lugs", "Vertical", "Horizontal", "saddles"],
    ["lugs", "Vertical", "Sphere", "legs"],
    ["skirt", "Vertical", "Sphere", "skirt"],
  ] as const)(
    "should give a tank on %s, turned from %s to %s, the nearest supports: %s",
    async (supports, from, to, fitted) => {
      const result = renderStyle({ supports });
      await pick(from, to);
      await waitFor(() => expect(result.value(path.supports)).toBe(fitted));
    },
  );

  it("should give a tank on saddles legs when it stands up", async () => {
    const result = renderStyle({
      shape: "horizontal",
      supports: "saddles",
      dimensions: { width: 200, height: 125 },
    });
    await pick("Horizontal", "Vertical");
    await waitFor(() => expect(result.value(path.supports)).toBe("legs"));
  });
});
