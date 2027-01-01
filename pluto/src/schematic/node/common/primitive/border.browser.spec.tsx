// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { renderThemed } from "@synnaxlabs/lyra/styletest";
import type { CSSProperties, ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { CSS } from "@/css";
import { Button } from "@/schematic/node/general/button";
import { Input } from "@/schematic/node/general/input";
import { Readout } from "@/schematic/node/general/readout";
import { Select } from "@/schematic/node/general/select";
import { Setpoint } from "@/schematic/node/general/setpoint";

// A width that no theme sets, so a border that follows the theme stands out.
const THEMED: CSSProperties = { [CSS.variable("border-width")]: "3px" };

const SYMBOLS: [string, ReactElement][] = [
  [
    "button",
    <Button.spec.Preview
      {...schematic.buttonNodeConfigZ.parse({ variant: "button" })}
    />,
  ],
  [
    "input",
    <Input.spec.Preview {...schematic.inputNodeConfigZ.parse({ variant: "input" })} />,
  ],
  [
    "select",
    <Select.spec.Preview
      {...schematic.selectNodeConfigZ.parse({ variant: "select" })}
    />,
  ],
  [
    "setpoint",
    <Setpoint.spec.Preview
      {...schematic.setpointNodeConfigZ.parse({ variant: "setpoint", step: 1 })}
    />,
  ],
  [
    "readout",
    <Readout.spec.Preview
      {...schematic.readoutNodeConfigZ.parse({ variant: "readout" })}
    />,
  ],
];

// Every border width that the elements draw, without the sides that draw none.
const widthsOf = (container: Element): number[] =>
  [...container.querySelectorAll("*")].flatMap((el) => {
    const style = getComputedStyle(el);
    return (["Top", "Right", "Bottom", "Left"] as const)
      .filter((side) => style[`border${side}Style`] !== "none")
      .map((side) => parseFloat(style[`border${side}Width`]))
      .filter((width) => width > 0);
  });

describe("the borders of a symbol", () => {
  it.each(SYMBOLS)("should be 1px wide on a %s on every screen", async (_, symbol) => {
    const { container } = await renderThemed(<div style={THEMED}>{symbol}</div>);
    const widths = widthsOf(container);
    expect(widths.length).toBeGreaterThan(0);
    expect(new Set(widths)).toEqual(new Set([1]));
  });
});
