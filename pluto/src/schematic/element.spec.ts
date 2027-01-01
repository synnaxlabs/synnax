// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { theme } from "@synnaxlabs/lyra/theme";
import { color } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Schematic } from "@/schematic";

const THEME: theme.Theme = theme.themeZ.parse(theme.SYNNAX_DARK);
const SERIES = [color.construct("#dc136c"), color.construct("#20a4f3")];

describe("colorFallback", () => {
  it("should return the fallback the variant's spec declares", () => {
    expect(Schematic.colorFallback("strokeColor", "gauge", THEME, SERIES)).toEqual(
      SERIES[0],
    );
    expect(Schematic.colorFallback("textColor", "tank", THEME, SERIES)).toEqual(
      THEME.colors.gray.l10,
    );
    expect(Schematic.colorFallback("fillColor", "button", THEME, SERIES)).toEqual(
      THEME.colors.primary.z,
    );
  });

  it("should return no fill for a variant that declares no fill fallback", () => {
    expect(Schematic.colorFallback("fillColor", "tank", THEME, SERIES)).toEqual(
      color.TRANSPARENT,
    );
  });

  it("should return the default for a stroke or text the variant does not override", () => {
    expect(Schematic.colorFallback("strokeColor", "polygon", THEME, SERIES)).toEqual(
      theme.symbolColor(THEME),
    );
    expect(Schematic.colorFallback("textColor", "readout", THEME, SERIES)).toEqual(
      THEME.colors.gray.l11,
    );
  });

  it("should paint a gauge transparent while the series colors load", () => {
    expect(Schematic.colorFallback("strokeColor", "gauge", THEME, [])).toEqual(
      color.TRANSPARENT,
    );
  });

  it.each(["pipe", "hose", "jacketed", "hydraulic", "pneumatic"] as const)(
    "should return the default color of a symbol for a %s line",
    (variant) => {
      expect(Schematic.colorFallback("strokeColor", variant, THEME, SERIES)).toEqual(
        theme.symbolColor(THEME),
      );
    },
  );

  it.each(["connection", "electric", "power", "data", "capillary"] as const)(
    "should return one step lighter for a %s line",
    (variant) => {
      expect(Schematic.colorFallback("strokeColor", variant, THEME, SERIES)).toEqual(
        THEME.colors.gray.l9,
      );
    },
  );

  it("should return the border of the box for the stroke of a readout", () => {
    expect(Schematic.colorFallback("strokeColor", "readout", THEME, SERIES)).toEqual(
      THEME.colors.gray.l6,
    );
  });
});

const createNode = (
  config: Schematic.Node.Input<Schematic.Node.Variant>,
  name = "",
): schematic.Node =>
  schematic.nodeZ.parse({
    key: "n",
    name,
    position: { x: 0, y: 0 },
    config: Schematic.Node.createConfig(config),
  });

const createLine = (name = ""): schematic.Edge =>
  schematic.edgeZ.parse({
    key: "e",
    name,
    source: { node: "a", param: "1" },
    target: { node: "b", param: "1" },
    config: { variant: "pipe" },
  });

const VALVE = {
  variant: "symbol",
  spec: { type: "builtin", name: "gate_valve" },
} as const;

describe("nameOf", () => {
  it("should return the name of a node that has one", () => {
    expect(Schematic.nameOf(createNode(VALVE, "OX-MV-01"))).toBe("OX-MV-01");
    const text = { variant: "text_box", value: "Purge first" } as const;
    expect(Schematic.nameOf(createNode(text, "Note"))).toBe("Note");
  });

  it("should return the text of a text box with no name", () => {
    const text = { variant: "text_box", value: "Purge first" } as const;
    expect(Schematic.nameOf(createNode(text))).toBe("Purge first");
  });

  it("should remove the whitespace at the ends", () => {
    const text = { variant: "text_box", value: " Purge first\n" } as const;
    expect(Schematic.nameOf(createNode(VALVE, " OX-MV-01 "))).toBe("OX-MV-01");
    expect(Schematic.nameOf(createNode(text, "  "))).toBe("Purge first");
    expect(Schematic.nameOf(createNode(VALVE, "  "))).toBe("Gate valve");
  });

  it.each([
    ["a built-in symbol", VALVE, "Gate valve"],
    [
      "an instrument bubble",
      { variant: "symbol", spec: { type: "builtin", name: "instrument_bubble" } },
      "Field bubble",
    ],
    ["a tank", { variant: "tank" }, "Tank"],
    ["an empty text box", { variant: "text_box", value: "" }, "Text box"],
    ["a group", { variant: "group_box" }, "Group"],
    [
      "a container",
      {
        variant: "group_box",
        wall: {
          kind: "sealed",
          outline: { type: "builtin", name: "outline_can" },
          dimensions: { width: 200, height: 100 },
        },
      },
      "Container",
    ],
    [
      "a custom symbol",
      {
        variant: "symbol",
        spec: { type: "custom", key: "8f5d9d1c-5b0e-4c43-9a50-3b7d1f0a3c11" },
      },
      "Custom symbol",
    ],
  ] as const)("should fall back to the kind of %s", (_, config, expected) => {
    expect(Schematic.nameOf(createNode(config))).toBe(expected);
  });
});

describe("lineNameOf", () => {
  const tank = createNode({ variant: "tank" }, "TK-1");
  const valve = createNode(VALVE);

  it("should return the name of a line that has one", () => {
    expect(Schematic.lineNameOf(createLine("LOX feed"), tank, valve)).toBe("LOX feed");
  });

  it("should join the names of the ends of a line with no name", () => {
    expect(Schematic.lineNameOf(createLine(), tank, valve)).toBe(
      `TK-1 to ${Schematic.nameOf(valve)}`,
    );
  });

  it("should fall back to the kind of a line whose end is unknown", () => {
    expect(Schematic.lineNameOf(createLine(), tank)).toBe("Pipe");
  });
});

describe("renameElement", () => {
  const doc = schematic.schematicZ.parse({
    name: "doc",
    nodes: [createNode({ variant: "tank" }, "Tank")],
    edges: [createLine()],
  });

  it("should set the name of a node and change nothing else", () => {
    const rename = Schematic.renameElement("nodes", "n", "TK-1");
    const { next } = schematic.reduceAll(doc, [rename]);
    expect(next).toEqual({ ...doc, nodes: [{ ...doc.nodes[0], name: "TK-1" }] });
  });

  it("should set the name of a line and change nothing else", () => {
    const rename = Schematic.renameElement("edges", "e", "LOX feed");
    const { next } = schematic.reduceAll(doc, [rename]);
    expect(next).toEqual({ ...doc, edges: [{ ...doc.edges[0], name: "LOX feed" }] });
  });
});

describe("inheritedColor", () => {
  it("should return the stroke color of a symbol", () => {
    const tank = schematic.elementConfigZ.parse({
      variant: "tank",
      strokeColor: { type: "fixed", value: "#0000ff" },
    });
    expect(Schematic.inheritedColor(tank)).toEqual({
      type: "fixed",
      value: [0, 0, 255, 255],
    });
  });

  it("should return undefined for a symbol with no stroke", () => {
    const tank = schematic.elementConfigZ.parse({ variant: "tank" });
    expect(Schematic.inheritedColor(tank)).toBeUndefined();
    expect(Schematic.inheritedColor(undefined)).toBeUndefined();
  });
});
