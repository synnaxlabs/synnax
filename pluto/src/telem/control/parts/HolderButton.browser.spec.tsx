// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { computed, resolve } from "@synnaxlabs/lyra/styletest";
import { Theming } from "@synnaxlabs/lyra/theming";
import { color } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";

import { HolderButton } from "@/telem/control/parts/HolderButton";
import type { Holder } from "@/telem/control/parts/store";

const ORANGE = "#E9A23B";
const PURGE: Holder = {
  key: "purge",
  colorKey: "purge",
  name: "Purge sequence",
  person: false,
  mine: false,
  absolute: false,
  authority: 100,
  color: color.construct(ORANGE),
};
const YOU: Holder = {
  ...PURGE,
  key: "self",
  mine: true,
  person: true,
  color: undefined,
};

const BLUE = "var(--pluto-primary-z)";
const NONE = "transparent";

const onHover = (tone: string): string =>
  `color-mix(in srgb, ${tone} 22%, var(--pluto-gray-l1))`;

describe.each([
  ["light", Theming.SYNNAX_LIGHT],
  ["dark", Theming.SYNNAX_DARK],
])("telem/control/parts/HolderButton in the %s theme", (_, theme) => {
  const mount = async (holder: Holder | null): Promise<Element> => {
    const { getByRole } = await render(
      <Theming.Provider theme={theme}>
        <HolderButton holder={holder} aria-label="holder" />
      </Theming.Provider>,
    );
    return getByRole("button").element();
  };

  /** Checks the fill, the line of the box, and the color of the icon. */
  const expectLook = async (
    el: Element,
    fill: string,
    line: string,
    icon: string,
  ): Promise<void> => {
    await expect
      .poll(() => computed(el, "background-color"))
      .toBe(resolve(fill, "background-color"));
    await expect.poll(() => computed(el, "border-top-color")).toBe(resolve(line));
    expect(computed(el, "color")).toBe(resolve(icon));
  };

  it.each<[string, Holder | null, string, string, string]>([
    [
      "an empty box for nobody",
      null,
      "var(--pluto-gray-l1)",
      "var(--pluto-gray-l6)",
      "var(--pluto-gray-l9)",
    ],
    [
      "a line box for another",
      PURGE,
      "var(--pluto-gray-l1)",
      "var(--pluto-gray-l6)",
      ORANGE,
    ],
    [
      "a full box for absolute control of another",
      { ...PURGE, absolute: true },
      ORANGE,
      ORANGE,
      "var(--pluto-gray-l0)",
    ],
    ["no box for this schematic", YOU, NONE, NONE, BLUE],
    [
      "a full box for absolute control of this schematic",
      { ...YOU, absolute: true },
      BLUE,
      BLUE,
      "var(--pluto-text-on-primary)",
    ],
  ])("should draw %s", async (_, holder, fill, line, icon) => {
    const el = await mount(holder);
    await expectLook(el, fill, line, icon);
    const { width, height } = el.getBoundingClientRect();
    expect({ width, height }).toEqual({ width: 20, height: 20 });
  });

  it.each<[string, Holder | null, string]>([
    ["nobody", null, "var(--pluto-gray-l9)"],
    ["another", PURGE, ORANGE],
    ["this schematic", YOU, BLUE],
  ])(
    "should draw a box in the color of %s under the pointer",
    async (_, holder, tone) => {
      const el = await mount(holder);
      await userEvent.hover(el);
      await expectLook(el, onHover(tone), tone, tone);
    },
  );

  it("should keep a full box under the pointer", async () => {
    const el = await mount({ ...PURGE, absolute: true });
    await userEvent.hover(el);
    await expectLook(el, ORANGE, ORANGE, "var(--pluto-gray-l0)");
  });
});
