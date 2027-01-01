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
import { computed, renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import { Theming } from "@synnaxlabs/lyra/theming";
import { deep, type location } from "@synnaxlabs/x";
import { fireEvent, render, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Node } from "@/schematic/node";
import { TextBox } from "@/schematic/node/general/textBox";
import { createSynnaxWrapper } from "@/testutil";

const CONFIG_Z = schematic.textBoxNodeConfigZ;
const path = deep.path<schematic.TextBoxNodeConfig>();
const SynnaxWrapper = createSynnaxWrapper({ client: null });
const NOOP = (): void => {};
const { l11 } = Theming.SYNNAX_LIGHT.colors.gray;

const Rendered = (): ReactElement | null => {
  const config = Form.useFieldValue(path);
  if (config == null) return null;
  return (
    <TextBox.spec.Node
      nodeKey="text"
      selected={false}
      config={config}
      name=""
      onNameChange={NOOP}
      onConfigChange={NOOP}
    />
  );
};

const FormAndSymbol = (): ReactElement => {
  const methods = Form.use<typeof CONFIG_Z>({
    values: Node.createConfig({ variant: "text_box", value: "Text" }),
    schema: CONFIG_Z,
  });
  return (
    <SynnaxWrapper>
      <Form.Form<typeof CONFIG_Z> {...methods}>
        <TextBox.spec.Form />
        <Rendered />
      </Form.Form>
    </SynnaxWrapper>
  );
};

const textBox = (): HTMLElement => {
  const el = document.querySelector<HTMLElement>(".pluto-text-box");
  if (el == null) throw new Error("text box not rendered");
  return el;
};

const ORIENTATIONS: Array<
  [orientation: location.Outer, button: string, writingMode: string]
> = [
  ["top", "Top", "vertical-rl"],
  ["bottom", "Bottom", "vertical-rl"],
  ["right", "Right", "horizontal-tb"],
  ["left", "Left", "horizontal-tb"],
];

describe("TextBoxForm orientation", () => {
  it("should render a new text box from the left", () => {
    render(<FormAndSymbol />);
    expect(textBox().classList).toContain("lyra--location-left");
    expect(getComputedStyle(textBox()).writingMode).toBe("horizontal-tb");
  });

  it.each(ORIENTATIONS)(
    "should turn the rendered text box to the %s",
    (orientation, button, writingMode) => {
      render(<FormAndSymbol />);
      fireEvent.click(screen.getByRole("button", { name: "Top" }));
      fireEvent.click(screen.getByRole("button", { name: button }));
      expect(textBox().classList).toContain(`lyra--location-${orientation}`);
      expect(getComputedStyle(textBox()).writingMode).toBe(writingMode);
    },
  );

  it("should turn the text upside down at the bottom", () => {
    render(<FormAndSymbol />);
    fireEvent.click(screen.getByRole("button", { name: "Bottom" }));
    expect(getComputedStyle(textBox()).transform).toBe("matrix(-1, 0, 0, -1, 0, 0)");
  });
});

describe("the color of a text box", () => {
  it("should read in the brightest ink while it has no color", async () => {
    const picked = { type: "fixed", value: l11 } as const;
    const boxes = [undefined, picked].map((textColor, i) => (
      <TextBox.spec.Node
        key={i}
        nodeKey={`${i}`}
        selected={false}
        config={Node.createConfig({ variant: "text_box", value: "Text", textColor })}
        name=""
        onNameChange={NOOP}
        onConfigChange={NOOP}
      />
    ));
    const { container } = await renderThemed(<SynnaxWrapper>{boxes}</SynnaxWrapper>);
    const [unset, brightest] = Array.from(
      container.querySelectorAll(".pluto-text-box .pluto-symbol__label"),
      (el) => computed(el, "color"),
    );
    expect(unset).toBe(brightest);
    expect(unset).not.toBe(resolve("var(--pluto-gray-l10)"));
  });
});
