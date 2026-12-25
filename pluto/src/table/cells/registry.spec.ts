// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type color, table } from "@synnaxlabs/client";
import { theme } from "@synnaxlabs/lyra/theme";
import { color as xcolor } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Cell } from "@/table/cells";

const RED: color.Ref = { type: "fixed", value: xcolor.construct("#ff0000") };
const KEY = "0d3c9a2e-5b7f-4c1d-8e6a-1f2b3c4d5e6f";

const parse = (config: Record<string, unknown>): table.CellConfig =>
  table.cellConfigZ.parse(config);

/** A config of each variant with a value in every field that another variant has. */
const CONFIGS: Record<Cell.Variant, table.CellConfig> = {
  text: parse({ variant: "text", value: "Heater", level: "h3", fillColor: RED }),
  readout: parse({
    variant: "readout",
    channel: 5,
    units: "psi",
    level: "h3",
    enumeration: KEY,
    stalenessTimeout: 7_000_000_000,
    fillColor: RED,
  }),
  button: parse({
    variant: "button",
    commandChannel: 6,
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
    for (const [field, value] of Object.entries(CONFIGS[from]))
      if (field in changed && !moved.has(field)) expect(changed[field]).toEqual(value);
  });

  it.each(PAIRS)(
    "should carry the fill from a %s to a %s only when both use it the same way",
    (from, to) => {
      const changed = Cell.changeConfig(CONFIGS[from], to);
      const same = isControl(CONFIGS[from]) === isControl(changed);
      expect(changed.fillColor).toEqual(same ? RED : undefined);
    },
  );
});

describe("Cell.dropChannel", () => {
  it("should change only the channel of a readout", () => {
    expect(Cell.dropChannel(CONFIGS.readout, 8)).toEqual({
      ...CONFIGS.readout,
      channel: 8,
    });
  });

  it("should change a text cell to a readout of the channel", () => {
    expect(Cell.dropChannel(CONFIGS.text, 8)).toEqual({
      ...Cell.changeConfig(CONFIGS.text, "readout"),
      channel: 8,
    });
  });

  it.each(["switch", "setpoint", "select"] as const)(
    "should change only the state channel of a %s",
    (variant) => {
      expect(Cell.dropChannel(CONFIGS[variant], 8)).toEqual({
        ...CONFIGS[variant],
        stateChannel: 8,
      });
    },
  );

  it("should not take a channel on a button", () => {
    expect(Cell.dropChannel(CONFIGS.button, 8)).toBeNull();
  });

  it.each(VARIANTS)("should agree with isDroppable for a %s", (variant) => {
    expect(Cell.dropChannel(CONFIGS[variant], 8) != null).toBe(
      Cell.isDroppable(variant),
    );
  });
});

describe("Cell.fillFallback", () => {
  const THEME = theme.themeZ.parse(theme.SYNNAX_LIGHT);

  it.each(VARIANTS)("should be the color that a %s paints with no fill", (variant) => {
    const control = isControl(Cell.defaultConfig(variant));
    expect(Cell.fillFallback(Cell.defaultConfig(variant), THEME)).toEqual(
      control ? THEME.colors.primary.z : xcolor.TRANSPARENT,
    );
  });
});
