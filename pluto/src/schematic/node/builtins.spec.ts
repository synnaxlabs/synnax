// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type enumeration, schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Theming } from "@synnaxlabs/lyra/theming";
import { color, deep, id, location, uuid } from "@synnaxlabs/x";
import { renderHook, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { beforeAll, describe, expect, it } from "vitest";

import { Flow } from "@/schematic/flow";
import { Node } from "@/schematic/node";
import { Custom } from "@/schematic/node/common/custom";
import { createReadings } from "@/schematic/node/common/custom/testutil";
import { Pumps } from "@/schematic/node/pumps";
import { Valves } from "@/schematic/node/valves";
import { definitionOf, parseDrawing } from "@/schematic/testutil";
import { Tube } from "@/schematic/tube";
import { createAsyncSynnaxWrapper } from "@/testutil";

/** SYMBOLS are the built-ins, each with its drawing as an SVG document. */
const SYMBOLS = [...Node.BUILTINS].map(([name, spec]) => ({
  name,
  spec,
  svg: parseDrawing(spec),
}));

/** STATE_COLORED are the parts that draw in the color of a state, by symbol. The valves
 * have checks of their own. */
const STATE_COLORED: Array<[names: string[], ...parts: string[]]> = [
  [
    [...Object.keys(Pumps.DEFINITIONS), "rotary_mixer"],
    "drawing",
    "solid",
    "casing while on",
  ],
  [["turbopump", "axial_fan"], "casing", "rest", "fill while on"],
  [
    [
      "bms",
      "battery_cycler_channel",
      "dc_power_supply",
      "inverter",
      "dc_dc_converter",
      "load_bank",
      "contactor",
      "circuit_breaker",
      "circuit_breaker_drawout",
      "disconnect_switch",
      "drive",
    ],
    "mark",
    "glow while on",
  ],
  [["electronic_load", "insulation_monitor"], "mark", "sign", "glow while on"],
  [["power_meter"], "sign", "glow while on"],
  [["ups"], "glow while on"],
  [["light"], "glass", "glow"],
  [["switch"], "drawing", "track while on"],
  [["process_switch"], "contact"],
  [["position_switch"], "light", "light while on"],
];

/** @returns the names of the symbols that fail check. */
const failing = <S extends { name: string }>(
  symbols: S[],
  check: (symbol: S) => boolean,
): string[] => symbols.filter((s) => !check(s)).map(({ name }) => name);

/** @returns true if a look applies while the active state of its symbol is value. */
const appliesAt = (look: schematic.symbol.Look, value: number): boolean =>
  deep.equal(look.when, { type: "equals", state: "active", values: [value] });

/** @returns pipes of one width on each handle of spec. */
const pipesOn = (spec: schematic.symbol.Spec, width: number): Custom.Tubes =>
  new Map(spec.handles.map(({ key }) => [key, width]));

describe("Schematic.Node.definitionOf", () => {
  it("should give each built-in its definition, and other symbols none", () => {
    expect(definitionOf("pump")?.spec).toBe(Node.BUILTINS.get("pump"));
    expect(definitionOf("not_a_symbol")).toBeUndefined();
    expect(definitionOf("constructor")).toBeUndefined();
    expect(Node.definitionOf({ type: "custom", key: id.create() })).toBeUndefined();
  });
});

describe("the scale a node takes", () => {
  const config = (name: string) =>
    Node.createConfig({ variant: "symbol", spec: { type: "builtin", name } });
  const [coil, pump] = [config("immersion_coil"), config("pump")];
  const least = definitionOf("immersion_coil")!.minScale!;

  it("should hold a coil at the least scale that keeps one full turn", () => {
    expect(least).toBeGreaterThan(0);
    expect(Node.clampScale(coil, 0.01)).toBe(least);
    expect(Node.clampScale(coil, 3)).toBe(3);
    expect(Node.clampScale(pump, 0.01)).toBe(0.01);
  });

  it("should offer each scale that at least one of the nodes takes", () => {
    const free = Node.Form.SCALE_BOUNDS;
    expect(Node.scaleBounds([coil, coil]).lower).toBe(Math.round(least * 100));
    expect(Node.scaleBounds([coil, pump])).toEqual(free);
    expect(Node.scaleBounds([])).toEqual(free);
  });
});

describe("flange faces of the built-ins", () => {
  const isFaced = (name: string) => definitionOf(name)?.flangeFaced === true;
  const valves = Node.GROUPS.find((g) => g.key === "valves")?.symbols ?? [];

  it("should face the ends of each valve", () => {
    expect(valves.length).toBeGreaterThan(0);
    expect(valves.filter((name) => !isFaced(name))).toEqual([]);
  });

  it("should face the ends of no pump, part, or other symbol", () => {
    const others = Node.GROUPS.filter((g) => g.key !== "valves").flatMap(
      (g) => g.symbols,
    );
    expect(others).toEqual(expect.arrayContaining(["pump", "flange", "t_junction"]));
    expect(others.filter((name) => isFaced(name))).toEqual([]);
  });
});

describe("labels inside the built-ins", () => {
  const isInside = (name: string) => definitionOf(name)?.labelInside === true;
  const BUBBLES = [
    "instrument_bubble",
    "instrument_bubble_panel",
    "instrument_bubble_dcs",
    "instrument_bubble_computer",
    "instrument_bubble_sis",
  ];

  it("should hold the label of each instrument bubble inside it", () => {
    expect(BUBBLES.filter((name) => !isInside(name))).toEqual([]);
  });

  it("should hold the label of every other built-in outside it", () => {
    const others = [...Node.BUILTINS.keys()].filter((name) => !BUBBLES.includes(name));
    expect(others.filter((name) => isInside(name))).toEqual([]);
  });
});

describe("Schematic.Node.labelSide", () => {
  const bubble = { type: "builtin", name: "instrument_bubble" } as const;
  const valve = { type: "builtin", name: "gate_valve" } as const;
  const places = schematic.placesZ.parse({
    items: [{ item: "label", side: "center" }],
  });

  it.each<[location.Location, string, Node.LabeledNodeConfig]>([
    ["center", "a new bubble", Node.createConfig({ variant: "symbol", spec: bubble })],
    ["top", "a new valve", Node.createConfig({ variant: "symbol", spec: valve })],
    ["top", "a new tank", Node.createConfig({ variant: "tank" })],
    ["center", "a tank that stores it", Node.createConfig({ variant: "tank", places })],
    [
      "top",
      "a valve that stores a center",
      Node.createConfig({ variant: "symbol", spec: valve, places }),
    ],
  ])("should be the %s of %s", (side, _, config) => {
    expect(Node.labelSide(config)).toBe(side);
  });

  it("should be the side that a move puts the label on, also when the body is turned", () => {
    for (const orientation of location.OUTER_LOCATIONS)
      for (const mirrored of [false, true])
        for (const side of location.OUTER_LOCATIONS) {
          const config = Node.createConfig({
            variant: "symbol",
            spec: valve,
            orientation,
            mirrored,
          });
          const places = Node.moveLabel(config, side);
          expect(Node.labelSide({ ...config, places })).toBe(side);
        }
  });
});

describe("Schematic.Node.isLabeled", () => {
  it("should tell a node with a label from one with none", () => {
    expect(Node.isLabeled(Node.createConfig({ variant: "tank" }))).toBe(true);
    expect(Node.isLabeled(Node.createConfig({ variant: "group_box" }))).toBe(false);
  });
});

describe("Schematic.Node.insideOf", () => {
  it.each([
    [
      "an instrument bubble",
      { variant: "symbol", spec: { type: "builtin", name: "instrument_bubble" } },
      { starts: true, holds: true },
    ],
    [
      "a valve",
      { variant: "symbol", spec: { type: "builtin", name: "gate_valve" } },
      { starts: false, holds: false },
    ],
    [
      "a custom symbol",
      {
        variant: "symbol",
        spec: { type: "custom", key: "00000000-0000-0000-0000-000000000000" },
      },
      { starts: false, holds: false },
    ],
    ["a tank", { variant: "tank" }, { starts: false, holds: true }],
    ["a box", { variant: "box" }, { starts: false, holds: true }],
  ] as const)("should place the label of %s", (_, input, inside) => {
    expect(Node.insideOf(Node.createConfig(input))).toEqual(inside);
  });
});

describe("frames of the built-ins", () => {
  const frameOf = (name: string) => definitionOf(name)?.frame;
  it("should give a valve the box its node keeps, with the drawing anchored in it", () => {
    const frame = frameOf("solenoid_valve");
    expect(frame?.dimensions.width).toBeGreaterThan(0);
    expect(frame?.anchor?.x).toBeGreaterThan(0);
    expect(frame?.anchor?.x).toBeLessThan(1);
  });

  it("should give no frame to a symbol that draws at its own size", () => {
    expect(frameOf("t_junction")).toBeUndefined();
    expect(frameOf("not_a_symbol")).toBeUndefined();
  });
});

describe("Schematic.Node.BUILTINS", () => {
  it("should hold a spec for each symbol that the Core lists", async () => {
    const builtins = await createTestClient().schematics.symbols.retrieveBuiltins();
    expect([...Node.BUILTINS.keys()].sort()).toEqual(
      builtins.map((b) => b.name).sort(),
    );
  });

  it("should list each symbol but the outlines in a group of the symbols toolbar", () => {
    const grouped = new Set(Node.GROUPS.flatMap((g) => g.symbols));
    const listed = (name: string): boolean =>
      grouped.has(Node.ALIASES.get(name) ?? name);
    expect(
      [...Node.BUILTINS.keys()].filter(
        (name) => !listed(name) && !Node.GroupBox.isOutline(name),
      ),
    ).toEqual([]);
  });

  it.each(Node.symbolSetZ.options)(
    "should list each symbol in one group of the %s set at most",
    (set) => {
      const grouped = Node.SET_GROUPS[set].flatMap((g) => g.symbols);
      expect(grouped.filter((name, i) => grouped.indexOf(name) !== i)).toEqual([]);
    },
  );

  it("should list no outline in a group of the symbols toolbar", () => {
    const grouped = Node.GROUPS.flatMap((g) => g.symbols);
    expect(grouped.filter((name) => Node.GroupBox.isOutline(name))).toEqual([]);
  });

  it("should list no alias in a group of the symbols toolbar", () => {
    const grouped = Node.GROUPS.flatMap((g) => g.symbols);
    expect(grouped.filter((name) => Node.ALIASES.has(name))).toEqual([]);
  });

  it("should alias only a built-in to another built-in", () => {
    for (const [alias, name] of Node.ALIASES)
      expect({
        alias,
        name,
        both: Node.BUILTINS.has(alias) && Node.BUILTINS.has(name),
      }).toEqual({ alias, name, both: true });
  });

  it("should hold no spec for a name that only an object prototype has", () => {
    expect(Node.BUILTINS.get("constructor")).toBeUndefined();
  });

  it("should give each symbol the states and commands the Core lists", async () => {
    const builtins = await createTestClient().schematics.symbols.retrieveBuiltins();
    for (const { name, states, commands } of builtins) {
      const spec = Node.BUILTINS.get(name);
      expect({ name, states: spec?.states, commands: spec?.commands }).toEqual({
        name,
        states,
        commands,
      });
    }
  });

  it("should give each part selectors that select a shape of its drawing", () => {
    for (const { name, spec, svg } of SYMBOLS) {
      const selectors = spec.parts.flatMap((p) => p.selectors);
      expect({
        name,
        missing: selectors.filter((s) => svg.querySelector(s) == null),
      }).toEqual({ name, missing: [] });
    }
  });

  it("should give the root of each drawing a stroke width of 2", () => {
    const width = (svg: Document) => svg.documentElement.getAttribute("stroke-width");
    expect(failing(SYMBOLS, ({ svg }) => width(svg) === "2")).toEqual([]);
  });

  it("should give each drawing with detail lines the detail part", () => {
    for (const { name, spec } of SYMBOLS)
      if (spec.drawing.markup.includes("pluto--detail"))
        expect({ name, parts: spec.parts.map((p) => p.key) }).toEqual({
          name,
          parts: expect.arrayContaining(["detail"]),
        });
  });

  it("should let a look fill each shape that reads the symbol color", () => {
    // A look cannot fill a text over the theme, so it fills a span in the text.
    const paintable = (el: Element): boolean =>
      el.tagName === "text"
        ? el.querySelector(":scope > tspan.pluto--solid") != null
        : el.matches(".pluto--solid");
    for (const { name, spec, svg } of SYMBOLS) {
      const reads = [
        ...svg.querySelectorAll("[fill*='--pluto-symbol'], [style*='--pluto-symbol']"),
      ];
      expect({ name, unpaintable: reads.filter((el) => !paintable(el)) }).toEqual({
        name,
        unpaintable: [],
      });
      if (reads.length > 0)
        expect({ name, parts: spec.parts.map((p) => p.key) }).toEqual({
          name,
          parts: expect.arrayContaining(["solid"]),
        });
    }
  });

  it("should keep each handle on the edge of its drawing or inside it", () => {
    const inside = (v: number): boolean => v >= 0 && v <= 1;
    expect(
      failing(SYMBOLS, ({ spec }) =>
        spec.handles.every(({ position: { x, y } }) => inside(x) && inside(y)),
      ),
    ).toEqual([]);
  });

  it("should keep the width of each stroke at every scale", () => {
    expect(failing(SYMBOLS, ({ spec }) => !spec.strokeScaled)).toEqual([]);
  });

  // A schematic draws hundreds of symbols at once.
  it("should draw at most 27 shapes, with no mask or clip path", () => {
    const shapes = "path, circle, ellipse, rect, line, polyline, polygon, text, use";
    const masks = "mask, clipPath, [mask], [clip-path]";
    expect(
      failing(
        SYMBOLS,
        ({ svg }) =>
          svg.querySelectorAll(shapes).length <= 27 && svg.querySelector(masks) == null,
      ),
    ).toEqual([]);
  });

  it("should move a part only with a number that the symbol reads", () => {
    const reads = ({ states }: schematic.symbol.Spec, key?: string): boolean =>
      states.some((s) => s.type === "number" && s.key === key);
    expect(
      failing(SYMBOLS, ({ spec }) =>
        spec.looks.every(({ motion }) => motion == null || reads(spec, motion.state)),
      ),
    ).toEqual([]);
  });

  // The Core lists the commands of each symbol, but not its clicks.
  it("should send the next of two commands on a click, but for those of a fire", () => {
    const FIRES = [
      "thruster",
      "igniter",
      "gas_generator",
      "solid_rocket_motor",
      "hybrid_rocket_motor",
      "iso_thruster",
    ];
    const click = {
      type: "next",
      key: "click",
      commands: ["deactivate", "activate"],
    };
    for (const { name, spec } of SYMBOLS)
      expect({ name, clicks: spec.interactions }).toEqual({
        name,
        clicks: spec.commands.length === 0 || FIRES.includes(name) ? [] : [click],
      });
  });

  it.each<[Node.SymbolSet, string[]]>([
    ["full", ["General", "Manual", "Orifice"]],
    ["iso", ["Nozzle", "Orifice"]],
  ])("should repeat no name in the %s set but %j", (set, repeated) => {
    const names = Node.SET_GROUPS[set]
      .flatMap((g) => g.symbols)
      .flatMap((name) => Node.builtinName(name) ?? []);
    expect(names.filter((name, i) => names.indexOf(name) !== i).sort()).toEqual(
      repeated,
    );
  });

  // Schematics store the key, which names the kind that an older drawing showed.
  it.each([
    ["agitator", "Pitched blade turbine", "Agitator"],
    ["cross_beam_agitator", "Gate agitator", "Gate agitator"],
    ["rotary_mixer", "Inline rotor stator", "Rotor stator mixer"],
    ["heat_exchanger_m", "U tube", "U tube heat exchanger"],
    [
      "heat_exchanger_straight_tube",
      "Fixed tube sheet",
      "Fixed tube sheet heat exchanger",
    ],
    ["flowmeter_pulse", "Vortex", "Vortex flowmeter"],
    ["flowmeter_positive_displacement", "Oval gear", "Oval gear flowmeter"],
    ["flowmeter_float_sensor", "Rotameter", "Rotameter"],
  ])("should name %s for the kind it draws", (key, name, label) => {
    expect(Node.builtinName(key)).toBe(name);
    expect(Node.builtinLabel(key)).toBe(label);
  });

  it.each([
    ["contactor", "Closed", "Open"],
    ["circuit_breaker", "Closed", "Open"],
    ["circuit_breaker_drawout", "Closed", "Open"],
    ["disconnect_switch", "Closed", "Open"],
    ["fuse", "Blown", "Intact"],
    ["emergency_stop", "Pressed", "Released"],
    ["guard_switch", "Open", "Closed"],
    ["arm_switch", "Armed", "Safe"],
  ])(
    "should show the part of %s named %s while on, and %s while off",
    (name, ...names) => {
      const { parts, looks } = Node.BUILTINS.get(name)!;
      const hiddenAt = (value: number) =>
        looks
          .filter((l) => l.hidden && appliesAt(l, value))
          .map((l) => parts.find((p) => p.key === l.part)?.name);
      expect([hiddenAt(0), hiddenAt(1)]).toEqual(names.map((n) => [n]));
    },
  );

  // The recorded drawings give no state a color, so they cannot tell the color of a
  // state from the color of the node.
  it("should draw only these parts of a symbol in the color of its state", () => {
    const colored = new Map(
      STATE_COLORED.flatMap(([names, ...parts]) => names.map((name) => [name, parts])),
    );
    const partOf = (look: schematic.symbol.Look): string => {
      const { part = "drawing" } = look;
      if (look.when == null) return part;
      return appliesAt(look, 1) ? `${part} while on` : `${part} at another value`;
    };
    for (const { name, spec } of SYMBOLS) {
      if (Object.hasOwn(Valves.DEFINITIONS, name)) continue;
      const looks = spec.looks.filter(({ fill, stroke }) =>
        [fill, stroke].some((paint) => paint?.type === "entry"),
      );
      expect({ name, parts: looks.map(partOf) }).toEqual({
        name,
        parts: colored.get(name) ?? [],
      });
    }
  });

  describe("on a pipe", () => {
    const FITTED = SYMBOLS.flatMap(({ name, spec }) => {
      const { draw, frame } = definitionOf(name) ?? {};
      if (draw == null) return [];
      const markupOn = (width: number, scale?: number): string =>
        draw(pipesOn(spec, width), scale).drawing.markup;
      return [{ name, spec, draw, frame, markupOn }];
    });

    it("should draw the spec of a symbol that no pipe holds", () => {
      for (const { name, spec, draw } of FITTED)
        expect({ name, spec: draw() }).toEqual({ name, spec });
    });

    it("should draw again for a wider pipe, but for a coil and a strainer", () => {
      // The tubing of the coil is a setting, and the leg of the strainer has one size.
      expect(
        failing(FITTED, ({ markupOn }) => markupOn(6) !== markupOn(20)).sort(),
      ).toEqual(["immersion_coil", "strainer"]);
    });

    it("should keep the drawing for the same pipes and scale, but for one", () => {
      expect(
        failing(
          FITTED,
          ({ spec, draw }) => draw(pipesOn(spec, 20), 2) === draw(pipesOn(spec, 20), 2),
        ),
      ).toEqual(["differential_pressure_transmitter"]);
    });

    it("should draw with finite numbers on each pipe at a small and a large scale", () => {
      const finite = (markup: string): boolean => !/NaN|Infinity/.test(markup);
      expect(
        failing(FITTED, ({ markupOn }) =>
          Tube.WIDTHS.every(
            (width) => finite(markupOn(width, 0.35)) && finite(markupOn(width, 2)),
          ),
        ),
      ).toEqual([]);
    });

    it("should lead a pipe under each part that it sizes, and around the others", () => {
      // A pipe sizes a strainer too, but for the leg that sets its height.
      const sized = FITTED.filter(({ name, frame, markupOn }) => {
        const [small, large] = [6, 20].map((w) => Node.Region.measure(markupOn(w)));
        return name === "strainer" || (frame == null && !deep.equal(small, large));
      }).map(({ name }) => name);
      const under = SYMBOLS.map(({ name }) => name).filter((name) => {
        const spec = { type: "builtin", name } as const;
        const config = Node.createConfig({ variant: "symbol", spec });
        return Node.routingOf(config) === "under";
      });
      expect(under).toEqual(sized);
    });
  });

  describe("medium at rest", () => {
    const REST = `${Flow.TINT.rest}`;

    const drawingOf = (name: string): Element =>
      parseDrawing(Node.BUILTINS.get(name)!).documentElement;

    // The path data of each shape that the medium tints, as it tints a pipe at rest.
    const tintedOf = (svg: Element): string[] =>
      [
        ...svg.querySelectorAll(`[fill-opacity="${REST}"], [stroke-opacity="${REST}"]`),
      ].map((el) => el.getAttribute("d")!);

    it.each([
      ["cap", 1],
      ["filter", 1],
      ["strainer", 1],
      ["vent", 1],
      ["flame_arrestor", 1],
      ["flame_arrestor_detonation", 1],
      ["differential_pressure_transmitter", 1],
      ["gate_valve", 2],
      ["three_way_valve", 3],
      ["check_valve", 1],
      // The housing holds the medium for the valve inside it.
      ["mass_flow_controller", 1],
      ["pump", 1],
      // The casing, and the drum that hides the blades behind it.
      ["compressor", 2],
      ["rotary_mixer", 1],
      ["turbopump", 1],
      ["axial_fan", 1],
      ["quick_disconnect", 1],
      // The room, and the tube that feeds it.
      ["environmental_chamber", 2],
      ["radiation_shield", 1],
      // The condensing line, and the vapor over the liquid in the still.
      ["dilution_unit", 2],
    ])("should tint the inside of %s once", (name, count) => {
      const tinted = tintedOf(drawingOf(name));
      expect(tinted).toHaveLength(count);
      expect(new Set(tinted).size).toBe(count);
    });

    it("should tint each tube in the color of its walls", () => {
      const tubes = [...Node.BUILTINS].flatMap(([name, { parts, looks }]) => {
        const walls = looks
          .filter(({ stroke }) => stroke?.type === "node")
          .flatMap(({ part }) => parts.find((p) => p.key === part)?.selectors ?? []);
        return [...drawingOf(name).querySelectorAll(`[stroke-opacity="${REST}"]`)].map(
          (el) => ({ name, colored: walls.some((w) => el.matches(w)) }),
        );
      });
      expect(tubes.map(({ name }) => name)).toEqual(
        expect.arrayContaining([
          "differential_pressure_transmitter",
          "flowmeter_coriolis",
          "flowmeter_orifice",
        ]),
      );
      expect(tubes.filter(({ colored }) => !colored)).toEqual([]);
    });

    it.each(["pump", "compressor", "rotary_mixer", "turbopump", "axial_fan"])(
      "should tint the casing of %s in the color of its state, as its walls draw",
      (name) => {
        const { parts, looks } = Node.BUILTINS.get(name)!;
        const fills = looks
          .filter(({ fill, when }) => fill != null && when == null)
          .map(({ fill, part }) => ({
            type: fill?.type,
            selectors: parts.find((p) => p.key === part)?.selectors ?? [],
          }));
        const tinted = [
          ...drawingOf(name).querySelectorAll(`[fill-opacity="${REST}"]`),
        ];
        // The last look that fills a shape wins.
        const types = tinted.map(
          (el) =>
            fills.findLast(({ selectors }) => selectors.some((s) => el.matches(s)))
              ?.type,
        );
        expect(new Set(types)).toEqual(new Set(["entry"]));
      },
    );

    it("should leave no fluid in a wire, a flange, or a lamp", () => {
      for (const name of ["flange", "light", "circuit_breaker"])
        expect({ name, tinted: tintedOf(drawingOf(name)) }).toEqual({
          name,
          tinted: [],
        });
    });

    it.each([
      ["gate_valve", ".pluto-valve__body"],
      ["ball_valve", ".pluto-valve__body"],
      ["mass_flow_controller", ".pluto-valve__body"],
      ["pump", ".pluto-pump__casing"],
      ["compressor", ".pluto-pump__casing"],
      ["rotary_mixer", ".pluto-agitator__casing"],
      ["turbopump", ".pluto-stand__fill"],
      ["axial_fan", ".pluto-stand__fill"],
    ])(
      "should draw the body of %s at 40%% over its medium while it is on",
      (name, selector) => {
        const svg = drawingOf(name);
        const [held] = tintedOf(svg);
        const body = [...svg.querySelectorAll(selector)].find(
          (el) => el.getAttribute("d") === held,
        );
        const open = Number(body?.getAttribute("fill-opacity"));
        expect(1 - (1 - Flow.TINT.rest) * (1 - open)).toBeCloseTo(0.4, 2);
      },
    );
  });

  it("should give each symbol a spec that the Core accepts", async () => {
    const client = createTestClient();
    const symbols = await client.schematics.symbols.create({
      symbols: [...Node.BUILTINS].map(([name, data]) => ({ name, data })),
    });
    await client.schematics.symbols.delete(symbols.map((s) => s.key));
  });

  describe("looks", () => {
    const client = createTestClient();
    const RED = color.construct("#ff0000");
    const GREEN = color.construct("#00ff00");
    // The light theme shows GREEN darker, so it reads on the background.
    const BANDED_GREEN = color.construct("#00e800");
    let wrapper: FC<PropsWithChildren>;
    let colored: enumeration.Key;

    // The built-in enumerations have no colors, so each state reads one that has.
    beforeAll(async () => {
      wrapper = await createAsyncSynnaxWrapper({ client });
      const created = await client.enumerations.create({
        name: "Built-in looks",
        entries: [
          { key: "off", value: 0, name: "Off", color: { type: "fixed", value: RED } },
          { key: "on", value: 1, name: "On", color: { type: "fixed", value: GREEN } },
        ],
      });
      colored = created.key;
    });

    const SOLID = ".pluto--solid";
    const VALVE_BODY = ".pluto-valve__body";
    const VALVE_ACTUATOR = ".pluto-valve__actuator";
    const PUMP_CASING = ".pluto-pump__casing";
    const PUMP_ROTOR = ".pluto-pump__rotor";
    const GLASS = ".pluto-control__glass";
    const GLOW = ".pluto-control__glow";
    // A running rotor draws white, which the light theme shows as black.
    const KEY = color.construct("#000000");

    const expectPaints = async (
      name: string,
      value: number,
      paints: Custom.Paint[],
      nodeColor?: color.Color,
    ) => {
      const spec = Node.BUILTINS.get(name);
      if (spec == null) throw new Error(`expected a spec for ${name}`);
      const states = spec.states.map((s) =>
        s.type === "enumeration" ? { ...s, enumeration: colored } : s,
      );
      const { result } = renderHook(
        () =>
          Custom.usePaints({ ...spec, states }, createReadings(spec, value), {
            builtin: true,
            nodeColor,
          }),
        { wrapper },
      );
      await waitFor(() => expect(result.current).toEqual(paints));
    };

    it.each<[string, number, Custom.Paint[]]>([
      ["valve", 0, [{ stroke: RED }, { selectors: [SOLID], fill: RED }]],
      [
        "valve",
        1,
        [
          { stroke: BANDED_GREEN },
          { selectors: [VALVE_BODY], fill: BANDED_GREEN },
          { selectors: [SOLID], fill: BANDED_GREEN },
        ],
      ],
      [
        "normally_open_solenoid_valve",
        0,
        [
          { stroke: RED },
          { selectors: [VALVE_BODY], fill: RED },
          { selectors: [SOLID], fill: RED },
        ],
      ],
      [
        "normally_open_solenoid_valve",
        1,
        [
          { stroke: BANDED_GREEN },
          { selectors: [VALVE_ACTUATOR], fill: BANDED_GREEN },
          { selectors: [SOLID], fill: BANDED_GREEN },
        ],
      ],
      [
        "solenoid_valve",
        1,
        [
          { stroke: BANDED_GREEN },
          { selectors: [VALVE_BODY], fill: BANDED_GREEN },
          { selectors: [VALVE_ACTUATOR], fill: BANDED_GREEN },
          { selectors: [SOLID], fill: BANDED_GREEN },
        ],
      ],
      ["pump", 0, [{ stroke: RED }, { selectors: [SOLID], fill: RED }]],
      [
        "pump",
        1,
        [
          { stroke: BANDED_GREEN },
          { selectors: [SOLID], fill: BANDED_GREEN },
          { selectors: [PUMP_CASING], fill: BANDED_GREEN },
          { selectors: [PUMP_ROTOR], stroke: KEY },
        ],
      ],
      [
        "globe_valve",
        1,
        [
          { stroke: BANDED_GREEN },
          { selectors: [VALVE_BODY], fill: BANDED_GREEN },
          { selectors: [SOLID], fill: BANDED_GREEN },
        ],
      ],
      [
        "switch",
        0,
        [
          { stroke: RED },
          { selectors: [".pluto-switch-symbol__knob-on"], hidden: true },
        ],
      ],
      [
        "switch",
        1,
        [
          { stroke: BANDED_GREEN },
          { selectors: [".pluto-switch-symbol__track"], fill: BANDED_GREEN },
          { selectors: [".pluto-switch-symbol__knob"], hidden: true },
          { selectors: [".pluto-switch-symbol__knob-on"], hidden: true },
          {
            selectors: [".pluto-switch-symbol__knob-on"],
            hidden: false,
            fill: color.construct("#000000e6"),
          },
        ],
      ],
    ])(
      "should paint %s at %d in the color of its entry",
      async (name, value, paints) => {
        await expectPaints(name, value, paints);
      },
    );

    it.each<[number, Custom.Paint[]]>([
      [
        0,
        [
          { selectors: [GLASS], fill: RED },
          { selectors: [GLOW], fill: RED },
          { selectors: [".pluto-control__on"], hidden: true },
        ],
      ],
      [
        1,
        [
          { selectors: [GLASS], fill: BANDED_GREEN },
          { selectors: [GLOW], fill: BANDED_GREEN },
        ],
      ],
    ])(
      "should tint the light's glass in its entry color at %d, glowing only while on",
      async (value, paints) => {
        await expectPaints("light", value, paints);
      },
    );

    const STATIC_SOLID = [
      "burst_disc",
      "iso_check_valve",
      "cross_junction",
      "t_junction",
    ];
    const ACTIVE_SOLID = ["breather_valve", "globe_valve", "needle_valve"];

    describe("brightness", () => {
      const VALVE = "0fdb5bf9-8929-4839-84f4-5bc0cda63344";
      const NORMALLY_OPEN = "18dd0627-e014-4c38-9fc8-cd077bdf3888";

      // The medium in a valve's body, which shows in every state.
      const MEDIUM: Custom.Paint = { selectors: [SOLID], fill: RED };

      const paintsOf = async (
        name: string,
        value: number | ReadonlyMap<string, number>,
        nodeColor?: color.Color,
        defaulted?: ReadonlySet<string>,
      ) => {
        const spec = Node.BUILTINS.get(name);
        if (spec == null) throw new Error(`expected a spec for ${name}`);
        const { result } = renderHook(
          () => ({
            paints: Custom.usePaints(spec, createReadings(spec, value), {
              builtin: true,
              nodeColor,
              defaulted,
            }),
          }),
          { wrapper },
        );
        await waitFor(() => expect(result.current.paints.length).toBeGreaterThan(0));
        return result.current;
      };

      it("should read its state from the built-in valve enumeration", () => {
        const spec = Node.BUILTINS.get("solenoid_valve");
        expect(spec?.states[0]).toMatchObject({ enumeration: VALVE });
      });

      it("should draw a valve that reads shut in its color, with only its medium", async () => {
        const { paints } = await paintsOf("solenoid_valve", 0, RED);
        expect(paints).toEqual([{ stroke: RED }, MEDIUM]);
      });

      it("should draw a valve whose channel has no data as shut, in its color", async () => {
        const { paints } = await paintsOf(
          "solenoid_valve",
          new Map([["active", NaN]]),
          RED,
        );
        expect(paints).toEqual([{ stroke: RED }, MEDIUM]);
      });

      it("should draw a normally open valve whose channel has no data as shut", async () => {
        const { paints } = await paintsOf(
          "normally_open_solenoid_valve",
          new Map([["active", NaN]]),
          RED,
        );
        expect(paints).toEqual([
          { stroke: RED },
          { selectors: [VALVE_ACTUATOR], fill: RED },
          MEDIUM,
        ]);
      });

      it("should draw a valve with no source in its color, with only its medium", async () => {
        const { paints } = await paintsOf("solenoid_valve", new Map(), RED);
        expect(paints).toEqual([{ stroke: RED }, MEDIUM]);
      });

      it("should draw an unbound normally open valve with only its medium", async () => {
        const { paints } = await paintsOf(
          "normally_open_solenoid_valve",
          new Map(),
          RED,
        );
        expect(paints).toEqual([{ stroke: RED }, MEDIUM]);
      });

      // Every valve reads the valve or the normally open valve enumeration.
      const VALVES = [...Node.BUILTINS].flatMap(([name, spec]) => {
        const [state] = spec.states;
        return state?.type === "enumeration" &&
          (state.enumeration === VALVE || state.enumeration === NORMALLY_OPEN)
          ? [name]
          : [];
      });

      it("should find both kinds of built-in valve", () => {
        expect(VALVES).toEqual(
          expect.arrayContaining(["solenoid_valve", "normally_open_solenoid_valve"]),
        );
      });

      it.each(VALVES)(
        "should draw %s with no source with only its medium",
        async (name) => {
          const { paints } = await paintsOf(name, new Map(), RED);
          expect(paints[0]).toEqual({ stroke: RED });
          // The medium, and the mark of a globe or needle valve, fill at every state.
          const filled = paints.filter((p) => p.fill != null).map((p) => p.selectors);
          expect(filled.filter((s) => s?.[0] !== SOLID)).toEqual([]);
        },
      );

      it("should draw an unbound normally open valve at its node default", async () => {
        const { paints } = await paintsOf(
          "normally_open_solenoid_valve",
          new Map(),
          RED,
          new Set(["active"]),
        );
        expect(paints).toEqual([
          { stroke: RED },
          { selectors: [VALVE_BODY], fill: RED },
          MEDIUM,
        ]);
      });

      it("should draw an unbound pump at its default, its jet hidden", async () => {
        const { paints } = await paintsOf("ejection_pump", new Map(), RED);
        expect(paints).toEqual([
          { stroke: RED },
          MEDIUM,
          { selectors: [PUMP_ROTOR], hidden: true },
        ]);
      });

      it("should draw an open valve in its color, with its body filled", async () => {
        const { paints } = await paintsOf("solenoid_valve", 1, RED);
        expect(paints).toEqual([
          { stroke: RED },
          { selectors: [VALVE_BODY], fill: RED },
          { selectors: [VALVE_ACTUATOR], fill: RED },
          MEDIUM,
        ]);
      });

      it("should draw a shut normally open valve in its color", async () => {
        const { paints } = await paintsOf("normally_open_solenoid_valve", 1, RED);
        expect(paints).toEqual([
          { stroke: RED },
          { selectors: [VALVE_ACTUATOR], fill: RED },
          MEDIUM,
        ]);
      });

      it("should draw a stopped pump with only its medium, in its color", async () => {
        const { paints } = await paintsOf("pump", 0, RED);
        expect(paints).toEqual([{ stroke: RED }, MEDIUM]);
      });

      it("should draw a pump whose channel has no data as stopped, in its color", async () => {
        const { paints } = await paintsOf("pump", new Map([["active", NaN]]), RED);
        expect(paints).toEqual([{ stroke: RED }, MEDIUM]);
      });

      it("should fill a running pump's casing in its color, with a white rotor", async () => {
        const { paints } = await paintsOf("pump", 1, RED);
        expect(paints).toEqual([
          { stroke: RED },
          MEDIUM,
          { selectors: [PUMP_CASING], fill: RED },
          { selectors: [PUMP_ROTOR], stroke: KEY },
        ]);
      });

      it("should show an ejector's jet only while it runs", async () => {
        const stopped = await paintsOf("ejection_pump", 0, RED);
        expect(stopped.paints).toEqual([
          { stroke: RED },
          MEDIUM,
          { selectors: [PUMP_ROTOR], hidden: true },
        ]);
        const { paints } = await paintsOf("ejection_pump", 1, RED);
        expect(paints).toEqual([
          { stroke: RED },
          MEDIUM,
          { selectors: [PUMP_CASING], fill: RED },
          { selectors: [PUMP_ROTOR], hidden: true },
          { selectors: [PUMP_ROTOR], stroke: KEY, hidden: false },
        ]);
      });

      it("should leave a stopped agitator's impeller still in its gray, with its flange in its color", async () => {
        const { paints } = await paintsOf("agitator", 0, RED);
        expect(paints).toEqual([{ selectors: [SOLID], fill: RED }]);
      });

      it("should light a running agitator's impeller in the brightest ink", async () => {
        const { paints } = await paintsOf("agitator", 1, RED);
        expect(paints).toEqual([
          { selectors: [SOLID], fill: RED },
          { selectors: [".pluto-agitator__impeller"], fill: KEY },
        ]);
      });
    });

    describe("ISO set", () => {
      const ISO_BODY = ".pluto-iso__body";

      // Gray l11 of the light theme, which the strokes of a symbol with no color take.
      let ink: color.Color;
      const FILLS: [string, number, string][] = [
        ["iso_valve", 1, ISO_BODY],
        ["iso_pump", 1, ISO_BODY],
        ["iso_agitator", 1, ISO_BODY],
        ["iso_helical_agitator", 1, ISO_BODY],
        ["iso_solenoid_valve", 1, ISO_BODY],
        ["iso_thruster", 1, ISO_BODY],
        ["iso_normally_open_solenoid_valve", 0, ".pluto-body"],
        ["iso_normally_open_solenoid_valve", 1, ".pluto-solenoid-valve__coil"],
      ];

      beforeAll(() => {
        const { result } = renderHook(() => Theming.use(), { wrapper });
        ink = Custom.grayOf("key", result.current);
      });

      it.each(FILLS)(
        "should fill %s at %d in the node color, not its entry colors",
        async (name, value, part) => {
          const selectors = [part];
          const paints = [
            { stroke: RED },
            { selectors, fill: ink },
            { selectors, fill: RED },
          ];
          await expectPaints(name, value, paints, RED);
        },
      );

      it.each(FILLS)(
        "should fill %s at %d in the theme's ink with no node color",
        async (name, value, part) => {
          const selectors = [part];
          await expectPaints(name, value, [
            {},
            { selectors, fill: ink },
            { selectors },
          ]);
        },
      );

      it("should draw a shut ISO valve in the node color", async () => {
        await expectPaints("iso_solenoid_valve", 0, [{ stroke: RED }], RED);
      });
    });

    it.each(STATIC_SOLID)(
      "should stroke %s and fill its solid shapes with the node color",
      async (name) => {
        await expectPaints(
          name,
          0,
          [{ stroke: RED }, { selectors: [SOLID], fill: RED }],
          RED,
        );
      },
    );

    it.each(STATIC_SOLID)(
      "should leave the stroke and solid shapes of %s to the theme with no node color",
      async (name) => {
        await expectPaints(name, 0, [{}, { selectors: [SOLID] }]);
      },
    );

    it.each(ACTIVE_SOLID)(
      "should fill the solid shapes of %s with the color of its stroke",
      async (name) => {
        await expectPaints(name, 0, [
          { stroke: RED },
          { selectors: [SOLID], fill: RED },
        ]);
      },
    );
  });
});

describe("Schematic.Node.changeConfig to a built-in", () => {
  const ACTIVE = schematic.stateBindingZ.parse({
    key: "active",
    source: { type: "channel", key: 12, command: 13 },
  });
  const LEVEL = schematic.stateBindingZ.parse({
    key: "level",
    source: { type: "channel", key: 14 },
  });
  const RESET: schematic.CommandBinding = { key: "reset", channel: 15 };

  const createConfig = (
    name: string,
    fields: Partial<schematic.SymbolNodeConfig> = {},
  ): schematic.SymbolNodeConfig =>
    schematic.symbolNodeConfigZ.parse({
      variant: "symbol",
      spec: { type: "builtin", name },
      ...fields,
    });

  const change = (
    config: schematic.SymbolNodeConfig,
    name: string,
  ): schematic.SymbolNodeConfig =>
    Node.changeConfig(
      config,
      { variant: "symbol", spec: { type: "builtin", name } },
      Node.BUILTINS.get(name),
    );

  it("should draw the built-in with the name", () => {
    const next = change(createConfig("gate_valve"), "globe_valve_motor");
    expect(next.spec).toEqual({ type: "builtin", name: "globe_valve_motor" });
  });

  it.each(["vent", "flange", "t_junction"])(
    "resets inherited scale when changing to %s",
    (name) => {
      const valve = createConfig("gate_valve", { scale: 1.5 });
      expect(change(valve, name).scale).toBe(1);
      expect(change(valve, "globe_valve").scale).toBe(1.5);
      expect(valve.scale).toBe(1.5);
    },
  );

  it("should keep only the dimensions the new built-in uses", () => {
    const original = createConfig("two_impeller_agitator", {
      shaftLength: 65,
      impellerDiameter: 30,
      impellerSpacing: 20,
    });
    const single = change(original, "anchor_agitator");
    expect(single).toMatchObject({ shaftLength: 65, impellerDiameter: 30 });
    expect(single.impellerSpacing).toBeUndefined();
    expect(original.impellerSpacing).toBe(20);
    expect(change(single, "two_impeller_agitator").impellerSpacing).toBeUndefined();
    const custom = Node.changeConfig(single, {
      variant: "symbol",
      spec: { type: "custom", key: uuid.create() },
    });
    expect(custom.shaftLength).toBeUndefined();
    expect(custom.impellerDiameter).toBeUndefined();
    const probe = change(single, "temperature_transmitter");
    expect(probe.shaftLength).toBeUndefined();
    expect(probe.impellerDiameter).toBeUndefined();
    const humid = change({ ...probe, probeDepth: 8 }, "humidity_transmitter");
    expect(humid.probeDepth).toBe(8);
    expect(change(humid, "pressure_transmitter").probeDepth).toBeUndefined();
  });

  it("should drop coil settings when changing to a valve", () => {
    const coil = createConfig("immersion_coil", { turns: 5, tubeSize: 3 });
    const valve = change(coil, "gate_valve");
    expect(valve.turns).toBeUndefined();
    expect(valve.tubeSize).toBeUndefined();
  });

  it("should keep each binding whose state the new symbol has", () => {
    const config = createConfig("solenoid_valve", { states: [ACTIVE] });
    expect(change(config, "ball_valve_pneumatic").states).toEqual([ACTIVE]);
  });

  it("should drop each binding whose state the new symbol lacks", () => {
    const config = createConfig("valve", { states: [ACTIVE] });
    expect(change(config, "check_valve").states).toEqual([]);
  });

  it("should keep and drop the bindings of one node by their state keys", () => {
    const config = createConfig("solenoid_valve", {
      states: [ACTIVE, LEVEL],
      commands: [RESET],
    });
    const next = change(config, "globe_valve");
    expect({ states: next.states, commands: next.commands }).toEqual({
      states: [ACTIVE],
      commands: [],
    });
  });
});
