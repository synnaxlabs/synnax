// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type color, table, type text } from "@synnaxlabs/client";
import { theme } from "@synnaxlabs/lyra/theme";
import { color as xcolor, location } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Cell } from "@/table/cells";

const RED: color.Ref = { type: "fixed", value: xcolor.construct("#ff0000") };
const KEY = "0d3c9a2e-5b7f-4c1d-8e6a-1f2b3c4d5e6f";

const TEXT_STYLE = { type: "fixed", size: 21, weight: 600 } as const;

const parse = (config: Record<string, unknown>): table.CellConfig =>
  table.cellConfigZ.parse(config);

const READOUT = table.CELL_CONFIG_SCHEMAS.readout.parse({
  variant: "readout",
  channel: 5,
  units: "psi",
  textStyle: TEXT_STYLE,
  enumeration: KEY,
  stalenessTimeout: 7_000_000_000,
  textColor: RED,
});

/** A config of each variant with a value in every field that another variant has. */
const CONFIGS: Record<Cell.Variant, table.CellConfig> = {
  text: parse({
    variant: "text",
    value: "Heater",
    textStyle: TEXT_STYLE,
    textColor: RED,
  }),
  readout: READOUT,
  button: parse({
    variant: "button",
    commandChannel: 6,
    stateChannel: 5,
    enumeration: KEY,
    stalenessTimeout: 7_000_000_000,
    label: "Vent",
    onClickDelay: 9,
    fillColor: RED,
  }),
  switch: parse({
    variant: "switch",
    commandChannel: 6,
    stateChannel: 5,
    stalenessTimeout: 7_000_000_000,
    onClickDelay: 9,
    fillColor: RED,
  }),
  setpoint: parse({
    variant: "setpoint",
    commandChannel: 6,
    stateChannel: 5,
    units: "psi",
    step: 5,
    level: "h3",
    stalenessTimeout: 7_000_000_000,
    onClickDelay: 9,
    fillColor: RED,
  }),
  select: parse({
    variant: "select",
    commandChannel: 6,
    stateChannel: 5,
    enumeration: KEY,
    units: "psi",
    stalenessTimeout: 7_000_000_000,
    onClickDelay: 9,
    fillColor: RED,
  }),
};

const VARIANTS = Object.keys(Cell.REGISTRY) as Cell.Variant[];
const PAIRS = VARIANTS.flatMap((from) => VARIANTS.map((to) => [from, to] as const));

const isControl = (config: table.CellConfig): boolean => "commandChannel" in config;
const shownChannel = (config: table.CellConfig): number | undefined => {
  if ("channel" in config) return config.channel;
  return "stateChannel" in config ? config.stateChannel : undefined;
};

describe("Cell.changeConfig", () => {
  it.each(PAIRS)("should make a valid config from a %s to a %s", (from, to) => {
    const changed = Cell.changeConfig(CONFIGS[from], to);
    expect(changed.variant).toBe(to);
    expect(table.cellConfigZ.parse(changed)).toEqual(changed);
  });

  it.each(PAIRS)("should command from a %s to a %s only what it did", (from, to) => {
    const changed = Cell.changeConfig(CONFIGS[from], to);
    if (!("commandChannel" in changed)) return;
    expect(changed.commandChannel).toBe(isControl(CONFIGS[from]) ? 6 : 0);
  });

  it.each(PAIRS)("should keep the shown channel from a %s to a %s", (from, to) => {
    const before = shownChannel(CONFIGS[from]);
    const after = shownChannel(Cell.changeConfig(CONFIGS[from], to));
    if (after != null) expect(after).toBe(before ?? 0);
  });

  it.each(PAIRS)("should keep each field that a %s and a %s share", (from, to) => {
    const changed: Record<string, unknown> = {
      ...Cell.changeConfig(CONFIGS[from], to),
    };
    const moved = new Set(["variant", "channel", "stateChannel", "fillColor"]);
    if (from === "readout" && to === "select") moved.add("units");
    for (const [field, value] of Object.entries(CONFIGS[from]))
      if (field in changed && !moved.has(field)) expect(changed[field]).toEqual(value);
  });

  it.each([
    ["without names", null, "psi"],
    ["with names, which ignores them", KEY, ""],
  ])("should give a select the units of a readout %s", (_, enumeration, units) => {
    const readout = parse({ variant: "readout", units: "psi", enumeration });
    expect(Cell.changeConfig(readout, "select").units).toBe(units);
  });

  it.each(PAIRS)("should keep a control color from a %s to a %s only", (from, to) => {
    const changed = Cell.changeConfig(CONFIGS[from], to);
    if (!("fillColor" in changed)) return;
    expect(changed.fillColor).toEqual(isControl(CONFIGS[from]) ? RED : undefined);
  });
});

