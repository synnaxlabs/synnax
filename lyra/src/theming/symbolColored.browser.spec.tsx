// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { CSS } from "@/css";
import { computed, renderThemed, resolve } from "@/styletest";
import { Theming } from "@/theming";

const COLOR = CSS.variable("symbol-color");
const FALLBACK = CSS.variable("symbol-seed");

const strokeOf = async (style: Record<string, string> = {}): Promise<string> => {
  const { container } = await renderThemed(
    <i className={CSS.symbolColored} style={style} />,
  );
  return computed(container.querySelector("i") as HTMLElement, "stroke");
};

const { l10, l11 } = Theming.SYNNAX_LIGHT.colors.gray;

describe("a symbol colored element", () => {
  it("should draw the default color of a symbol while it has no color", async () => {
    const stroke = await strokeOf();
    expect(stroke).toBe(resolve("var(--pluto-gray-l10)", "stroke"));
    expect(stroke).not.toBe("none");
  });

  it("should snap a gray of its own to the extreme, though it is the default gray", async () => {
    const stroke = await strokeOf({ [COLOR]: color.rgbString(l10) });
    const lightness = Number(/^oklch\(([\d.]+)/.exec(stroke)?.[1]);
    expect(lightness).toBeLessThan(0.1);
  });

  it("should draw its fallback color before the default", async () => {
    const channels = color.rgbString(l11);
    const stroke = await strokeOf({ [FALLBACK]: channels });
    expect(stroke).toBe(await strokeOf({ [COLOR]: channels }));
    expect(stroke).not.toBe(await strokeOf());
  });
});
