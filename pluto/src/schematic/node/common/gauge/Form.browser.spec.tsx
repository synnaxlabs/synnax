// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { color, deep, id } from "@synnaxlabs/x";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import type { ComponentProps, FC, PropsWithChildren } from "react";
import { beforeAll, describe, expect, it, vi } from "vitest";
import type { z } from "zod";

import { Gauge } from "@/schematic/node/general/gauge";
import { Scale } from "@/schematic/node/general/scale";
import { createAsyncSynnaxWrapper, pickOption, renderForm } from "@/testutil";

const client = createTestClient();
const gaugePath = deep.path<schematic.GaugeNodeConfig>();
const scalePath = deep.path<schematic.ScaleNodeConfig>();

type Tab = ComponentProps<typeof Gauge.spec.Form>["tab"];

const LIMITS: color.Scale = {
  bands: [
    {
      key: "high",
      threshold: 80,
      color: color.construct("#ff0000"),
      flashing: false,
      normal: false,
    },
  ],
  smooth: false,
};
const BLUE = { type: "fixed", value: color.construct("#0000ff") } as const;
const CLEAR = { type: "fixed", value: color.TRANSPARENT } as const;

describe("Gauge form", () => {
  let wrapper: FC<PropsWithChildren>;
  beforeAll(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
  });

  const renderGauge = (
    config: Omit<z.input<typeof schematic.gaugeNodeConfigZ>, "variant"> = {},
    tab: Tab = "style",
  ) =>
    renderForm(
      <Gauge.spec.Form tab={tab} onTabChange={vi.fn()} />,
      schematic.gaugeNodeConfigZ.parse({ variant: "gauge", ...config }),
      schematic.gaugeNodeConfigZ,
      wrapper,
    );

  const renderScale = (
    config: Omit<z.input<typeof schematic.scaleNodeConfigZ>, "variant"> = {},
  ) =>
    renderForm(
      <Scale.spec.Form tab="style" onTabChange={vi.fn()} />,
      schematic.scaleNodeConfigZ.parse({ variant: "scale", ...config }),
      schematic.scaleNodeConfigZ,
      wrapper,
    );

  const input = (label: string): HTMLInputElement => {
    const el = screen
      .getByText(label)
      .closest(".lyra-input__item")
      ?.querySelector("input");
    if (el == null) throw new Error(`expected an input for ${label}`);
    return el;
  };

  const type = (label: string, text: string): void => {
    const el = input(label);
    fireEvent.change(el, { target: { value: text } });
    fireEvent.blur(el);
  };

  const shown = (label: string): boolean => screen.queryByText(label) != null;

  it("should store the shape that a person picks", () => {
    const { value } = renderGauge();
    fireEvent.click(screen.getByRole("button", { name: "180°" }));
    expect(value(gaugePath.shape)).toBe("half");
  });

  describe("size", () => {
    const styleAfter = (
      size: schematic.ComponentSize,
      name: string,
      style?: schematic.LabelConfig["textStyle"],
    ): unknown => {
      const { value, unmount } = renderGauge({
        size,
        label: style == null ? {} : { textStyle: style },
      });
      fireEvent.click(screen.getByRole("button", { name }));
      const next = value(gaugePath.label.textStyle);
      unmount();
      return next;
    };

    it("should grow the name with the gauge, and back", async () => {
      const styles = await client.textStyles.retrieve({});
      const named = (name: string) => ({
        type: "named",
        key: styles.find((s) => s.name === name)?.key,
      });
      const small = styleAfter("medium", "S");
      expect(small).toEqual(named("Note"));
      const { value } = renderGauge();
      for (const [size, name] of [
        ["XS", "Note"],
        ["M", "Label"],
        ["L", "Heading"],
        ["XL", "Heading"],
        ["S", "Note"],
      ]) {
        fireEvent.click(screen.getByRole("button", { name: size }));
        expect(value(gaugePath.label.textStyle)).toEqual(named(name));
      }
    });

    it("should keep a style that a person picked for the name", () => {
      const fixed = { type: "fixed", size: 20, weight: 700 } as const;
      expect(styleAfter("medium", "XL", fixed)).toEqual(fixed);
    });
  });

  describe("widths", () => {
    it.each([
      ["no color and no redline", {}, [true, false]],
      ["a redline", { redline: LIMITS }, [false, true]],
      ["a color and a redline", { barColor: BLUE, redline: LIMITS }, [true, true]],
      [
        "a clear color and a redline",
        { barColor: CLEAR, redline: LIMITS },
        [false, true],
      ],
    ] as const)(
      "should show the width of each track with %s",
      (_, config, expected) => {
        renderGauge(config);
        expect([shown("Bar width"), shown("Redline width")]).toEqual(expected);
      },
    );

    it("should be automatic until a person types one", () => {
      const { value } = renderGauge({ barColor: BLUE, redline: LIMITS });
      expect(input("Bar width").value).toBe("");
      type("Bar width", "9");
      type("Redline width", "3");
      expect(value(gaugePath.barWidth)).toBe(9);
      expect(value(gaugePath.redlineWidth)).toBe(3);
      type("Bar width", "");
      expect(value(gaugePath.barWidth)).toBeUndefined();
    });
  });

  describe("scale", () => {
    it("should show the numbers around a gauge only when a person asks", () => {
      const { value } = renderGauge();
      expect(screen.getByRole<HTMLInputElement>("checkbox").checked).toBe(false);
      fireEvent.click(screen.getByRole("checkbox", { name: "Scale" }));
      expect(value(gaugePath.scaleVisible)).toBe(true);
    });

    it("should show the readout and the numbers of a scale until a person hides them", () => {
      const { value } = renderScale();
      for (const name of ["Readout", "Scale"]) {
        const box = screen.getByRole<HTMLInputElement>("checkbox", { name });
        expect(box.checked).toBe(true);
        fireEvent.click(box);
      }
      expect(value(scalePath.readoutHidden)).toBe(true);
      expect(value(scalePath.scaleHidden)).toBe(true);
    });

    it.each(["tiny", "small"] as const)(
      "should not offer numbers on a %s gauge or scale",
      (size) => {
        const gauge = renderGauge({ size });
        expect(screen.queryByRole("checkbox", { name: "Scale" })).toBeNull();
        gauge.unmount();
        renderScale({ size });
        expect(screen.queryByRole("checkbox", { name: "Scale" })).toBeNull();
      },
    );

    it("should store the length of a scale", () => {
      const { value } = renderScale();
      type("Length", "240");
      expect(value(scalePath.length)).toBe(240);
      // The Core refuses a scale with no length.
      type("Length", "0");
      expect(value(scalePath.length)).toBe(1);
    });
  });

  describe("telemetry", () => {
    const createChannel = async (unit = "") =>
      await client.channels.create({
        name: `gauge_${id.create()}`,
        dataType: DataType.FLOAT64,
        virtual: true,
        unit,
      });

    it("should store a picked target, and 0 when a person clears it", async () => {
      const target = await createChannel();
      const { value } = renderGauge({}, "telemetry");
      const buttons = await screen.findAllByRole("button", { name: /channel/i });
      fireEvent.click(buttons[1]);
      await pickOption(target.name, "Search channels...");
      await waitFor(() => expect(value(gaugePath.targetChannel)).toBe(target.key));
      fireEvent.click(await screen.findByLabelText(`Clear ${target.name}`));
      await waitFor(() => expect(value(gaugePath.targetChannel)).toBe(0));
    });

    it("should convert the range and the redline to the unit that a person picks", async () => {
      const ch = await createChannel("psi");
      const { value } = renderGauge(
        { channel: ch.key, redline: LIMITS, bounds: { lower: 0, upper: 100 } },
        "telemetry",
      );
      fireEvent.click(await screen.findByRole("button", { name: /^Unit / }));
      fireEvent.click(await screen.findByRole("option", { name: /^kPa/ }));
      await waitFor(() => expect(value(gaugePath.units)).toBe("kPa"));
      expect(value(gaugePath.bounds.upper)).toBeCloseTo(689.476, 3);
      const redline = value(gaugePath.redline) as color.Scale;
      expect(redline.bands[0].threshold).toBeCloseTo(551.581, 3);
    });
  });
});