describe("Cell.changeConfig of the text style", () => {
  it.each([
    ["text", "readout"],
    ["readout", "text"],
  ] as const)(
    "should move a %s on the style that it starts with to the one of a %s",
    (from, to) => {
      const { textStyle } = Cell.changeConfig(Cell.defaultConfig(from), to);
      expect(textStyle).toEqual(Cell.defaultConfig(to).textStyle);
      expect(textStyle).not.toEqual(Cell.defaultConfig(from).textStyle);
    },
  );

  it("should keep a style that no type of cell starts with", () => {
    const textStyle: text.Ref = { type: "named", key: KEY };
    const config = { ...Cell.defaultConfig("text"), textStyle };
    expect(Cell.changeConfig(config, "readout").textStyle).toEqual(textStyle);
  });

  it("should keep the style that the other type starts with", () => {
    const { textStyle } = Cell.defaultConfig("readout");
    const config = { ...Cell.defaultConfig("text"), textStyle };
    expect(Cell.changeConfig(config, "readout").textStyle).toEqual(textStyle);
  });
});

describe("Cell.defaultPlace", () => {
  it.each(VARIANTS)("should center the content of a new %s", (variant) => {
    const config = Cell.defaultConfig(variant);
    expect(Cell.defaultPlace(config, false)).toEqual(location.CENTER);
  });

  it("should put a number at the left of its sparkline while it shows", () => {
    const config = { variant: "readout", sparkline: { visible: true } };
    expect(Cell.defaultPlace(parse(config), false)).toEqual(location.CENTER_LEFT);
  });

  it("should center a name, which hides its sparkline", () => {
    const sparkline = { visible: true };
    const config = { variant: "readout", enumeration: KEY, sparkline };
    expect(Cell.defaultPlace(parse(config), false)).toEqual(location.CENTER);
  });

  it("should center text, which hides its sparkline", () => {
    const config = { variant: "readout", sparkline: { visible: true } };
    expect(Cell.defaultPlace(parse(config), true)).toEqual(location.CENTER);
  });
});

describe("Cell.lossesOf", () => {
  it.each(VARIANTS)("should lose nothing from a new %s", (from) => {
    const config = Cell.defaultConfig(from);
    expect(VARIANTS.flatMap((to) => Cell.lossesOf(config, to))).toEqual([]);
  });

  it.each(VARIANTS)("should lose nothing when a %s stays one", (variant) => {
    expect(Cell.lossesOf(CONFIGS[variant], variant)).toEqual([]);
  });

  it.each([
    ["text", "readout", ["text"]],
    ["readout", "text", ["channel", "enumeration", "units"]],
    ["readout", "select", []],
    ["button", "switch", ["label", "enumeration"]],
    ["button", "select", ["label"]],
    ["setpoint", "readout", ["command channel", "step"]],
    ["setpoint", "switch", ["units", "step"]],
    ["setpoint", "text", ["state channel", "command channel", "units", "step"]],
    ["select", "setpoint", ["enumeration"]],
  ] as const)("should name what a %s loses as a %s", (from, to, losses) => {
    expect(Cell.lossesOf(CONFIGS[from], to)).toEqual(losses);
  });
});

