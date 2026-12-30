// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { theme } from "@synnaxlabs/lyra/theme";
import { color, DataType, deep, id } from "@synnaxlabs/x";
import { fireEvent, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Edge } from "@/schematic/edge";
import { createAsyncSynnaxWrapper, renderForm, renderFormSuspended } from "@/testutil";
import type { Properties } from "@/vis/properties";

const path = deep.path<schematic.PipeEdgeConfig>();

const { pipe: PIPE } = Edge.REGISTRY;

const CONFIG = PIPE.defaultConfig();

const RED = color.construct("#ff0000");
const LIGHT = theme.themeZ.parse(theme.SYNNAX_LIGHT);

const renderPipeForm = (config: schematic.PipeEdgeConfig, tab?: Properties.TabKey) =>
  renderForm(<PIPE.Form tab={tab} />, config, PIPE.configZ);

const input = (container: HTMLElement): HTMLInputElement => {
  const field = container.querySelector<HTMLInputElement>("input[type='text']");
  if (field == null) throw new Error("expected a numeric input");
  return field;
};

describe("Segmented form", () => {
  it("should write a typed color as a fixed color reference", async () => {
    const { getAllByLabelText, value } = renderPipeForm(CONFIG);
    const hex = getAllByLabelText("Color").find(
      (el): el is HTMLInputElement => el instanceof HTMLInputElement,
    );
    if (hex == null) throw new Error("expected a color input");
    fireEvent.change(hex, { target: { value: "ff0000" } });
    await waitFor(() =>
      expect(value(path.strokeColor)).toEqual({
        type: "fixed",
        value: color.construct("#ff0000"),
      }),
    );
  });

  it.each([
    ["vacuum", false],
    ["power", true],
    ["capillary", true],
  ] as const)("shows only the style fields %s draws", (variant, color) => {
    const spec = Edge.resolveSpec(variant);
    const { queryByText } = renderForm(
      <spec.Form />,
      spec.defaultConfig(),
      spec.configZ,
    );
    expect(queryByText("Color") != null).toBe(color);
    expect(queryByText("Glow")).toBeNull();
  });

  it.each([8, 0])(
    "sets a nominal rate of %i without changing the contents",
    async (upper) => {
      const contents = schematic.stateBindingZ.parse({
        key: "contents",
        source: { type: "local", value: 2 },
      });
      const wrapper = await createAsyncSynnaxWrapper({ client: createTestClient() });
      const { findByLabelText, findByText, value } = await renderFormSuspended(
        <PIPE.Form tab="telemetry" />,
        {
          ...CONFIG,
          states: [
            contents,
            schematic.stateBindingZ.parse({
              key: "flow",
              source: { type: "local", value: 5 },
            }),
          ],
        },
        PIPE.configZ,
        wrapper,
      );
      const field = await findByLabelText("Nominal");
      fireEvent.change(field, { target: { value: String(upper) } });
      fireEvent.blur(field);
      const rate = await findByLabelText("Value", { selector: "input" });
      fireEvent.change(rate, { target: { value: "-4" } });
      fireEvent.blur(rate);
      await waitFor(() =>
        expect(schematic.stateBindingZ.array().parse(value(path.states))).toMatchObject(
          [
            contents,
            {
              key: "flow",
              source: { type: "local", value: -4 },
              bounds: { upper },
            },
          ],
        ),
      );
      fireEvent.click(await findByText("Reset"));
      expect(value(path.states)).toEqual([
        contents,
        schematic.stateBindingZ.parse({
          key: "flow",
          source: { type: "local", value: -4 },
        }),
      ]);
      expect(field).toHaveProperty("value", "100");
    },
  );

  it.each([
    { dataType: DataType.BOOLEAN, rated: false },
    { dataType: DataType.UINT8, rated: false },
    { dataType: DataType.FLOAT32, rated: true },
  ])(
    "should show a nominal rate for a $dataType channel = $rated",
    async ({ dataType, rated }) => {
      const client = createTestClient();
      const { key, name } = await client.channels.create({
        name: `form_${id.create()}`,
        dataType,
        virtual: true,
      });
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { findByText, queryByLabelText, queryByText } = await renderFormSuspended(
        <PIPE.Form tab="telemetry" />,
        {
          ...CONFIG,
          states: [
            schematic.stateBindingZ.parse({
              key: "flow",
              source: { type: "channel", key },
              bounds: { lower: 0, upper: 8 },
            }),
          ],
        },
        PIPE.configZ,
        wrapper,
      );
      await findByText(name);
      await waitFor(() => {
        expect(queryByLabelText("Nominal") != null).toBe(rated);
        expect(queryByText("Reset") != null).toBe(rated);
      });
    },
  );

  it("should show the default stroke width of a new edge", () => {
    const { container } = renderPipeForm(CONFIG);
    expect(input(container).value).toBe("2");
  });

  it("should show the stroke width of an edge that has one", () => {
    const { container } = renderPipeForm({ ...CONFIG, strokeWidth: 6 });
    expect(input(container).value).toBe("6");
  });

  it("should write a changed stroke width to the config", async () => {
    const { container, value } = renderPipeForm(CONFIG);
    const field = input(container);
    fireEvent.change(field, { target: { value: "6" } });
    fireEvent.blur(field);
    await waitFor(() => expect(value(path.strokeWidth)).toBe(6));
  });

  it.each([
    { name: "above the maximum", typed: "21", expected: 20 },
    { name: "below the minimum", typed: "0", expected: 1 },
    { name: "with a fraction", typed: "2.6", expected: 3 },
  ])("should round and clamp a stroke width $name", async ({ typed, expected }) => {
    const { container, value } = renderPipeForm(CONFIG);
    const field = input(container);
    fireEvent.change(field, { target: { value: typed } });
    fireEvent.blur(field);
    await waitFor(() => expect(value(path.strokeWidth)).toBe(expected));
  });

  it("should write the text of the label", async () => {
    const { getByLabelText, value } = renderPipeForm(CONFIG, "label");
    fireEvent.change(getByLabelText("Text"), { target: { value: "N2" } });
    await waitFor(() => expect(value(path.label.text)).toBe("N2"));
  });

  it.each([
    { variant: "pipe", drawn: "in the color of the line", shown: RED },
    { variant: "vacuum", drawn: "in gray", shown: LIGHT.colors.gray.l10 },
  ] as const)(
    "should show Auto $drawn for the label of a colored $variant line",
    ({ variant, shown }) => {
      const spec = Edge.resolveSpec(variant);
      const { container } = renderForm(
        <spec.Form tab="label" />,
        { ...spec.defaultConfig(), strokeColor: { type: "fixed", value: RED } },
        spec.configZ,
      );
      const swatch = container.querySelector<HTMLElement>(".lyra-color-swatch");
      expect(swatch?.style.getPropertyValue("--pluto-swatch-color")).toBe(
        color.cssString(shown),
      );
    },
  );

  it("should show an automatic path with no reset", () => {
    const { getByText, queryByText } = renderPipeForm(CONFIG, "arrange");
    expect(getByText("Automatic")).toBeTruthy();
    expect(queryByText("Reset")).toBeNull();
  });

  it("should reset a manual path so that the router draws it", async () => {
    const { getByText, value } = renderPipeForm(
      {
        ...CONFIG,
        bends: [{ x: 40, y: 0 }],
        segments: [{ direction: "x", length: 20 }],
      },
      "arrange",
    );
    expect(getByText("Manual")).toBeTruthy();
    fireEvent.click(getByText("Reset"));
    await waitFor(() => {
      expect(value(path.bends)).toEqual([]);
      expect(value(path.segments)).toEqual([]);
    });
    expect(getByText("Automatic")).toBeTruthy();
  });
});
