// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { theme } from "@synnaxlabs/lyra/theme";
import { color } from "@synnaxlabs/x";
import { fireEvent, render } from "@testing-library/react";
import type { ReactElement } from "react";
import { assert, describe, expect, it, vi } from "vitest";

import { Flow } from "@/schematic/flow";
import { Node } from "@/schematic/node";
import { Box } from "@/schematic/node/general/box";
import { Scale } from "@/schematic/node/general/scale";
import { Tank } from "@/schematic/node/vessels/tank";
import { createSynnaxWrapper } from "@/testutil";

const SynnaxWrapper = createSynnaxWrapper({ client: null });

const CONFIG_Z = schematic.nodeConfigZ;

interface FormWrapperProps {
  values: schematic.NodeConfig;
  children: ReactElement;
  onPrecisionChange?: (precision: number | undefined) => void;
}

const FormWrapper = ({
  values,
  children,
  onPrecisionChange,
}: FormWrapperProps): ReactElement => {
  const methods = Form.use<typeof CONFIG_Z>({
    values,
    schema: CONFIG_Z,
    onChange: ({ path, values }) => {
      if (path === "precision" && "precision" in values)
        onPrecisionChange?.(values.precision);
    },
  });
  return (
    <SynnaxWrapper>
      <Form.Form<typeof CONFIG_Z> {...methods}>{children}</Form.Form>
    </SynnaxWrapper>
  );
};

const checked = (el: HTMLElement): boolean => {
  assert(el instanceof HTMLInputElement);
  return el.checked;
};

// The color the swatch of the field with the label shows.
const swatchColor = (container: HTMLElement, label: string): string => {
  const item = Array.from(container.querySelectorAll(".lyra-input__item")).find(
    (el) => el.querySelector("label")?.textContent?.trim() === label,
  );
  const swatch = item?.querySelector<HTMLElement>(".lyra-color-swatch");
  assert(swatch != null, `no color field labeled ${label}`);
  return swatch.style.getPropertyValue("--pluto-swatch-color");
};

describe("scale display fields", () => {
  it("should show the scale's value and axis unless they are hidden", () => {
    const { getByRole, getByText } = render(
      <FormWrapper
        values={{ ...Node.createConfig({ variant: "scale" }), caretHidden: true }}
      >
        <Scale.spec.Form />
      </FormWrapper>,
    );
    fireEvent.click(getByText("Style"));
    expect(checked(getByRole("checkbox", { name: "Value" }))).toBe(false);
    expect(checked(getByRole("checkbox", { name: "Scale" }))).toBe(true);
  });

  it("should hide the tank's value and axis unless they are visible", () => {
    const { getByRole } = render(
      <FormWrapper
        values={{
          ...Node.createConfig({ variant: "tank" }),
          channel: 1,
          caretVisible: true,
        }}
      >
        <Tank.spec.Form />
      </FormWrapper>,
    );
    fireEvent.click(getByRole("tab", { name: "Fill" }));
    expect(checked(getByRole("checkbox", { name: "Value" }))).toBe(true);
    expect(checked(getByRole("checkbox", { name: "Scale" }))).toBe(false);
  });
});

describe("tank colors", () => {
  it("should edit the wall and the axis as separate colors", () => {
    const { container, getByRole } = render(
      <FormWrapper
        values={{
          ...Node.createConfig({ variant: "tank" }),
          channel: 1,
          strokeColor: { type: "fixed", value: color.construct("#ff0000") },
          axisColor: { type: "fixed", value: color.construct("#00ff00") },
        }}
      >
        <Tank.spec.Form />
      </FormWrapper>,
    );
    expect(swatchColor(container, "Stroke")).toBe("#ff0000");
    fireEvent.click(getByRole("tab", { name: "Fill" }));
    expect(swatchColor(container, "Axis")).toBe("#00ff00");
  });
});

describe("Auto level color", () => {
  const LIGHT = theme.themeZ.parse(theme.SYNNAX_LIGHT);
  const levelOver = (wall: color.Color): string =>
    color.cssString(color.over(wall, LIGHT.colors.gray.l0, Flow.TINT.level));

  const shownFor = (strokeColor?: string): string => {
    const { container, getByRole } = render(
      <FormWrapper
        values={{
          ...Node.createConfig({ variant: "tank" }),
          channel: 1,
          strokeColor:
            strokeColor == null
              ? undefined
              : { type: "fixed", value: color.construct(strokeColor) },
        }}
      >
        <Tank.spec.Form />
      </FormWrapper>,
    );
    fireEvent.click(getByRole("tab", { name: "Fill" }));
    return swatchColor(container, "Level");
  };

  it("should show the tint of the default color for a tank with no color", () => {
    expect(shownFor()).toBe(levelOver(theme.symbolColor(LIGHT)));
  });

  it("should show the tint of the color of the wall", () => {
    expect(shownFor("#336699")).toBe(levelOver(theme.symbolColor(LIGHT, "#336699")));
  });
});

describe("box border radius", () => {
  it("should show one border radius field and no corner fields", () => {
    const { getByText, queryByText } = render(
      <FormWrapper values={Node.createConfig({ variant: "box" })}>
        <Box.spec.Form />
      </FormWrapper>,
    );
    expect(getByText("Border radius")).toBeTruthy();
    expect(queryByText("X border radius")).toBeNull();
  });
});

const precisionInput = (container: HTMLElement): HTMLInputElement => {
  const item = Array.from(container.querySelectorAll(".lyra-input__item")).find(
    (el) => el.querySelector("label")?.textContent?.trim() === "Precision",
  );
  const input = item?.querySelector("input");
  assert(input != null);
  return input;
};

describe("precision", () => {
  it("should show 2 places when the precision is absent", () => {
    const { container } = render(
      <FormWrapper values={Node.createConfig({ variant: "scale" })}>
        <Scale.spec.Form tab="telemetry" onTabChange={vi.fn()} />
      </FormWrapper>,
    );
    expect(precisionInput(container).value).toBe("2");
  });

  it("should show an explicit precision of 0", () => {
    const { container } = render(
      <FormWrapper
        values={{ ...Node.createConfig({ variant: "scale" }), precision: 0 }}
      >
        <Scale.spec.Form tab="telemetry" onTabChange={vi.fn()} />
      </FormWrapper>,
    );
    expect(precisionInput(container).value).toBe("0");
  });

  it("should round a typed fraction to a whole number", () => {
    const onPrecisionChange = vi.fn();
    const { getByText } = render(
      <FormWrapper
        values={Node.createConfig({ variant: "scale" })}
        onPrecisionChange={onPrecisionChange}
      >
        <Scale.spec.Form tab="telemetry" onTabChange={vi.fn()} />
      </FormWrapper>,
    );
    const input = getByText("Precision")
      .closest(".lyra-input__item")
      ?.querySelector("input");
    assert(input != null);
    fireEvent.change(input, { target: { value: "2.6" } });
    fireEvent.blur(input);
    expect(onPrecisionChange).toHaveBeenLastCalledWith(3);
  });
});