describe("Cell.haulVariant", () => {
  it("should read the variant that a drag carries", () => {
    const items = [Cell.createHaulItem("setpoint")];
    expect(Cell.haulVariant(items)).toBe("setpoint");
    expect(Cell.canDropVariant({ source: { key: "s", type: "s" }, items })).toBe(true);
  });

  it("should read nothing from another drag", () => {
    const items = [{ key: "text", type: "channel" }];
    expect(Cell.haulVariant(items)).toBeUndefined();
    expect(Cell.canDropVariant({ source: { key: "s", type: "s" }, items })).toBe(false);
  });
});

describe("Cell.clearContent", () => {
  it("should empty the text of a text cell and keep its style", () => {
    expect(Cell.clearContent(CONFIGS.text)).toEqual({ ...CONFIGS.text, value: "" });
  });

  it("should empty the label of a button and keep its settings", () => {
    expect(Cell.clearContent(CONFIGS.button)).toEqual({
      ...CONFIGS.button,
      commandChannel: 0,
      stateChannel: 0,
      label: "",
    });
  });

  it.each(VARIANTS)("should keep a %s valid, with no channel", (variant) => {
    const cleared = Cell.clearContent(CONFIGS[variant]);
    expect(cleared.variant).toBe(variant);
    expect(table.cellConfigZ.parse(cleared)).toEqual(cleared);
    for (const [field, value] of Object.entries(cleared))
      if (field.toLowerCase().endsWith("channel")) expect(value).toBe(0);
  });

  it("should keep the units and the format of a readout", () => {
    expect(Cell.clearContent(CONFIGS.readout)).toMatchObject({
      units: "psi",
      textStyle: TEXT_STYLE,
      textColor: RED,
    });
  });
});

describe("Cell.clearChannelFacts", () => {
  it("should clear the units, the redline, and the enumeration of a readout", () => {
    const bands = [{ key: "a", threshold: 80, color: "#ff0000" }];
    const redline = xcolor.scaleZ.parse({ bands });
    const { redline: none } = Cell.defaultConfig("readout");
    const config = Cell.clearChannelFacts({ ...READOUT, redline });
    expect(config).toEqual({
      ...READOUT,
      units: "",
      redline: none,
      enumeration: undefined,
    });
  });

  it("should clear the units and the step of a setpoint", () => {
    expect(Cell.clearChannelFacts(CONFIGS.setpoint)).toEqual({
      ...CONFIGS.setpoint,
      units: "",
      step: undefined,
    });
  });

  it.each(VARIANTS)("should keep the other settings of a %s", (variant) => {
    const cleared: Record<string, unknown> = {
      ...Cell.clearChannelFacts(CONFIGS[variant]),
    };
    for (const [field, value] of Object.entries(CONFIGS[variant]))
      if (!["units", "redline", "enumeration", "step"].includes(field))
        expect(cleared[field]).toEqual(value);
  });

  it("should clear the enumeration of a select", () => {
    expect(Cell.clearChannelFacts(CONFIGS.select)).not.toHaveProperty("enumeration");
  });
});

describe("Cell.isEmpty", () => {
  it.each(VARIANTS)(
    "should tell a %s cell with content from one without",
    (variant) => {
      expect(Cell.isEmpty(CONFIGS[variant])).toBe(false);
      expect(Cell.isEmpty(Cell.clearContent(CONFIGS[variant]))).toBe(true);
      expect(Cell.isEmpty(Cell.defaultConfig(variant))).toBe(true);
    },
  );
});

describe("Cell.colorFallbacks", () => {
  const THEME = theme.themeZ.parse(theme.SYNNAX_LIGHT);

  it("should give text the color that suits its fill", () => {
    const { textColor } = Cell.colorFallbacks;
    expect(textColor(THEME)).toEqual(THEME.colors.gray.l11);
    expect(xcolor.isLight(textColor(THEME, xcolor.construct("#101010")))).toBe(true);
    expect(xcolor.isDark(textColor(THEME, xcolor.construct("#f0f0f0")))).toBe(true);
  });

  it("should give a control the primary color", () => {
    expect(Cell.colorFallbacks.controlColor(THEME)).toEqual(THEME.colors.primary.z);
  });
});
